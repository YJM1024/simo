package chat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	coresession "simo/internal/core/session"
	"simo/internal/platform/workspace"
)

const maxUploadActionContentBytes = 32 * 1024

// executeFilesAction exposes the existing session file projection and upload
// read contract to registered actions. The session scope always comes from the
// caller; action arguments cannot select another session or an arbitrary path.
func (m *Module) executeFilesAction(ctx context.Context, sessionID, name string, args map[string]any) (any, error) {
	sessionID = strings.TrimSpace(sessionID)
	switch name {
	case "file.deliverables", "session.deliverables":
		service, ok := m.taskSvc.(interface {
			ActionDeliverables(context.Context, string, string, int, int, bool) (any, error)
		})
		if !ok {
			return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "交付物读取不可用", Status: http.StatusNotImplemented}
		}
		limit, validLimit := filesActionInteger(args, "limit", 20)
		if !validLimit {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "limit 必须是整数", Status: http.StatusBadRequest}
		}
		if limit < 1 || limit > 100 {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "limit 必须在 1..100", Status: http.StatusBadRequest}
		}
		if name == "file.deliverables" {
			if ctx.Value(localDecisionKey{}) != true {
				return nil, &actionError{Code: "FORBIDDEN", Message: "全局交付物仅允许已授权的操作员读取", Status: http.StatusForbidden}
			}
			if strings.TrimSpace(stringArg(args, "sessionId")) != "" || strings.TrimSpace(stringArg(args, "session")) != "" {
				return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "全局交付物查询不接受会话参数", Status: http.StatusBadRequest}
			}
			offset, validOffset := filesActionInteger(args, "offset", 0)
			if !validOffset {
				return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "offset 必须是整数", Status: http.StatusBadRequest}
			}
			if offset < 0 {
				return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "offset 必须大于等于 0", Status: http.StatusBadRequest}
			}
			result, err := service.ActionDeliverables(ctx, "", "", limit, offset, true)
			return result, filesActionServiceError(err)
		}
		if sessionID == "" || !validPathSegment(sessionID) {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "会话交付物读取要求有效的当前会话", Status: http.StatusBadRequest}
		}
		if requestedID := strings.TrimSpace(stringArg(args, "id")); requestedID != "" && requestedID != sessionID {
			return nil, &actionError{Code: "FORBIDDEN", Message: "不能读取其他会话的交付物", Status: http.StatusForbidden}
		}
		result, err := service.ActionDeliverables(ctx, sessionID, strings.TrimSpace(stringArg(args, "taskId")), limit, 0, false)
		return result, filesActionServiceError(err)
	case "session.files", "file.upload-meta", "file.upload-get":
		if sessionID == "" || !validPathSegment(sessionID) {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "会话文件读取要求有效的当前会话", Status: http.StatusBadRequest}
		}
	}
	switch name {
	case "session.files":
		if m.sessions != nil {
			if _, err := m.sessions.Get(ctx, sessionID); err != nil {
				if errors.Is(err, coresession.ErrNotFound) {
					return nil, &actionError{Code: "NOT_FOUND", Message: "会话不存在", Status: http.StatusNotFound}
				}
				return nil, err
			}
		}
		kind := strings.TrimSpace(stringArg(args, "kind"))
		if kind != "" && kind != "artifact" && kind != "upload" && kind != "workspace" {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "kind 只支持 artifact|upload|workspace", Status: http.StatusBadRequest}
		}
		files, err := m.listSessionFiles(ctx, sessionID, kind)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "files": files, "total": len(files)}, nil
	case "file.upload-meta", "file.upload-get":
		id := strings.TrimSpace(stringArg(args, "id"))
		if id == "" {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "需要上传文件 id", Status: http.StatusBadRequest}
		}
		att, err := m.getUpload(ctx, id)
		if errors.Is(err, errUploadNotFound) || (err == nil && att.SessionID != sessionID) {
			// Do not reveal whether an upload ID exists in another session.
			return nil, &actionError{Code: "FILE_NOT_FOUND", Message: "本会话没有该上传文件", Status: http.StatusNotFound}
		}
		if err != nil {
			return nil, err
		}
		metadata := map[string]any{
			"id": att.ID, "name": att.Name, "mime": att.Mime,
			"size": att.Size, "createdAt": att.CreatedAt,
		}
		if name == "file.upload-meta" {
			return map[string]any{"upload": metadata}, nil
		}
		if m.sandbox == nil || !validPathSegment(att.SessionID) ||
			path.Dir(att.RelPath) != path.Join(uploadsRoot, att.SessionID) || !validPathSegment(path.Base(att.RelPath)) {
			return nil, &actionError{Code: "FILE_NOT_FOUND", Message: "本会话没有该上传文件", Status: http.StatusNotFound}
		}
		file, err := workspace.OpenStoredFile(m.sandbox.Workspace, filepath.Join(m.sandbox.Workspace, filepath.FromSlash(att.RelPath)))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, &actionError{Code: "FILE_NOT_FOUND", Message: "上传文件内容不存在", Status: http.StatusNotFound}
			}
			return nil, &actionError{Code: "FILE_READ_FAILED", Message: "无法读取上传文件", Status: http.StatusInternalServerError}
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return nil, &actionError{Code: "FILE_NOT_FOUND", Message: "上传文件内容不存在", Status: http.StatusNotFound}
		}
		if info.Size() > maxUploadActionContentBytes {
			return nil, uploadActionTooLarge(att.ID)
		}
		contents, err := io.ReadAll(io.LimitReader(file, maxUploadActionContentBytes+1))
		if err != nil {
			return nil, &actionError{Code: "FILE_READ_FAILED", Message: "无法读取上传文件", Status: http.StatusInternalServerError}
		}
		if len(contents) > maxUploadActionContentBytes {
			return nil, uploadActionTooLarge(att.ID)
		}
		result := map[string]any{"upload": metadata}
		if utf8.Valid(contents) {
			result["content"] = string(contents)
			result["encoding"] = "utf-8"
		} else {
			result["contentBase64"] = base64.StdEncoding.EncodeToString(contents)
			result["encoding"] = "base64"
		}
		encoded, err := json.Marshal(result)
		if err != nil || len(encoded) > maxToolOutputBytes {
			return nil, uploadActionTooLarge(att.ID)
		}
		return result, nil
	default:
		return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "文件动作尚未实现", Status: http.StatusNotImplemented}
	}
}

func filesActionServiceError(err error) error {
	if err == nil {
		return nil
	}
	var actionErr *actionError
	if errors.As(err, &actionErr) {
		return err
	}
	return taskActionError(err)
}

func filesActionInteger(args map[string]any, key string, fallback int) (int, bool) {
	value, exists := args[key]
	if !exists {
		return fallback, true
	}
	switch number := value.(type) {
	case int:
		return number, true
	case int64:
		maxInt := int64(^uint(0) >> 1)
		minInt := -maxInt - 1
		if number < minInt || number > maxInt {
			return 0, false
		}
		converted := int(number)
		return converted, true
	case float64:
		if math.IsNaN(number) || math.IsInf(number, 0) || math.Trunc(number) != number {
			return 0, false
		}
		intLimit := math.Ldexp(1, strconv.IntSize-1)
		if number < -intLimit || number >= intLimit {
			return 0, false
		}
		converted := int(number)
		return converted, float64(converted) == number
	default:
		return 0, false
	}
}

func uploadActionTooLarge(id string) *actionError {
	return &actionError{
		Code: "FILE_CONTENT_TOO_LARGE", Status: http.StatusRequestEntityTooLarge,
		Message: "文件超过动作读取上限；请使用正式下载地址 /api/uploads/" + id + " 获取完整内容",
	}
}
