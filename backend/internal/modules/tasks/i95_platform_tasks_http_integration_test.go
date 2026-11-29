package tasks_test

import (
	"database/sql"
	"encoding/json"
	"mime"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	coretask "simo/internal/core/task"
)

func i95TaskWrite(t *testing.T, site *taskSite, statement string, values ...any) {
	t.Helper()
	if err := site.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), statement, values...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func i95TaskHTTP(t *testing.T, site *taskSite, method, target, body string, status int, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	reply := httptest.NewRecorder()
	site.mux.ServeHTTP(reply, request)
	if reply.Code != status {
		t.Fatalf("%s %s = %d, want %d: %s", method, target, reply.Code, status, reply.Body)
	}
	return reply
}

func i95TaskDecode[T any](t *testing.T, reply *httptest.ResponseRecorder) T {
	t.Helper()
	var result T
	if err := json.Unmarshal(reply.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode %q: %v", reply.Body, err)
	}
	return result
}

func TestIntegrationDeadlineRemindersRecoverWithoutDuplicateOrPartialClaims(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		site := newTaskSite(t, nil)
		owner := site.child("截止提醒恢复")
		route := "/api/sessions/" + owner + "/tasks"
		due := time.Now().Add(10 * time.Second).UnixMilli()
		data, err := json.Marshal(coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
			{Title: "审核年末凭单", DeadlineAt: due}, {Title: "核对季度报表", DeadlineAt: due},
		}})
		if err != nil {
			t.Fatal(err)
		}
		batch := i95TaskDecode[coretask.BatchCreateResult](t, i95TaskHTTP(t, site, "POST", route, string(data), 201, nil))
		if len(batch.Tasks) != 2 {
			t.Fatalf("deadline admission = %+v", batch)
		}
		first, second := batch.Tasks[0].ID, batch.Tasks[1].ID
		advance := func() {
			time.Sleep(30 * time.Second)
			synctest.Wait()
		}
		count := func(id string) int {
			return site.number(`SELECT count(*) FROM events WHERE type='task.reminder' AND json_extract(payload,'$.taskId')=?`, id)
		}
		check := func(id string, want int) {
			t.Helper()
			got := i95TaskDecode[struct{ Task coretask.Task }](t, i95TaskHTTP(t, site, "GET", route+"/"+id, "", 200, nil)).Task
			if got.DeadlineAt != due || (got.DeadlineRemindedAt >= due) != (want == 1) || count(id) != want || got.Status != coretask.StatusQueued {
				t.Fatalf("task %s deadline receipt = %+v with %d events, want %d", id, got, count(id), want)
			}
		}
		i95TaskWrite(t, site, "ALTER TABLE tasks RENAME TO unavailable_deadline_tasks")
		advance()
		i95TaskWrite(t, site, "ALTER TABLE unavailable_deadline_tasks RENAME TO tasks")
		check(first, 0)
		check(second, 0)
		i95TaskWrite(t, site, "UPDATE tasks SET progress='unreadable old value' WHERE id=?", second)
		advance()
		i95TaskWrite(t, site, "UPDATE tasks SET progress=0 WHERE id=?", second)
		check(first, 0)
		check(second, 0)
		i95TaskWrite(t, site, `CREATE TRIGGER reject_one_deadline BEFORE UPDATE OF deadline_reminded_at ON tasks
			WHEN NEW.title='审核年末凭单' AND NEW.deadline_reminded_at>0
			BEGIN SELECT RAISE(ABORT,'deadline receipt unavailable'); END`)
		advance()
		check(first, 0)
		check(second, 1)
		i95TaskWrite(t, site, "DROP TRIGGER reject_one_deadline")
		advance()
		check(first, 1)
		check(second, 1)
		advance()
		check(first, 1)
		check(second, 1)
	})
}

func TestIntegrationTaskAdmissionCommitsDatabaseAndWorkspaceTogether(t *testing.T) {
	for _, scenario := range []string{"existing workspace file", "deferred storage constraint", "incomplete legacy ownership"} {
		t.Run(scenario, func(t *testing.T) {
			site := newTaskSite(t, nil)
			parent := site.child("每月交割")
			child, err := site.sessions.Create(t.Context(), parent, "本月工作")
			if err != nil {
				t.Fatal(err)
			}
			root := filepath.Join(site.workspace, "main", "conversations", parent, "conversations", child.ID)
			if err := os.MkdirAll(root, 0755); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(root, "已有说明.txt")
			if err := os.WriteFile(marker, []byte("原工作资料"), 0600); err != nil {
				t.Fatal(err)
			}
			taskRoot := filepath.Join(root, "tasks")
			switch scenario {
			case "existing workspace file":
				if err := os.WriteFile(taskRoot, []byte("保留这个文件"), 0600); err != nil {
					t.Fatal(err)
				}
			case "deferred storage constraint":
				i95TaskWrite(t, site, `CREATE TABLE i95_batch_prerequisite(id TEXT PRIMARY KEY)`)
				i95TaskWrite(t, site, `CREATE TABLE i95_batch_proof(id TEXT REFERENCES i95_batch_prerequisite(id) DEFERRABLE INITIALLY DEFERRED)`)
				i95TaskWrite(t, site, `CREATE TRIGGER i95_reject_commit AFTER INSERT ON task_batches
					BEGIN INSERT INTO i95_batch_proof VALUES ('missing'); END`)
			case "incomplete legacy ownership":
				i95TaskWrite(t, site, "UPDATE sessions SET parent_id=? WHERE id=?", child.ID, parent)
			}
			body := coretask.BatchCreateInput{Mode: "plan", ClientMutationID: "monthly-close", Tasks: []coretask.BatchTaskInput{
				{Key: "reconcile", Title: "核对发票", Steps: []string{"打开明细", "核对合计"}},
				{Key: "summary", Title: "发布汇总", DependsOn: []string{"reconcile"}},
			}}
			payload, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			base := "/api/sessions/" + child.ID + "/tasks"
			site.request("POST", base, body, 500)
			if list := site.request("GET", base, nil, 200); len(list.Tasks) != 0 {
				t.Fatalf("failed admission exposed task rows: %+v", list)
			}
			for _, query := range []string{
				`SELECT count(*) FROM task_batches WHERE session_id=?`,
				`SELECT count(*) FROM messages WHERE session_id=? AND batch_id<>''`,
				`SELECT count(*) FROM events WHERE type='task.created' AND json_extract(payload,'$.sessionId')=?`,
			} {
				var n int
				if err := site.db.QueryRow(t.Context(), query, child.ID).Scan(&n); err != nil || n != 0 {
					t.Fatalf("failed admission was published: %s = %d / %v", query, n, err)
				}
			}
			switch scenario {
			case "existing workspace file":
				if contents, err := os.ReadFile(taskRoot); err != nil || string(contents) != "保留这个文件" {
					t.Fatalf("preexisting task path was overwritten: %q / %v", contents, err)
				}
				if err := os.Remove(taskRoot); err != nil {
					t.Fatal(err)
				}
			case "deferred storage constraint", "incomplete legacy ownership":
				if _, err := os.Stat(taskRoot); !os.IsNotExist(err) {
					t.Fatalf("failed admission left provisional workspace: %v", err)
				}
				if scenario == "deferred storage constraint" {
					i95TaskWrite(t, site, `DROP TRIGGER i95_reject_commit`)
				} else {
					i95TaskWrite(t, site, "UPDATE sessions SET parent_id='main' WHERE id=?", parent)
				}
			}
			admitted := i95TaskDecode[coretask.BatchCreateResult](t, i95TaskHTTP(t, site, "POST", base, string(payload), 201, nil))
			replay := i95TaskDecode[coretask.BatchCreateResult](t, i95TaskHTTP(t, site, "POST", base, string(payload), 201, nil))
			if len(admitted.Tasks) != 2 || len(replay.Tasks) != 2 || admitted.BatchID == "" || replay.BatchID != admitted.BatchID ||
				admitted.MessageID == "" || replay.MessageID != admitted.MessageID || admitted.Idempotent || !replay.Idempotent {
				t.Fatalf("repaired admission or mutation replay diverged: %+v / %+v", admitted, replay)
			}
			for i, item := range admitted.Tasks {
				if replay.Tasks[i].ID != item.ID || item.SessionID != child.ID {
					t.Fatalf("persisted ownership or replay ID changed: %+v / %+v", item, replay.Tasks[i])
				}
				for _, area := range []string{"code", "data", "output", "_internal"} {
					if info, err := os.Stat(filepath.Join(taskRoot, item.ID, area)); err != nil || !info.IsDir() {
						t.Fatalf("%s %s workspace = %v / %v", item.ID, area, info, err)
					}
				}
			}
			if contents, err := os.ReadFile(marker); err != nil || string(contents) != "原工作资料" {
				t.Fatalf("existing session data changed: %q / %v", contents, err)
			}
		})
	}
}

func TestIntegrationGlobalTaskAndArtifactRoutesKeepOwnershipAndNativeDownloadHeaders(t *testing.T) {
	site := newTaskSite(t, nil)
	parent := site.child("批次审核")
	child, err := site.sessions.Create(t.Context(), parent, "子批次")
	if err != nil {
		t.Fatal(err)
	}
	other := site.child("不同范围")
	makeTask := func(session, title string) coretask.Task {
		result := site.request("POST", "/api/sessions/"+session+"/tasks",
			coretask.BatchCreateInput{Mode: "react", Title: title, Goal: title}, 201)
		if len(result.Tasks) != 1 {
			t.Fatalf("creation returned %+v", result)
		}
		return result.Tasks[0]
	}
	local := makeTask(parent, "季度主表")
	nested := makeTask(child.ID, "子表")
	outsider := makeTask(other, "独立表")
	if local.BatchID == "" {
		t.Fatal("create response lacked batch identity")
	}
	resp := site.request("GET", "/api/tasks?status=pending&batchId="+url.QueryEscape(local.BatchID), nil, 200)
	if len(resp.Tasks) != 1 || resp.Tasks[0].ID != local.ID || !slices.Equal(resp.Tasks[0].ChildSessionIDs, []string{child.ID}) {
		t.Fatalf("global filtered tasks = %+v", resp.Tasks)
	}
	team := i95TaskDecode[struct {
		Total   int
		Members []struct{ Role, SessionID, TaskID, Name string }
	}](t, i95TaskHTTP(t, site, "GET", "/api/team?sessionId="+parent, "", 200, nil))
	if team.Total != 2 || team.Members[0].TaskID != local.ID || team.Members[1].SessionID != child.ID || team.Members[1].Role != "session" {
		t.Fatalf("owned task and child team = %+v", team)
	}
	if got := site.request("GET", "/api/tasks/"+local.ID+"?sessionId="+parent, nil, 200).Task; got.ID != local.ID || got.Title != local.Title {
		t.Fatalf("legacy detail lost the owning task: %+v", got)
	}
	for _, accept := range []struct {
		value      string
		structured bool
	}{
		{"application/vnd.simo.task-detail+json; q=0.9, application/json; q=0.2", true},
		{"application/vnd.simo.task-detail+json; q=0.2, application/json", false},
		{"application/vnd.simo.task-detail+json; q=2, application/json; q=oops, invalid", false},
	} {
		for _, target := range []string{"/api/tasks/" + outsider.ID + "?sessionId=" + parent, "/api/sessions/" + parent + "/tasks/" + outsider.ID} {
			reply := i95TaskHTTP(t, site, "GET", target, "", 404, map[string]string{"Accept": accept.value})
			body := i95TaskDecode[map[string]any](t, reply)
			_, structured := body["error"].(map[string]any)
			if structured != accept.structured || body["code"] != "task_not_found" || strings.Contains(reply.Body.String(), outsider.Title) {
				t.Fatalf("Accept %q leaked or formatted unknown ownership incorrectly: %v", accept.value, body)
			}
		}
	}
	if got := site.request("GET", "/api/tasks/"+local.ID, nil, 400); got.Code != "task_session_required" {
		t.Fatalf("unscoped task detail = %+v", got)
	}
	artifactRoot := filepath.Join(filepath.Dir(site.workspace), "artifacts")
	artifact := func(id, taskID, name, contents string, at int) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(artifactRoot, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		i95TaskWrite(t, site, `INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path)
			VALUES(?,?,?,?,'',?,?,'user_delivery','legacy_artifacts','')`, id, taskID, name, name, len(contents), at)
	}
	artifact("quarter-note", local.ID, "季度.txt", "季度凭证", 11)
	artifact("child-csv", nested.ID, "子表.csv", "id,amount\nQ-804,20\n", 12)
	artifact("parent-json", "session:"+parent, "manifest.json", `{"items":1}`, 13)
	artifact("other-note", outsider.ID, "其他.md", "独立记录", 14)
	artifactIDs := func(target string, want ...string) {
		t.Helper()
		body := i95TaskDecode[struct{ Artifacts []coretask.Artifact }](t, i95TaskHTTP(t, site, "GET", target, "", 200, nil))
		ids := make([]string, 0, len(body.Artifacts))
		for _, file := range body.Artifacts {
			ids = append(ids, file.ID)
		}
		if !slices.Equal(ids, want) || body.Artifacts == nil {
			t.Fatalf("%s artifacts = %v, want %v", target, ids, want)
		}
	}
	artifactIDs("/api/artifacts?taskId="+local.ID, "quarter-note")
	artifactIDs("/api/artifacts?taskId=unknown")
	artifactIDs("/api/artifacts", "quarter-note", "child-csv", "parent-json", "other-note")
	artifactIDs("/api/artifacts?sessionId="+parent, "quarter-note", "parent-json")
	artifactIDs("/api/artifacts?sessionId="+parent+"&includeChildren=1", "quarter-note", "child-csv", "parent-json")
	artifactIDs("/api/sessions/"+parent+"/artifacts", "quarter-note", "parent-json")
	i95TaskHTTP(t, site, "GET", "/api/sessions/missing/artifacts", "", 404, nil)
	i95TaskHTTP(t, site, "GET", "/api/artifacts?sessionId=missing", "", 404, nil)
	metadata := i95TaskDecode[struct{ Artifact coretask.Artifact }](t, i95TaskHTTP(t, site, "GET", "/api/artifacts/child-csv", "", 200, nil))
	if metadata.Artifact.Name != "子表.csv" || metadata.Artifact.TaskID != nested.ID {
		t.Fatalf("artifact metadata = %+v", metadata)
	}
	for _, file := range []struct{ id, name, media, content string }{
		{"quarter-note", "季度.txt", "text/plain", "季度凭证"},
		{"child-csv", "子表.csv", "text/csv", "id,amount\nQ-804,20\n"},
		{"parent-json", "manifest.json", "application/json", `{"items":1}`},
	} {
		reply := i95TaskHTTP(t, site, "GET", "/api/artifacts/"+file.id+"/content?download=1", "", 200, nil)
		mode, params, err := mime.ParseMediaType(reply.Header().Get("Content-Disposition"))
		if err != nil || mode != "attachment" || params["filename"] != file.name || !strings.HasPrefix(reply.Header().Get("Content-Type"), file.media) || reply.Body.String() != file.content {
			t.Fatalf("download %s = %q %v / %v", file.id, reply.Body, reply.Header(), err)
		}
	}
	if err := os.Remove(filepath.Join(artifactRoot, "子表.csv")); err != nil {
		t.Fatal(err)
	}
	i95TaskHTTP(t, site, "GET", "/api/artifacts/child-csv/content", "", 404, nil)
	i95TaskHTTP(t, site, "GET", "/api/artifacts/missing/content", "", 404, nil)
}

func TestIntegrationLegacyChainCancellationAndSessionRetryKeepDownstreamHistory(t *testing.T) {
	site := newTaskSite(t, nil)
	session := site.child("账单队列恢复")
	base := "/api/sessions/" + session + "/tasks"
	created := site.request("POST", base, coretask.BatchCreateInput{Mode: "react", Tasks: []coretask.BatchTaskInput{
		{Key: "source", Title: "读取账单"},
		{Key: "reconcile", Title: "核对差异", DependsOn: []string{"source"}},
		{Key: "approved", Title: "确认已审核汇总", DependsOn: []string{"reconcile"}},
	}}, 201)
	if len(created.Tasks) != 3 {
		t.Fatalf("missing chained tasks: %+v", created)
	}
	up, down, done := created.Tasks[0].ID, created.Tasks[1].ID, created.Tasks[2].ID
	// A persisted attempt may be observed after workers stop. Populate those
	// historical statuses while the next normal execution stays deferred.
	i95TaskWrite(t, site, `UPDATE tasks SET status='running', progress=40, waiting_reason='' WHERE id IN (?,?)`, up, down)
	i95TaskWrite(t, site, `UPDATE tasks SET status='done', progress=100, summary='原验收', waiting_reason='' WHERE id=?`, done)
	i95TaskWrite(t, site, `UPDATE task_steps SET status='running' WHERE id=(SELECT id FROM task_steps WHERE task_id=? ORDER BY seq LIMIT 1)`, down)
	canceled := i95TaskDecode[struct {
		Task      coretask.Task
		Cancelled []string
		Changed   bool
	}](t, i95TaskHTTP(t, site, "POST", "/api/tasks/"+up+"/cancel?sessionId="+session+"&scope=chain", "", 200, nil))
	if !canceled.Changed || canceled.Task.Status != coretask.StatusCancelled || !slices.Equal(canceled.Cancelled, []string{up}) {
		t.Fatalf("chain cancellation = %+v", canceled)
	}
	detail := i95TaskDecode[struct {
		Task   coretask.Task
		Traces []struct{ Category, Text string }
	}](t, i95TaskHTTP(t, site, "GET", base+"/"+down, "", 200, nil))
	if detail.Task.Status != coretask.StatusInterrupted || !slices.ContainsFunc(detail.Traces, func(trace struct{ Category, Text string }) bool {
		return trace.Category == "interrupt" && strings.Contains(trace.Text, "上游")
	}) {
		t.Fatalf("downstream interruption had no durable trace: %+v", detail)
	}
	if got := site.request("POST", base+"/"+up+"/retry", nil, 200).Task; got.Status != coretask.StatusQueued || got.Attempt != 2 || got.Progress != 0 {
		t.Fatalf("retry = %+v", got)
	}
	if got := site.request("GET", base+"/"+down, nil, 200).Task; got.Status != coretask.StatusQueued || got.Attempt != 2 || got.Progress != 0 {
		t.Fatalf("retry omitted interrupted dependent: %+v", got)
	}
	if got := site.request("GET", base+"/"+done, nil, 200).Task; got.Status != coretask.StatusDone || got.Attempt != 1 || got.Summary != "原验收" {
		t.Fatalf("retry rewrote the approved downstream task: %+v", got)
	}
}

func TestIntegrationCancellationAndLegacyRetryRecoverFromIncompleteTaskStorage(t *testing.T) {
	site := newTaskSite(t, nil)
	session := site.child("单据处理")
	base := "/api/sessions/" + session + "/tasks"
	batch := site.request("POST", base, coretask.BatchCreateInput{Mode: "react", Tasks: []coretask.BatchTaskInput{
		{Key: "review", Title: "校验待付单据"},
		{Key: "close", Title: "准备后续汇总", DependsOn: []string{"review"}},
		{Key: "prior", Title: "上月已经复核"},
	}}, 201)
	if len(batch.Tasks) != 3 {
		t.Fatalf("batch admission = %+v", batch)
	}
	source, downstream, retained := batch.Tasks[0], batch.Tasks[1], batch.Tasks[2]
	i95TaskWrite(t, site, `UPDATE tasks SET status='done',progress=100,summary='原审核结果' WHERE id=?`, retained.ID)
	invalid := i95TaskDecode[map[string]any](t, i95TaskHTTP(t, site, "POST", base+"/"+source.ID+"/cancel?scope=parent", "", 400, nil))
	if invalid["code"] != "invalid_argument" {
		t.Fatalf("invalid task cancellation scope = %+v", invalid)
	}
	i95TaskWrite(t, site, `ALTER TABLE task_deps RENAME TO pending_dependency_recovery`)
	reply := i95TaskHTTP(t, site, "POST", base+"/"+source.ID+"/cancel?scope=chain", "", 500, nil)
	if strings.Contains(reply.Body.String(), "pending_dependency_recovery") || strings.Contains(reply.Body.String(), "no such table") {
		t.Fatalf("chain failure exposed DB internals: %s", reply.Body)
	}
	if got := site.request("GET", base+"/"+source.ID, nil, 200).Task; got.Status != coretask.StatusQueued || got.EndMessageID != "" {
		t.Fatalf("chain failure started a partial cancellation: %+v", got)
	}
	if got := site.request("GET", base+"/"+downstream.ID, nil, 200).Task; got.Status != coretask.StatusPending || got.WaitingReason != "dependency" {
		t.Fatalf("missing dependency map changed a dependent: %+v", got)
	}
	reply = i95TaskHTTP(t, site, "POST", base+"/"+source.ID+"/cancel?scope=self", "", 200, nil)
	self := i95TaskDecode[struct {
		Task      coretask.Task
		Cancelled []string
		Changed   bool
	}](t, reply)
	if !self.Changed || !slices.Equal(self.Cancelled, []string{source.ID}) ||
		self.Task.Status != coretask.StatusCancelled || self.Task.EndMessageID == "" {
		t.Fatalf("independent cancellation during dependency storage failure = %+v", self)
	}
	i95TaskWrite(t, site, `ALTER TABLE pending_dependency_recovery RENAME TO task_deps`)
	i95TaskWrite(t, site, `ALTER TABLE task_steps RENAME TO pending_step_recovery`)
	legacy := "/api/tasks/" + source.ID + "/retry?sessionId=" + session
	reply = i95TaskHTTP(t, site, "POST", legacy, "", 500, nil)
	if strings.Contains(reply.Body.String(), "task_steps") {
		t.Fatalf("legacy retry exposed a storage error: %s", reply.Body)
	}
	var state, receipt string
	var attempt int
	if err := site.db.QueryRow(t.Context(), "SELECT status,attempt,end_message_id FROM tasks WHERE id=?", source.ID).Scan(&state, &attempt, &receipt); err != nil ||
		state != coretask.StatusCancelled || attempt != 1 || receipt != self.Task.EndMessageID {
		t.Fatalf("failed retry published an attempt or changed cancellation evidence: %q %d %q / %v", state, attempt, receipt, err)
	}
	i95TaskWrite(t, site, `ALTER TABLE pending_step_recovery RENAME TO task_steps`)
	retry := site.request("POST", legacy, nil, 200).Task
	if retry.ID != source.ID || retry.Attempt != 2 || retry.Status != coretask.StatusQueued || retry.EndMessageID != "" {
		t.Fatalf("legacy retry after storage recovery = %+v", retry)
	}
	if got := site.request("GET", base+"/"+downstream.ID, nil, 200).Task; got.Attempt != 1 || got.Status != coretask.StatusPending || got.WaitingReason != "dependency" {
		t.Fatalf("legacy retry altered non-terminal downstream: %+v", got)
	}
	if got := site.request("GET", base+"/"+retained.ID, nil, 200).Task; got.Status != coretask.StatusDone || got.Summary != "原审核结果" {
		t.Fatalf("storage recovery altered an already accepted result: %+v", got)
	}
	var progressRows int
	if err := site.db.QueryRow(t.Context(), "SELECT count(*) FROM messages WHERE task_id=? AND category='progress'", source.ID).Scan(&progressRows); err != nil ||
		progressRows != 1 {
		t.Fatalf("retry published duplicate cancellation receipts: %d / %v", progressRows, err)
	}
}

func TestIntegrationChainCancellationKeepsAllTasksWhenItsDependencyCursorFails(t *testing.T) {
	site := newTaskSite(t, nil)
	session := site.child("保留原处理链")
	base := "/api/sessions/" + session + "/tasks"
	batch := site.request("POST", base, coretask.BatchCreateInput{Mode: "react", Tasks: []coretask.BatchTaskInput{
		{Key: "source", Title: "读取当前订单"},
		{Key: "first", Title: "已发起复核", DependsOn: []string{"source"}},
		{Key: "second", Title: "已发起会计核对", DependsOn: []string{"source"}},
	}}, 201)
	if len(batch.Tasks) != 3 {
		t.Fatalf("batch admission = %+v", batch)
	}
	source, first, second := batch.Tasks[0].ID, batch.Tasks[1].ID, batch.Tasks[2].ID
	i95TaskWrite(t, site, `UPDATE tasks SET status='running', waiting_reason='', progress=20 WHERE batch_id=?`, batch.Tasks[0].BatchID)
	i95TaskWrite(t, site, `ALTER TABLE task_deps RENAME TO saved_chain_edges`)
	i95TaskWrite(t, site, `CREATE TABLE unreadable_chain_edge(id TEXT NOT NULL, legacy_value TEXT NOT NULL)`)
	i95TaskWrite(t, site, `INSERT INTO unreadable_chain_edge VALUES (?,'not valid historical JSON')`, second)
	for _, fixture := range []struct{ name, expression string }{
		{"invalid column type", `NULL`},
		{"error after one row", `json_extract(problem.legacy_value, '$.related_id')`},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			i95TaskWrite(t, site, `CREATE VIEW task_deps AS
				SELECT task_id, dep_id, join_mode FROM saved_chain_edges WHERE task_id NOT IN (SELECT id FROM unreadable_chain_edge)
				UNION ALL SELECT `+fixture.expression+`, old_edge.dep_id, old_edge.join_mode
				FROM saved_chain_edges old_edge JOIN unreadable_chain_edge problem ON problem.id=old_edge.task_id`)
			rows, err := site.db.Query(t.Context(), `SELECT task_id FROM task_deps WHERE dep_id=?`, source)
			if err != nil {
				t.Fatal(err)
			}
			var initial string
			if !rows.Next() || rows.Scan(&initial) != nil || initial != first {
				rows.Close()
				t.Fatalf("legacy fixture did not yield a readable dependency first: %q", initial)
			}
			rows.Close()
			reply := i95TaskHTTP(t, site, "POST", base+"/"+source+"/cancel?scope=chain", "", 500, nil)
			if strings.Contains(reply.Body.String(), "legacy_value") || strings.Contains(reply.Body.String(), "related_id") {
				t.Fatalf("cancel exposed an internal storage error: %s", reply.Body)
			}
			for _, id := range []string{source, first, second} {
				got := site.request("GET", base+"/"+id, nil, 200).Task
				if got.Status != coretask.StatusRunning || got.Progress != 20 || got.EndMessageID != "" || got.Attempt != 1 {
					t.Fatalf("incomplete traversal mutated task %s: %+v", id, got)
				}
			}
			i95TaskWrite(t, site, `DROP VIEW task_deps`)
		})
	}
	i95TaskWrite(t, site, `ALTER TABLE saved_chain_edges RENAME TO task_deps`)
	got := site.request("POST", base+"/"+source+"/cancel?scope=chain", nil, 200).Task
	if got.Status != coretask.StatusCancelled || got.EndMessageID == "" || got.Attempt != 1 {
		t.Fatalf("repaired dependency cancellation did not commit its original task: %+v", got)
	}
	for _, id := range []string{first, second} {
		row := site.request("GET", base+"/"+id, nil, 200).Task
		if row.Status != coretask.StatusInterrupted || row.EndMessageID == "" || row.Attempt != 1 {
			t.Fatalf("repaired chain omitted an actual running dependent: %+v", row)
		}
	}
}

func TestIntegrationWorkflowReadRejectsAPartialCatalogueAndAcceptsItsRestoration(t *testing.T) {
	site := newTaskSite(t, nil)
	owner := site.child("采购批次观测")
	create := func(title string) coretask.Workflow {
		t.Helper()
		flow, err := site.tasks.CreateWorkflow(t.Context(), coretask.NewWorkflow{
			SessionID: owner, Title: title,
			Tasks: []coretask.NewWorkflowTask{{Key: "source", Title: "读取申请"}, {Key: "check", Title: "核查归档", DependsOn: []string{"source"}}},
		})
		if err != nil || len(flow.Tasks) != 2 {
			t.Fatalf("workflow admission = %+v / %v", flow, err)
		}
		return flow
	}
	bad, readable := create("历史采购"), create("当期采购")
	i95TaskWrite(t, site, `UPDATE workflows SET created_at=CASE WHEN id=? THEN 1 ELSE 2 END WHERE session_id=?`, bad.ID, owner)
	i95TaskWrite(t, site, `CREATE TABLE historical_projection_errors(id TEXT PRIMARY KEY, body TEXT NOT NULL)`)
	i95TaskWrite(t, site, `INSERT INTO historical_projection_errors VALUES (?,'wrong old format'),(?,'wrong old format')`, bad.ID, bad.Tasks[1].ID)
	listPath := "/api/workflows?sessionId=" + owner
	detail := func(id string) coretask.Workflow {
		t.Helper()
		return i95TaskDecode[struct{ Workflow coretask.Workflow }](t, i95TaskHTTP(t, site, "GET", "/api/workflows/"+id, "", 200, nil)).Workflow
	}
	assertReadable := func() {
		t.Helper()
		actual := detail(readable.ID)
		if actual.ID != readable.ID || actual.SessionID != owner || len(actual.Tasks) != 2 || actual.Tasks[0].ID != readable.Tasks[0].ID {
			t.Fatalf("healthy workflow became unreadable: %+v", actual)
		}
	}
	assertIncomplete := func() {
		t.Helper()
		reply := i95TaskHTTP(t, site, "GET", listPath, "", 500, nil)
		if strings.Contains(reply.Body.String(), "workflows") || strings.Contains(reply.Body.String(), readable.Title) || strings.Contains(reply.Body.String(), "wrong old format") {
			t.Fatalf("workflow list exposed partial data or storage details: %s", reply.Body)
		}
		i95TaskHTTP(t, site, "GET", "/api/workflows/"+bad.ID, "", 500, nil)
		assertReadable()
	}
	i95TaskWrite(t, site, `ALTER TABLE workflows RENAME TO saved_workflow_projection`)
	i95TaskWrite(t, site, `CREATE VIEW workflows AS
		SELECT w.id,w.session_id,w.title,w.status,w.plan_json,w.summary,w.created_at,
		CASE WHEN bad.id IS NULL THEN w.updated_at ELSE json_extract(bad.body,'$.updated_at') END AS updated_at
		FROM saved_workflow_projection w LEFT JOIN historical_projection_errors bad ON bad.id=w.id`)
	assertIncomplete()
	i95TaskWrite(t, site, `DROP VIEW workflows`)
	i95TaskWrite(t, site, `ALTER TABLE saved_workflow_projection RENAME TO workflows`)
	i95TaskWrite(t, site, `ALTER TABLE tasks RENAME TO saved_workflow_tasks`)
	i95TaskWrite(t, site, `ALTER TABLE saved_workflow_tasks RENAME COLUMN progress TO stored_progress`)
	i95TaskWrite(t, site, `CREATE VIEW tasks AS
		SELECT t.*, CASE WHEN bad.id IS NULL THEN t.stored_progress ELSE json_extract(bad.body,'$.progress') END AS progress
		FROM saved_workflow_tasks t LEFT JOIN historical_projection_errors bad ON bad.id=t.id`)
	assertIncomplete()
	i95TaskWrite(t, site, `DROP VIEW tasks`)
	i95TaskWrite(t, site, `ALTER TABLE saved_workflow_tasks RENAME COLUMN stored_progress TO progress`)
	i95TaskWrite(t, site, `ALTER TABLE saved_workflow_tasks RENAME TO tasks`)
	recovered := i95TaskDecode[struct{ Workflows []coretask.Workflow }](t, i95TaskHTTP(t, site, "GET", listPath, "", 200, nil)).Workflows
	if len(recovered) != 2 || recovered[0].ID != readable.ID || recovered[1].ID != bad.ID ||
		len(recovered[1].Tasks) != 2 || recovered[1].Tasks[1].ID != bad.Tasks[1].ID || recovered[1].Tasks[1].Attempt != 1 {
		t.Fatalf("restored catalogue replaced or omitted a workflow or task: %+v", recovered)
	}
}
