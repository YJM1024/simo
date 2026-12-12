package chat

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	coretask "simo/internal/core/task"
)

type scopedTaskReadRequest struct {
	kind, session, task, mode, batch, cursor string
	status                                   []string
	limit, traceBefore                       int
}

type scopedTaskReadProbe struct {
	coretask.Service
	requests []scopedTaskReadRequest
	data     map[string]any
	err      error
}

func (p *scopedTaskReadProbe) record(req scopedTaskReadRequest) (map[string]any, error) {
	p.requests = append(p.requests, req)
	return p.data, p.err
}
func (p *scopedTaskReadProbe) ConvTaskPageForAction(_ context.Context, session, mode, batch, before string, status []string, limit int) (map[string]any, error) {
	return p.record(scopedTaskReadRequest{kind: "page", session: session, mode: mode, batch: batch, cursor: before, status: status, limit: limit})
}
func (p *scopedTaskReadProbe) ConvTaskDetailForAction(_ context.Context, session, id string, limit, before int) (map[string]any, error) {
	return p.record(scopedTaskReadRequest{kind: "detail", session: session, task: id, limit: limit, traceBefore: before})
}
func (p *scopedTaskReadProbe) TaskGraphForAction(_ context.Context, session, batch string) (map[string]any, error) {
	return p.record(scopedTaskReadRequest{kind: "graph", session: session, batch: batch})
}

func TestUnitSessionTaskReadActionsKeepCallerFiltersAndResults(t *testing.T) {
	for _, tc := range []struct {
		action string
		args   map[string]any
		want   scopedTaskReadRequest
		result map[string]any
	}{
		{"session.tasks", map[string]any{"sessionId": "owner", "mode": "plan", "batchId": "b-2", "before": "80:x", "status": "running,pending", "limit": "25"}, scopedTaskReadRequest{kind: "page", session: "owner", mode: "plan", batch: "b-2", cursor: "80:x", status: []string{"running", "pending"}, limit: 25}, map[string]any{"tasks": []string{"second"}, "nextBefore": "47:second", "hasMore": true, "total": 39}},
		{"session.task.get", map[string]any{"sessionId": "owner", "taskId": "work", "traceLimit": 500.0, "traceBefore": "19"}, scopedTaskReadRequest{kind: "detail", session: "owner", task: "work", limit: 500, traceBefore: 19}, map[string]any{"currentStepId": "step-4", "tracesHasMore": true, "traces": []string{"trace-18"}}},
		{"task.graph", map[string]any{"sessionId": "owner", "batchId": "b-2"}, scopedTaskReadRequest{kind: "graph", session: "owner", batch: "b-2"}, map[string]any{"total": 2, "nodes": []string{"first", "next"}, "edges": []string{"first-next"}}},
	} {
		t.Run(tc.action, func(t *testing.T) {
			port := &scopedTaskReadProbe{data: tc.result}
			m := &Module{taskSvc: port}
			got, err := m.executeAction(t.Context(), "owner", tc.action, tc.args)
			if err != nil || !reflect.DeepEqual(got, tc.result) || !reflect.DeepEqual(port.requests, []scopedTaskReadRequest{tc.want}) {
				t.Fatalf("action=%s result=%v error=%v service requests=%+v", tc.action, got, err, port.requests)
			}
			port.err = errors.New("private store detail")
			got, err = m.executeAction(t.Context(), "owner", tc.action, tc.args)
			var public *actionError
			if got != nil || !errors.As(err, &public) || public.Status != 500 || public.Code != "ACTION_INTERNAL" || public.Message == port.err.Error() {
				t.Fatalf("could not read projection: got=%v err=%v", got, err)
			}
		})
	}
}

func TestUnitSessionTaskReadActionsRejectInvalidWindowAndMismatchedOwnerBeforeRead(t *testing.T) {
	for _, tc := range []struct {
		action string
		args   map[string]any
		status int
		code   string
	}{
		{"session.tasks", map[string]any{}, 400, "INVALID_ACTION_ARGS"},
		{"session.task.get", map[string]any{"sessionId": "owner"}, 400, "INVALID_ACTION_ARGS"},
		{"task.graph", map[string]any{}, 400, "INVALID_ACTION_ARGS"},
		{"session.tasks", map[string]any{"sessionId": "other"}, 404, "NOT_FOUND"},
		{"session.task.get", map[string]any{"sessionId": "other", "taskId": "work"}, 404, "NOT_FOUND"},
		{"task.graph", map[string]any{"sessionId": "other"}, 404, "NOT_FOUND"},
		{"session.tasks", map[string]any{"sessionId": "owner", "limit": 101}, 400, "invalid_task_limit"},
		{"session.tasks", map[string]any{"sessionId": "owner", "limit": "many"}, 400, "invalid_task_limit"},
		{"session.task.get", map[string]any{"sessionId": "owner", "taskId": "work", "traceLimit": 501}, 400, "invalid_task_limit"},
		{"session.task.get", map[string]any{"sessionId": "owner", "taskId": "work", "traceBefore": -1}, 400, "invalid_task_limit"},
	} {
		port := &scopedTaskReadProbe{}
		m := &Module{taskSvc: port}
		got, err := m.executeAction(t.Context(), "owner", tc.action, tc.args)
		var public *actionError
		if got != nil || !errors.As(err, &public) || public.Status != tc.status || public.Code != tc.code || len(port.requests) != 0 {
			t.Errorf("%s %v: result=%v error=%v reads=%+v", tc.action, tc.args, got, err, port.requests)
		}
	}
}

func TestUnitTaskLegacyReadsKeepForeignAndMissingTasksOutOfTheResult(t *testing.T) {
	port := &sol30Tasks{rows: []coretask.Task{{ID: "id-2", SessionID: "other", Title: "Unrelated task"}}}
	m := &Module{taskSvc: port}
	for _, id := range []string{"missing", "id-2"} {
		got, err := m.executeAction(t.Context(), "owner", "task.get", map[string]any{"id": id})
		var public *actionError
		if got != nil || !errors.As(err, &public) || public.Status != http.StatusNotFound || public.Code != "NOT_FOUND" {
			t.Fatalf("lookup %q: %v %v", id, got, err)
		}
	}
	port.err = errors.New("private store detail")
	for _, action := range []string{"task.get", "task.list"} {
		// An operator requested a global lookup. A storage outage cannot be presented as an empty result.
		operator := context.WithValue(t.Context(), localDecisionKey{}, true)
		got, err := m.executeAction(operator, "main", action, map[string]any{"taskId": "id-2"})
		var public *actionError
		if got != nil || !errors.As(err, &public) || public.Code != "ACTION_INTERNAL" || public.Status != 500 || public.Message == port.err.Error() {
			t.Fatalf("%s result=%v err=%v", action, got, err)
		}
	}
}

func TestUnitTaskLegacyReadsRejectConflictingSessionSelectorsBeforeLookup(t *testing.T) {
	port := &sol30Tasks{rows: []coretask.Task{{ID: "owned", SessionID: "owner"}}}
	m := &Module{taskSvc: port}
	for _, tc := range []struct {
		action string
		args   map[string]any
		code   string
	}{
		{"task.list", map[string]any{"session": "outside"}, "NOT_FOUND"},
		{"task.get", map[string]any{"id": "owned", "sessionId": "outside"}, "NOT_FOUND"},
		{"task.get", map[string]any{"sessionId": "owner", "taskId": " "}, "INVALID_ACTION_ARGS"},
	} {
		got, err := m.executeAction(t.Context(), "owner", tc.action, tc.args)
		var public *actionError
		if got != nil || !errors.As(err, &public) || public.Code != tc.code {
			t.Errorf("%s %v: %v %v", tc.action, tc.args, got, err)
		}
	}
	if len(port.listScopes) != 0 || len(port.getIDs) != 0 {
		t.Fatalf("invalid selectors reached task storage: list=%v IDs=%v", port.listScopes, port.getIDs)
	}
}
