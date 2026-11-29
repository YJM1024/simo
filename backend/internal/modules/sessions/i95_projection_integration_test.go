package sessions

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	corespec "simo/internal/core/spec"
	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

func i95AwaitSpec(t *testing.T, a *i95SessionApp, id string, accept func(corespec.Spec) bool) corespec.Spec {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for {
		result, err := a.session.GetBySession(t.Context(), id)
		if err == nil && accept(result) {
			return result
		}
		if time.Now().After(deadline) {
			t.Fatalf("spec did not reach expected state: %+v, %v", result, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestIntegrationI95SpecTaskPageRetainsOrderAndRejectsStaleCursor(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "采购批次", false)
	other := a.create(t, "main", "另一个采购批次", false)
	for i := 2; i >= 0; i-- {
		state := []string{"pending", "queued", "blocked"}[i%3]
		id := fmt.Sprintf("contract-%02d", i)
		a.exec(t, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at)
			VALUES(?,?,?,'mock',?,'{}',100,110)`, id, session.ID, id, state)
	}
	a.exec(t, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at)
		VALUES('foreign',?,'outside batch','mock','pending','{}',100,110)`, other.ID)

	base := "/api/sessions/" + session.ID + "/spec-projection/tasks/"
	type page struct {
		Items     []specTaskView
		NextAfter string
	}
	var want page
	const continuation = "pending?after=contract-00"
	a.request(t, http.MethodGet, base+continuation, "", http.StatusOK, &want)
	if len(want.Items) != 2 || want.Items[0].ID != "contract-01" || want.Items[1].ID != "contract-02" || want.NextAfter != "" {
		t.Fatalf("unexpected baseline page: %+v", want)
	}
	a.request(t, http.MethodGet, base+"pending?after=foreign", "", http.StatusBadRequest, nil)
	a.exec(t, `UPDATE tasks SET created_at='invalid old timestamp' WHERE id='contract-00'`)
	var unreadableCursor map[string]any
	a.request(t, http.MethodGet, base+continuation, "", http.StatusInternalServerError, &unreadableCursor)
	if unreadableCursor["error"] != "读取任务位置失败" || unreadableCursor["items"] != nil {
		t.Fatalf("unreadable cursor passed as ordinary input failure: %#v", unreadableCursor)
	}
	a.exec(t, `UPDATE tasks SET created_at=100 WHERE id='contract-00'`)
	a.exec(t, `UPDATE tasks SET updated_at='invalid old timestamp' WHERE id='contract-02'`)
	var unreadableRow map[string]any
	a.request(t, http.MethodGet, base+continuation, "", http.StatusInternalServerError, &unreadableRow)
	if unreadableRow["error"] != "读取任务分组失败" || unreadableRow["items"] != nil {
		t.Fatalf("unreadable second row returned a partial list: %#v", unreadableRow)
	}
	a.exec(t, `UPDATE tasks SET updated_at=110 WHERE id='contract-02'`)
	a.exec(t, `ALTER TABLE tasks RENAME TO unavailable_tasks`)
	a.request(t, http.MethodGet, base+"pending", "", http.StatusInternalServerError, nil)
	a.exec(t, `ALTER TABLE unavailable_tasks RENAME TO tasks`)
	a.exec(t, `ALTER TABLE tasks RENAME TO archived_task_rows;
		CREATE INDEX spec_page_cursor_fixture ON archived_task_rows(session_id,created_at,id);
		CREATE VIEW tasks AS SELECT id,session_id,status,created_at,updated_at,
			json_extract(CASE WHEN id='contract-02' THEN '{' ELSE json_quote(title) END,'$') AS title FROM archived_task_rows`)
	rows, err := a.db.Query(t.Context(), `SELECT title FROM tasks WHERE session_id=? AND id<>'contract-00' ORDER BY created_at,id`, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() || rows.Next() || rows.Err() == nil {
		rows.Close()
		t.Fatal("SQLite did not stream the good task before encountering the unreadable legacy title")
	}
	rows.Close()
	var interrupted map[string]any
	a.request(t, http.MethodGet, base+continuation, "", http.StatusInternalServerError, &interrupted)
	if interrupted["error"] != "读取任务分组失败" || interrupted["items"] != nil {
		t.Fatalf("later database failure published a partial task page: %#v", interrupted)
	}
	a.exec(t, `DROP VIEW tasks; ALTER TABLE archived_task_rows RENAME TO tasks`)
	var recovered page
	a.request(t, http.MethodGet, base+continuation, "", http.StatusOK, &recovered)
	if !reflect.DeepEqual(recovered, want) {
		t.Fatalf("restored task store changed pagination or response: %+v, originally %+v", recovered, want)
	}
}

func TestIntegrationI95SpecProjectionJoinsScopedTasksArtifactsApprovalsAndCards(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	parent := a.create(t, "main", "采购验收", false)
	child := a.create(t, parent.ID, "有自己的交付物", false)
	grand := a.create(t, child.ID, "孙会话", false)
	a.exec(t, `UPDATE specs SET status='verified',goal=' 达成验收 ',constraints='["限定含税价"," ","在周五提交"]' WHERE session_id=?`, parent.ID)
	for i, state := range []string{"done", "done", "running", "running", "queued", "pending", "failed"} {
		id := fmt.Sprintf("task-%d", i)
		a.exec(t, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at) VALUES(?,?,?,'mock',?,'{}',?,?)`, id, parent.ID, id, state, i+1, i+10)
	}
	for i, id := range []string{child.ID, grand.ID} {
		a.exec(t, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at) VALUES(?,?,?,'mock','done','{}',20,30)`, fmt.Sprintf("child-%d", i), id, "子会话专有任务")
	}
	for i, message := range []struct {
		id, session string
		internal    int
	}{{"private", parent.ID, 1}, {"foreign", child.ID, 0}, {"visible-first", parent.ID, 0}, {"visible-later", parent.ID, 0}} {
		a.exec(t, `INSERT INTO messages(id,session_id,task_id,role,text,at,status,internal) VALUES(?,?,'task-2','agent','task evidence',?,'done',?)`, message.id, message.session, i+1, message.internal)
	}
	for i, fixture := range []struct{ id, task, name, mime, delivery string }{
		{"image", "task-0", "chart.png", "image/png", "user_delivery"},
		{"text", "task-0", "report.txt", "text/plain", "user_delivery"},
		{"markdown", "task-0", "readme.md", "application/octet-stream", "user_delivery"},
		{"fourth", "task-1", "account.bin", "application/octet-stream", "user_delivery"},
		{"internal", "task-0", "audit.log", "text/plain", "internal"},
		{"foreign", "child-0", "child.png", "image/png", "user_delivery"},
	} {
		a.exec(t, `INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope) VALUES(?,?,?,?,?,11,?,?,'legacy_artifacts')`,
			fixture.id, fixture.task, fixture.name, fixture.name, fixture.mime, i+1, fixture.delivery)
	}
	if err := os.WriteFile(filepath.Join(a.policy.Artifacts, "report.txt"), []byte("验收原件"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.exec(t, `INSERT INTO approvals(id,tool,args,status,created_at,session_id) VALUES('ok','生成运单','{}','pending',120,?),('wrong','敏感审批','{}','pending',130,?),('closed','已处理','{}','approved',132,?)`, parent.ID, child.ID, parent.ID)
	for i, card := range []struct{ id, schema, status, session string }{
		{"untitled", `{}`, "active", parent.ID}, {"choice", `{"title":"挑选收货点"}`, "active", parent.ID},
		{"confirm", `{"title":"确认收货"}`, "active", parent.ID}, {"foreign", `{"title":"远端待确认"}`, "active", child.ID},
		{"expired", `{"title":"失效卡片"}`, "expired", parent.ID},
	} {
		a.exec(t, `INSERT INTO message_cards(id,session_id,message_id,schema_json,fallback_text,status,created_at,updated_at) VALUES(?,?,'linked',?,'manual fallback',?,?,?)`,
			card.id, card.session, card.schema, card.status, i+200, i+200)
	}
	a.exec(t, `INSERT INTO message_cards(id,session_id,message_id,schema_json,fallback_text,status,created_at,updated_at)
		VALUES('damaged-old-card',?,'linked','{"title":"不得显示坏卡片"}','legacy note','active','unreadable date',201)`, parent.ID)
	a.exec(t, `INSERT INTO task_plans(id,session_id,complexity,status,created_at) VALUES('oldest',?,'medium','pending',20),('newer',?,'medium','pending',40),('decided',?,'medium','approved',10),('foreign',?,'medium','pending',7)`, parent.ID, parent.ID, parent.ID, child.ID)

	base := "/api/sessions/" + parent.ID
	var p specProjection
	etag := a.request(t, http.MethodGet, base+"/spec-projection?taskLimit=1", "", http.StatusOK, &p).Get("ETag")
	if p.Goal == nil || p.Goal.Text != "达成验收" || !p.Goal.Achieved || p.Status != "completed" ||
		len(p.Constraints) != 2 || p.Constraints[1].ID != "c3" || p.Constraints[1].Text != "在周五提交" ||
		p.ChildSessionCount != 1 || !reflect.DeepEqual(p.ChildSessionIDs, []string{child.ID}) || p.Links.Self != base+"/spec-projection?taskLimit=1" {
		t.Fatalf("incomplete session projection: %+v", p)
	}
	if p.OldestPendingPlanAt == nil || *p.OldestPendingPlanAt != 20 || p.TaskItems == nil || len(*p.TaskItems) != 3 ||
		p.Tasks.Done.Total != 2 || p.Tasks.Running.Total != 2 || p.Tasks.Pending.Total != 2 || !p.Tasks.Pending.HasMore ||
		(*p.TaskItems)[0].ID != "task-2" || (*p.TaskItems)[0].MessageID != "visible-first" || (*p.TaskItems)[2].State != "done" {
		t.Fatalf("task projection miscounted a state or leaked a scoped message: %+v", p)
	}
	if p.Deliverables.Total != 4 || !p.Deliverables.HasMore || len(p.Deliverables.Items) != 3 ||
		p.Deliverables.Items[0].Kind != "image" || p.Deliverables.Items[1].Kind != "text" || p.Deliverables.Items[2].Kind != "text" ||
		p.Deliverables.Items[1].DownloadRef != "artifact:text" {
		t.Fatalf("incorrect scoped deliverables: %+v", p.Deliverables)
	}
	if p.PendingConfirmations.Total != 4 || !p.PendingConfirmations.HasMore || len(p.PendingConfirmations.Items) != 3 ||
		p.PendingConfirmations.Items[0].Kind != "approval" || p.PendingConfirmations.Items[1].CardID != "confirm" ||
		p.PendingConfirmations.Items[1].Kind != "confirm" || p.PendingConfirmations.Items[2].Kind != "choice" {
		t.Fatalf("incorrect scoped confirmations: %+v", p.PendingConfirmations)
	}
	download, err := a.server.Client().Get(a.server.URL + p.Deliverables.Items[1].DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	bytes, readErr := io.ReadAll(download.Body)
	download.Body.Close()
	if readErr != nil || download.StatusCode != http.StatusOK || string(bytes) != "验收原件" {
		t.Fatalf("persisted artifact link: %d %q %v", download.StatusCode, bytes, readErr)
	}
	checkConditional := func(validator string, status int) string {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, a.server.URL+base+"/spec-projection?taskLimit=1", nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("If-None-Match", validator)
		result, err := a.server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer result.Body.Close()
		body, err := io.ReadAll(result.Body)
		if err != nil || result.StatusCode != status || status == http.StatusNotModified && len(body) != 0 {
			t.Fatalf("conditional projection received %d, %q, %v", result.StatusCode, body, err)
		}
		return result.Header.Get("ETag")
	}
	if etag == "" || checkConditional(etag, http.StatusNotModified) != etag {
		t.Fatalf("unmodified projection lost validator %q", etag)
	}
	if wildcard := checkConditional("*", http.StatusNotModified); wildcard != etag {
		t.Fatalf("wildcard validator changed the current projection tag: %q", wildcard)
	}
	if malformed := checkConditional(strings.Trim(etag, `"`), http.StatusOK); malformed != etag {
		t.Fatalf("bare validator changed the current projection tag: %q", malformed)
	}
	a.exec(t, `UPDATE task_plans SET status='approved' WHERE id='oldest'`)
	if newETag := checkConditional(etag, http.StatusOK); newETag == etag || newETag == "" {
		t.Fatal("old validator survived a real pending-plan decision")
	}
	a.request(t, http.MethodGet, base+"/spec-projection?taskLimit=51", "", http.StatusBadRequest, nil)
	a.request(t, http.MethodGet, "/api/sessions/missing/spec-projection", "", http.StatusNotFound, nil)
	var kids struct {
		Children []ChildSessionView
		Count    int
	}
	a.request(t, http.MethodGet, base+"/children", "", http.StatusOK, &kids)
	if kids.Count != 1 || kids.Children[0].ID != child.ID || kids.Children[0].TaskCount != 1 {
		t.Fatalf("wrong direct child scope: %+v", kids)
	}
	a.exec(t, `INSERT INTO sessions(id,parent_id,title,created_at,archived) VALUES(NULL,?,'未识别的旧子记录',1,0)`, parent.ID)
	a.request(t, http.MethodGet, base+"/children", "", http.StatusInternalServerError, nil)
	var damagedSibling specProjection
	a.request(t, http.MethodGet, base+"/spec-projection", "", http.StatusOK, &damagedSibling)
	if damagedSibling.ChildSessionCount != 1 || !reflect.DeepEqual(damagedSibling.ChildSessionIDs, []string{child.ID}) {
		t.Fatalf("damaged historical ID added a ghost child to the projection: %+v", damagedSibling)
	}
	a.exec(t, `DELETE FROM sessions WHERE id IS NULL`)
	a.request(t, http.MethodGet, "/api/sessions/missing/children", "", http.StatusNotFound, nil)
	a.exec(t, `UPDATE specs SET version=0 WHERE session_id=?`, parent.ID)
	var normalized specProjection
	a.request(t, http.MethodGet, base+"/spec-projection", "", 200, &normalized)
	if normalized.Revision != 1 || normalized.Goal == nil || normalized.Goal.Text != p.Goal.Text {
		t.Fatalf("legacy zero revision suppressed an existing goal: %+v", normalized)
	}
	a.exec(t, `UPDATE specs SET version='bad stored revision' WHERE session_id=?`, parent.ID)
	var noSpec map[string]any
	a.request(t, http.MethodGet, base+"/spec-projection", "", 500, &noSpec)
	if noSpec["ok"] != false || noSpec["projection"] != nil {
		t.Fatalf("a projection with unreadable source spec was reported as valid: %#v", noSpec)
	}
	a.exec(t, `UPDATE specs SET version=1 WHERE session_id=?`, parent.ID)
	a.exec(t, `UPDATE task_artifacts SET delivery_kind='internal' WHERE id IN ('image','text','markdown')`)
	var binaryOnly specProjection
	a.request(t, http.MethodGet, base+"/spec-projection", "", 200, &binaryOnly)
	if len(binaryOnly.Deliverables.Items) != 1 || binaryOnly.Deliverables.Items[0].Kind != "file" ||
		binaryOnly.Deliverables.Items[0].DownloadRef != "artifact:fourth" {
		t.Fatalf("projection lost a general binary deliverable or exposed recategorized internal items: %+v", binaryOnly.Deliverables)
	}
	a.exec(t, `UPDATE sessions SET created_at='bad saved date' WHERE id=?`, child.ID)
	a.request(t, http.MethodGet, base+"/children", "", http.StatusInternalServerError, nil)
	a.exec(t, `UPDATE sessions SET created_at=? WHERE id=?`, child.CreatedAt, child.ID)
	sibling := a.create(t, parent.ID, "后来归档的计划", false)
	a.exec(t, `UPDATE sessions SET created_at=? WHERE id=?`, child.CreatedAt+1, sibling.ID)
	a.exec(t, `UPDATE sessions SET pinned=1 WHERE id=?`, parent.ID)
	a.exec(t, `ALTER TABLE sessions RENAME TO retained_sessions;
		CREATE INDEX retained_children_order ON retained_sessions(parent_id,created_at,id);
		CREATE INDEX retained_sessions_order ON retained_sessions(pinned DESC,created_at DESC,id DESC)`)
	a.exec(t, `CREATE VIEW sessions AS SELECT id,parent_id,created_at,archived,pinned,owner_agent_id,
		CASE WHEN id='`+sibling.ID+`' THEN json_extract('damaged historical session','$.title') ELSE title END AS title
		FROM retained_sessions`)
	var unreadableChildren map[string]any
	a.request(t, http.MethodGet, base+"/children", "", http.StatusInternalServerError, &unreadableChildren)
	if unreadableChildren["ok"] != false || unreadableChildren["children"] != nil {
		t.Fatalf("child list returned a partial hierarchy after a source cursor failure: %#v", unreadableChildren)
	}
	var unreadableRoot map[string]any
	a.request(t, http.MethodGet, "/api/sessions", "", http.StatusInternalServerError, &unreadableRoot)
	if unreadableRoot["ok"] != false || unreadableRoot["sessions"] != nil {
		t.Fatalf("session home treated a partial list as the complete workspace: %#v", unreadableRoot)
	}
	a.exec(t, `DROP VIEW sessions; ALTER TABLE retained_sessions RENAME TO sessions`)
	a.request(t, http.MethodGet, base+"/children", "", http.StatusOK, &kids)
	if kids.Count != 2 || kids.Children[0].ID != child.ID || kids.Children[0].TaskCount != 1 || kids.Children[1].ID != sibling.ID {
		t.Fatalf("fixing the source lost child order or task counts: %+v", kids)
	}
	a.exec(t, `ALTER TABLE sessions RENAME COLUMN parent_id TO retained_parent_id;
		ALTER TABLE sessions ADD COLUMN parent_id TEXT GENERATED ALWAYS AS (
			CASE WHEN id='`+sibling.ID+`' THEN json_extract('unreadable old parent field','$.owner') ELSE retained_parent_id END
		) VIRTUAL`)
	var missingChildren specProjection
	a.request(t, http.MethodGet, base+"/spec-projection", "", 200, &missingChildren)
	if missingChildren.ChildSessionCount != 0 || len(missingChildren.ChildSessionIDs) != 0 || missingChildren.Goal == nil ||
		missingChildren.Goal.Text != p.Goal.Text || missingChildren.TaskItems == nil {
		t.Fatalf("unavailable optional child index damaged the authoritative spec and unrelated tasks: %+v", missingChildren)
	}
	a.exec(t, `ALTER TABLE sessions DROP COLUMN parent_id; ALTER TABLE sessions RENAME COLUMN retained_parent_id TO parent_id`)
	var recoveredChildren specProjection
	a.request(t, http.MethodGet, base+"/spec-projection", "", 200, &recoveredChildren)
	if !reflect.DeepEqual(recoveredChildren.ChildSessionIDs, []string{child.ID, sibling.ID}) || recoveredChildren.ChildSessionCount != 2 {
		t.Fatalf("repairing the parent index changed the actual child list: %+v", recoveredChildren)
	}
	a.exec(t, `ALTER TABLE tasks RENAME TO unavailable_tasks`)
	a.request(t, http.MethodGet, base+"/children", "", http.StatusInternalServerError, nil)
	var degraded specProjection
	a.request(t, http.MethodGet, base+"/spec-projection", "", http.StatusOK, &degraded)
	if degraded.TaskItems != nil || degraded.Goal == nil || degraded.PendingConfirmations.Total != 4 {
		t.Fatalf("valid projection sources were lost with the task store: %+v", degraded)
	}
	var blocked map[string]any
	a.request(t, http.MethodPost, base+"/archive", "", http.StatusConflict, &blocked)
	if blocked["code"] != "archive_blocked" || !strings.Contains(fmt.Sprint(blocked["blockers"]), "任务列表不可用") {
		t.Fatalf("archive did not fail closed when task state could not be read: %+v", blocked)
	}
	a.exec(t, `ALTER TABLE unavailable_tasks RENAME TO tasks`)
	var restoredKids struct {
		Children []ChildSessionView
		Count    int
	}
	a.request(t, http.MethodGet, base+"/children", "", http.StatusOK, &restoredKids)
	if !reflect.DeepEqual(restoredKids.Children, kids.Children) || restoredKids.Count != kids.Count {
		t.Fatalf("children changed while task lookup was unavailable: %+v / %+v", kids, restoredKids)
	}
	a.exec(t, `ALTER TABLE task_plans RENAME COLUMN created_at TO broken_fixture_column`)
	a.request(t, http.MethodGet, base+"/spec-projection", "", http.StatusInternalServerError, nil)
}

func TestIntegrationI95RealTaskEventsAdvanceSpecArchiveGateAndMirror(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	i95StartModule(t, a.session)
	session := a.create(t, "main", "核对证据和附表", false)
	base := "/api/sessions/" + session.ID
	appendFrame := func(typ, id, state string) {
		t.Helper()
		if _, err := a.journal.Append(t.Context(), typ, map[string]any{"id": id, "sessionId": session.ID, "status": state}); err != nil {
			t.Fatal(err)
		}
	}
	appendFrame(eventlog.TypeTaskCreated, "", "")
	appendFrame(eventlog.TypeTaskUpdated, "", "")
	appendFrame(eventlog.TypeTaskCreated, "one", "")
	appendFrame(eventlog.TypeTaskCreated, "one", "")
	appendFrame(eventlog.TypeTaskCreated, "two", "")
	plan := i95AwaitSpec(t, a, session.ID, func(spec corespec.Spec) bool { return len(spec.AcceptanceKeys) == 2 })
	if plan.Status != corespec.StatusPlanning || !reflect.DeepEqual(plan.AcceptanceKeys, []string{"task:one", "task:two"}) {
		t.Fatalf("event stream duplicated or lost acceptance keys: %+v", plan)
	}
	a.exec(t, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at) VALUES('one',?,'核对主表','mock','running','{}',10,11),('two',?,'核对附表','mock','queued','{}',10,11)`, session.ID, session.ID)
	appendFrame(eventlog.TypeTaskUpdated, "one", "running")
	i95AwaitSpec(t, a, session.ID, func(spec corespec.Spec) bool { return spec.Status == corespec.StatusExecuting })
	var blocked struct {
		Code     string
		Blockers []string
	}
	a.request(t, http.MethodPost, base+"/archive", "", http.StatusConflict, &blocked)
	if blocked.Code != "archive_blocked" || !reflect.DeepEqual(blocked.Blockers, []string{"task:one is running", "task:two is queued", "missing evidence: task:one", "missing evidence: task:two"}) {
		t.Fatalf("archive gate lost task state or evidence: %+v", blocked)
	}
	appendFrame(eventlog.TypeTaskUpdated, "one", "failed")
	i95AwaitSpec(t, a, session.ID, func(spec corespec.Spec) bool { return spec.Status == corespec.StatusConfirmed })
	appendFrame(eventlog.TypeTaskUpdated, "one", "done")
	verify := i95AwaitSpec(t, a, session.ID, func(spec corespec.Spec) bool { return spec.Status == corespec.StatusVerifying })
	if !reflect.DeepEqual(verify.Evidence, []string{"task:one"}) {
		t.Fatalf("premature evidence: %+v", verify.Evidence)
	}
	a.exec(t, `UPDATE tasks SET status='done' WHERE session_id=?`, session.ID)
	appendFrame(eventlog.TypeTaskUpdated, "two", "done")
	i95AwaitSpec(t, a, session.ID, func(spec corespec.Spec) bool { return spec.Status == corespec.StatusVerified })
	var archived struct {
		Session Session
	}
	a.request(t, http.MethodPost, base+"/archive", "", http.StatusOK, &archived)
	if archived.Session.Archived != 1 {
		t.Fatalf("verified session retained write access: %+v", archived)
	}
	appendFrame(eventlog.TypeTaskCreated, "late", "")
	appendFrame(eventlog.TypeTaskUpdated, "late", "done")
	final := i95AwaitSpec(t, a, session.ID, func(spec corespec.Spec) bool { return len(spec.Evidence) == 3 })
	if final.Status != corespec.StatusArchived || final.Evidence[2] != "task:late" {
		t.Fatalf("delayed event reopened archived spec: %+v", final)
	}
	mirror, err := a.policy.SpecFile([]string{"main", session.ID})
	if err != nil {
		t.Fatal(err)
	}
	var mirrorBody []byte
	deadline := time.Now().Add(time.Second)
	for {
		mirrorBody, err = os.ReadFile(mirror)
		if err == nil && strings.Contains(string(mirrorBody), "task:late") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("archive evidence did not reach durable workspace mirror: %q, %v", mirrorBody, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(string(mirrorBody), "状态：archived") {
		t.Fatalf("workspace mirror lost archived state: %s", mirrorBody)
	}
	a.request(t, http.MethodPost, base+"/unarchive", "", http.StatusOK, nil)
	restored := i95AwaitSpec(t, a, session.ID, func(spec corespec.Spec) bool { return spec.Status == corespec.StatusConfirmed })
	if !reflect.DeepEqual(restored.Evidence, final.Evidence) {
		t.Fatalf("restoring session changed existing evidence: %+v", restored)
	}
	frames, err := a.journal.Replay(t.Context(), 0)
	if err != nil || len(frames) != 11 {
		t.Fatalf("expected persisted task lifecycle, got %d events: %v", len(frames), err)
	}
	var data struct{ ID, SessionID string }
	if err := json.Unmarshal(frames[len(frames)-1].Payload, &data); err != nil || data.ID != "late" || data.SessionID != session.ID {
		t.Fatalf("event replay wrong session or task: %+v / %v", data, err)
	}
}

func TestIntegrationI95SpecRoutesPreserveDurableStateAfterRejectedEdits(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "签收规格", false)
	query := "/api/debug/spec?sessionId=" + session.ID
	var view struct {
		OK         bool
		Spec       corespec.Spec
		CanArchive corespec.ArchiveCheck
	}
	a.request(t, http.MethodGet, "/api/debug/spec", "", http.StatusOK, &view)
	if !view.OK || view.Spec.SessionID != "main" || !view.CanArchive.Allowed {
		t.Fatalf("main spec discovery returned wrong scope: %+v", view)
	}
	for _, operation := range []string{"transition", "reopen", "executor"} {
		a.request(t, http.MethodPost, "/api/debug/spec/"+operation, `{`, http.StatusBadRequest, nil)
	}
	for _, input := range []struct{ action, body string }{
		{"transition", `{"sessionId":"unrestored-session","to":"confirmed"}`},
		{"reopen", `{"sessionId":"unrestored-session"}`},
		{"executor", `{"sessionId":"unrestored-session","agentId":"simo"}`},
	} {
		var refused map[string]any
		a.request(t, http.MethodPost, "/api/debug/spec/"+input.action, input.body, http.StatusBadRequest, &refused)
		if refused["ok"] != false || refused["spec"] != nil ||
			i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id='unrestored-session'`) != 0 {
			t.Fatalf("unknown original session was published as an operable spec: %#v", refused)
		}
	}
	a.request(t, http.MethodPost, "/api/debug/spec/reopen", fmt.Sprintf(`{"sessionId":%q}`, session.ID), http.StatusBadRequest, nil)
	a.request(t, http.MethodPost, "/api/debug/spec/executor", fmt.Sprintf(`{"sessionId":%q,"agentId":"unknown"}`, session.ID), http.StatusBadRequest, nil)
	a.request(t, http.MethodGet, query, "", http.StatusOK, &view)
	if view.Spec.Status != "draft" || view.Spec.Version != 1 || i95RowCount(t, a, `SELECT count(*) FROM events`) != 0 {
		t.Fatalf("invalid edits changed revision or audit: %+v", view)
	}
	confirmed := fmt.Sprintf(`{"sessionId":%q,"to":"confirmed"}`, session.ID)
	for _, failure := range []struct{ table, operation string }{{"specs", "UPDATE OF status"}, {"events", "INSERT"}} {
		t.Run(failure.table, func(t *testing.T) {
			a.exec(t, fmt.Sprintf(`CREATE TRIGGER reject_spec_commit BEFORE %s ON %s
				BEGIN SELECT RAISE(ABORT,'specification journal temporarily unavailable'); END`, failure.operation, failure.table))
			post, err := http.NewRequestWithContext(t.Context(), http.MethodPost, a.server.URL+"/api/debug/spec/transition", strings.NewReader(confirmed))
			if err != nil {
				t.Fatal(err)
			}
			post.Header.Set("Content-Type", "application/json")
			response, err := a.server.Client().Do(post)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var rejected map[string]any
			if err := json.NewDecoder(response.Body).Decode(&rejected); err != nil || response.StatusCode < 400 ||
				rejected["spec"] != nil || rejected["ok"] != false {
				t.Fatalf("failed spec and audit transition returned a success receipt: %d %#v / %v", response.StatusCode, rejected, err)
			}
			a.request(t, http.MethodGet, query, "", http.StatusOK, &view)
			if view.Spec.Status != "draft" || view.Spec.Version != 1 ||
				i95RowCount(t, a, `SELECT count(*) FROM spec_transitions WHERE session_id=?`, session.ID) != 0 ||
				i95RowCount(t, a, `SELECT count(*) FROM events`) != 0 {
				t.Fatalf("failed spec transition committed one part of its journal: %+v", view)
			}
			a.exec(t, `DROP TRIGGER reject_spec_commit`)
		})
	}
	a.request(t, http.MethodPost, "/api/debug/spec/transition", confirmed, http.StatusOK, nil)
	a.exec(t, `CREATE TRIGGER reject_spec_revision BEFORE UPDATE OF version ON specs BEGIN SELECT RAISE(IGNORE); END`)
	for _, request := range []struct{ operation, extras string }{{"reopen", `"reason":"同一版本"`}, {"executor", `"agentId":"simo"`}} {
		var got map[string]any
		a.request(t, http.MethodPost, "/api/debug/spec/"+request.operation, fmt.Sprintf(`{"sessionId":%q,%s}`, session.ID, request.extras), http.StatusConflict, &got)
		if got["code"] != "spec_version_conflict" {
			t.Fatalf("%s returned wrong conflict code: %#v", request.operation, got)
		}
	}
	a.exec(t, `DROP TRIGGER reject_spec_revision`)
	if count := i95RowCount(t, a, `SELECT count(*) FROM events`); count != 1 {
		t.Fatalf("stale revision changes published false audit events: %d", count)
	}
	a.request(t, http.MethodPost, "/api/debug/spec/reopen", fmt.Sprintf(`{"sessionId":%q,"reason":"补充交付结果"}`, session.ID), http.StatusOK, nil)
	a.request(t, http.MethodPost, "/api/debug/spec/executor", fmt.Sprintf(`{"sessionId":%q,"agentId":"task-npc"}`, session.ID), http.StatusOK, nil)
	a.exec(t, `UPDATE specs SET goal='交付归档资料',current='核对签收',constraints='["不覆盖原始内容"]',acceptance_keys='["receipt","signed"]',evidence='["receipt"]' WHERE session_id=?`, session.ID)
	prompt, err := a.session.ContextForTurn(t.Context(), session.ID)
	if err != nil || !strings.Contains(prompt, "version=4") || !strings.Contains(prompt, "receipt:evidenced, signed:pending") || !strings.Contains(prompt, "- 不覆盖原始内容") {
		t.Fatalf("model context failed to reflect committed spec evidence: %q, %v", prompt, err)
	}
	a.request(t, http.MethodGet, query, "", http.StatusOK, &view)
	if view.Spec.Status != "executing" || view.Spec.Version != 4 || view.CanArchive.Allowed || !reflect.DeepEqual(view.CanArchive.Blockers, []string{"missing evidence: signed"}) {
		t.Fatalf("debug read lost the durable gate result: %+v", view)
	}
	legacy := a.create(t, "main", "尚未迁移的会话", false)
	a.exec(t, `DELETE FROM specs WHERE session_id=?`, legacy.ID)
	a.request(t, http.MethodGet, "/api/debug/spec?sessionId="+legacy.ID, "", http.StatusNotFound, nil)
	a.request(t, http.MethodPost, "/api/sessions/"+legacy.ID+"/archive", "", http.StatusOK, nil)
	var archived struct{ Spec corespec.Spec }
	a.request(t, http.MethodGet, "/api/debug/spec?sessionId="+legacy.ID, "", http.StatusOK, &archived)
	if archived.Spec.Status != "archived" || archived.Spec.Version != 2 || i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND archived=1`, legacy.ID) != 1 {
		t.Fatalf("legacy archive did not repair the spec atomically: %+v", archived)
	}
}

func TestIntegrationI95SessionHTTPDoesNotServePartialTreesOrCountsOnDatabaseFailure(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "完整列表", false)
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES('message',?,'user','保留计数',1,'done')`, session.ID)
	a.exec(t, `ALTER TABLE messages RENAME COLUMN internal TO unavailable_count`)
	for _, route := range []string{"/api/sessions", "/api/sessions?pinned=false", "/api/sessions/tree"} {
		got := map[string]any{}
		a.request(t, http.MethodGet, route, "", http.StatusInternalServerError, &got)
		if got["ok"] != false || got["sessions"] != nil || got["tree"] != nil {
			t.Fatalf("unavailable count source was reported as an empty read: %#v", got)
		}
	}
	a.exec(t, `ALTER TABLE messages RENAME COLUMN unavailable_count TO internal`)
	a.exec(t, `ALTER TABLE sessions RENAME TO unavailable_sessions`)
	a.request(t, http.MethodGet, "/api/sessions", "", http.StatusInternalServerError, nil)
	a.request(t, http.MethodGet, "/api/sessions?pinned=true", "", http.StatusInternalServerError, nil)
	a.request(t, http.MethodGet, "/api/sessions/tree", "", http.StatusInternalServerError, nil)
	a.request(t, http.MethodPost, "/api/sessions", `{"title":"绝不会提交"}`, http.StatusInternalServerError, nil)
	a.exec(t, `ALTER TABLE unavailable_sessions RENAME TO sessions`)
	var tree struct{ Sessions []sessionView }
	a.request(t, http.MethodGet, "/api/sessions/tree", "", http.StatusOK, &tree)
	if len(tree.Sessions) != 2 || tree.Sessions[1].ID != session.ID || tree.Sessions[1].MessageCount != 1 {
		t.Fatalf("recoverable schema failure changed reconstructed tree: %+v", tree)
	}
}

func TestIntegrationI95ArchiveUsesCommittedTaskEvidenceBeforeTheConsumerReplays(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "待补事件记录的归档", false)
	const taskID = "legacy-receipt-signoff"
	a.exec(t, `UPDATE specs SET acceptance_keys='["task:legacy-receipt-signoff"]',evidence='[]' WHERE session_id=?`, session.ID)
	a.exec(t, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at)
		VALUES(?,?,'签收原件','mock','failed','{}',10,20)`, taskID, session.ID)
	archive := "/api/sessions/" + session.ID + "/archive"
	var rejected map[string]any
	a.request(t, http.MethodPost, archive, "", http.StatusConflict, &rejected)
	if rejected["code"] != "archive_blocked" || !strings.Contains(fmt.Sprint(rejected["blockers"]), "missing evidence: task:"+taskID) ||
		i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND archived=0`, session.ID) != 1 {
		t.Fatalf("failed historical task incorrectly satisfied archive gate: %#v", rejected)
	}
	// A historical worker committed done before the current event consumer
	// observed the task. Both the gate and archive must use the durable state.
	a.exec(t, `UPDATE tasks SET status='done',updated_at=30 WHERE id=?`, taskID)
	probe := "/api/debug/spec?sessionId=" + session.ID
	var saved struct {
		Spec       corespec.Spec
		CanArchive corespec.ArchiveCheck
	}
	a.request(t, http.MethodGet, probe, "", 200, &saved)
	if !saved.CanArchive.Allowed || len(saved.Spec.Evidence) != 0 {
		t.Fatalf("the gate lost durable completed evidence or fabricated a consumed event: %+v", saved)
	}
	a.request(t, http.MethodPost, archive, "", http.StatusOK, nil)
	if i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND archived=1`, session.ID) != 1 ||
		i95RowCount(t, a, `SELECT count(*) FROM tasks WHERE id=? AND status='done'`, taskID) != 1 {
		t.Fatal("archiving changed the previously committed task result")
	}
}

func TestIntegrationI95RecordedTaskEventsRestoreMissingSpecAndRecoverAfterStorageFault(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "到货结单", false)
	barrier := a.create(t, "main", "后续到货结单", false)
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status)
		VALUES('retained',?,'user','验收交付',1,'done'),('later',?,'user','待验收交付',1,'done')`, session.ID, barrier.ID)
	i95StartModule(t, a.session)
	a.exec(t, `DELETE FROM specs WHERE session_id=?`, session.ID)
	a.exec(t, fmt.Sprintf(`CREATE TRIGGER block_spec_recovery BEFORE INSERT ON specs WHEN NEW.session_id='%s'
		BEGIN SELECT RAISE(ABORT, 'stored spec projection temporarily unavailable'); END`, session.ID))
	appendEvent := func(typ, id, status string) eventlog.Event {
		t.Helper()
		event, err := a.journal.Append(t.Context(), typ, map[string]any{"id": id, "sessionId": session.ID, "status": status})
		if err != nil {
			t.Fatal(err)
		}
		return event
	}
	event := appendEvent(eventlog.TypeTaskCreated, "retained-task", "")
	// A subsequent event on a second persisted session acts as the consumer barrier.
	if _, err := a.journal.Append(t.Context(), eventlog.TypeTaskCreated, map[string]string{"id": "later-task", "sessionId": barrier.ID}); err != nil {
		t.Fatal(err)
	}
	i95AwaitSpec(t, a, barrier.ID, func(s corespec.Spec) bool { return s.Status == corespec.StatusPlanning })
	if i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=?`, session.ID) != 0 {
		t.Fatal("failed projection published partial spec data")
	}
	replayed, err := a.journal.Replay(t.Context(), event.ID-1)
	if err != nil || len(replayed) != 2 || replayed[0].ID != event.ID || replayed[0].Type != eventlog.TypeTaskCreated {
		t.Fatalf("failed projection lost its recorded input: %+v / %v", replayed, err)
	}
	a.exec(t, `DROP TRIGGER block_spec_recovery`)
	appendEvent(eventlog.TypeTaskCreated, "retained-task", "")
	restored := i95AwaitSpec(t, a, session.ID, func(s corespec.Spec) bool { return s.Status == corespec.StatusPlanning })
	if !reflect.DeepEqual(restored.AcceptanceKeys, []string{"task:retained-task"}) {
		t.Fatalf("retry failed to materialize legacy missing spec and recorded key: %+v", restored)
	}
	a.exec(t, `UPDATE specs SET version='invalid stored revision' WHERE session_id=?`, session.ID)
	appendEvent(eventlog.TypeTaskUpdated, "retained-task", "done")
	a.exec(t, `UPDATE specs SET acceptance_keys='null',evidence='null' WHERE session_id=?`, barrier.ID)
	if _, err := a.journal.Append(t.Context(), eventlog.TypeTaskUpdated,
		map[string]string{"id": "later-task", "sessionId": barrier.ID, "status": "running"}); err != nil {
		t.Fatal(err)
	}
	normalized := i95AwaitSpec(t, a, barrier.ID, func(s corespec.Spec) bool { return s.Status == corespec.StatusExecuting })
	if normalized.AcceptanceKeys == nil || normalized.Evidence == nil ||
		i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=? AND status='planning' AND evidence='[]'`, session.ID) != 1 {
		t.Fatalf("one unreadable revision poisoned subsequent projections or invented a completed state: %+v", normalized)
	}
	a.exec(t, `UPDATE specs SET version=? WHERE session_id=?`, restored.Version, session.ID)
	appendEvent(eventlog.TypeTaskUpdated, "retained-task", "failed")
	stopped := i95AwaitSpec(t, a, session.ID, func(s corespec.Spec) bool { return s.Status == corespec.StatusConfirmed })
	if !reflect.DeepEqual(stopped.AcceptanceKeys, restored.AcceptanceKeys) || len(stopped.Evidence) != 0 {
		t.Fatalf("failed task invented acceptance evidence or lost requirements: %+v", stopped)
	}
}

func TestIntegrationI95StandaloneSpecKeepsVersionedPathsWhenOptionalServicesAreAbsent(t *testing.T) {
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "standalone.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	standalone := New(store.New(db), slog.New(slog.DiscardHandler), Options{Debug: true})
	if err := db.Migrate(t.Context(), standalone.ID(), standalone.Migrations()); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	standalone.Register(mux)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	a := &i95SessionApp{db: db, session: standalone, server: server}
	i95StartModule(t, standalone)
	session := a.create(t, "main", "独立会话交付", false)
	specRoute := "/api/debug/spec?sessionId=" + session.ID
	transition := func(to string, status int) {
		t.Helper()
		a.request(t, http.MethodPost, "/api/debug/spec/transition", fmt.Sprintf(`{"sessionId":%q,"to":%q}`, session.ID, to), status, nil)
	}
	// The first compatible retry must recreate an absent pre-v3 spec exactly once.
	a.exec(t, `DELETE FROM specs WHERE session_id=?`, session.ID)
	a.exec(t, `CREATE TRIGGER deny_legacy_spec BEFORE INSERT ON specs BEGIN SELECT RAISE(ABORT,'storage cannot create a legacy spec'); END`)
	transition("confirmed", http.StatusBadRequest)
	if i95RowCount(t, a, `SELECT count(*) FROM spec_transitions WHERE session_id=?`, session.ID) != 0 ||
		i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=?`, session.ID) != 0 {
		t.Fatal("failed lazy repair left a partial spec or transition")
	}
	a.exec(t, `DROP TRIGGER deny_legacy_spec`)
	transition("verified", http.StatusConflict)
	transition("confirmed", http.StatusOK)
	a.exec(t, `UPDATE specs SET acceptance_keys='null',constraints='null',evidence='null',executor_agent_id='' WHERE session_id=?`, session.ID)
	var got struct{ Spec corespec.Spec }
	a.request(t, http.MethodGet, specRoute, "", http.StatusOK, &got)
	if got.Spec.Status != "confirmed" || got.Spec.Version != 2 || got.Spec.Evidence == nil || got.Spec.AcceptanceKeys == nil ||
		len(got.Spec.Constraints) != 0 || got.Spec.ExecutorAgentID != corespec.ExecutorTaskNPC ||
		i95RowCount(t, a, `SELECT count(*) FROM spec_transitions WHERE session_id=? AND to_status='confirmed'`, session.ID) != 1 {
		t.Fatalf("standalone versioned spec did not normalize historical nulls or audit the accepted transition: %+v", got)
	}
	var list struct{ Sessions []sessionView }
	a.request(t, http.MethodGet, "/api/sessions", "", http.StatusOK, &list)
	if len(list.Sessions) != 2 || list.Sessions[0].MessageCount != 0 || list.Sessions[1].MessageCount != 0 {
		t.Fatalf("absent optional message store prevented standalone session lists: %+v", list)
	}
}
