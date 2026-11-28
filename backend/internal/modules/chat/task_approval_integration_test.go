package chat

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"simo/internal/platform/sqlite"
)

func TestIntegrationTaskApprovalConcurrentDecision(t *testing.T) {
	m, _ := generationSite(t)
	ctx := context.Background()
	args := map[string]any{"file_path": "ordinary.txt", "content": "approved"}
	ap, err := m.createApproval(ctx, "main", "write", args, "R1", sandboxWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	decide := func(decision string) int {
		r := httptest.NewRequest(http.MethodPost, "/api/approvals/"+ap.ID, strings.NewReader(`{"decision":"`+decision+`"}`))
		r.RemoteAddr = "127.0.0.1:3200"
		r.SetPathValue("id", ap.ID)
		w := httptest.NewRecorder()
		m.handleApprovalDecision(w, r)
		return w.Code
	}
	results := make(chan int, 2)
	for range 2 {
		go func() { results <- decide("allow_once") }()
	}
	statuses := map[int]int{}
	statuses[<-results]++
	statuses[<-results]++
	if statuses[200] != 1 || statuses[409] != 1 {
		t.Fatalf("statuses=%v", statuses)
	}
	if m.hasSessionGrant(ctx, ap.SessionID, "write", args) {
		t.Fatal("allow_once persisted a session grant")
	}
	ap, err = m.createApproval(ctx, "main", "write", args, "R1", sandboxWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	m.perms.set("main", permissionSettings{Sandbox: sandboxReadOnly, Approval: approvalAsk})
	if code := decide("allow_session"); code != 403 {
		t.Fatalf("policy narrowed: %d", code)
	}
	m.perms.set("main", permissionSettings{Sandbox: sandboxWorkspaceWrite, Approval: approvalAsk})
	if code := decide("allow_session"); code != 200 || !m.hasSessionGrant(ctx, ap.SessionID, "write", args) {
		t.Fatalf("explicit session approval: %d", code)
	}
}

func TestIntegrationTaskApprovalMigrationPreservesExplicitGrant(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "simo.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ms := migrations()
	if err := db.Migrate(ctx, "chat", ms[:sort.Search(len(ms), func(i int) bool { return ms[i].Version >= 26 })]); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO approvals(id,tool,args,status,result,session_id,decision,created_at,decided_at,decided_by)
			VALUES('auto','write','{"file_path":"a.txt"}','approved','','s','allow_session',1,1,'task_confirmation'),
			('both-auto','write','{"file_path":"b.txt"}','approved','','s','allow_session',1,1,'task_confirmation'),
			('both-user','write','{"file_path":"b.txt"}','approved','','s','allow_session',1,2,'user'),
			('pending-old','write','{}','pending','','s','',1,0,'');
			INSERT INTO approval_grants(id,session_id,tool,grant_key,created_at) VALUES('1','s','write','path:a.txt',1),('2','s','write','path:b.txt',1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, "chat", ms); err != nil {
		t.Fatal(err)
	}
	var key string
	if err := db.QueryRow(ctx, "SELECT group_concat(grant_key) FROM approval_grants").Scan(&key); err != nil || key != "path:b.txt" {
		t.Fatalf("remaining: %s %v", key, err)
	}
	var status, owner string
	if err := db.QueryRow(ctx, "SELECT status,task_id FROM approvals WHERE id='pending-old'").Scan(&status, &owner); err != nil || status != "pending" || owner != "" {
		t.Fatalf("legacy pending: %s/%s %v", status, owner, err)
	}
}
