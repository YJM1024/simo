package tasks_test

import (
	"encoding/json"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/modules/tasks"
)

func TestIntegrationI95ContractTaskDetailRejectsInterruptedStepAndTraceStreams(t *testing.T) {
	site := newTaskSite(t, nil)
	owner := site.child("Read restored step history")
	base := "/api/sessions/" + owner + "/tasks"
	batch := convStoreRequest[coretask.BatchCreateResult](t, site, "POST", base, coretask.BatchCreateInput{Mode: "plan", Tasks: []coretask.BatchTaskInput{
		{Title: "Reconcile bank report", Steps: []string{"Open original", "Verify amounts", "Prepare evidence"}},
		{Title: "Read separate evidence", Steps: []string{"Check statement"}},
	}}, 201)
	if len(batch.Tasks) != 2 {
		t.Fatal(batch)
	}
	item, other := batch.Tasks[0], batch.Tasks[1]
	path := base + "/" + item.ID
	detail := convStoreRequest[tasks.ConvDetail](t, site, "GET", path, nil, 200)
	if len(detail.Steps) != 3 || detail.CurrentStepID != detail.Steps[0].ID {
		t.Fatal(detail)
	}
	first, second := detail.Steps[0], detail.Steps[1]
	i95TaskWrite(t, site, "UPDATE task_steps SET status='done',summary='Original balance saved' WHERE id=?", first.ID)
	i95TaskWrite(t, site, "UPDATE task_steps SET status='running' WHERE id=?", second.ID)
	i95TaskWrite(t, site, `INSERT INTO task_traces(id,task_id,step_id,seq,category,text,at) VALUES
		('fixture-trace-open',?,?,1,'observe','Opened original',1),
		('fixture-trace-commit',?,?,2,'observe','Saved the starting balance',2),
		('fixture-trace-verify',?,?,3,'observe','Verified current amounts',3)`, item.ID, first.ID, item.ID, first.ID, item.ID, second.ID)
	check := func() {
		t.Helper()
		state := convStoreRequest[tasks.ConvDetail](t, site, "GET", path+"?traceLimit=2", nil, 200)
		if state.Task.ID != item.ID || len(state.Steps) != 3 || state.CurrentStepID != second.ID || state.Steps[0].TraceCount != 2 ||
			state.Steps[1].TraceCount != 1 || state.Steps[0].Summary != "Original balance saved" || !state.TracesHasMore || len(state.Traces) != 2 ||
			state.Traces[0].ID != "fixture-trace-commit" || state.Traces[1].ID != "fixture-trace-verify" {
			t.Fatalf("persisted task history is inconsistent: %+v", state)
		}
	}
	check()
	assertFailed := func() {
		t.Helper()
		broken := convStoreRequest[map[string]json.RawMessage](t, site, "GET", path+"?traceLimit=2", nil, 500)
		if broken["steps"] != nil || broken["traces"] != nil || broken["task"] != nil || broken["error"] == nil {
			t.Fatalf("history reported an incomplete projected task: %v", broken)
		}
	}
	i95TaskWrite(t, site, "ALTER TABLE task_steps RENAME TO stored_audit_steps")
	i95TaskWrite(t, site, `CREATE VIEW task_steps AS SELECT id,task_id,seq,status,summary,fail_reason,started_at,finished_at,
		CASE WHEN id='`+second.ID+`' THEN json_extract('invalid historical step title','$.title') ELSE title END AS title
		FROM stored_audit_steps INDEXED BY idx_task_steps_task`)
	assertFailed()
	if read := convStoreRequest[tasks.ConvDetail](t, site, "GET", base+"/"+other.ID, nil, 200); read.Task.ID != other.ID || len(read.Steps) != 1 {
		t.Fatal(read)
	}
	i95TaskWrite(t, site, "DROP VIEW task_steps")
	i95TaskWrite(t, site, "ALTER TABLE stored_audit_steps RENAME TO task_steps")
	check()
	i95TaskWrite(t, site, "ALTER TABLE task_traces RENAME TO stored_audit_traces")
	assertFailed()
	i95TaskWrite(t, site, `CREATE VIEW task_traces AS SELECT id,task_id,step_id,seq,category,tool,at,
		CASE WHEN seq=2 THEN json_extract('invalid restored trace','$.text') ELSE text END AS text
		FROM stored_audit_traces INDEXED BY idx_task_traces_task`)
	assertFailed()
	i95TaskWrite(t, site, "DROP VIEW task_traces")
	i95TaskWrite(t, site, "ALTER TABLE stored_audit_traces RENAME TO task_traces")
	check()
	older := convStoreRequest[tasks.ConvDetail](t, site, "GET", path+"?traceLimit=2&traceBefore=2", nil, 200)
	if older.TracesHasMore || len(older.Traces) != 1 || older.Traces[0].ID != "fixture-trace-open" || older.Steps[0].TraceCount != 2 {
		t.Fatal(older)
	}
	i95ContractCount(t, site, 3, "SELECT COUNT(*) FROM task_steps WHERE task_id=?", item.ID)
	i95ContractCount(t, site, 3, "SELECT COUNT(*) FROM task_traces WHERE task_id=?", item.ID)
}
