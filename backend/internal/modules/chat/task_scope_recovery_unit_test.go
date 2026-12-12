package chat

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
)

// The task service only sees the approved caller's scope and typed input.
// Use a recording port so the negative cases can also assert zero dispatch.
type actionTaskCallLog struct {
	coretask.Service
	calls   []string
	failure error
}

func (p *actionTaskCallLog) CreateBatch(_ context.Context, sid string, input coretask.BatchCreateInput) (coretask.BatchCreateResult, error) {
	p.calls = append(p.calls, sid+"/create/"+input.ClientMutationID+"/"+input.Title)
	return coretask.BatchCreateResult{BatchID: "batch"}, p.failure
}

func (p *actionTaskCallLog) ConvTaskResumeForAction(_ context.Context, sid, id, reason string) (map[string]any, error) {
	p.calls = append(p.calls, sid+"/resume/"+id+"/"+reason)
	return map[string]any{"id": id}, p.failure
}

func (p *actionTaskCallLog) WorkflowMembersForSession(_ context.Context, sid, id string) (map[string]any, error) {
	p.calls = append(p.calls, sid+"/members/"+id)
	return map[string]any{"workflowId": id}, p.failure
}

func TestUnitTaskActionsForwardOnlyTheApprovedScopeAndPayload(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     map[string]any
		wantCall string
		result   any
	}{
		{"task.create", map[string]any{"mode": "plan", "clientMutationId": "client-7", "title": "Draft"}, "active/create/client-7/Draft", coretask.BatchCreateResult{BatchID: "batch"}},
		{"task.resume", map[string]any{"taskId": "job", "reason": "budget raised"}, "active/resume/job/budget raised", map[string]any{"id": "job"}},
		{"workflow.members", map[string]any{"id": "review"}, "active/members/review", map[string]any{"workflowId": "review"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			invoke := func(args map[string]any) (any, error) {
				return f.m.executeScheduleAction(t.Context(), "active", tc.name, args)
			}
			expect := func(args map[string]any, code string) {
				t.Helper()
				value, err := invoke(args)
				var ae *actionError
				if value != nil || !errors.As(err, &ae) || ae.Code != code || strings.Contains(ae.Message, "internal store detail") {
					t.Fatal(value, err)
				}
			}
			f.m.taskSvc = nil
			expect(tc.args, "ACTION_UNSUPPORTED")
			service := &actionTaskCallLog{}
			f.m.taskSvc = service
			tc.args["sessionId"] = "another"
			expect(tc.args, "NOT_FOUND")
			if tc.name == "task.create" {
				expect(map[string]any{"tasks": "wrong type"}, "INVALID_ACTION_ARGS")
			}
			if tc.name == "workflow.members" {
				expect(map[string]any{}, "INVALID_ACTION_ARGS")
			}
			if len(service.calls) != 0 {
				t.Fatal(service.calls)
			}
			tc.args["sessionId"] = "active"
			service.failure = errors.New("internal store detail")
			expect(tc.args, "ACTION_INTERNAL")
			service.failure = nil
			result, err := invoke(tc.args)
			if err != nil || !reflect.DeepEqual(tc.result, result) || !reflect.DeepEqual(service.calls, []string{tc.wantCall, tc.wantCall}) {
				t.Fatal(result, err, service.calls)
			}
		})
	}
}
