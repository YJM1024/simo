package chat

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/core/module"
	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/modules/sessions"
	"simo/internal/modules/tasks"
	"simo/internal/platform/llm"
	"simo/internal/platform/sqlite"
	"simo/internal/platform/tokenmeter"
	"simo/internal/platform/workspace"
)

func TestIntegrationP4RecoveredApprovedFileFailurePersistsOnce(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	dbPath := filepath.Join(home, "simo.db")
	var openedDBs []*sqlite.DB
	var openedJobs []*tasks.Module
	t.Cleanup(func() {
		for i := len(openedJobs) - 1; i >= 0; i-- {
			_ = openedJobs[i].Stop(context.Background())
		}
		for i := len(openedDBs) - 1; i >= 0; i-- {
			_ = openedDBs[i].Close()
		}
	})
	openSite := func(provider llm.Provider) (*sqlite.DB, *store.Store, *sessions.Module, *tasks.Module, *Module, *http.ServeMux) {
		t.Helper()
		db, err := sqlite.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		openedDBs = append(openedDBs, db)
		st := store.New(db)
		events := eventlog.New(st)
		sandbox, err := workspace.New(home, filepath.Join(home, "workspace"), filepath.Join(home, "artifacts"))
		if err != nil {
			t.Fatal(err)
		}
		jobs := tasks.New(st, events, slog.Default(), sandbox)
		openedJobs = append(openedJobs, jobs)
		ss := sessions.New(st, slog.Default(), sessions.Options{Workspace: sandbox, Tasks: jobs})
		chat := New(st, events, provider, jobs, tokenmeter.New(), sandbox, nil, Options{Sessions: ss})
		mux := http.NewServeMux()
		if err := db.Migrate(ctx, "core/eventlog", eventlog.Migrations()); err != nil {
			t.Fatal(err)
		}
		for _, mod := range []module.Module{ss, chat, jobs} {
			if err := db.Migrate(ctx, mod.ID(), mod.Migrations()); err != nil {
				t.Fatal(err)
			}
			mod.Register(mux)
		}
		jobs.SetExecutor(chat)
		return db, st, ss, jobs, chat, mux
	}
	model := llm.NewMockWithScripts(llm.MockScript{ToolCalls: []llm.ToolCall{{
		ID: "approved-invalid-pdf", Type: "function",
		Function: llm.FunctionCall{Name: "make_pdf", Arguments: `{}`},
	}}})
	db, st, ss, jobs, chat, mux := openSite(model)
	owner, err := ss.Create(ctx, "main", "Restarted PDF failure")
	if err != nil {
		t.Fatal(err)
	}
	chat.perms.set(owner.ID, permissionSettings{Sandbox: sandboxWorkspaceWrite, Approval: approvalAsk})
	jobs.StartDelay = 0
	if err := jobs.Start(ctx); err != nil {
		t.Fatal(err)
	}
	task, err := jobs.Create(ctx, coretask.NewTask{SessionID: owner.ID, Title: "Approved invalid PDF", Kind: "real", Payload: "Generate an invalid PDF and report any failure."})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	approvalID := ""
	for time.Now().Before(deadline) {
		if err := st.QueryRow(ctx, `SELECT id FROM approvals WHERE task_id=? AND status='pending'`, task.ID).Scan(&approvalID); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if approvalID == "" {
		current, _ := jobs.Get(ctx, task.ID)
		t.Fatalf("task did not create its real file-generator approval: %+v", current)
	}
	// Keep the approved task in the durable queued window to simulate a process
	// exit after the user decision commits and before the worker claims the tool.
	jobs.StartDelay = time.Minute
	approvalResponse := fiveHTTP(t, mux, http.MethodPost, "/api/approvals/"+approvalID+"?sessionId="+owner.ID,
		map[string]any{"decision": "allow_once"}, http.StatusOK)
	if approvalResponse["status"] != "approved" {
		t.Fatalf("operator decision was not durably accepted: %v", approvalResponse)
	}
	assertDeliveryCount(t, chat, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='approved' AND dispatch_state='ready' AND decided_by='user'", 1, approvalID)
	queued, err := jobs.Get(ctx, task.ID)
	if err != nil || queued.Status != coretask.StatusQueued {
		t.Fatalf("approved task did not enter restart-safe queue: %+v (%v)", queued, err)
	}
	if err := jobs.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen the same SQLite database and SIMO_HOME with fresh service objects.
	providerAfterRestart := llm.NewMockWithScripts()
	db, st, _, jobs, chat, mux = openSite(providerAfterRestart)
	chat.perms.set(owner.ID, permissionSettings{Sandbox: sandboxWorkspaceWrite, Approval: approvalAsk})
	jobs.StartDelay = 0
	if err := jobs.Start(ctx); err != nil {
		t.Fatal(err)
	}
	finishedBy := time.Now().Add(5 * time.Second)
	var failed coretask.Task
	for time.Now().Before(finishedBy) {
		failed, err = jobs.Get(ctx, task.ID)
		if err == nil && failed.Status == coretask.StatusFailed {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil || failed.ID != task.ID || failed.Status != coretask.StatusFailed || failed.Outcome != "failed" ||
		!strings.Contains(failed.FailReason, "bad_arguments") {
		t.Fatalf("recovered approved generator was not failed on its original task: %+v (%v)", failed, err)
	}
	var dispatchState, result string
	if err := st.QueryRow(ctx, "SELECT dispatch_state,result FROM approvals WHERE id=?", approvalID).Scan(&dispatchState, &result); err != nil ||
		dispatchState != "done" || !strings.Contains(result, "bad_arguments") {
		t.Fatalf("recovered approval did not persist its one real failure result: %q %q (%v)", dispatchState, result, err)
	}
	var artifactCount int
	if err := st.QueryRow(ctx, "SELECT COUNT(*) FROM task_artifacts WHERE task_id=?", task.ID).Scan(&artifactCount); err != nil || artifactCount != 0 {
		t.Fatalf("restart failure left a delivered artifact: %d (%v)", artifactCount, err)
	}
	files := fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+owner.ID+"/files", nil, http.StatusOK)["files"].([]any)
	if len(files) != 0 {
		t.Fatalf("restart failure exposed a partial file: %v", files)
	}
	if entries, err := os.ReadDir(filepath.Join(home, "tmp")); err == nil && len(entries) != 0 {
		t.Fatalf("restart failure left temporary outputs: %v", entries)
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	assertDeliveryCount(t, chat, "SELECT COUNT(*) FROM approvals WHERE task_id=? AND status='approved'", 1, task.ID)
	if err := jobs.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// A second startup must not execute or report the same failed operation again.
	db, st, _, jobs, chat, _ = openSite(llm.NewMockWithScripts())
	jobs.StartDelay = 0
	if err := jobs.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = jobs.Stop(context.Background())
		_ = db.Close()
	}()
	time.Sleep(80 * time.Millisecond)
	unchanged, err := jobs.Get(ctx, task.ID)
	if err != nil || unchanged.Status != coretask.StatusFailed || unchanged.Outcome != "failed" {
		t.Fatalf("second recovery rewrote the terminal task: %+v (%v)", unchanged, err)
	}
	assertDeliveryCount(t, chat, "SELECT COUNT(*) FROM approvals WHERE id=? AND dispatch_state='done'", 1, approvalID)
	assertDeliveryCount(t, chat, "SELECT COUNT(*) FROM task_artifacts WHERE task_id=?", 0, task.ID)
}
