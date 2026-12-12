package chat

import (
	"context"
	"errors"
	"reflect"
	"testing"

	coretask "simo/internal/core/task"
	taskmodule "simo/internal/modules/tasks"
)

type taskDecisionCall struct {
	action, session, id, scope string
	proposal                   coretask.TaskPlanInput
}

// These methods represent the task service boundary after the action's approval policy is applied.
type taskDecisionProbe struct {
	coretask.Service
	calls  []taskDecisionCall
	plan   coretask.TaskPlan
	result map[string]any
	err    error
}

func (p *taskDecisionProbe) ConvTaskCancelForAction(_ context.Context, session, id, scope string) (map[string]any, error) {
	p.calls = append(p.calls, taskDecisionCall{action: "cancel", session: session, id: id, scope: scope})
	return p.result, p.err
}

func (p *taskDecisionProbe) ConvTaskRetryForAction(_ context.Context, session, id string) (map[string]any, error) {
	p.calls = append(p.calls, taskDecisionCall{action: "retry", session: session, id: id})
	return p.result, p.err
}

func (p *taskDecisionProbe) ListTaskPlans(_ context.Context, session string) ([]coretask.TaskPlan, error) {
	p.calls = append(p.calls, taskDecisionCall{action: "plans", session: session})
	return []coretask.TaskPlan{p.plan}, p.err
}

func (p *taskDecisionProbe) GetTaskPlan(_ context.Context, session, id string) (coretask.TaskPlan, error) {
	p.calls = append(p.calls, taskDecisionCall{action: "getPlan", session: session, id: id})
	return p.plan, p.err
}

func (p *taskDecisionProbe) CreateTaskPlanForAction(_ context.Context, session string, in coretask.TaskPlanInput) (map[string]any, error) {
	p.calls = append(p.calls, taskDecisionCall{action: "propose", session: session, proposal: in})
	return p.result, p.err
}

func TestUnitTaskDecisionPlanActionsPreserveTheOriginalRequestAndApprovalState(t *testing.T) {
	const owner = "owner"
	const id = "proposal"
	plan := coretask.TaskPlan{ID: id, SessionID: owner, Status: "pending", PlanMessageID: "card", RequestText: "Prepare the monthly report", TaskCount: 2}
	proposal := coretask.TaskPlanInput{
		RequestText: plan.RequestText,
		Steps:       []string{"verify", "summarize"},
		MultiRound:  true,
	}
	port := &taskDecisionProbe{plan: plan, result: map[string]any{"requiresConfirmation": true, "planId": id, "planMessageId": plan.PlanMessageID}}
	m := &Module{taskSvc: port}
	for _, tc := range []struct {
		action string
		args   map[string]any
		call   taskDecisionCall
		want   map[string]any
	}{
		{"task.plan.list", map[string]any{}, taskDecisionCall{action: "plans", session: owner}, map[string]any{"ok": true, "plans": []coretask.TaskPlan{plan}}},
		{"task.plan.get", map[string]any{"sessionId": owner, "planId": id}, taskDecisionCall{action: "getPlan", session: owner, id: id}, map[string]any{"ok": true, "plan": plan}},
		{"task.plan.propose", map[string]any{"sessionId": owner, "requestText": plan.RequestText, "steps": []any{"verify", "summarize"}, "multiRound": true}, taskDecisionCall{action: "propose", session: owner, proposal: proposal}, port.result},
	} {
		t.Run(tc.action, func(t *testing.T) {
			port.calls = nil
			got, err := m.executeAction(t.Context(), owner, tc.action, tc.args)
			if err != nil || !reflect.DeepEqual(got, tc.want) || !reflect.DeepEqual(port.calls, []taskDecisionCall{tc.call}) {
				t.Fatalf("action returned %v, err=%v, calls=%+v", got, err, port.calls)
			}
		})
	}
}

func TestUnitTaskDecisionControlsReportTheActualScopeAndAttempt(t *testing.T) {
	for _, tc := range []struct {
		action, scope string
		call          taskDecisionCall
		result        map[string]any
	}{
		{"session.task.cancel", "self", taskDecisionCall{action: "cancel", session: "owner", id: "work", scope: "self"}, map[string]any{"changed": true, "cancelled": []string{"work"}}},
		{"session.task.cancel", "chain", taskDecisionCall{action: "cancel", session: "owner", id: "work", scope: "chain"}, map[string]any{"changed": true, "cancelled": []string{"work", "dependent"}}},
		{"session.task.retry", "", taskDecisionCall{action: "retry", session: "owner", id: "work"}, map[string]any{"attempt": 2, "resetStepCount": 3}},
	} {
		args := map[string]any{"sessionId": "owner", "taskId": "work"}
		if tc.scope != "" {
			args["scope"] = tc.scope
		}
		port := &taskDecisionProbe{result: tc.result}
		m := &Module{taskSvc: port}
		got, err := m.executeAction(t.Context(), "owner", tc.action, args)
		if err != nil || !reflect.DeepEqual(got, tc.result) || !reflect.DeepEqual(port.calls, []taskDecisionCall{tc.call}) {
			t.Errorf("%s %s returned %v, err=%v calls=%+v", tc.action, tc.scope, got, err, port.calls)
		}
	}
}

func TestUnitTaskDecisionActionsRejectInvalidOwnershipAndArgumentsBeforeDispatch(t *testing.T) {
	type refusalCase struct {
		action string
		args   map[string]any
		code   string
	}
	tests := []refusalCase{
		{"session.task.cancel", map[string]any{"sessionId": "owner", "taskId": "work", "scope": "all"}, "invalid_argument"},
		{"session.task.cancel", map[string]any{"sessionId": "owner"}, "INVALID_ACTION_ARGS"},
		{"session.task.retry", map[string]any{"taskId": "work"}, "INVALID_ACTION_ARGS"},
		{"task.plan.propose", map[string]any{"requestText": " \t "}, "INVALID_ACTION_ARGS"},
		{"task.plan.propose", map[string]any{"requestText": "review", "steps": "one"}, "INVALID_ACTION_ARGS"},
	}
	for _, action := range []string{"session.task.cancel", "session.task.retry", "task.plan.list", "task.plan.get", "task.plan.propose"} {
		tests = append(tests, refusalCase{action, map[string]any{"sessionId": "other", "taskId": "work", "planId": "plan", "requestText": "review"}, "NOT_FOUND"})
	}
	for _, tc := range tests {
		port := &taskDecisionProbe{}
		m := &Module{taskSvc: port}
		got, err := m.executeAction(t.Context(), "owner", tc.action, tc.args)
		var public *actionError
		if got != nil || !errors.As(err, &public) || public.Code != tc.code || len(port.calls) != 0 {
			t.Errorf("%s %v returned %v err=%v calls=%v", tc.action, tc.args, got, err, port.calls)
		}
	}
}

func TestUnitTaskDecisionActionsKeepServiceFailuresDistinctFromMissingCapabilities(t *testing.T) {
	for _, action := range []string{"session.task.cancel", "session.task.retry", "task.plan.list", "task.plan.get", "task.plan.propose"} {
		t.Run(action, func(t *testing.T) {
			args := map[string]any{"sessionId": "owner", "taskId": "work", "planId": "plan", "requestText": "review"}
			port := &taskDecisionProbe{err: &taskmodule.ConvError{Code: "task_state_conflict", Status: 409, Message: "Task state changed"}}
			m := &Module{taskSvc: port}
			got, err := m.executeAction(t.Context(), "owner", action, args)
			var public *actionError
			if got != nil || !errors.As(err, &public) || public.Code != "task_state_conflict" || public.Status != 409 || public.Message != "Task state changed" || len(port.calls) != 1 {
				t.Fatalf("domain conflict: data=%v err=%v calls=%+v", got, err, port.calls)
			}
			m.taskSvc = &sol30Tasks{}
			got, err = m.executeAction(t.Context(), "owner", action, args)
			if got != nil || !errors.As(err, &public) || public.Code != "ACTION_UNSUPPORTED" || public.Status != 501 {
				t.Fatalf("service missing support: data=%v err=%v", got, err)
			}
		})
	}
}
