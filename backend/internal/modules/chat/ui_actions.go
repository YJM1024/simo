package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"simo/internal/core/eventlog"
	"simo/internal/platform/httpserver"
)

// Theme/layout are durable. Navigation and toggles apply only to a connected
// view of the selected session and must not fire again on reconnect.
type uiState struct {
	SessionID     string `json:"sessionId"`
	Revision      int64  `json:"revision"`
	Theme         string `json:"theme,omitempty"`
	ThemeRevision int64  `json:"themeRevision,omitempty"`
	Layout        string `json:"layout,omitempty"`
	Changed       string `json:"changed,omitempty"`
	Panel         string `json:"panel,omitempty"`
	Page          string `json:"page,omitempty"`
}

func replayUIState(raw json.RawMessage) bool {
	var state uiState
	return json.Unmarshal(raw, &state) == nil && (state.Changed == "theme" || state.Changed == "layout")
}

const uiSnapshotQuery = `SELECT payload FROM events
	WHERE type = ? AND json_extract(payload, '$.sessionId') = ? ORDER BY id DESC LIMIT 1`

func readUIState(row *sql.Row, sessionID string) (uiState, error) {
	var raw []byte
	if err := row.Scan(&raw); errors.Is(err, sql.ErrNoRows) {
		return uiState{SessionID: sessionID}, nil
	} else if err != nil {
		return uiState{}, err
	}
	var state uiState
	if err := json.Unmarshal(raw, &state); err != nil || state.SessionID != sessionID || state.Revision < 1 {
		return uiState{}, errors.New("无法读取界面设置")
	}
	state.Panel, state.Page, state.Changed = "", "", ""
	return state, nil
}

func (m *Module) handleUIState(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	if id == "" {
		id = defaultSessionID
	}
	state, err := readUIState(m.store.QueryRow(r.Context(), uiSnapshotQuery, eventlog.TypeUIStateChanged, id), id)
	if err != nil {
		httpserver.WriteError(w, http.StatusServiceUnavailable, "读取界面设置失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, state)
}

func (s *uiState) change(name string, args map[string]any) error {
	key := map[string]string{"ui.theme.set": "theme", "ui.layout.set": "layout", "ui.panel.toggle": "panel", "ui.open": "page"}[name]
	value := stringArg(args, key)
	switch {
	case key == "theme" && slices.Contains([]string{"light", "dark", "system", "light-tech"}, value):
		if value == "light-tech" {
			value = "light"
		}
		s.Theme, s.ThemeRevision = value, s.Revision+1
	case key == "layout" && slices.Contains([]string{"default", "compact"}, value):
		s.Layout = value
	case key == "panel" && slices.Contains([]string{"overview", "tasks", "task", "deliverables"}, value):
		if value == "task" {
			value = "tasks"
		}
		s.Panel = value
	case key == "page" && slices.Contains([]string{"chat", "workbench", "schedules", "team", "settings", "tools"}, value):
		s.Page = value
	default:
		return &actionError{Code: "INVALID_ACTION_ARGS", Message: "不支持该界面选项", Status: http.StatusBadRequest}
	}
	s.Revision++
	s.Changed = key
	return nil
}

func (m *Module) executeUIAction(ctx context.Context, sessionID, name string, args map[string]any) (any, error) {
	journal, ok := m.events.(interface {
		AppendPrepared(context.Context, func(*sql.Tx) ([]eventlog.Entry, error)) ([]eventlog.Event, error)
	})
	unavailable := &actionError{Code: "UI_UNAVAILABLE", Message: "无法保存界面设置", Status: http.StatusServiceUnavailable}
	if !ok {
		return nil, unavailable
	}
	// Read the preceding revision and append the whole snapshot under the
	// same writer lease. No action can publish a partial or stale merge.
	var state uiState
	_, err := journal.AppendPrepared(ctx, func(tx *sql.Tx) ([]eventlog.Entry, error) {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE id=?)", sessionID).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			return nil, &actionError{Code: "SESSION_NOT_FOUND", Message: "会话不存在", Status: http.StatusNotFound}
		}
		var err error
		state, err = readUIState(tx.QueryRowContext(ctx, uiSnapshotQuery, eventlog.TypeUIStateChanged, sessionID), sessionID)
		if err != nil {
			return nil, err
		}
		previous := state
		if err := state.change(name, args); err != nil {
			return nil, err
		}
		// Retrying the same preference does not generate a new revision.
		// A different setting, or an explicit new command, may reapply it.
		if ctx.Value(explicitActionKey{}) != true && (state.Changed == "theme" && previous.Theme == state.Theme || state.Changed == "layout" && previous.Layout == state.Layout) {
			state = previous
			return nil, nil
		}
		return []eventlog.Entry{{Type: eventlog.TypeUIStateChanged, Payload: state}}, nil
	})
	if err != nil {
		var public *actionError
		if errors.As(err, &public) {
			return nil, public
		}
		return nil, unavailable
	}
	return map[string]any{"ok": true, "value": args, "revision": state.Revision}, nil
}
