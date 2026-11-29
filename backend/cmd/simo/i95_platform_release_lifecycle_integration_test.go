package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	coretask "simo/internal/core/task"
	"simo/internal/modules/sessions"
	"simo/internal/modules/tasks"
	platformlog "simo/internal/platform/log"
)

func TestIntegrationOfflineVersionAndHelpCanGuideARealServiceStartup(t *testing.T) {
	home := filepath.Join(t.TempDir(), "private-profile")
	t.Setenv("SIMO_HOME", home)
	t.Setenv("SIMO_CONFIG", "")
	t.Setenv("SIMO_MODULES", "")
	t.Setenv("SIMO_DISABLE_MODULES", "")
	t.Setenv("SIMO_BASE_URL", "")
	capture := func(command string) (string, string) {
		t.Helper()
		dir := t.TempDir()
		stdout, err := os.Create(filepath.Join(dir, "stdout"))
		if err != nil {
			t.Fatal(err)
		}
		defer stdout.Close()
		stderr, err := os.Create(filepath.Join(dir, "stderr"))
		if err != nil {
			t.Fatal(err)
		}
		defer stderr.Close()
		originalArgs, originalOut, originalErr := os.Args, os.Stdout, os.Stderr
		defer func() { os.Args, os.Stdout, os.Stderr = originalArgs, originalOut, originalErr }()
		os.Args, os.Stdout, os.Stderr = []string{"simo", command}, stdout, stderr
		main()
		read := func(f *os.File) string {
			t.Helper()
			data, err := os.ReadFile(f.Name())
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
		return read(stdout), read(stderr)
	}
	version, versionError := capture("version")
	helpOutput, help := capture("help")
	if strings.TrimSpace(version) != "simo m1" || versionError != "" || helpOutput != "" ||
		!strings.Contains(help, "simo serve [flag...]") || !strings.Contains(help, "-addr") || !strings.Contains(help, "-model") {
		t.Fatalf("offline CLI identification and startup guidance are incorrect: version %q / %q, help %q / %q", version, versionError, helpOutput, help)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("offline identification created the instance profile or a database lock: %v", err)
	}

	address := make(chan string, 1)
	stop := make(chan os.Signal, 1)
	result := make(chan int, 1)
	runtime := serveRuntime{
		build: buildApp,
		listen: func(s *http.Server) error {
			listener, err := net.Listen("tcp", s.Addr)
			if err != nil {
				return err
			}
			address <- "http://" + listener.Addr().String()
			return s.Serve(listener)
		},
		shutdown:            (*http.Server).Shutdown,
		subscribeInterrupts: func() (<-chan os.Signal, func()) { return stop, func() {} },
	}
	go func() {
		result <- serveWithRuntime([]string{"-addr", "127.0.0.1:0", "-model", "mock"}, platformlog.Discard(), runtime)
	}()
	finished := false
	defer func() {
		if finished {
			return
		}
		select {
		case stop <- os.Interrupt:
		default:
		}
		select {
		case <-result:
		case <-time.After(12 * time.Second):
			t.Error("service started from the help flags did not shut down")
		}
	}()
	var base string
	select {
	case base = <-address:
	case code := <-result:
		finished = true
		t.Fatalf("service exited before the configured listener was ready: %d", code)
	case <-time.After(8 * time.Second):
		t.Fatal("service did not start from the documented flags")
	}
	client := &http.Client{Timeout: 5 * time.Second}
	ready, err := client.Get(base + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	var readiness struct {
		Ready  bool
		Checks struct{ DB string }
	}
	decodeErr := json.NewDecoder(ready.Body).Decode(&readiness)
	_ = ready.Body.Close()
	if ready.StatusCode != http.StatusOK || decodeErr != nil || !readiness.Ready || readiness.Checks.DB != "ok" {
		t.Fatalf("started instance was not ready on its real listener: %d / %+v / %v", ready.StatusCode, readiness, decodeErr)
	}
	cmd := i95Command(t, "system", "health", "--base-url", base, "--json")
	cmd.require(t, 0, `"ready":true`)
	if got := i95Decode[struct {
		OK   bool
		Data struct {
			Ready bool
			DB    string
		}
	}](t, []byte(cmd.stdout)); !got.OK || !got.Data.Ready || got.Data.DB != "ok" {
		t.Fatalf("public CLI did not reach a healthy new private instance: %+v", got)
	}
	stop <- os.Interrupt
	select {
	case code := <-result:
		finished = true
		if code != 0 {
			t.Fatalf("started application returned %d on graceful shutdown", code)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("started application did not shut down")
	}
	if state, err := os.Stat(filepath.Join(home, "simo.db")); err != nil || !state.Mode().IsRegular() {
		t.Fatalf("the real service did not initialize its private database: %v / %v", state, err)
	}
	if _, err := os.Stat(filepath.Join(home, "simo.db.lock")); !os.IsNotExist(err) {
		t.Fatalf("started application retained its database lock after shutdown: %v", err)
	}
}

func TestIntegrationDependencyGraphRejectsAnUnreadableTailAfterACommittedCancellation(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	i95WorkflowService(t, site).StartDelay = time.Hour
	const base = "/api/sessions/main/tasks"
	batch := i95Decode[coretask.BatchCreateResult](t, i95HTTP(t, site, "POST", base, coretask.BatchCreateInput{Mode: "react", Tasks: []coretask.BatchTaskInput{
		{Key: "paper", Title: "纸质凭证"}, {Key: "digital", Title: "电子凭证"},
		{Key: "review", Title: "对照申报", DependsOn: []string{"paper", "digital"}, JoinMode: "any"},
	}}, 201))
	if len(batch.Tasks) != 3 {
		t.Fatalf("expected two prerequisites and one dependent: %+v", batch)
	}
	paper, digital, review := batch.Tasks[0], batch.Tasks[1], batch.Tasks[2]
	path := base + "/graph?batchId=" + batch.BatchID
	canceled := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "POST", base+"/"+paper.ID+"/cancel", nil, 200)).Task
	if canceled.Status != coretask.StatusCancelled || canceled.EndMessageID == "" {
		t.Fatalf("cancellation did not persist before graph read: %+v", canceled)
	}
	i95ExecSQL(t, site.db, `CREATE TABLE old_graph_fault(dependency TEXT PRIMARY KEY)`)
	i95ExecSQL(t, site.db, `INSERT INTO old_graph_fault VALUES (?)`, digital.ID)
	i95ExecSQL(t, site.db, `ALTER TABLE task_deps RENAME TO saved_dependency_graph`)
	// The compound view delivers the readable prerequisite before decoding the damaged one.
	i95ExecSQL(t, site.db, `CREATE VIEW task_deps AS
		SELECT d.task_id, d.dep_id, d.join_mode, d.created_at FROM saved_dependency_graph d
		WHERE NOT EXISTS(SELECT 1 FROM old_graph_fault f WHERE f.dependency=d.dep_id)
		UNION ALL
		SELECT d.task_id, d.dep_id, json_extract(d.join_mode,'$.join'), d.created_at FROM saved_dependency_graph d
		JOIN old_graph_fault f ON f.dependency=d.dep_id`)
	func() {
		rows, err := site.db.Query(t.Context(), `SELECT dep_id,join_mode FROM task_deps WHERE task_id=?`, review.ID)
		if err != nil {
			t.Fatalf("archive fixture failed before yielding the readable edge: %v", err)
		}
		defer rows.Close()
		var predecessor, mode string
		if !rows.Next() {
			t.Fatalf("archive fixture did not produce a readable prerequisite: %v", rows.Err())
		}
		if err := rows.Scan(&predecessor, &mode); err != nil || predecessor != paper.ID || mode != "any" {
			t.Fatalf("archive fixture did not preserve the first edge: %q / %q / %v", predecessor, mode, err)
		}
		if rows.Next() || rows.Err() == nil || !strings.Contains(rows.Err().Error(), "malformed JSON") {
			t.Fatalf("archive fault did not occur at the cursor tail: %v", rows.Err())
		}
	}()
	rejected := i95Decode[map[string]json.RawMessage](t, i95HTTP(t, site, "GET", path, nil, 500))
	if string(rejected["ok"]) != "false" || rejected["edges"] != nil || rejected["nodes"] != nil {
		t.Fatalf("an unreadable prerequisite returned part of the graph: %+v", rejected)
	}
	i95ExecSQL(t, site.db, `DROP VIEW task_deps`)
	i95ExecSQL(t, site.db, `ALTER TABLE saved_dependency_graph RENAME TO task_deps`)
	graph := i95Decode[tasks.ConvGraph](t, i95HTTP(t, site, "GET", path, nil, 200))
	if len(graph.Edges) != 2 || graph.Total != 3 {
		t.Fatalf("repaired graph did not restore all three tasks and both edges: %+v", graph)
	}
	styles := make(map[string]string)
	for _, edge := range graph.Edges {
		if edge.To != review.ID || edge.JoinMode != "any" {
			t.Fatalf("repaired graph changed the dependent or its join policy: %+v", edge)
		}
		styles[edge.From] = edge.Style
	}
	if styles[paper.ID] != "dashed" || styles[digital.ID] != "solid" {
		t.Fatalf("repaired graph lost the cancellation or the eligible prerequisite: %+v", graph.Edges)
	}
}

type i95WorkflowSnapshotGateKey struct{}

type i95WorkflowSnapshotGate struct {
	reached, release chan struct{}
	once             sync.Once
}

type i95WorkflowSessions struct{ *sessions.Module }

func (s i95WorkflowSessions) TaskExecutorOverride(ctx context.Context, id string) (string, error) {
	executor, err := s.Module.TaskExecutorOverride(ctx, id)
	if gate, ok := ctx.Value(i95WorkflowSnapshotGateKey{}).(*i95WorkflowSnapshotGate); ok {
		gate.once.Do(func() { close(gate.reached) })
		select {
		case <-gate.release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return executor, err
}

func TestIntegrationWorkflowControlsReadBackTheWinningCommittedCancellation(t *testing.T) {
	for _, operation := range []string{"pause", "resume", "cancel"} {
		t.Run(operation, func(t *testing.T) {
			a, err := buildApp(t.Context(), i95IsolatedConfig(t), platformlog.Discard())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := a.Close(); err != nil {
					t.Error(err)
				}
			})
			site := i95LiveSite{app: a}
			var sessionService *sessions.Module
			for _, candidate := range a.registry.Modules() {
				if module, ok := candidate.(*sessions.Module); ok {
					sessionService = module
					break
				}
			}
			if sessionService == nil {
				t.Fatal("real session service is unavailable")
			}
			worker := i95WorkflowService(t, site)
			worker.SetSessions(i95WorkflowSessions{sessionService})
			worker.StartDelay = time.Hour
			if err := a.registry.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			gate := &i95WorkflowSnapshotGate{reached: make(chan struct{}), release: make(chan struct{})}
			var finish sync.Once
			unblock := func() { finish.Do(func() { close(gate.release) }) }
			defer unblock()
			// Hold only the selected request after the real task projection has read SQLite.
			site.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Integration-Wait-After-Workflow-Read") == "yes" {
					r = r.WithContext(context.WithValue(r.Context(), i95WorkflowSnapshotGateKey{}, gate))
				}
				a.handler.ServeHTTP(w, r)
			}))
			t.Cleanup(site.Server.Close)
			flow := i95MakeWorkflow(t, site, "同一工作流的并发操作", "读取申报凭据", "复核提交内容")
			path := "/api/workflows/" + flow.ID
			request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, site.URL+path+"/"+operation, nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("X-Integration-Wait-After-Workflow-Read", "yes")
			type response struct {
				status int
				flow   coretask.Workflow
				err    error
				body   []byte
			}
			delayed := make(chan response, 1)
			go func() {
				reply, err := site.Client().Do(request)
				if err != nil {
					delayed <- response{err: err}
					return
				}
				defer reply.Body.Close()
				body, err := io.ReadAll(reply.Body)
				var envelope struct{ Workflow coretask.Workflow }
				if err == nil {
					err = json.Unmarshal(body, &envelope)
				}
				delayed <- response{status: reply.StatusCode, flow: envelope.Workflow, err: err, body: body}
			}()
			select {
			case <-gate.reached:
			case result := <-delayed:
				t.Fatalf("control completed before reading the original state: %+v", result)
			case <-time.After(8 * time.Second):
				t.Fatal("control did not reach the real persisted workflow projection")
			}
			winner := i95Decode[struct{ Workflow coretask.Workflow }](t, i95HTTP(t, site, "POST", path+"/cancel", nil, 200)).Workflow
			if winner.Status != "cancelled" || len(winner.Tasks) != 2 || winner.Tasks[0].EndMessageID == "" || winner.Tasks[1].EndMessageID == "" {
				t.Fatalf("winning request did not persist both member cancellations: %+v", winner)
			}
			unblock()
			select {
			case result := <-delayed:
				if result.err != nil || result.status != 200 || result.flow.Status != winner.Status || result.flow.UpdatedAt != winner.UpdatedAt ||
					result.flow.Summary != winner.Summary || len(result.flow.Tasks) != 2 || result.flow.Tasks[0].EndMessageID != winner.Tasks[0].EndMessageID ||
					result.flow.Tasks[1].EndMessageID != winner.Tasks[1].EndMessageID {
					t.Fatalf("stale %s did not return the committed winning state: %+v / %s / %v", operation, result.flow, result.body, result.err)
				}
			case <-time.After(8 * time.Second):
				t.Fatalf("stale %s did not verify the winning state", operation)
			}
			var notices, ends int
			if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE type='task.report' AND json_extract(payload,'$.workflowId')=?
				AND COALESCE(json_extract(payload,'$.taskId'),'')='' AND json_extract(payload,'$.text') LIKE '工作流已%'`, flow.ID).Scan(&notices); err != nil || notices != 1 {
				t.Fatalf("stale %s published an additional workflow control notice: %d / %v", operation, notices, err)
			}
			if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE workflow_id=? AND text LIKE '任务结束：%'`, flow.ID).Scan(&ends); err != nil || ends != 2 {
				t.Fatalf("stale %s changed member receipt count: %d / %v", operation, ends, err)
			}
		})
	}
}
