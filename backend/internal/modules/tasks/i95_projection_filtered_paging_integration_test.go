package tasks_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"testing"

	coretask "simo/internal/core/task"
)

func TestIntegrationI95ProjectionFilteredCursorKeepsQueuedAndDependencyWaitingTasksWithIdenticalTime(t *testing.T) {
	site := newTaskSite(t, nil)
	owner, other := site.child("待处理会话"), site.child("独立会话")
	base := "/api/sessions/" + owner + "/tasks"
	create := func(session string, input []coretask.BatchTaskInput) coretask.BatchCreateResult {
		t.Helper()
		return convStoreRequest[coretask.BatchCreateResult](t, site, "POST", "/api/sessions/"+session+"/tasks",
			coretask.BatchCreateInput{Tasks: input}, http.StatusCreated)
	}
	group := create(owner, []coretask.BatchTaskInput{
		{Title: "提交待验的凭证", Key: "collect", Mode: "plan"},
		{Title: "凭证到齐后复核", Key: "review", DependsOn: []string{"collect"}, Mode: "plan"},
		{Title: "快速登记备注", Mode: "react"},
	})
	foreign := create(other, []coretask.BatchTaskInput{{Title: "其他会话凭证", Mode: "plan"}}).Tasks[0]
	if group.Tasks[0].Status != coretask.StatusQueued || group.Tasks[1].Status != coretask.StatusPending || group.Tasks[1].WaitingReason != "dependency" {
		t.Fatalf("fixture did not produce queued and dependency-waiting work: %+v", group.Tasks)
	}
	// Imported records may share the same update time. Only the timestamp
	// is made identical here so the public cursor must rely on task ID.
	planSQL(t, site, "UPDATE tasks SET updated_at=1700000000000 WHERE id IN (?,?,?,?)",
		group.Tasks[0].ID, group.Tasks[1].ID, group.Tasks[2].ID, foreign.ID)
	expected := []string{group.Tasks[0].ID, group.Tasks[1].ID}
	sort.Sort(sort.Reverse(sort.StringSlice(expected)))
	type page struct {
		Tasks      []coretask.Task
		NextBefore string
		Counts     map[string]int
		Total      int
		HasMore    bool
	}
	route := base + "?status=pending&mode=plan&batchId=" + group.BatchID + "&limit=1"
	get := func(path string) page {
		t.Helper()
		return convStoreRequest[page](t, site, "GET", path, nil, http.StatusOK)
	}
	first := get(route)
	if len(first.Tasks) != 1 || first.Tasks[0].ID != expected[0] || !first.HasMore || first.NextBefore != "1700000000000:"+expected[0] ||
		first.Total != 2 || first.Counts["all"] != 3 || first.Counts["pending"] != 3 {
		t.Fatalf("first page did not keep the full scope totals and stable tie break: %+v", first)
	}
	secondRoute := route + "&before=" + url.QueryEscape(first.NextBefore)
	verifySecond := func() {
		t.Helper()
		second := get(secondRoute)
		if len(second.Tasks) != 1 || second.Tasks[0].ID != expected[1] || second.Tasks[0].SessionID != owner ||
			second.Tasks[0].DisplayStatus != coretask.StatusPending || second.HasMore || second.NextBefore != "" || second.Total != 2 || second.Counts["all"] != 3 {
			t.Fatalf("the cursor lost or duplicated a pending-filtered task: %+v", second)
		}
	}
	verifySecond()

	// Readable counters must never turn a page with an unreadable task into
	// a successful empty result. The cursor stays usable after repair.
	planSQL(t, site, "ALTER TABLE tasks RENAME TO archived_tasks")
	planSQL(t, site, `CREATE VIEW tasks AS SELECT
		CASE WHEN id='`+expected[1]+`' THEN NULL ELSE title END AS title, archived_tasks.* FROM archived_tasks`)
	failed := convStoreRequest[map[string]json.RawMessage](t, site, "GET", secondRoute, nil, http.StatusInternalServerError)
	if failed["error"] == nil || failed["tasks"] != nil || failed["counts"] != nil || failed["nextBefore"] != nil {
		t.Fatalf("an unreadable page returned partial success: %v", failed)
	}
	planSQL(t, site, "DROP VIEW tasks")
	planSQL(t, site, "ALTER TABLE archived_tasks RENAME TO tasks")
	verifySecond()
}
