// Package system exposes the local operator's runtime and data maintenance.
package system

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/platform/config"
	"simo/internal/platform/httpserver"
	"simo/internal/platform/sqlite"
)

var Version = "m1"

type Service struct {
	cfg            config.Config
	db             *sqlite.DB
	runtimeLogs    *RuntimeLogs
	backupSnapshot func(context.Context, string, func() error) error
	verifyArchive  func(context.Context, string, string) (string, error)
	verifySchema   func(context.Context, string, string) error
	appendEvent    func(context.Context, string, any) (eventlog.Event, error)
	auditRead      func(context.Context, int, int64) ([]auditEvent, int64, error)
	portableSource func() (packageInfo, string)
	writePortable  func(context.Context, io.Writer, packageInfo, string) error
	now            func() time.Time
	mu             sync.Mutex
}

func New(cfg config.Config, db *sqlite.DB, events *eventlog.Logger) *Service {
	s := &Service{cfg: cfg, db: db, now: time.Now, portableSource: portableInfo, writePortable: writePortableZip,
		verifyArchive: verifyBackup, verifySchema: sqlite.VerifyCompatibleSnapshot}
	s.auditRead = s.auditPage
	if db != nil {
		s.backupSnapshot = func(ctx context.Context, image string, consume func() error) error {
			return db.Snapshot(ctx, image, consume)
		}
	}
	if events != nil {
		s.appendEvent = events.Append
	}
	return s
}

func (s *Service) SetRuntimeLogs(logs *RuntimeLogs) { s.runtimeLogs = logs }

func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/system/info", httpserver.RequireOperator(s.info))
	mux.HandleFunc("GET /api/system/audit", httpserver.RequireOperator(s.audit))
	mux.HandleFunc("GET /api/system/logs", httpserver.RequireOperator(s.runtimeLogPage))
	mux.HandleFunc("GET /api/settings/model", httpserver.RequireOperator(s.getModel))
	mux.HandleFunc("PUT /api/settings/model", httpserver.RequireOperator(s.putModel))
	s.registerBackups(mux)
	s.registerPortable(mux)
}

func (s *Service) info(w http.ResponseWriter, _ *http.Request) {
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{
		"ok": true, "version": Version, "os": runtime.GOOS, "arch": runtime.GOARCH,
		"listenAddress": s.cfg.Addr, "localOnly": s.cfg.AccessToken == "", "dataDirectory": s.cfg.Home,
		"databasePath": s.db.Path(), "backupDirectory": filepath.Join(s.cfg.Home, "backups"),
	})
}

type modelState struct {
	Mode                 string                 `json:"mode"`
	Provider             string                 `json:"provider"`
	Name                 string                 `json:"name"`
	MaxOutputTokens      int                    `json:"maxOutputTokens"`
	CredentialConfigured bool                   `json:"credentialConfigured"`
	Editable             bool                   `json:"editable"`
	ModeEditable         bool                   `json:"modeEditable"`
	NameEditable         bool                   `json:"nameEditable"`
	Pending              *config.ModelSelection `json:"pending,omitempty"`
	RestartRequired      bool                   `json:"restartRequired"`
}

func (s *Service) model() (modelState, error) {
	active := config.ModelSelection{Mode: s.cfg.ModelMode, Name: s.cfg.LLM.Model}
	name, provider := active.Name, config.DefaultProvider
	if active.Mode == config.ModelMock {
		name, provider = "mock-provider", "mock"
	}
	state := modelState{
		Mode: active.Mode, Provider: provider, Name: name, MaxOutputTokens: s.cfg.LLM.MaxOutputTokens,
		CredentialConfigured: s.cfg.LLM.APIKey != "", Editable: !s.cfg.ModelModeLocked || !s.cfg.ModelNameLocked,
		ModeEditable: !s.cfg.ModelModeLocked, NameEditable: !s.cfg.ModelNameLocked,
	}
	pending, err := config.ReadModelSelection(s.cfg.Home)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return modelState{}, err
	}
	if s.cfg.ModelModeLocked {
		pending.Mode = active.Mode
	}
	if s.cfg.ModelNameLocked {
		pending.Name = active.Name
	}
	if pending != active {
		state.Pending, state.RestartRequired = &pending, true
	}
	return state, nil
}

func (s *Service) getModel(w http.ResponseWriter, _ *http.Request) {
	model, err := s.model()
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取模型设置失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "model": model})
}

func (s *Service) putModel(w http.ResponseWriter, r *http.Request) {
	var selection config.ModelSelection
	if err := decodeJSON(r, &selection); err != nil {
		httpserver.WriteError(w, http.StatusBadRequest, "请求体不是合法的模型设置")
		return
	}
	selection.Mode, selection.Name = strings.TrimSpace(selection.Mode), strings.TrimSpace(selection.Name)
	if selection.Mode == config.ModelMock && (selection.Name == "" || selection.Name == "mock-provider") {
		selection.Name = s.cfg.LLM.Model
	}
	if err := selection.Validate(); err != nil {
		httpserver.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.cfg.ModelModeLocked && selection.Mode != s.cfg.ModelMode || s.cfg.ModelNameLocked && selection.Name != s.cfg.LLM.Model {
		httpserver.WriteErrorCode(w, http.StatusConflict, "model_locked", "启动参数或环境变量锁定了此设置")
		return
	}
	if selection.Mode == config.ModelReal && s.cfg.LLM.APIKey == "" {
		httpserver.WriteErrorCode(w, http.StatusBadRequest, "credential_required", "启用真实模型前请配置 Provider 凭据")
		return
	}
	if !s.mu.TryLock() {
		httpserver.WriteErrorCode(w, http.StatusConflict, "maintenance_busy", "另一个维护操作正在进行")
		return
	}
	defer s.mu.Unlock()
	if err := config.SaveModelSelection(s.cfg.Home, selection); err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "保存模型设置失败")
		return
	}
	s.record(r.Context(), eventlog.TypeModelSelectionChanged, map[string]any{"decision": "saved"})
	s.getModel(w, r)
}

func (s *Service) record(ctx context.Context, kind string, payload map[string]any) {
	if s.appendEvent == nil {
		return
	}
	_, _ = s.appendEvent(ctx, kind, payload)
}

func decodeJSON(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 32<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("JSON 后含多余数据")
	}
	return nil
}

type auditEvent struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	At        int64  `json:"at"`
	SessionID string `json:"sessionId,omitempty"`
	Tool      string `json:"tool,omitempty"`
	Action    string `json:"action,omitempty"`
	Result    string `json:"result,omitempty"`
	Risk      string `json:"risk,omitempty"`
}

func (s *Service) audit(w http.ResponseWriter, r *http.Request) {
	limit, before := 50, int64(0)
	query := r.URL.Query()
	if raw := query.Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 100 {
			httpserver.WriteError(w, http.StatusBadRequest, "limit 必须为 1 至 100")
			return
		}
		limit = value
	}
	if raw := query.Get("before"); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value <= 0 {
			httpserver.WriteError(w, http.StatusBadRequest, "before 必须是正整数事件编号")
			return
		}
		before = value
	}
	read := s.auditRead
	if read == nil {
		read = s.auditPage
	}
	items, next, err := read(r.Context(), limit, before)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取审计日志失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "events": items, "nextBefore": next})
}

func (s *Service) auditPage(ctx context.Context, limit int, before int64) ([]auditEvent, int64, error) {
	rows, err := s.db.Query(ctx, `SELECT id, at, type, payload FROM events WHERE (?=0 OR id<?)
	  AND type IN ('tool.call','action.executed','permission.changed','approval.expired','approval.resolved',
	              'system.model.changed','system.backup.created','system.backup.staged',
	              'system.backup.applied','capability.changed','capability.refresh')
	  ORDER BY id DESC LIMIT ?`, before, before, limit+1)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	result := make([]auditEvent, 0, limit)
	for rows.Next() {
		var item auditEvent
		var raw []byte
		if err := rows.Scan(&item.ID, &item.At, &item.Type, &raw); err != nil {
			return nil, 0, err
		}
		if len(result) == limit {
			return result, result[limit-1].ID, nil
		}
		var payload struct {
			SessionID string `json:"sessionId"`
			Tool      string `json:"tool"`
			Action    string `json:"action"`
			Decision  string `json:"decision"`
			Risk      string `json:"risk"`
		}
		if json.Unmarshal(raw, &payload) == nil {
			item.SessionID = auditIdentifier(payload.SessionID)
			item.Tool = auditIdentifier(payload.Tool)
			item.Action = auditIdentifier(payload.Action)
			switch payload.Decision {
			case "allow", "ask", "deny", "allow_once", "allow_session", "saved", "created", "staged", "applied", "failed", "enabled", "disabled", "refreshed":
				item.Result = payload.Decision
			}
			switch payload.Risk {
			case "R0", "R1", "R2", "R3", "R4", "R5":
				item.Risk = payload.Risk
			}
		}
		result = append(result, item)
	}
	return result, 0, rows.Err()
}

func auditIdentifier(value string) string {
	if len(value) > 128 {
		return ""
	}
	for _, c := range value {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '.', c == ':', c == '-':
		default:
			return ""
		}
	}
	return value
}
