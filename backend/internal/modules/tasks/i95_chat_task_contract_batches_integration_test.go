package tasks_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/modules/tasks"
)

func i95ContractCount(t *testing.T, site *taskSite, want int, sql string, args ...any) {
	t.Helper()
	if got := site.number(sql, args...); got != want {
		t.Fatalf("%s %v returned %d, want %d", sql, args, got, want)
	}
}

func TestIntegrationI95ContractBatchRetryKeepsTheCommittedDependencyGraphAndReceipt(t *testing.T) {
	site := newTaskSite(t, nil)
	owner := site.child("Reopen this month's task batch")
	root := "/api/sessions/" + owner + "/tasks"
	input := coretask.BatchCreateInput{Mode: "plan", ClientMutationID: "monthly-dispatch", Tasks: []coretask.BatchTaskInput{
		{Key: "ledger", Title: "Review the ledger", Steps: []string{"Read original", "Validate amounts"}},
		{Key: "summary", Title: "Prepare the summary", DependsOn: []string{"ledger"}},
	}}
	assertNoPartial := func() {
		t.Helper()
		failed := convStoreRequest[map[string]json.RawMessage](t, site, "POST", root, input, 500)
		if failed["error"] == nil || failed["batchId"] != nil || failed["messageId"] != nil || failed["tasks"] != nil || failed["counts"] != nil {
			t.Fatalf("an unsuccessful submission returned partial batch state: %v", failed)
		}
	}
	batch := convStoreRequest[coretask.BatchCreateResult](t, site, "POST", root, input, http.StatusCreated)
	if batch.Idempotent || batch.BatchID == "" || batch.MessageID == "" || len(batch.Tasks) != 2 || batch.Counts["all"] != 2 {
		t.Fatal(batch)
	}
	first, dependent := batch.Tasks[0], batch.Tasks[1]
	if first.ID == "" || dependent.ID == "" || first.Status != coretask.StatusQueued || dependent.Status != coretask.StatusPending || dependent.WaitingReason != "dependency" {
		t.Fatal(batch)
	}
	i95ContractCount(t, site, 1, "SELECT COUNT(*) FROM task_deps WHERE task_id=? AND dep_id=?", dependent.ID, first.ID)
	i95ContractCount(t, site, 1, "SELECT COUNT(*) FROM messages WHERE session_id=? AND batch_id=? AND id=?", owner, batch.BatchID, batch.MessageID)
	for _, item := range batch.Tasks {
		if dir, err := os.Stat(filepath.Join(site.workspace, "main", "conversations", owner, "tasks", item.ID)); err != nil || !dir.IsDir() {
			t.Fatalf("accepted task lacks its work directory: %v (%v)", dir, err)
		}
	}
	i95TaskWrite(t, site, "ALTER TABLE task_batches RENAME TO unavailable_batch_receipts")
	assertNoPartial()
	i95ContractCount(t, site, 2, "SELECT COUNT(*) FROM tasks WHERE session_id=?", owner)
	i95TaskWrite(t, site, "ALTER TABLE unavailable_batch_receipts RENAME TO task_batches")
	i95TaskWrite(t, site, "ALTER TABLE tasks RENAME TO unreadable_batch_task_records")
	assertNoPartial()
	i95ContractCount(t, site, 1, "SELECT COUNT(*) FROM task_batches WHERE id=? AND message_id=?", batch.BatchID, batch.MessageID)
	i95TaskWrite(t, site, "ALTER TABLE unreadable_batch_task_records RENAME TO tasks")
	i95TaskWrite(t, site, "UPDATE tasks SET updated_at=? WHERE id=?", batch.Tasks[0].UpdatedAt+10, first.ID)
	i95TaskWrite(t, site, "ALTER TABLE tasks RENAME TO recovered_task_history")
	i95TaskWrite(t, site, "CREATE INDEX fixture_task_replay_order ON recovered_task_history(batch_id,order_index,id)")
	i95TaskWrite(t, site, "CREATE INDEX fixture_task_list_order ON recovered_task_history(session_id,batch_id,updated_at DESC,id DESC)")
	i95TaskWrite(t, site, "CREATE INDEX fixture_task_graph_order ON recovered_task_history(session_id,batch_id,order_index,id)")
	createUnreadableTitle := func(index string) {
		t.Helper()
		i95TaskWrite(t, site, `CREATE VIEW tasks AS
			SELECT CASE WHEN id='`+dependent.ID+`' THEN json_extract('unreadable second task summary','$.title') ELSE title END AS title,
			recovered_task_history.* FROM recovered_task_history INDEXED BY `+index)
	}
	createUnreadableTitle("fixture_task_replay_order")
	assertNoPartial()
	i95TaskWrite(t, site, "DROP VIEW tasks")
	createUnreadableTitle("fixture_task_list_order")
	failedList := convStoreRequest[map[string]json.RawMessage](t, site, "GET", root+"?batchId="+batch.BatchID+"&limit=2", nil, 500)
	if failedList["tasks"] != nil || failedList["counts"] != nil || failedList["total"] != nil || failedList["error"] == nil {
		t.Fatalf("unexpected partial task history: %v", failedList)
	}
	i95TaskWrite(t, site, "DROP VIEW tasks")
	createUnreadableTitle("fixture_task_graph_order")
	graphPath := root + "/graph?batchId=" + batch.BatchID
	failedGraph := convStoreRequest[map[string]json.RawMessage](t, site, "GET", graphPath, nil, 500)
	if failedGraph["nodes"] != nil || failedGraph["edges"] != nil || failedGraph["error"] == nil {
		t.Fatalf("unexpected partial batch diagram: %v", failedGraph)
	}
	i95TaskWrite(t, site, "DROP VIEW tasks")
	i95TaskWrite(t, site, "ALTER TABLE recovered_task_history RENAME TO tasks")
	if graph := convStoreRequest[tasks.ConvGraph](t, site, "GET", graphPath, nil, 200); len(graph.Nodes) != 2 || len(graph.Edges) != 1 || graph.Edges[0].From != first.ID || graph.Edges[0].To != dependent.ID {
		t.Fatalf("recovered batch lost its diagram edge: %+v", graph)
	}
	stalePage := convStoreRequest[taskResponse](t, site, "GET", root+"?batchId="+batch.BatchID+"&before=1:", nil, 200)
	if len(stalePage.Tasks) != 0 || stalePage.Total != 2 {
		t.Fatalf("incomplete replay cursor changed the stored batch count: %+v", stalePage)
	}
	if invalid := convStoreRequest[taskResponse](t, site, "GET", root+"?batchId=batch-000000000000000z", nil, 400); invalid.Code != "invalid_argument" {
		t.Fatal(invalid)
	}
	prior := convStoreRequest[coretask.BatchCreateResult](t, site, "POST", root, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{{Title: "Separate historical record"}}}, 201)
	if len(prior.Tasks) != 1 || prior.Tasks[0].ID == "" {
		t.Fatal(prior)
	}
	i95TaskWrite(t, site, "ALTER TABLE tasks RENAME TO recovered_count_records")
	i95TaskWrite(t, site, `CREATE VIEW tasks AS
		SELECT CASE WHEN id='`+prior.Tasks[0].ID+`' THEN NULL ELSE status END AS status, recovered_count_records.* FROM recovered_count_records`)
	assertNoPartial()
	i95TaskWrite(t, site, "DROP VIEW tasks")
	i95TaskWrite(t, site, "ALTER TABLE recovered_count_records RENAME TO tasks")
	replay := convStoreRequest[coretask.BatchCreateResult](t, site, "POST", root, input, http.StatusCreated)
	if !replay.Idempotent || replay.BatchID != batch.BatchID || replay.MessageID != batch.MessageID || len(replay.Tasks) != 2 ||
		replay.Tasks[0].ID != first.ID || replay.Tasks[1].ID != dependent.ID || replay.Counts["all"] != 3 {
		t.Fatalf("batch recovery did not restore its original receipt and current counts: %+v", replay)
	}
	i95ContractCount(t, site, 1, "SELECT COUNT(*) FROM task_batches WHERE session_id=? AND client_mutation_id=?", owner, input.ClientMutationID)
	i95ContractCount(t, site, 1, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", eventlog.TypeMessageCreated, batch.MessageID)
	i95ContractCount(t, site, 1, "SELECT COUNT(*) FROM task_deps WHERE task_id=? AND dep_id=?", dependent.ID, first.ID)
}

func TestIntegrationI95ContractChainCancellationRequiresAReadableTargetOrder(t *testing.T) {
	site := newTaskSite(t, nil)
	owner := site.child("Keep the task chain consistent")
	base := "/api/sessions/" + owner + "/tasks"
	batch := convStoreRequest[coretask.BatchCreateResult](t, site, "POST", base, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
		{Key: "source", Title: "Audit shipment figures"},
		{Key: "consumer", Title: "Review the same shipment", DependsOn: []string{"source"}},
	}}, 201)
	if len(batch.Tasks) != 2 {
		t.Fatal(batch)
	}
	source, child := batch.Tasks[0].ID, batch.Tasks[1].ID
	i95TaskWrite(t, site, "UPDATE tasks SET status='running',waiting_reason='',progress=30 WHERE id=?", child)
	i95TaskWrite(t, site, "UPDATE task_steps SET status='running' WHERE task_id=? AND seq=1", child)
	path := base + "/" + source + "/cancel?scope=chain"
	i95TaskWrite(t, site, "ALTER TABLE tasks RENAME TO ordered_task_records")
	i95TaskWrite(t, site, `CREATE VIEW tasks AS
		SELECT CASE WHEN id='`+child+`' THEN json_extract('bad imported sort order','$.order') ELSE order_index END AS order_index,
		ordered_task_records.* FROM ordered_task_records`)
	broken := convStoreRequest[map[string]json.RawMessage](t, site, "POST", path, nil, 500)
	if broken["cancelled"] != nil || broken["changed"] != nil || broken["error"] == nil {
		t.Fatalf("unknown cancellation order exposed a partial terminal state: %v", broken)
	}
	i95ContractCount(t, site, 1, "SELECT COUNT(*) FROM ordered_task_records WHERE id=? AND status='queued' AND end_message_id=''", source)
	i95ContractCount(t, site, 1, "SELECT COUNT(*) FROM ordered_task_records WHERE id=? AND status='running' AND progress=30 AND end_message_id=''", child)
	i95ContractCount(t, site, 0, "SELECT COUNT(*) FROM messages WHERE task_id IN (?,?) AND category='progress'", source, child)
	i95TaskWrite(t, site, "DROP VIEW tasks")
	i95TaskWrite(t, site, "ALTER TABLE ordered_task_records RENAME TO tasks")
	accepted := convStoreRequest[struct {
		Task      coretask.Task
		Cancelled []string
		Changed   bool
	}](t, site, "POST", path, nil, 200)
	if !accepted.Changed || accepted.Task.Status != coretask.StatusCancelled || len(accepted.Cancelled) != 1 || accepted.Cancelled[0] != source || accepted.Task.EndMessageID == "" {
		t.Fatal(accepted)
	}
	recovered := convStoreRequest[tasks.ConvDetail](t, site, "GET", base+"/"+child, nil, 200)
	if recovered.Task.Status != coretask.StatusInterrupted || recovered.Task.Attempt != 1 || recovered.Task.Progress != 30 || len(recovered.Traces) != 1 || recovered.Traces[0].Category != "interrupt" {
		t.Fatalf("reconciled cancellation omitted the in-progress task: %+v", recovered)
	}
	i95ContractCount(t, site, 2, "SELECT COUNT(*) FROM messages WHERE task_id IN (?,?) AND category='progress'", source, child)
}
