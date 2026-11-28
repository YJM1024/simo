package tasks

import (
	"database/sql/driver"
	"errors"
	"reflect"
	"slices"
	"testing"

	coretask "simo/internal/core/task"
)

func TestUnitTaskGraphLayersStylesAndOwnerBoundaries(t *testing.T) {
	u := taskUnitFixture(t)
	tasks := []coretask.Task{unitTaskRow("a", "failed"), unitTaskRow("b", "done"), unitTaskRow("c", "running"), unitTaskRow("d", "pending")}
	tasks[2].WaitingReason = WaitingResource
	tasks[2].Progress = 32
	tasks[0].FailReason = "来源已关闭"
	tasks[1].Mode = "react"
	batch := "batch-000000000000abcd"
	u.mock.ExpectQuery("FROM tasks WHERE session_id = . AND batch_id").WithArgs("owner", batch).WillReturnRows(taskRows(tasks...))
	parents := [][][]driver.Value{nil, nil, {{"a", "any"}, {"b", "any"}, {"outside-owner", "any"}}, {{"a", "all"}, {"c", "all"}}}
	for i, task := range tasks {
		u.mock.ExpectQuery("SELECT dep_id, join_mode").WithArgs(task.ID).WillReturnRows(unitRows("dep mode", parents[i]...))
	}
	g, err := u.TaskGraph(u.ctx, "owner", batch)
	wantLayers := []GraphLayer{{Index: 0, NodeIDs: []string{"a", "b"}}, {Index: 1, NodeIDs: []string{"c"}}, {Index: 2, NodeIDs: []string{"d"}}}
	if err != nil || g.Total != 4 || !reflect.DeepEqual(g.Layers, wantLayers) || len(g.Edges) != 4 {
		t.Fatal(g, err)
	}
	for i, style := range []string{"dashed", "solid", "dashed", "solid"} {
		if g.Edges[i].Style != style {
			t.Fatal(g.Edges)
		}
	}
	if g.Nodes[0].FailReason != "来源已关闭" || g.Nodes[1].Mode != "react" || g.Nodes[2].Mode != "plan" || g.Nodes[2].Progress != 32 || g.Nodes[2].WaitingReason != "resource" || !slices.Equal(g.Nodes[2].DependsOn, []string{"a", "b"}) || g.Nodes[3].Layer != 2 {
		t.Fatal(g.Nodes)
	}
	u.quiet(t)
}
func TestUnitTaskGraphRejectsCyclicOrUnreadableDependencies(t *testing.T) {
	for _, kind := range []string{"cycle", "query", "scan", "iteration", "invalid batch", "empty"} {
		t.Run(kind, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("a", "queued")
			failure := errors.New("offline")
			batch := ""
			switch kind {
			case "invalid batch":
				batch = "foreign"
			case "empty":
				u.mock.ExpectQuery("FROM tasks WHERE session_id").WithArgs("owner").WillReturnRows(taskRows())
			default:
				u.mock.ExpectQuery("FROM tasks WHERE session_id").WithArgs("owner").WillReturnRows(taskRows(task))
				dep := u.mock.ExpectQuery("SELECT dep_id, join_mode").WithArgs(task.ID)
				switch kind {
				case "cycle":
					dep.WillReturnRows(unitRows("id mode", []driver.Value{"a", "all"}))
				case "query":
					dep.WillReturnError(failure)
				case "scan":
					dep.WillReturnRows(unitRows("wrong", []driver.Value{"a"}))
				case "iteration":
					dep.WillReturnRows(unitRows("id mode", []driver.Value{"a", "all"}).RowError(0, failure))
				}
			}
			g, err := u.TaskGraph(u.ctx, "owner", batch)
			if g.Total != 0 {
				t.Fatal(g)
			}
			if kind == "empty" {
				if err != nil || g.Nodes == nil || g.Edges == nil || g.Layers == nil {
					t.Fatal(g, err)
				}
				return
			}
			if err == nil {
				t.Fatal("graph hid", kind)
			}
			if kind == "cycle" || kind == "invalid batch" {
				var ce *ConvError
				if !errors.As(err, &ce) || ce.Status != 400 {
					t.Fatal(err)
				}
			}
			if (kind == "query" || kind == "iteration") && !errors.Is(err, failure) {
				t.Fatal(err)
			}
		})
	}
}
func TestUnitTaskListOwnCursorLabelsAndRawCounts(t *testing.T) {
	u := taskUnitFixture(t)
	one, two, plus := unitTaskRow("a", "cancelled"), unitTaskRow("b", "done"), unitTaskRow("c", "pending")
	one.UpdatedAt = 90
	two.UpdatedAt = 80
	plus.UpdatedAt = 70
	u.mock.ExpectQuery("FROM tasks WHERE session_id = . AND .*updated_at < .*id DESC LIMIT").WithArgs("owner", 100, 100, "before", 3).WillReturnRows(taskRows(one, two, plus))
	u.mock.ExpectQuery("SELECT parent_id, id FROM sessions").WithArgs("owner").WillReturnRows(unitRows("parent id", []driver.Value{"owner", "child"}))
	list, more, cursor, err := u.ListConvTasks(u.ctx, "owner", ListFilter{Limit: 2, Before: "100:before"})
	if err != nil || !more || cursor != "80:b" || len(list) != 2 || list[0].Status != "cancelled" || list[0].DisplayStatus != "failed" || !slices.Equal(list[0].ChildSessionIDs, []string{"child"}) || list[1].ChildSessionCount != 1 {
		t.Fatal(list, more, cursor, err)
	}
	u.mock.ExpectQuery("SELECT COUNT").WithArgs("owner", "failed", "cancelled", "interrupted").WillReturnRows(unitRows("count", []driver.Value{3}))
	n, err := u.CountConvTasks(u.ctx, "owner", ListFilter{Status: []string{"failed"}})
	if err != nil || n != 3 {
		t.Fatal(n, err)
	}
	u.mock.ExpectQuery("SELECT status, COUNT").WithArgs("owner").WillReturnRows(unitRows("status count", []driver.Value{"queued", 3}, []driver.Value{"blocked", 2}, []driver.Value{"cancelled", 1}, []driver.Value{"done", 4}))
	counts, err := u.sessionTaskCounts(u.ctx, "owner")
	if err != nil || !reflect.DeepEqual(counts, map[string]int{"all": 10, "pending": 5, "failed": 1, "done": 4, "running": 0}) {
		t.Fatal(counts, err)
	}
	list, more, cursor, err = u.ListConvTasks(u.ctx, "owner", ListFilter{Before: "expired"})
	if err != nil || more || cursor != "" || len(list) != 0 {
		t.Fatal(list, cursor, err)
	}
	for _, f := range []ListFilter{{Limit: 101}, {Status: []string{"alien"}}} {
		_, _, _, err := u.ListConvTasks(u.ctx, "owner", f)
		var ce *ConvError
		if !errors.As(err, &ce) || ce.Status != 400 {
			t.Fatal(err)
		}
	}
}
func TestUnitTaskDeliverableGroupingBadgesAndEmptyTasks(t *testing.T) {
	u := taskUnitFixture(t)
	rows := unitRows("id name mime size created task title status", []driver.Value{"f1", "data.XLSX", "", 3, 1, "one", "清单", "done"}, []driver.Value{"f2", "render", "image/png", 9, 2, "one", "清单", "done"}, []driver.Value{"f3", "plot.webp", "", 12, 3, "two", "图", "done"}, []driver.Value{nil, nil, nil, nil, nil, "empty", "规划", "pending"})
	u.mock.ExpectQuery("LEFT JOIN task_artifacts .*delivery_kind = 'user_delivery'.*WHERE t.session_id").WithArgs("owner").WillReturnRows(rows)
	g, err := u.SessionDeliverables(u.ctx, "owner", "", 2)
	if err != nil || g.Total != 3 || g.FileCount != 3 || !g.HasMore || len(g.Groups) != 2 || g.Groups[0].Count != 2 || g.Groups[1].Count != 1 {
		t.Fatal(g, err)
	}
	f := g.Groups[0].Files
	if f[0].TypeBadge != "sheet" || f[1].TypeBadge != "image" || g.Groups[1].Files[0].TypeBadge != "image" || f[0].DownloadURL != "/api/artifacts/f1/content?download=1" {
		t.Fatal(g)
	}
	u.mock.ExpectQuery("WHERE t.session_id.* AND t.id").WithArgs("owner", "empty").WillReturnRows(unitRows("id name mime size created task title status", []driver.Value{nil, nil, nil, nil, nil, "empty", "规划", "pending"}))
	g, err = u.SessionDeliverables(u.ctx, "owner", "empty", 0)
	if err != nil || g.Total != 1 || g.Groups[0].Files == nil || g.Groups[0].Count != 0 || g.FileCount != 0 {
		t.Fatal(g, err)
	}
	if typeBadgeFor("book", "text/csv") != "sheet" || typeBadgeFor("report.pdf", "application/pdf") != "doc" {
		t.Fatal("incorrect file badges")
	}
}
