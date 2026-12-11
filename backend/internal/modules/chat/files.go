package chat

import (
	"context"
	"errors"
	"net/http"
	"strings"

	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
	"simo/internal/platform/httpserver"
	"simo/internal/platform/workspace"
)

type sessionFile struct {
	ID          string            `json:"id"`
	Kind        string            `json:"kind"`
	Name        string            `json:"name"`
	Mime        string            `json:"mime"`
	Size        int64             `json:"size"`
	CreatedAt   int64             `json:"createdAt"`
	Source      map[string]string `json:"source"`
	PreviewURL  string            `json:"previewUrl"`
	DownloadURL string            `json:"downloadUrl"`
}

// handleSessionFiles 聚合本会话任务产物 + 上传附件；按路径去重（M11）。
func (m *Module) handleSessionFiles(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimSpace(r.PathValue("id"))
	if sessionID == "" || !validPathSegment(sessionID) {
		httpserver.WriteStructuredError(w, http.StatusBadRequest, "", "sessionId 非法")
		return
	}
	if m.sessions != nil {
		if _, err := m.sessions.Get(r.Context(), sessionID); err != nil {
			if errors.Is(err, coresession.ErrNotFound) {
				httpserver.WriteStructuredError(w, http.StatusNotFound, "", "会话不存在")
			} else {
				m.log.Error("查询文件所属会话失败", "err", err)
				httpserver.WriteStructuredError(w, http.StatusInternalServerError, "", "读取文件失败")
			}
			return
		}
	}
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	if kind != "" && kind != "artifact" && kind != "upload" && kind != "workspace" {
		httpserver.WriteStructuredError(w, http.StatusBadRequest, "", "kind 只支持 artifact|upload|workspace")
		return
	}
	files, err := m.listSessionFiles(r.Context(), sessionID, kind)
	if err != nil {
		m.log.Error("查询会话文件失败", "err", err, "sessionId", sessionID)
		httpserver.WriteStructuredError(w, http.StatusInternalServerError, "", "读取文件失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "files": files, "total": len(files)})
}

func (m *Module) listSessionFiles(ctx context.Context, sessionID, kind string) ([]sessionFile, error) {
	files := make([]sessionFile, 0, 8)
	seen := make(map[string]bool)
	if kind != "upload" {
		rows, err := m.store.Query(ctx, `SELECT a.id, a.task_id, a.name, a.rel_path, a.mime, a.size, a.created_at,
			a.storage_scope, a.workspace_rel_path
			FROM task_artifacts a LEFT JOIN tasks t ON t.id = a.task_id
			WHERE (t.session_id = ? OR a.task_id = ?) AND a.delivery_kind = 'user_delivery'
			  AND (? <> 'workspace' OR (a.storage_scope = 'workspace' AND a.workspace_rel_path <> ''))
			ORDER BY a.created_at ASC, a.id ASC`, sessionID, "session:"+sessionID, kind)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, taskID, name, relPath, mime, storageScope, workspaceRel string
			var size, createdAt int64
			if err := rows.Scan(&id, &taskID, &name, &relPath, &mime, &size, &createdAt, &storageScope, &workspaceRel); err != nil {
				_ = rows.Close()
				return nil, err
			}
			var sourcePath string
			switch storageScope {
			case coretask.ArtifactStorageWorkspace:
				area, _, err := workspace.ArtifactArea(workspaceRel, sessionID, taskID)
				if err != nil || area != "output" {
					continue
				}
				sourcePath = "workspace/" + filepathToSlash(workspaceRel)
			case coretask.ArtifactStorageArtifacts:
				area, taskScoped, err := workspace.ArtifactArea(relPath, sessionID, taskID)
				if err != nil || !taskScoped || area != "output" {
					continue
				}
				sourcePath = "artifacts/" + filepathToSlash(relPath)
			case "", coretask.ArtifactStorageLegacy:
				if !workspace.ValidArtifactPath(filepathToSlash(relPath)) {
					continue
				}
				sourcePath = "artifacts/" + filepathToSlash(relPath)
			default:
				continue
			}
			key := strings.ToLower(strings.TrimPrefix(sourcePath, "./"))
			if seen[key] {
				continue
			}
			seen[key] = true
			fileKind := "artifact"
			if kind == "workspace" {
				fileKind = "workspace"
			}
			files = append(files, sessionFile{
				ID: "file-artifact-" + id, Kind: fileKind, Name: name, Mime: mime, Size: size,
				CreatedAt:   createdAt,
				Source:      map[string]string{"taskId": taskID, "path": sourcePath},
				PreviewURL:  "/api/artifacts/" + id + "/content?source=files",
				DownloadURL: "/api/artifacts/" + id + "/content?download=1&source=files",
			})
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	if kind == "" || kind == "upload" {
		rows, err := m.store.Query(ctx, `SELECT u.id, u.name, u.rel_path, u.mime, u.size, u.created_at,
			COALESCE((SELECT ma.message_id FROM message_attachments ma WHERE ma.upload_id = u.id ORDER BY ma.rowid ASC LIMIT 1), '')
			FROM uploads u WHERE u.session_id = ? ORDER BY u.created_at ASC, u.id ASC`, sessionID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, name, relPath, mime, messageID string
			var size, createdAt int64
			if err := rows.Scan(&id, &name, &relPath, &mime, &size, &createdAt, &messageID); err != nil {
				_ = rows.Close()
				return nil, err
			}
			key := strings.ToLower("workspace/" + strings.TrimPrefix(filepathToSlash(relPath), "./"))
			if seen[key] {
				continue
			}
			seen[key] = true
			files = append(files, sessionFile{
				ID: "file-upload-" + id, Kind: "upload", Name: name, Mime: mime, Size: size,
				CreatedAt:   createdAt,
				Source:      map[string]string{"messageId": messageID, "uploadId": id, "path": "workspace/" + filepathToSlash(relPath)},
				PreviewURL:  "/api/uploads/" + id + "?preview=1",
				DownloadURL: "/api/uploads/" + id,
			})
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return files, nil
}

func filepathToSlash(path string) string {
	return strings.ReplaceAll(path, "\\", "/")
}
