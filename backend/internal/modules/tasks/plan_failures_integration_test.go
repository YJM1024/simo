package tasks_test

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
)

func planSQL(t *testing.T, s *taskSite, statement string, args ...any) {
	t.Helper()
	if err := s.db.Write(s.ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(s.ctx, statement, args...); return err }); err != nil {
		t.Fatal(err)
	}
}

type planHTTPReply struct {
	OK    bool
	Code  string
	Plan  *coretask.TaskPlan
	Plans []coretask.TaskPlan
	Tasks []coretask.Task
}

func rawPlanReply(s *taskSite, method, path, body string) (int, planHTTPReply, error) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	var reply planHTTPReply
	err := json.Unmarshal(rec.Body.Bytes(), &reply)
	return rec.Code, reply, err
}

func TestIntegrationPlanContractHttpReadAndMalformedDecisions(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("市场部")
	other := s.child("人事部")
	base := "/api/sessions/" + owner + "/task-plans"
	request := func(method, path, body string, status int) planHTTPReply {
		t.Helper()
		code, reply, err := rawPlanReply(s, method, path, body)
		if code != status || err != nil || reply.OK != (status >= 200 && status < 300) {
			t.Fatalf("%s %s: %d %+v %v", method, path, code, reply, err)
		}
		return reply
	}
	empty := request("GET", base, "", 200)
	if empty.Plans == nil || len(empty.Plans) != 0 {
		t.Fatal(empty)
	}
	for _, op := range []struct{ method, suffix string }{{"POST", ""}, {"GET", ""}, {"GET", "/none"}, {"POST", "/none/confirm"}, {"POST", "/none/reject"}} {
		missing := request(op.method, "/api/sessions/no-such-owner/task-plans"+op.suffix, "{}", 404)
		if missing.Code != "task_not_found" {
			t.Fatal(op, missing)
		}
	}
	if bad := request("POST", base, `{"crossDomain":`, 400); bad.Code != "invalid_task_mode" {
		t.Fatal(bad)
	}
	const body = `{"requestText":"汇总季度数据","tasks":[{"title":"统计","steps":["收集","复核"]},{"title":"归档","steps":["汇总"]}]}`
	first := request("POST", base, body, 201).Plan
	if first == nil || first.Complexity != "C3" || !slices.Equal(first.PlanSteps, []string{"收集", "复核", "汇总"}) || first.Attempt != 0 || first.PlanMessageID == "" {
		t.Fatal(first)
	}
	path := base + "/" + first.ID
	for _, invalid := range []string{`{"reason":`, `{"reason":"停止"}invalid`, "{}{}", strings.Repeat(" ", 1<<20) + "{}"} {
		if result := request("POST", path+"/reject", invalid, 400); result.Code != "invalid_argument" {
			t.Fatal(result)
		}
	}
	unchanged := request("GET", path, "", 200).Plan
	if unchanged == nil || unchanged.Status != "pending" || unchanged.Attempt != 0 || unchanged.DecidedAt != 0 {
		t.Fatal(unchanged)
	}
	foreign := "/api/sessions/" + other + "/task-plans/" + first.ID
	for _, op := range []struct{ method, suffix string }{{"GET", ""}, {"POST", "/confirm"}, {"POST", "/reject"}} {
		out := request(op.method, foreign+op.suffix, "", 404)
		if out.Code != "task_plan_not_found" || out.Plan != nil {
			t.Fatal(op, out)
		}
	}
	// An empty body is the existing optional-reason contract.
	refused := request("POST", path+"/reject", "", 200).Plan
	if refused == nil || refused.Status != "rejected" || refused.RejectedReason != "" || refused.DecidedAt == 0 {
		t.Fatal(refused)
	}
	repeat := request("POST", path+"/reject", `{"reason":"新理由"}`, 200).Plan
	if repeat == nil || repeat.RejectedReason != "" || repeat.DecidedAt != refused.DecidedAt {
		t.Fatal(repeat)
	}
	if retry := request("POST", path+"/confirm", "", 409); retry.Code != "task_plan_rejected" {
		t.Fatal(retry)
	}
	second := request("POST", base, `{"crossDomain":true,"requestText":"跨域复查"}`, 201).Plan
	if second == nil {
		t.Fatal("second plan missing")
	}
	all := request("GET", base, "", 200).Plans
	byID := map[string]string{}
	for _, p := range all {
		byID[p.ID] = p.Status
		if p.SessionID != owner || p.ChildSessionIDs == nil || p.TaskIDs == nil {
			t.Fatal(all)
		}
	}
	if len(byID) != 2 || byID[first.ID] != "rejected" || byID[second.ID] != "pending" || len(request("GET", "/api/sessions/"+other+"/task-plans", "", 200).Plans) != 0 {
		t.Fatal(all)
	}
	if s.number("SELECT COUNT(*) FROM tasks") != 0 || s.number("SELECT COUNT(*) FROM sessions WHERE parent_id=?", owner) != 0 {
		t.Fatal("A rejected plan dispatched work")
	}
}

func TestIntegrationPlanContractFailureRollsBackEveryDerivedRow(t *testing.T) {
	cases := []struct {
		name, sql string
		stage     string
	}{
		{"plan", "BEFORE INSERT ON task_plans", "create"},
		{"confirmation card", "BEFORE INSERT ON messages WHEN NEW.category='confirmation'", "create"},
		{"child", "BEFORE INSERT ON sessions WHEN NEW.title LIKE '%子会话 2'", "confirm"},
		{"child spec", "BEFORE INSERT ON specs WHEN NEW.session_id IN (SELECT id FROM sessions WHERE title LIKE '%子会话 2')", "confirm"},
		{"task", "BEFORE INSERT ON tasks WHEN NEW.order_index=1", "confirm"},
		{"step", "BEFORE INSERT ON task_steps WHEN NEW.seq=2", "confirm"},
		{"task card", "BEFORE INSERT ON messages WHEN NEW.category='task'", "confirm"},
		{"confirm receipt", "BEFORE UPDATE ON task_plans WHEN NEW.status='confirmed'", "confirm"},
		{"reject receipt", "BEFORE UPDATE ON task_plans WHEN NEW.status='rejected'", "reject"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newTaskSite(t, nil)
			owner := s.child("交付")
			path := "/api/sessions/" + owner + "/task-plans"
			input := coretask.TaskPlanInput{CrossDomain: true, RequestText: "编制季度报告", Steps: []string{"准备", "复核", "交付"}}
			var pending *coretask.TaskPlan
			if c.stage != "create" {
				pending = s.plan(owner, input).Plan
				if pending == nil {
					t.Fatal("missing pending plan")
				}
			}
			tables := []string{"task_plans", "messages", "sessions", "specs", "tasks", "task_steps", "events"}
			before := map[string]int{}
			for _, table := range tables {
				before[table] = s.number("SELECT count(*) FROM " + table)
			}
			planSQL(t, s, "CREATE TRIGGER fail_plan_write "+c.sql+" BEGIN SELECT RAISE(ABORT,'interrupted plan transaction'); END")
			target := path
			var payload any = input
			if pending != nil {
				target += "/" + pending.ID + "/" + c.stage
				payload = nil
			}
			failed := s.request("POST", target, payload, 500)
			if failed.Plan != nil || len(failed.Tasks) != 0 {
				t.Fatal(failed)
			}
			for _, table := range tables {
				if n := s.number("SELECT COUNT(*) FROM " + table); n != before[table] {
					t.Fatalf("%s: %d rows before, %d after rejected write", table, before[table], n)
				}
			}
			if pending != nil {
				current := s.request("GET", path+"/"+pending.ID, nil, 200).Plan
				if current == nil || current.Status != "pending" || current.Attempt != 0 || current.DecidedAt != 0 || len(current.ChildSessionIDs) != 0 || len(current.TaskIDs) != 0 {
					t.Fatal(current)
				}
			}
			planSQL(t, s, "DROP TRIGGER fail_plan_write")
			switch c.stage {
			case "create":
				p := s.plan(owner, input).Plan
				if p == nil || p.Status != "pending" || s.number("SELECT COUNT(*) FROM messages WHERE id=? AND category='confirmation'", p.PlanMessageID) != 1 {
					t.Fatal(p)
				}
			case "reject":
				p := s.request("POST", target, map[string]string{"reason": "预算不足"}, 200).Plan
				if p == nil || p.Status != "rejected" || p.RejectedReason != "预算不足" || s.number("SELECT COUNT(*) FROM tasks") != 0 {
					t.Fatal(p)
				}
			case "confirm":
				result := s.request("POST", target, nil, 200)
				if result.Plan == nil || result.Plan.Status != "confirmed" || result.Plan.Attempt != 1 || len(result.Tasks) != 3 || len(result.Plan.ChildSessionIDs) != 3 || s.number("SELECT COUNT(*) FROM tasks WHERE session_id=?", owner) != 0 {
					t.Fatal(result)
				}
				for i, task := range result.Tasks {
					child := result.Plan.ChildSessionIDs[i]
					if task.ID != result.Plan.TaskIDs[i] || task.SessionID != child ||
						s.number("SELECT COUNT(*) FROM sessions WHERE id=? AND parent_id=?", child, owner) != 1 ||
						s.number("SELECT COUNT(*) FROM specs WHERE session_id=? AND status='draft'", child) != 1 ||
						s.number("SELECT COUNT(*) FROM messages WHERE session_id=? AND task_id=? AND category='task'", child, task.ID) != 1 {
						t.Fatal(i, task, child)
					}
					detail, err := s.tasks.ConvTaskDetail(s.ctx, child, task.ID, 5, 0)
					if err != nil || len(detail.Steps) != 3 || detail.Task.Attempt != 1 || detail.Task.Status != "queued" {
						t.Fatal(detail, err)
					}
					for j, step := range detail.Steps {
						if step.Seq != j+1 || step.Title != input.Steps[j] || step.Status != "pending" {
							t.Fatal(step)
						}
					}
				}
			}
		})
	}
}

func TestIntegrationPlanContractConcurrentConfirmRejectHasOnlyOneDecision(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("汇总")
	p := s.plan(owner, coretask.TaskPlanInput{Steps: []string{"收集", "审核", "交付"}, CrossDomain: true, RequestText: "跨域月报"}).Plan
	if p == nil {
		t.Fatal("plan missing")
	}
	path := "/api/sessions/" + owner + "/task-plans/" + p.ID
	type answer struct {
		action string
		code   int
		data   planHTTPReply
		err    error
	}
	start := make(chan struct{})
	replies := make(chan answer, 12)
	for i := 0; i < 12; i++ {
		go func(i int) {
			action := "confirm"
			if i%2 == 1 {
				action = "reject"
			}
			<-start
			code, body, err := rawPlanReply(s, "POST", path+"/"+action, `{"reason":"停止派发"}`)
			replies <- answer{action, code, body, err}
		}(i)
	}
	close(start)
	out := make([]answer, 0, 12)
	for range 12 {
		out = append(out, <-replies)
	}
	final := s.request("GET", path, nil, 200).Plan
	if final == nil || (final.Status != "confirmed" && final.Status != "rejected") {
		t.Fatal(final)
	}
	for _, r := range out {
		winner := (r.action == "confirm" && final.Status == "confirmed") || (r.action == "reject" && final.Status == "rejected")
		if r.err != nil {
			t.Fatal(r.err)
		}
		if winner {
			if r.code != 200 || r.data.Plan == nil || r.data.Plan.DecidedAt != final.DecidedAt || r.data.Plan.Status != final.Status || !slices.Equal(r.data.Plan.TaskIDs, final.TaskIDs) || len(r.data.Tasks) != len(final.TaskIDs) {
				t.Fatal(r.code, r.data)
			}
		} else if r.code != 409 || r.data.Code != "task_plan_"+final.Status || r.data.Plan != nil {
			t.Fatal(r.code, r.data)
		}
	}
	want := 0
	events := 0
	if final.Status == "confirmed" {
		want = 3
		events = 1
	}
	if len(final.TaskIDs) != want || len(final.ChildSessionIDs) != want || s.number("SELECT COUNT(*) FROM tasks") != want || s.number("SELECT COUNT(*) FROM sessions WHERE parent_id=?", owner) != want || s.number("SELECT COUNT(*) FROM events WHERE type='task_confirmed' AND json_extract(payload,'$.plan_id')=?", p.ID) != events {
		t.Fatal(final)
	}
}

func TestIntegrationPlanContractUnreadableTaskDoesNotReturnEmptySuccess(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("重放")
	plan := s.plan(owner, coretask.TaskPlanInput{Steps: []string{"核查", "校验", "提交"}, RequestText: "核对资料"}).Plan
	if plan == nil {
		t.Fatal("missing plan")
	}
	path := "/api/sessions/" + owner + "/task-plans/" + plan.ID + "/confirm"
	first := s.request("POST", path, nil, 200)
	if len(first.Tasks) != 1 || first.Plan == nil {
		t.Fatal(first)
	}
	// Simulate a partially restored DB: the referenced task exists but its persisted receipt cannot be read.
	planSQL(t, s, `INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path)
		VALUES('incomplete-receipt',?,'receipt.txt','','text/plain','invalid-size',1,'user_delivery','legacy_artifacts','')`, first.Tasks[0].ID)
	failed := s.request("POST", path, nil, 500)
	if failed.Plan != nil || len(failed.Tasks) != 0 || s.number("SELECT COUNT(*) FROM tasks WHERE session_id=?", owner) != 1 {
		t.Fatal(failed)
	}
	planSQL(t, s, "DELETE FROM task_artifacts WHERE id='incomplete-receipt'")
	replay := s.request("POST", path, nil, 200)
	if len(replay.Tasks) != 1 || replay.Tasks[0].ID != first.Tasks[0].ID || replay.Plan == nil || replay.Plan.DecidedAt != first.Plan.DecidedAt || s.number("SELECT COUNT(*) FROM events WHERE type='task_confirmed' AND json_extract(payload,'$.plan_id')=?", plan.ID) != 1 {
		t.Fatal(replay)
	}
}

func TestIntegrationPlanContractDamagedPlanReadReturnsNoPartialDecision(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("读取异常")
	path := "/api/sessions/" + owner + "/task-plans"
	p := s.plan(owner, coretask.TaskPlanInput{MultiRound: true, RequestText: "整理会务"}).Plan
	if p == nil {
		t.Fatal("missing plan")
	}
	planSQL(t, s, "UPDATE task_plans SET task_count='unreadable' WHERE id=?", p.ID)
	for _, tc := range []struct{ method, suffix string }{{"GET", ""}, {"GET", "/" + p.ID}, {"POST", "/" + p.ID + "/confirm"}, {"POST", "/" + p.ID + "/reject"}} {
		code, out, err := rawPlanReply(s, tc.method, path+tc.suffix, "")
		if err != nil || code != 500 || out.OK || out.Plan != nil || len(out.Plans) != 0 || len(out.Tasks) != 0 {
			t.Fatal(tc, code, out, err)
		}
	}
	if s.number("SELECT COUNT(*) FROM task_plans WHERE id=? AND status='pending' AND attempt=0", p.ID) != 1 || s.number("SELECT COUNT(*) FROM sessions WHERE parent_id=?", owner) != 0 {
		t.Fatalf("unexpected partial decision on %s", p.ID)
	}
}

func TestIntegrationPlanContractRestoredNullableStepListsRemainUsable(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("历史协作")
	// Earlier stores permit JSON null for optional lists and an empty request. Exercise
	// the public read and decision endpoints against that persisted representation.
	planSQL(t, s, `INSERT INTO task_plans(id, session_id, complexity, status, plan_steps_json,
		child_session_ids, task_ids_json, task_count, child_session_count, created_at)
		VALUES('legacy-plan',?,'C3','pending','null','null','null',1,1,1)`, owner)
	path := "/api/sessions/" + owner + "/task-plans/legacy-plan"
	previous := s.request("GET", path, nil, 200).Plan
	if previous == nil || previous.PlanSteps == nil || previous.ChildSessionIDs == nil || previous.TaskIDs == nil {
		t.Fatal(previous)
	}
	result := s.request("POST", path+"/confirm", nil, 200)
	if result.Plan == nil || len(result.Tasks) != 1 || len(result.Plan.ChildSessionIDs) != 1 || len(result.Plan.TaskIDs) != 1 {
		t.Fatal(result)
	}
	child, task := result.Plan.ChildSessionIDs[0], result.Tasks[0]
	if task.ID != result.Plan.TaskIDs[0] || task.SessionID != child || task.Title != "任务" || s.number("SELECT COUNT(*) FROM tasks WHERE session_id=?", owner) != 0 ||
		s.number("SELECT COUNT(*) FROM sessions WHERE id=? AND parent_id=? AND title='任务'", child, owner) != 1 {
		t.Fatal(task, result.Plan)
	}
	detail, err := s.tasks.ConvTaskDetail(s.ctx, child, task.ID, 5, 0)
	if err != nil || len(detail.Steps) != 3 || len(detail.Task.Steps) != 3 {
		t.Fatal(detail, err)
	}
	for i, title := range []string{"收集信息", "产出草稿", "整理结果"} {
		if detail.Steps[i].Seq != i+1 || detail.Steps[i].Title != title || detail.Steps[i].Status != "pending" || detail.Task.Steps[i].ID != detail.Steps[i].ID {
			t.Fatal(detail)
		}
	}
	replay := s.request("POST", path+"/confirm", nil, 200)
	if replay.Plan == nil || len(replay.Tasks) != 1 || replay.Tasks[0].ID != task.ID || replay.Plan.DecidedAt != result.Plan.DecidedAt {
		t.Fatal(replay)
	}
}
