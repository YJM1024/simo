package chat

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/modules/tasks"
)

func TestIntegrationDeliverablesActionsKeepGlobalAndCurrentSessionScopes(t *testing.T) {
	m, mux := generationSite(t)
	m.taskSvc.(*tasks.Module).SetSessions(m.sessions)
	ctx := t.Context()
	owner := i95ChatSession(t, mux, "main", "Deliverable owner")
	other := i95ChatSession(t, mux, "main", "Other deliverable owner")
	ownerTask, err := m.taskSvc.Create(ctx, coretask.NewTask{SessionID: owner, Title: "Owner report"})
	if err != nil {
		t.Fatal(err)
	}
	otherTask, err := m.taskSvc.Create(ctx, coretask.NewTask{SessionID: other, Title: "Other report"})
	if err != nil {
		t.Fatal(err)
	}
	ownerArtifact, err := m.publishDelivery(context.WithValue(ctx, deliveryTaskKey{}, ownerTask.ID), owner,
		"owner-report.txt", "text/plain", bytes.NewBufferString("owner payload"), int64(len("owner payload")))
	if err != nil {
		t.Fatal(err)
	}
	otherArtifact, err := m.publishDelivery(context.WithValue(ctx, deliveryTaskKey{}, otherTask.ID), other,
		"other-report.txt", "text/plain", bytes.NewBufferString("other payload"), int64(len("other payload")))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := m.executeFilesAction(ctx, "", "file.deliverables", map[string]any{"limit": 20}); !isActionCode(err, "FORBIDDEN") {
		t.Fatalf("empty scope without operator permission returned %v", err)
	}
	if _, err := m.executeFilesAction(context.WithValue(ctx, localDecisionKey{}, true), "", "file.deliverables",
		map[string]any{"limit": 20, "sessionId": owner}); !isActionCode(err, "INVALID_ACTION_ARGS") {
		t.Fatalf("global query silently accepted a session selector: %v", err)
	}
	operator := context.WithValue(ctx, localDecisionKey{}, true)
	globalValue, err := m.executeFilesAction(operator, "", "file.deliverables", map[string]any{"limit": 20, "offset": 0})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(globalValue)
	if err != nil {
		t.Fatal(err)
	}
	var global struct {
		OK           bool `json:"ok"`
		Total        int  `json:"total"`
		Deliverables []struct {
			ID        string `json:"id"`
			SessionID string `json:"sessionId"`
		} `json:"deliverables"`
	}
	if err := json.Unmarshal(raw, &global); err != nil {
		t.Fatal(err)
	}
	if !global.OK || global.Total != 2 || len(global.Deliverables) != 2 {
		t.Fatalf("operator global page = %s", raw)
	}
	globalScopes := map[string]bool{}
	globalIDs := map[string]bool{}
	for _, item := range global.Deliverables {
		globalScopes[item.SessionID] = true
		globalIDs[item.ID] = true
	}
	if !globalScopes[owner] || !globalScopes[other] || !globalIDs[ownerArtifact.ID] || !globalIDs[otherArtifact.ID] {
		t.Fatalf("global page omitted a real artifact/session: %s", raw)
	}
	denied := i95ChatRaw(t, mux, "POST", "/api/actions/file.deliverables",
		strings.NewReader(`{"limit":20}`), false, 403)
	sol30ErrorCode(t, denied, "FORBIDDEN")
	globalFromHTTP := i95ChatObjectAction(t, mux, "file.deliverables", map[string]any{"limit": 20, "offset": 0})
	if globalFromHTTP["total"] != float64(2) || len(globalFromHTTP["deliverables"].([]any)) != 2 {
		t.Fatalf("trusted public action did not return global rows: %v", globalFromHTTP)
	}
	page0 := i95ChatObjectAction(t, mux, "file.deliverables", map[string]any{"limit": 1, "offset": 0})
	page1 := i95ChatObjectAction(t, mux, "file.deliverables", map[string]any{"limit": 1, "offset": 1})
	first := sol30Object(t, page0["deliverables"].([]any)[0])
	second := sol30Object(t, page1["deliverables"].([]any)[0])
	if page0["hasMore"] != true || page1["hasMore"] != false || first["id"] == second["id"] || first["id"] == "" || second["id"] == "" {
		t.Fatalf("global pagination did not return two stable distinct entries: page0=%v page1=%v", page0, page1)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
		code string
	}{
		{"invalid global limit", map[string]any{"limit": 101}, "INVALID_ACTION_ARGS"},
		{"fractional global limit", map[string]any{"limit": 1.5}, "INVALID_ACTION_ARGS"},
		{"negative global offset", map[string]any{"offset": -1}, "INVALID_ACTION_ARGS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := i95ChatRaw(t, mux, "POST", "/api/actions/file.deliverables", strings.NewReader(sol30JSON(t, tc.args)), true, 400)
			sol30ErrorCode(t, response, tc.code)
		})
	}

	sessionValue, err := m.executeFilesAction(ctx, owner, "session.deliverables", map[string]any{"taskId": otherTask.ID, "limit": 20})
	if err != nil {
		t.Fatal(err)
	}
	sessionRaw, err := json.Marshal(sessionValue)
	if err != nil {
		t.Fatal(err)
	}
	var scoped struct {
		OK     bool `json:"ok"`
		Total  int  `json:"total"`
		Groups []struct {
			TaskID string `json:"taskId"`
			Files  []struct {
				ID string `json:"id"`
			} `json:"files"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(sessionRaw, &scoped); err != nil {
		t.Fatal(err)
	}
	if !scoped.OK || scoped.Total != 0 || len(scoped.Groups) != 0 {
		t.Fatalf("foreign task leaked into current session: %s", sessionRaw)
	}

	sessionValue, err = m.executeFilesAction(ctx, owner, "session.deliverables", map[string]any{"taskId": ownerTask.ID, "limit": 20})
	if err != nil {
		t.Fatal(err)
	}
	sessionRaw, err = json.Marshal(sessionValue)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(sessionRaw, &scoped); err != nil {
		t.Fatal(err)
	}
	if !scoped.OK || scoped.Total != 1 || len(scoped.Groups) != 1 || scoped.Groups[0].TaskID != ownerTask.ID ||
		len(scoped.Groups[0].Files) != 1 || scoped.Groups[0].Files[0].ID != ownerArtifact.ID {
		t.Fatalf("current-session task projection = %s", sessionRaw)
	}
	if _, err := m.executeFilesAction(ctx, owner, "session.deliverables", map[string]any{"id": other, "limit": 20}); !isActionCode(err, "FORBIDDEN") {
		t.Fatalf("another explicit session ID was accepted: %v", err)
	}
	publicScoped := i95ChatObjectAction(t, mux, "session.deliverables", map[string]any{"sessionId": owner, "taskId": ownerTask.ID, "limit": 20})
	if publicScoped["total"] != float64(1) || publicScoped["fileCount"] != float64(1) || len(publicScoped["groups"].([]any)) != 1 {
		t.Fatalf("session action route lost scope: %v", publicScoped)
	}
	if response := i95ChatRaw(t, mux, "POST", "/api/actions/session.deliverables",
		strings.NewReader(`{"sessionId":"missing-session","limit":20}`), true, 404); response["ok"] != false {
		t.Fatalf("scoped action accepted a missing session: %v", response)
	}
	if response := i95ChatRaw(t, mux, "POST", "/api/actions/session.deliverables",
		strings.NewReader(sol30JSON(t, map[string]any{"sessionId": owner, "limit": 101})), true, 400); response["ok"] != false {
		t.Fatalf("scoped action accepted an out-of-range page size: %v", response)
	}

	service := m.taskSvc.(interface {
		ActionDeliverables(context.Context, string, string, int, int, bool) (any, error)
	})
	defaulted, err := service.ActionDeliverables(ctx, "", "", 0, 0, true)
	if err != nil || defaulted.(map[string]any)["limit"] != 20 {
		t.Fatalf("task adapter did not apply its default page size: %#v (%v)", defaulted, err)
	}
	for _, tc := range []struct {
		name           string
		session, task  string
		limit, offset  int
		operatorGlobal bool
	}{
		{"limit over maximum", "", "", 101, 0, true},
		{"negative offset", "", "", 20, -1, true},
		{"scoped offset", owner, ownerTask.ID, 20, 1, false},
	} {
		if _, err := service.ActionDeliverables(ctx, tc.session, tc.task, tc.limit, tc.offset, tc.operatorGlobal); err == nil {
			t.Fatalf("task adapter accepted %s", tc.name)
		}
	}
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`ALTER TABLE task_artifacts RENAME TO action_test_task_artifacts`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	renamed := true
	defer func() {
		if renamed {
			if err := m.store.Write(context.Background(), func(tx *sql.Tx) error {
				_, err := tx.Exec(`ALTER TABLE action_test_task_artifacts RENAME TO task_artifacts`)
				return err
			}); err != nil {
				t.Errorf("restore task_artifacts after injected storage fault: %v", err)
			}
		}
	}()
	for _, tc := range []struct{ name, path, body string }{
		{"global storage query", "/api/actions/file.deliverables", `{"limit":20}`},
		{"session storage query", "/api/actions/session.deliverables", `{"sessionId":"` + owner + `","limit":20}`},
	} {
		response := i95ChatRaw(t, mux, "POST", tc.path, strings.NewReader(tc.body), true, 500)
		errorData := sol30Object(t, response["error"])
		if response["ok"] != false || errorData["code"] != "ACTION_INTERNAL" || strings.Contains(errorData["message"].(string), "action_test_task_artifacts") {
			t.Fatalf("database query failure was hidden for %s: %v", tc.name, response)
		}
	}
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`ALTER TABLE action_test_task_artifacts RENAME TO task_artifacts`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	renamed = false
	if restored := i95ChatObjectAction(t, mux, "file.deliverables", map[string]any{"limit": 20}); restored["total"] != float64(2) {
		t.Fatalf("global delivery query did not recover after restoring SQLite table: %v", restored)
	}
}
