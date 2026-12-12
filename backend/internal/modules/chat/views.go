package chat

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"simo/internal/core/action"
	"simo/internal/core/eventlog"
	"simo/internal/platform/httpserver"
)

const (
	viewSchemaVersion = 1
	viewMaxBytes      = 256 * 1024
	viewMaxBlocks     = 200
	viewMaxVersions   = 20
)

var viewIDPattern = regexp.MustCompile(`^view-[a-z0-9-]{1,80}$`)

var viewBlockTypes = map[string]bool{
	"chat": true, "form": true, "ask": true, "action": true, "deliverable": true,
	"text": true, "markdown": true, "table": true, "image": true, "progress": true,
	"timeline": true, "dag": true, "kanban": true,
}

var viewBlockAllowedActions = map[string]map[string]bool{
	"chat":        {"chat.send": true, "chat.reply": true, "chat.correct": true, "chat.retract": true},
	"form":        {"chat.send": true, "session.create": true, "schedule.create": true},
	"ask":         {"chat.send": true},
	"action":      {"*": true},
	"deliverable": {"file.preview": true, "file.download": true, "file.delete": true},
	"table":       {"task.get": true, "task.cancel": true, "task.retry": true, "workflow.pause": true, "workflow.resume": true},
	"image":       {},
	"progress":    {"task.cancel": true, "task.retry": true, "workflow.pause": true, "workflow.resume": true},
	"timeline":    {},
	"dag":         {"task.get": true, "task.retry": true, "task.cancel": true},
	"kanban":      {"task.get": true, "task.cancel": true, "task.retry": true, "workflow.resume": true},
}

type viewValidationError struct {
	Code    string
	Message string
	Status  int
}

func (e *viewValidationError) Error() string { return e.Message }

func newViewError(code, message string, status int) *viewValidationError {
	return &viewValidationError{Code: code, Message: message, Status: status}
}

func viewActionError(err error) error {
	var viewErr *viewValidationError
	if ok := errors.As(err, &viewErr); ok {
		return &actionError{Code: viewErr.Code, Message: viewErr.Message, Status: viewErr.Status}
	}
	return err
}

func (m *Module) registerViewHTTP(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/views", m.handleViewList)
	mux.HandleFunc("GET /api/views/{id}", m.handleViewGet)
	mux.HandleFunc("GET /api/views/{id}/versions", m.handleViewVersions)
	mux.HandleFunc("GET /api/views/{id}/versions/{v}", m.handleViewVersionGet)
	mux.HandleFunc("GET /api/views/{id}/render-state", m.handleViewRenderState)
}

func (m *Module) handleViewList(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	if sessionID == "" {
		httpserver.WriteJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": map[string]any{"code": "bad_request", "message": "sessionId 不能为空"}})
		return
	}
	result, err := m.listViewPages(r.Context(), sessionID)
	if err != nil {
		m.writeViewError(w, err)
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, result)
}

func (m *Module) listViewPages(ctx context.Context, sessionID string) (map[string]any, error) {
	rows, err := m.store.Query(ctx, `SELECT id,title,current_version,status,created_at,updated_at FROM view_pages
		WHERE session_id=? AND status='active' ORDER BY updated_at DESC`, sessionID)
	if err != nil {
		return nil, newViewError("VIEW_READ_FAILED", "读取视图失败", 500)
	}
	defer rows.Close()
	pages := make([]map[string]any, 0, 8)
	for rows.Next() {
		var id, title, statusValue string
		var version int
		var createdAt, updatedAt int64
		if err := rows.Scan(&id, &title, &version, &statusValue, &createdAt, &updatedAt); err != nil {
			return nil, newViewError("VIEW_READ_FAILED", "读取视图失败", 500)
		}
		pages = append(pages, map[string]any{"id": id, "title": title, "version": version,
			"status": statusValue, "createdAt": createdAt, "updatedAt": updatedAt})
	}
	if err := rows.Err(); err != nil {
		return nil, newViewError("VIEW_READ_FAILED", "读取视图失败", 500)
	}
	return map[string]any{"ok": true, "views": pages, "pages": pages, "items": pages, "total": len(pages)}, nil
}

func (m *Module) loadViewPage(ctx context.Context, id string) (map[string]any, string, int, string, error) {
	var schemaJSON, sessionID, statusValue, title string
	var version int
	var updatedAt int64
	err := m.store.QueryRow(ctx, `SELECT schema_json,session_id,status,title,current_version,updated_at
		FROM view_pages WHERE id=?`, id).Scan(&schemaJSON, &sessionID, &statusValue, &title, &version, &updatedAt)
	if err == sql.ErrNoRows {
		return nil, "", 0, "", newViewError("VIEW_NOT_FOUND", "视图不存在", http.StatusNotFound)
	}
	if err != nil {
		return nil, "", 0, "", err
	}
	if statusValue == "deleted" {
		return nil, sessionID, version, statusValue, newViewError("VIEW_DELETED", "视图已删除", http.StatusGone)
	}
	schema := map[string]any{}
	if err := json.Unmarshal([]byte(schemaJSON), &schema); err != nil {
		return nil, sessionID, version, statusValue, err
	}
	return schema, sessionID, version, statusValue, nil
}

func (m *Module) requestedView(ctx context.Context, session, id string) (map[string]any, string, int, string, error) {
	schema, owner, version, status, err := m.loadViewPage(ctx, id)
	if session != "" && owner != "" && owner != session {
		return nil, "", 0, "", newViewError("VIEW_CROSS_SESSION_DENIED", "视图属于其他会话", http.StatusForbidden)
	}
	return schema, owner, version, status, err
}

func (m *Module) handleViewGet(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	schema, sessionID, version, _, err := m.requestedView(r.Context(), r.URL.Query().Get("sessionId"), id)
	if err != nil {
		m.writeViewError(w, err)
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "sessionId": sessionID,
		"version": version, "title": stringArg(schema, "title"), "schema": schema,
		"view": map[string]any{"id": id, "sessionId": sessionID, "version": version, "schema": schema}})
	if m.events != nil {
		_, _ = m.events.Append(r.Context(), eventlog.TypeViewRender, map[string]any{
			"pageId": id, "sessionId": sessionID, "version": version,
		})
	}
}

func (m *Module) handleViewVersions(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	result, err := m.listViewVersions(r.Context(), r.URL.Query().Get("sessionId"), id)
	if err != nil {
		m.writeViewError(w, err)
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, result)
}

func (m *Module) listViewVersions(ctx context.Context, sessionID, id string) (map[string]any, error) {
	if _, _, _, _, err := m.requestedView(ctx, sessionID, id); err != nil {
		return nil, err
	}
	rows, err := m.store.Query(ctx, `SELECT version,created_by,created_at,base_version,reason,schema_hash
		FROM view_versions WHERE page_id=? ORDER BY version DESC`, id)
	if err != nil {
		return nil, newViewError("VIEW_READ_FAILED", "读取版本失败", 500)
	}
	defer rows.Close()
	versions := make([]map[string]any, 0, 8)
	for rows.Next() {
		var version, baseVersion int
		var createdBy, reason, hash string
		var createdAt int64
		if err := rows.Scan(&version, &createdBy, &createdAt, &baseVersion, &reason, &hash); err != nil {
			return nil, newViewError("VIEW_READ_FAILED", "读取版本失败", 500)
		}
		versions = append(versions, map[string]any{"version": version, "createdBy": createdBy,
			"createdAt": createdAt, "baseVersion": baseVersion, "reason": reason, "hash": hash})
	}
	if err := rows.Err(); err != nil {
		return nil, newViewError("VIEW_READ_FAILED", "读取版本失败", 500)
	}
	return map[string]any{"ok": true, "versions": versions, "total": len(versions)}, nil
}

func (m *Module) handleViewVersionGet(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	result, err := m.readViewVersion(r.Context(), r.URL.Query().Get("sessionId"), id, atoiDefaultView(r.PathValue("v")))
	if err != nil {
		m.writeViewError(w, err)
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, result)
}

func (m *Module) readViewVersion(ctx context.Context, sessionID, id string, version int) (map[string]any, error) {
	if _, _, _, _, err := m.requestedView(ctx, sessionID, id); err != nil {
		return nil, err
	}
	var schemaJSON string
	var createdAt int64
	var createdBy, reason string
	var baseVersion int
	if err := m.store.QueryRow(ctx, `SELECT schema_json,created_at,created_by,reason,base_version
		FROM view_versions WHERE page_id=? AND version=?`, id, version).Scan(&schemaJSON, &createdAt, &createdBy, &reason, &baseVersion); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = newViewError("VIEW_NOT_FOUND", "版本不存在", http.StatusNotFound)
		}
		return nil, err
	}
	schema := map[string]any{}
	if err := json.Unmarshal([]byte(schemaJSON), &schema); err != nil {
		return nil, newViewError("VIEW_READ_FAILED", "无法读取版本内容", 500)
	}
	return map[string]any{"ok": true, "id": id, "version": version,
		"createdBy": createdBy, "createdAt": createdAt, "reason": reason, "baseVersion": baseVersion, "schema": schema}, nil
}

func (m *Module) handleViewRenderState(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	// Independent adapters may publish updates while another block is resolving.
	// Re-read once if their event sequence or the page version has advanced.
	for attempt := 0; attempt < 2; attempt++ {
		schema, sessionID, version, _, err := m.requestedView(r.Context(), r.URL.Query().Get("sessionId"), id)
		if err != nil {
			m.writeViewError(w, err)
			return
		}
		var asOfSeq int64
		if err := m.store.QueryRow(r.Context(), `SELECT COALESCE(MAX(id),0) FROM events`).Scan(&asOfSeq); err != nil {
			httpserver.WriteError(w, 500, "读取渲染版本失败")
			return
		}
		blocks, _ := schema["blocks"].([]any)
		bindings := make([]map[string]any, 0, len(blocks))
		for _, raw := range blocks {
			block, _ := raw.(map[string]any)
			bindings = append(bindings, m.resolveViewBinding(r.Context(), sessionID, id, block))
		}
		// Read all events within the snapshot window so a valid update cannot
		// short-circuit before damaged data would be checked.
		var currentVersion bool
		var updates int
		err = m.store.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM view_pages WHERE id=? AND current_version=? AND status='active'),
			COUNT(*) FILTER (WHERE COALESCE(NULLIF(json_extract(payload,'$.sessionId'),''),?)=?)
			FROM events WHERE id>? AND type NOT IN (?,?,?,?,?)`,
			id, version, sessionID, sessionID, asOfSeq, eventlog.TypeViewRender, eventlog.TypeViewBindingFailed,
			eventlog.TypeViewBindingDenied, eventlog.TypeViewRendererError, eventlog.TypeActionExecuted).Scan(&currentVersion, &updates)
		if err != nil {
			httpserver.WriteError(w, 500, "核对渲染版本失败")
			return
		}
		if currentVersion && updates == 0 {
			httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "pageId": id, "sessionId": sessionID,
				"version": version, "asOfSeq": asOfSeq, "bindings": bindings, "warnings": []string{}})
			return
		}
	}
	m.writeViewError(w, newViewError("VIEW_RENDER_CHANGED", "数据正在更新，请刷新后查看", http.StatusConflict))
}

func (m *Module) writeViewError(w http.ResponseWriter, err error) {
	var viewErr *viewValidationError
	if errors.As(err, &viewErr) {
		// Keep the existing REST storage-error envelope. Action callers receive
		// their own typed error from viewActionError.
		if viewErr.Code == "VIEW_READ_FAILED" {
			httpserver.WriteError(w, viewErr.Status, viewErr.Message)
			return
		}
		httpserver.WriteJSON(w, viewErr.Status, map[string]any{"ok": false,
			"error": map[string]any{"code": viewErr.Code, "message": viewErr.Message}})
		return
	}
	httpserver.WriteError(w, http.StatusInternalServerError, "视图操作失败")
}

// ---- actions ----

func (m *Module) uiSetView(ctx context.Context, sessionID string, args map[string]any) (map[string]any, error) {
	reason := strings.TrimSpace(stringArg(args, "reason"))
	if reason == "" {
		return nil, newViewError("VIEW_SCHEMA_INVALID", "reason 不能为空", http.StatusBadRequest)
	}
	if requested := strings.TrimSpace(stringArg(args, "sessionId")); requested != "" && requested != sessionID {
		return nil, newViewError("VIEW_CROSS_SESSION_DENIED", "sessionId 必须是当前会话", http.StatusForbidden)
	}
	mode := strings.TrimSpace(stringArg(args, "mode"))
	if mode == "" {
		mode = "create"
	}
	pageID := strings.TrimSpace(stringArg(args, "pageId"))
	baseVersion, err := viewBaseVersion(args)
	if err != nil {
		return nil, err
	}
	dryRun := boolArg(args, "dryRun") || boolArg(args, "dry_run")
	createdBy := strings.TrimSpace(stringArg(args, "createdBy"))
	if createdBy == "" {
		createdBy = "agent"
	}
	var fresh map[string]any
	switch mode {
	case "create", "replace":
		if args["schema"] == nil || remarshalJSON(args["schema"], &fresh) != nil || fresh == nil {
			return nil, newViewError("VIEW_SCHEMA_INVALID", "schema 必须是对象", http.StatusBadRequest)
		}
		if owner := stringArg(fresh, "sessionId"); owner != "" && owner != sessionID {
			return nil, newViewError("VIEW_CROSS_SESSION_DENIED", "schema.sessionId 与当前会话不一致", http.StatusForbidden)
		}
		if pageID == "" {
			pageID = stringArg(fresh, "id")
		}
	case "rollback", "patch":
	default:
		return nil, newViewError("VIEW_SCHEMA_INVALID", "未知的视图保存方式", http.StatusBadRequest)
	}
	if pageID == "" && mode == "create" {
		pageID = "view-" + fmt.Sprintf("%x", time.Now().UnixNano())
	}
	if !viewIDPattern.MatchString(pageID) {
		return nil, newViewError("VIEW_SCHEMA_INVALID", "pageId 不符合 view-[a-z0-9-]", http.StatusBadRequest)
	}

	var result map[string]any
	var updated map[string]any
	err = m.store.Write(ctx, func(tx *sql.Tx) error {
		var owner, status, oldJSON string
		var version int
		err := tx.QueryRowContext(ctx, `SELECT session_id,status,schema_json,current_version FROM view_pages WHERE id=?`, pageID).Scan(&owner, &status, &oldJSON, &version)
		switch {
		case err == sql.ErrNoRows:
			if mode != "create" {
				return newViewError("VIEW_NOT_FOUND", "视图不存在", http.StatusNotFound)
			}
		case err != nil:
			return err
		case owner != sessionID:
			return newViewError("VIEW_CROSS_SESSION_DENIED", "视图属于其他会话", http.StatusForbidden)
		case status == "deleted":
			return newViewError("VIEW_DELETED", "视图已删除", http.StatusGone)
		}
		var schema map[string]any
		switch mode {
		case "rollback":
			target := intArg(args, "targetVersion", 0)
			if target < 1 {
				return newViewError("VIEW_SCHEMA_INVALID", "targetVersion 不合法", http.StatusBadRequest)
			}
			var data string
			if err := tx.QueryRowContext(ctx, `SELECT schema_json FROM view_versions WHERE page_id=? AND version=?`, pageID, target).Scan(&data); err != nil {
				if err == sql.ErrNoRows {
					return newViewError("VIEW_NOT_FOUND", "目标版本不存在", http.StatusNotFound)
				}
				return err
			}
			if err := json.Unmarshal([]byte(data), &schema); err != nil {
				return err
			}
		case "patch":
			patchBase := oldJSON
			if baseVersion >= 0 && baseVersion != version {
				if baseVersion < 1 || baseVersion != version-1 {
					return newViewError("VIEW_BASE_CONFLICT", "baseVersion 已过期", http.StatusConflict)
				}
				// Retry structural edits against their original version. Applying an add
				// or a removal to the committed result changes the patch's meaning.
				if err := tx.QueryRowContext(ctx, `SELECT schema_json FROM view_versions WHERE page_id=? AND version=?`, pageID, baseVersion).Scan(&patchBase); err != nil {
					return err
				}
			}
			var previous map[string]any
			if err := json.Unmarshal([]byte(patchBase), &previous); err != nil {
				return err
			}
			var err error
			schema, err = applyViewPatch(previous, args["patch"])
			if err != nil {
				return err
			}
		default:
			schema = fresh
		}
		schema["id"], schema["sessionId"] = pageID, sessionID
		warnings, err := m.validateView(ctx, sessionID, schema)
		if err != nil {
			return err
		}
		if err := validateViewPageBlocks(schema); err != nil {
			return err
		}
		encoded, err := json.Marshal(schema)
		if err != nil {
			return err
		}
		// An exact retry can observe the version it committed without appending another row.
		replayed := baseVersion >= 0 && baseVersion == version-1
		if oldJSON == string(encoded) && (replayed || (mode != "rollback" && (baseVersion < 0 || baseVersion == version))) {
			result = map[string]any{"pageId": pageID, "version": version, "warnings": warnings, "idempotent": true}
			return nil
		}
		if mode == "create" && version > 0 {
			return newViewError("VIEW_BASE_CONFLICT", "视图已存在", http.StatusConflict)
		}
		if baseVersion >= 0 && baseVersion != version {
			return newViewError("VIEW_BASE_CONFLICT", "baseVersion 已过期", http.StatusConflict)
		}
		if dryRun {
			result = map[string]any{"pageId": pageID, "version": version, "dryRun": true, "warnings": warnings}
			return nil
		}
		newVersion := version + 1
		now := time.Now().UnixMilli()
		hash := viewSchemaHash(schema)
		if version == 0 {
			_, err = tx.ExecContext(ctx, `INSERT INTO view_pages(id,session_id,title,schema_json,current_version,status,created_by,created_at,updated_at) VALUES(?,?,?,?,?,'active',?,?,?)`, pageID, sessionID, stringArg(schema, "title"), string(encoded), newVersion, createdBy, now, now)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE view_pages SET schema_json=?,current_version=?,title=?,updated_at=? WHERE id=? AND session_id=?`, string(encoded), newVersion, stringArg(schema, "title"), now, pageID, sessionID)
		}
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO view_versions(page_id,version,schema_json,created_by,created_at,base_version,reason,schema_hash) VALUES(?,?,?,?,?,?,?,?)`, pageID, newVersion, string(encoded), createdBy, now, version, reason, hash); err != nil {
			return err
		}
		updated = map[string]any{"pageId": pageID, "sessionId": sessionID, "version": newVersion, "baseVersion": version, "mode": mode, "reason": reason, "hash": hash}
		result = map[string]any{"pageId": pageID, "version": newVersion, "warnings": warnings, "schemaHash": hash}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if updated != nil && m.events != nil {
		_, _ = m.events.Append(ctx, eventlog.TypeViewUpdated, updated)
	}
	return result, nil
}

func (m *Module) uiGetView(ctx context.Context, sessionID string, args map[string]any) (map[string]any, error) {
	pageID := strings.TrimSpace(stringArg(args, "pageId"))
	if pageID == "" {
		return nil, newViewError("VIEW_SCHEMA_INVALID", "pageId 不能为空", http.StatusBadRequest)
	}
	schema, actualSession, version, _, err := m.loadViewPage(ctx, pageID)
	if err != nil {
		return nil, err
	}
	if actualSession != sessionID {
		return nil, newViewError("VIEW_CROSS_SESSION_DENIED", "不能读取其他会话的视图", http.StatusForbidden)
	}
	return map[string]any{"pageId": pageID, "sessionId": actualSession, "version": version, "schema": schema}, nil
}

func (m *Module) uiDeleteView(ctx context.Context, sessionID string, args map[string]any) (map[string]any, error) {
	pageID := strings.TrimSpace(stringArg(args, "pageId"))
	if pageID == "" {
		return nil, newViewError("VIEW_SCHEMA_INVALID", "pageId 不能为空", http.StatusBadRequest)
	}
	base, err := viewBaseVersion(args)
	if err != nil {
		return nil, err
	}
	var version int
	err = m.store.Write(ctx, func(tx *sql.Tx) error {
		var owner, status string
		err := tx.QueryRowContext(ctx, `SELECT session_id,current_version,status FROM view_pages WHERE id=?`, pageID).Scan(&owner, &version, &status)
		if errors.Is(err, sql.ErrNoRows) {
			return newViewError("VIEW_NOT_FOUND", "视图不存在", http.StatusNotFound)
		}
		if err != nil {
			return err
		}
		if owner != sessionID {
			return viewDenied()
		}
		if status == "deleted" {
			return newViewError("VIEW_DELETED", "视图已删除", http.StatusGone)
		}
		if base >= 0 && base != version {
			return newViewError("VIEW_BASE_CONFLICT", "视图已经更新", http.StatusConflict)
		}
		_, err = tx.ExecContext(ctx, `UPDATE view_pages SET status='deleted',updated_at=? WHERE id=?`, time.Now().UnixMilli(), pageID)
		return err
	})
	if err != nil {
		return nil, err
	}

	if m.events != nil {
		_, _ = m.events.Append(ctx, eventlog.TypeViewUpdated, map[string]any{
			"pageId": pageID, "sessionId": sessionID, "version": version, "deleted": true,
			"reason": stringArg(args, "reason"),
		})
	}
	return map[string]any{"deleted": true, "pageId": pageID}, nil
}

// ---- validation ----

func (m *Module) validateView(ctx context.Context, sessionID string, schema map[string]any) ([]string, error) {
	warnings := make([]string, 0, 4)
	encoded, err := json.Marshal(schema)
	if err != nil {
		return nil, newViewError("VIEW_SCHEMA_INVALID", "schema 不能序列化", http.StatusBadRequest)
	}
	if len(encoded) > viewMaxBytes {
		return nil, newViewError("VIEW_LIMIT_EXCEEDED", "视图超过 256KB", http.StatusBadRequest)
	}
	if err := validateViewSafe(schema, ""); err != nil {
		return nil, err
	}
	for key := range schema {
		switch key {
		case "schemaVersion", "id", "sessionId", "title", "layout", "blocks", "equivalence", "meta":
		default:
			return nil, newViewError("VIEW_UNKNOWN_FIELD", "未知顶层字段: "+key, http.StatusBadRequest)
		}
	}
	version := intArg(schema, "schemaVersion", 0)
	if version != viewSchemaVersion {
		return nil, newViewError("VIEW_SCHEMA_VERSION_UNSUPPORTED", "仅支持 schemaVersion=1", http.StatusBadRequest)
	}
	if actual := stringArg(schema, "sessionId"); actual != "" && actual != sessionID {
		return nil, newViewError("VIEW_CROSS_SESSION_DENIED", "schema.sessionId 与当前会话不一致", http.StatusForbidden)
	}
	title := stringArg(schema, "title")
	if len([]rune(title)) < 1 || len([]rune(title)) > 80 {
		return nil, newViewError("VIEW_SCHEMA_INVALID", "title 长度必须为 1–80", http.StatusBadRequest)
	}
	if meta, ok := schema["meta"].(map[string]any); ok {
		if createdBy := stringArg(meta, "createdBy"); createdBy != "" && createdBy != "agent" && createdBy != "user" {
			return nil, newViewError("VIEW_SCHEMA_INVALID", "meta.createdBy 只能是 agent|user", http.StatusBadRequest)
		}
	} else {
		return nil, newViewError("VIEW_SCHEMA_INVALID", "meta 必须是对象", http.StatusBadRequest)
	}
	blocks, ok := schema["blocks"].([]any)
	if !ok || len(blocks) == 0 {
		return nil, newViewError("VIEW_SCHEMA_INVALID", "blocks 必须是非空数组", http.StatusBadRequest)
	}
	if len(blocks) > viewMaxBlocks {
		return nil, newViewError("VIEW_LIMIT_EXCEEDED", "块数超过 200", http.StatusBadRequest)
	}
	layout, ok := schema["layout"].(map[string]any)
	if !ok {
		return nil, newViewError("VIEW_SCHEMA_INVALID", "layout 必须是对象", http.StatusBadRequest)
	}
	if kind := stringArg(layout, "kind"); kind != "rows" && kind != "grid" {
		return nil, newViewError("VIEW_SCHEMA_INVALID", "layout.kind 只能是 rows|grid", http.StatusBadRequest)
	}
	if cols := intArg(layout, "columns", 0); cols > 12 || cols < 0 {
		return nil, newViewError("VIEW_LIMIT_EXCEEDED", "grid.columns 不能超过 12", http.StatusBadRequest)
	}
	blockIDs := map[string]bool{}
	hasActionBinding := false
	boundActionNames := map[string]bool{}
	for _, raw := range blocks {
		block, ok := raw.(map[string]any)
		if !ok {
			return nil, newViewError("VIEW_SCHEMA_INVALID", "block 必须是对象", http.StatusBadRequest)
		}
		for key := range block {
			switch key {
			case "id", "type", "props", "data", "actions":
			default:
				return nil, newViewError("VIEW_UNKNOWN_FIELD", "块未知字段: "+key, http.StatusBadRequest)
			}
		}
		blockID := stringArg(block, "id")
		if blockID == "" || len(blockID) > 80 || blockIDs[blockID] {
			return nil, newViewError("VIEW_SCHEMA_INVALID", "block.id 缺失或重复", http.StatusBadRequest)
		}
		blockIDs[blockID] = true
		blockType := stringArg(block, "type")
		if !viewBlockTypes[blockType] {
			return nil, newViewError("VIEW_UNKNOWN_BLOCK", "未知块类型: "+blockType, http.StatusBadRequest)
		}
		props, ok := block["props"].(map[string]any)
		if _, exists := block["props"]; exists && !ok {
			return nil, newViewError("VIEW_SCHEMA_INVALID", "props 必须是对象", http.StatusBadRequest)
		}
		if err := checkViewBlockLimits(blockType, props); err != nil {
			return nil, err
		}
		if _, exists := block["data"]; exists {
			if _, ok := block["data"].(map[string]any); !ok {
				return nil, newViewError("VIEW_SCHEMA_INVALID", "data 必须是对象", http.StatusBadRequest)
			}
		}
		if _, exists := block["actions"]; exists {
			if _, ok := block["actions"].([]any); !ok {
				return nil, newViewError("VIEW_SCHEMA_INVALID", "actions 必须是数组", http.StatusBadRequest)
			}
		}
		if err := validateViewSafe(props, blockType); err != nil {
			return nil, err
		}
		if data, ok := block["data"].(map[string]any); ok {
			if err := m.validateViewBinding(ctx, sessionID, data); err != nil {
				return nil, err
			}
		}
		if actions, ok := block["actions"].([]any); ok && len(actions) > 0 {
			hasActionBinding = true
			if err := m.validateViewActions(blockType, actions); err != nil {
				return nil, err
			}
			for _, rawAction := range actions {
				if actionMap, ok := rawAction.(map[string]any); ok {
					boundActionNames[stringArg(actionMap, "action")] = true
				}
			}
		}
		if data, ok := block["data"].(map[string]any); ok {
			boundActionNames[stringArg(data, "action")] = true
		}
	}
	if _, exists := layout["areas"]; exists {
		if _, ok := layout["areas"].([]any); !ok {
			return nil, newViewError("VIEW_SCHEMA_INVALID", "layout.areas 必须是数组", http.StatusBadRequest)
		}
	}
	if areas, ok := layout["areas"].([]any); ok {
		if len(areas) > 200 {
			return nil, newViewError("VIEW_LIMIT_EXCEEDED", "layout.areas 超过 200", http.StatusBadRequest)
		}
		seen := map[string]bool{}
		for _, raw := range areas {
			area, _ := raw.(map[string]any)
			blockID := stringArg(area, "block")
			if blockID == "" || !blockIDs[blockID] || seen[blockID] {
				return nil, newViewError("VIEW_SCHEMA_INVALID", "layout.areas 必须恰好覆盖每个 block 一次", http.StatusBadRequest)
			}
			seen[blockID] = true
		}
		if len(seen) != len(blockIDs) {
			return nil, newViewError("VIEW_SCHEMA_INVALID", "layout.areas 必须恰好覆盖每个 block 一次", http.StatusBadRequest)
		}
	}
	equivalence, _ := schema["equivalence"].(map[string]any)
	chatPrompt := strings.TrimSpace(stringArg(equivalence, "chatPrompt"))
	if hasActionBinding && chatPrompt == "" {
		return nil, newViewError("VIEW_EQUIVALENCE_MISSING", "含动作绑定的页面必须提供 equivalence.chatPrompt", http.StatusBadRequest)
	}
	if chatPrompt != "" {
		if len([]rune(chatPrompt)) > 500 {
			return nil, newViewError("VIEW_LIMIT_EXCEEDED", "chatPrompt 超过 500 字", http.StatusBadRequest)
		}
		for _, word := range []string{"点击", "拖拽", "按钮", "下拉框"} {
			if strings.Contains(chatPrompt, word) {
				return nil, newViewError("VIEW_EQUIVALENCE_MISSING", "chatPrompt 不能只描述 UI 操作", http.StatusBadRequest)
			}
		}
	}
	if seq, ok := equivalence["actionSequence"].([]any); ok {
		seqNames := map[string]bool{}
		for _, raw := range seq {
			item, _ := raw.(map[string]any)
			name := stringArg(item, "action")
			if _, exists := action.Find(name); !exists {
				return nil, newViewError("VIEW_ACTION_UNKNOWN", "等价动作不存在: "+name, http.StatusBadRequest)
			}
			if !boundActionNames[name] {
				return nil, newViewError("VIEW_EQUIVALENCE_MISMATCH", "actionSequence 包含未绑定动作: "+name, http.StatusBadRequest)
			}
			seqNames[name] = true
		}
		for name := range boundActionNames {
			if !seqNames[name] {
				return nil, newViewError("VIEW_EQUIVALENCE_MISMATCH", "actionSequence 缺少绑定动作: "+name, http.StatusBadRequest)
			}
		}
	}
	if len(warnings) == 0 && len(blocks) > 50 {
		warnings = append(warnings, "块数较多，建议拆分页面")
	}
	return warnings, nil
}

// Pages and message cards share block schemas but have different presentation budgets.
func validateViewPageBlocks(schema map[string]any) error {
	blocks, _ := schema["blocks"].([]any)
	limits := map[string]int{"ask": 1, "action": 30, "image": 10, "progress": 20}
	counts := map[string]int{}
	for _, raw := range blocks {
		block, _ := raw.(map[string]any)
		kind := stringArg(block, "type")
		if limit, ok := limits[kind]; ok {
			counts[kind]++
			if counts[kind] > limit {
				return newViewError("VIEW_LIMIT_EXCEEDED", fmt.Sprintf("每个页面最多包含 %d 个 %s 块", limit, kind), http.StatusBadRequest)
			}
		}
		if kind == "image" {
			props, _ := block["props"].(map[string]any)
			if strings.TrimSpace(stringArg(props, "alt")) == "" {
				return newViewError("VIEW_SCHEMA_INVALID", "图片必须有替代文本", http.StatusBadRequest)
			}
		}
	}
	return nil
}

func checkViewBlockLimits(kind string, props map[string]any) error {
	limit := func(key string, max int) error {
		if values, ok := props[key].([]any); ok && len(values) > max {
			return newViewError("VIEW_LIMIT_EXCEEDED", key+" 超过允许的数量", http.StatusBadRequest)
		}
		if n := intArg(props, key, 0); n < 0 || n > max {
			return newViewError("VIEW_LIMIT_EXCEEDED", key+" 超过允许的范围", http.StatusBadRequest)
		}
		return nil
	}
	switch kind {
	case "form":
		return limit("fields", 20)
	case "table":
		if err := limit("columns", 12); err != nil {
			return err
		}
		return limit("pageSize", 100)
	case "timeline":
		return limit("maxItems", 100)
	case "ask":
		if n := len([]rune(stringArg(props, "question"))); n > 300 {
			return newViewError("VIEW_LIMIT_EXCEEDED", "问题过长", http.StatusBadRequest)
		}
		if options, ok := props["options"].([]any); ok && (len(options) < 2 || len(options) > 5) {
			return newViewError("VIEW_LIMIT_EXCEEDED", "选项数量应为 2–5", http.StatusBadRequest)
		}
	case "action":
		if len([]rune(stringArg(props, "label"))) > 40 {
			return newViewError("VIEW_LIMIT_EXCEEDED", "操作标签过长", http.StatusBadRequest)
		}
	case "text":
		if len(stringArg(props, "text")) > 8*1024 {
			return newViewError("VIEW_LIMIT_EXCEEDED", "文本块超过 8KB", http.StatusBadRequest)
		}
	case "markdown":
		if len(stringArg(props, "markdown")) > 32*1024 {
			return newViewError("VIEW_LIMIT_EXCEEDED", "Markdown 块超过 32KB", http.StatusBadRequest)
		}
	}
	return nil
}

func (m *Module) validateViewBinding(ctx context.Context, sessionID string, data map[string]any) error {
	name := stringArg(data, "action")
	definition, ok := action.Find(name)
	if !ok {
		return newViewError("VIEW_ACTION_UNKNOWN", "数据绑定动作不存在: "+name, http.StatusBadRequest)
	}
	if !definition.ReadOnly {
		return newViewError("VIEW_BINDING_INVALID", "数据绑定只能引用只读动作: "+name, http.StatusBadRequest)
	}
	if _, exists := data["args"]; exists {
		if _, ok := data["args"].(map[string]any); !ok {
			return newViewError("VIEW_BINDING_INVALID", "args 必须是对象", http.StatusBadRequest)
		}
	}
	if args, ok := data["args"].(map[string]any); ok {
		for key, raw := range args {
			value, _ := raw.(string)
			if key == "sessionId" && value != "" && value != "$session" && value != sessionID {
				return newViewError("VIEW_CROSS_SESSION_DENIED", "禁止绑定其他会话数据", http.StatusForbidden)
			}
		}
	}
	if raw, exists := data["refresh"]; exists {
		refresh, ok := raw.(map[string]any)
		if !ok {
			return newViewError("VIEW_BINDING_INVALID", "refresh 必须是对象", http.StatusBadRequest)
		}
		for key, val := range refresh {
			switch key {
			case "on":
				events, ok := val.([]any)
				if !ok || len(events) == 0 {
					return newViewError("VIEW_BINDING_INVALID", "refresh.on 必须是非空事件列表", http.StatusBadRequest)
				}
				for _, event := range events {
					switch event {
					case "view.open", "view.refresh", "ws:task.updated", "ws:workflow.updated", "ws:message.created":
					default:
						return newViewError("VIEW_BINDING_INVALID", "refresh.on 含有不支持的事件", http.StatusBadRequest)
					}
				}
			case "maxEverySec":
				n := intArg(refresh, key, 0)
				if n < 1 {
					return newViewError("VIEW_BINDING_INVALID", "maxEverySec 必须是正整数", http.StatusBadRequest)
				}
				if number, ok := val.(float64); ok && number != float64(n) {
					return newViewError("VIEW_BINDING_INVALID", "maxEverySec 必须是正整数", http.StatusBadRequest)
				}
			default:
				return newViewError("VIEW_UNKNOWN_FIELD", "未知刷新选项: "+key, http.StatusBadRequest)
			}
		}
	}
	if _, err := projectViewData(nil, stringArg(data, "select"), data["fields"]); err != nil {
		return err
	}
	return nil
}

func (m *Module) validateViewActions(blockType string, actions []any) error {
	allowed := viewBlockAllowedActions[blockType]
	seen := map[string]bool{}
	for _, raw := range actions {
		item, ok := raw.(map[string]any)
		if !ok {
			return newViewError("VIEW_SCHEMA_INVALID", "action 绑定必须是对象", http.StatusBadRequest)
		}
		id := stringArg(item, "id")
		if id == "" || seen[id] {
			return newViewError("VIEW_SCHEMA_INVALID", "action.id 缺失或重复", http.StatusBadRequest)
		}
		seen[id] = true
		name := stringArg(item, "action")
		definition, exists := action.Find(name)
		if !exists || definition.Disabled {
			return newViewError("VIEW_ACTION_UNKNOWN", "动作不存在: "+name, http.StatusBadRequest)
		}
		if !allowed["*"] && !allowed[name] {
			return newViewError("VIEW_ACTION_NOT_ALLOWED", "块不允许该动作: "+name, http.StatusBadRequest)
		}
		confirm := stringArg(item, "confirm")
		if confirm == "none" && definition.Confirmation != "none" {
			return newViewError("VIEW_ACTION_NOT_ALLOWED", "不能降低动作的确认等级", http.StatusBadRequest)
		}
		if confirm != "" && confirm != "none" && confirm != "risk" && confirm != "always" {
			return newViewError("VIEW_SCHEMA_INVALID", "confirm 只能是 none|risk|always", http.StatusBadRequest)
		}
	}
	return nil
}

func validateViewSafe(value any, blockType string) error {
	return validateViewValue(value, blockType, "")
}

func validateViewValue(value any, blockType, path string) error {
	switch item := value.(type) {
	case map[string]any:
		for key, child := range item {
			lower := strings.ToLower(strings.TrimSpace(key))
			switch lower {
			case "html", "script", "jsx", "component", "eval", "style", "classname", "iframe", "onclick", "onload", "onerror":
				return newViewError("VIEW_UNSAFE_CONTENT", "禁止可执行/样式字段: "+key, http.StatusBadRequest)
			}
			refreshEvents := path == "blocks[].data.refresh" && key == "on"
			if strings.HasPrefix(lower, "on") && !refreshEvents {
				return newViewError("VIEW_UNSAFE_CONTENT", "禁止事件属性: "+key, http.StatusBadRequest)
			}
			if strings.EqualFold(blockType, "image") && lower == "src" {
				src, _ := child.(string)
				if !strings.HasPrefix(src, "artifact:") && !strings.HasPrefix(src, "attachment:") {
					return newViewError("VIEW_UNSAFE_CONTENT", "图片只允许 artifact/attachment 引用", http.StatusBadRequest)
				}
			}
			childPath := key
			if path != "" {
				childPath = path + "." + key
			}
			if err := validateViewValue(child, blockType, childPath); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range item {
			if err := validateViewValue(child, blockType, path+"[]"); err != nil {
				return err
			}
		}
	case string:
		lower := strings.ToLower(item)
		for _, forbidden := range []string{"<script", "<iframe", "<style", "javascript:", "data:text/html", "{{", "}}"} {
			if strings.Contains(lower, forbidden) {
				return newViewError("VIEW_UNSAFE_CONTENT", "禁止可执行内容", http.StatusBadRequest)
			}
		}
	}
	return nil
}

func applyViewPatch(schema map[string]any, raw any) (map[string]any, error) {
	patch, ok := raw.(map[string]any)
	if !ok {
		return nil, newViewError("VIEW_SCHEMA_INVALID", "patch 必须是对象", http.StatusBadRequest)
	}
	ops, ok := patch["ops"].([]any)
	if !ok || len(ops) == 0 {
		return nil, newViewError("VIEW_SCHEMA_INVALID", "patch.ops 不能为空", http.StatusBadRequest)
	}
	out := deepCopyMap(schema)
	blocks, _ := out["blocks"].([]any)
	for _, rawOp := range ops {
		op, _ := rawOp.(map[string]any)
		switch stringArg(op, "op") {
		case "set_page_props":
			if title := stringArg(op, "title"); title != "" {
				out["title"] = title
			}
		case "replace_blocks":
			next, ok := op["blocks"].([]any)
			if !ok {
				return nil, newViewError("VIEW_SCHEMA_INVALID", "replace_blocks.blocks 非法", http.StatusBadRequest)
			}
			blocks = next
			out["blocks"] = blocks
		case "set_block_props":
			block := findViewBlock(blocks, stringArg(op, "blockId"))
			if block == nil {
				return nil, newViewError("VIEW_SCHEMA_INVALID", "patch 目标块不存在", http.StatusBadRequest)
			}
			block["props"] = op["props"]
		case "set_block_actions":
			block := findViewBlock(blocks, stringArg(op, "blockId"))
			if block == nil {
				return nil, newViewError("VIEW_SCHEMA_INVALID", "patch 目标块不存在", http.StatusBadRequest)
			}
			block["actions"] = op["actions"]
		case "add_block":
			block, ok := op["block"].(map[string]any)
			if !ok {
				return nil, newViewError("VIEW_SCHEMA_INVALID", "add_block.block 非法", http.StatusBadRequest)
			}
			after := stringArg(op, "after")
			position := len(blocks)
			if after != "" {
				position = -1
				for index, raw := range blocks {
					existing, _ := raw.(map[string]any)
					if stringArg(existing, "id") == after {
						position = index + 1
						break
					}
				}
			}
			if position < 0 {
				return nil, newViewError("VIEW_SCHEMA_INVALID", "patch 前置块不存在", http.StatusBadRequest)
			}
			blocks = append(blocks[:position], append([]any{block}, blocks[position:]...)...)
			out["blocks"] = blocks
		case "remove_block":
			target := stringArg(op, "blockId")
			filtered := make([]any, 0, len(blocks))
			found := false
			for _, raw := range blocks {
				block, _ := raw.(map[string]any)
				if stringArg(block, "id") == target {
					found = true
					continue
				}
				filtered = append(filtered, raw)
			}
			if !found {
				return nil, newViewError("VIEW_SCHEMA_INVALID", "patch 目标块不存在", http.StatusBadRequest)
			}
			blocks = filtered
			out["blocks"] = blocks
		default:
			return nil, newViewError("VIEW_SCHEMA_INVALID", "不支持的 patch op", http.StatusBadRequest)
		}
	}
	// Preserve geometry for retained blocks, and keep the layout valid after a structural patch.
	layout, _ := out["layout"].(map[string]any)
	if areas, ok := layout["areas"].([]any); ok {
		previous := map[string]any{}
		for _, raw := range areas {
			area, _ := raw.(map[string]any)
			previous[stringArg(area, "block")] = area
		}
		next := make([]any, 0, len(blocks))
		for _, raw := range blocks {
			b, _ := raw.(map[string]any)
			id := stringArg(b, "id")
			area := previous[id]
			if area == nil {
				area = map[string]any{"block": id}
			}
			next = append(next, area)
		}
		layout["areas"] = next
	}
	return out, nil
}

func findViewBlock(blocks []any, id string) map[string]any {
	for _, raw := range blocks {
		block, _ := raw.(map[string]any)
		if stringArg(block, "id") == id {
			return block
		}
	}
	return nil
}

func deepCopyMap(value map[string]any) map[string]any {
	encoded, _ := json.Marshal(value)
	out := map[string]any{}
	_ = json.Unmarshal(encoded, &out)
	return out
}

func remarshalJSON(raw any, out *map[string]any) error {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, out)
}

func viewSchemaHash(schema map[string]any) string {
	encoded, _ := json.Marshal(schema)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func viewBaseVersion(args map[string]any) (int, error) {
	raw, ok := args["baseVersion"]
	if !ok {
		return -1, nil
	}
	base := intArg(args, "baseVersion", -1)
	if n, isFloat := raw.(float64); base < 0 || (isFloat && n != float64(base)) {
		return -1, newViewError("VIEW_SCHEMA_INVALID", "baseVersion 必须是非负整数", http.StatusBadRequest)
	}
	return base, nil
}

func atoiDefaultView(raw string) int {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0
	}
	return value
}
