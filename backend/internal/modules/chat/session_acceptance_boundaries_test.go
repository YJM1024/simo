package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coretask "simo/internal/core/task"
)

type acceptanceTaskUsage struct {
	coretask.Service
	limit, used int
}

func (provider acceptanceTaskUsage) RuntimeBudget(coretask.Task) (int, int) {
	return provider.limit, provider.used
}

func TestUnitSessionAcceptanceTaskBudgetReflectsLegacyAndLiveUsage(t *testing.T) {
	cases := []struct {
		name, saved     string
		source          coretask.Service
		max, used, left int
	}{
		{"legacy task before budget fields", "", nil, 12000, 0, 12000},
		{"saved task resumes remaining amount", `{"maxTokens":40,"usedTokens":9}`, nil, 40, 9, 31},
		{"saved over-budget state", `{"maxTokens":15,"usedTokens":20}`, nil, 15, 20, 0},
		{"live executor supersedes old saved checkpoint", `{"maxTokens":50,"usedTokens":5}`, acceptanceTaskUsage{limit: 30, used: 19}, 30, 19, 11},
		{"negative provider readings do not expose impossible budget", "{}", acceptanceTaskUsage{limit: -10, used: -2}, 0, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runtimeTaskBudget(tc.source, coretask.Task{BudgetJSON: tc.saved})
			want := map[string]any{"taskTokenBudget": tc.max, "used": tc.used, "remaining": tc.left}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("visible runtime budget %v, want %v", got, want)
			}
		})
	}
}

func TestUnitSessionAcceptanceRepeatCardReportsCurrentApprovalOutcome(t *testing.T) {
	cases := []struct {
		name, state, dispatch, value string
		queryErr                     error
		status                       int
		code                         string
		result                       any
	}{
		{"approval temporarily unreadable", "", "", "", errors.New("unavailable"), 503, "CARD_APPROVAL_UNAVAILABLE", nil},
		{"approval pending", "pending", "", "", nil, 202, "", nil},
		{"rejected", "denied", "done", "", nil, 403, "CARD_APPROVAL_CLOSED", nil},
		{"approved dispatch is not complete", "approved", "running", "", nil, 409, "CARD_ACTION_IN_PROGRESS", nil},
		{"approved execution reports failure", "approved", "done", "  Error: output unavailable", nil, 409, "CARD_ACTION_FAILED", nil},
		{"older plain text result preserved", "approved", "done", "已保存原文件", nil, 200, "", "已保存原文件"},
		{"object result preserved", "approved", "done", `{"version":3}`, nil, 200, "", map[string]any{"version": float64(3)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			query := f.sql.ExpectQuery("SELECT status,result,dispatch_state FROM approvals").WithArgs("review-one", "session-one")
			if tc.queryErr != nil {
				query.WillReturnError(tc.queryErr)
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"status", "result", "dispatch_state"}).AddRow(tc.state, tc.value, tc.dispatch))
			}
			res, ok := f.m.replayCardReceipt(context.Background(), Card{ID: "original-card", SessionID: "session-one"}, "confirm", `{"approvalId":"review-one","status":202}`)
			if !ok || !res.Idempotent || res.CardID != "original-card" || res.ActionID != "confirm" || res.ApprovalID != "review-one" || res.Status != tc.status || res.OK != (tc.code == "") || !reflect.DeepEqual(res.Result, tc.result) {
				t.Fatalf("unexpected prior approval receipt: %+v", res)
			}
			if tc.code != "" {
				failure, ok := res.Error.(map[string]any)
				if !ok || failure["code"] != tc.code {
					t.Fatalf("error %v, want %q", res.Error, tc.code)
				}
			}
			if len(f.events.entries) != 0 {
				t.Fatalf("replaying the existing decision emitted a second action: %v", f.events.entries)
			}
		})
	}
}

func TestUnitSessionAcceptanceSendFailuresTellClientWhatCanBeRetried(t *testing.T) {
	f := unitLoop(t)
	for _, tc := range []struct {
		code   string
		status int
	}{
		{"invalid_attachment", 400}, {"too_many_attachments", 400}, {"file_too_large", 413}, {"invalid_path", 400}, {codeMutationInProgress, 409}, {"session_not_found", 404},
	} {
		t.Run(tc.code, func(t *testing.T) {
			w := httptest.NewRecorder()
			f.m.writeRequestError(w, newRequestError(tc.code, "请重新检查消息"))
			var res struct {
				OK          bool
				Code, Error string
			}
			if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
				t.Fatal(err)
			}
			if w.Code != tc.status || res.OK || res.Code != tc.code || res.Error != "请重新检查消息" {
				t.Fatalf("send response %d %s", w.Code, w.Body)
			}
		})
	}
	w := httptest.NewRecorder()
	f.m.writeRequestError(w, errors.New("private storage detail"))
	if w.Code != 500 || strings.Contains(w.Body.String(), "private storage detail") || !strings.Contains(w.Body.String(), "发送消息失败") {
		t.Errorf("unexpected public failure %d %s", w.Code, w.Body)
	}
}

func TestUnitSessionAcceptanceWorkbenchRejectsMalformedEditsAndKeepsValidText(t *testing.T) {
	m := &Module{}
	for _, tc := range []struct {
		name, field string
		value       any
		code        string
	}{
		{"properties must be an object", "props", "paragraph", "VIEW_SCHEMA_INVALID"},
		{"binding must be an object", "data", []any{"chat.list"}, "VIEW_SCHEMA_INVALID"},
		{"actions must be a list", "actions", map[string]any{"id": "action"}, "VIEW_SCHEMA_INVALID"},
		{"ordinary text with a nested label", "props", map[string]any{"text": "原有内容", "description": []any{"第一行", "第二行"}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema := workbenchSchema()
			schema["blocks"] = []any{map[string]any{"id": "note", "type": "text", tc.field: tc.value}}
			_, err := m.validateView(context.Background(), "main", schema)
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var problem *viewValidationError
			if !errors.As(err, &problem) || problem.Code != tc.code || problem.Status != 400 {
				t.Fatalf("view error %v, want %s", err, tc.code)
			}
		})
	}
}

func TestUnitSessionAcceptanceSVGRecognizesTrailerAndReportsIncompleteDocument(t *testing.T) {
	const source = `<svg xmlns="http://www.w3.org/2000/svg" width="40" height="20"></svg>`
	for _, tail := range []string{"", " \n\t", "<!-- editor metadata -->", "<?document ended?>"} {
		w, h, err := svgCanvas(source + tail)
		if err != nil || w != 40 || h != 20 {
			t.Errorf("image with trailer %q produced %dx%d, %v", tail, w, h, err)
		}
	}
	for _, tail := range []string{"adjacent contents", "<extra/>", "<!-- broken comment"} {
		if _, _, err := svgCanvas(source + tail); err == nil {
			t.Errorf("unexpectedly accepted trailing %q", tail)
		}
	}
}

func TestUnitSessionAcceptanceDispatchReadsOnlyStructuredMemberAssignments(t *testing.T) {
	analyst := map[string]any{"agentId": "researcher", "title": "调查"}
	editor := map[string]any{"agentId": "editor", "title": "整理"}
	for _, tc := range []struct {
		name       string
		input      any
		lookUpTeam bool
		code       string
	}{
		{"old client sends text in place of assignment list", "researcher/editor", false, "INVALID_TEAM_TASK_BATCH"},
		{"two scalar list entries do not invent members", []any{"researcher", 42}, false, "INVALID_TEAM_TASK_BATCH"},
		{"a malformed entry does not count as the second member", []any{analyst, 42}, false, "INVALID_TEAM_TASK_BATCH"},
		{"two structured assignments reach the actual team lookup", []any{analyst, nil, editor}, true, "TEAM_NOT_FOUND"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			if tc.lookUpTeam {
				f.sql.ExpectQuery("SELECT lead_session_id,status FROM teams").WithArgs("team").WillReturnRows(sqlmock.NewRows([]string{"lead_session_id", "status"}))
			}
			_, err := f.m.executeAction(t.Context(), "origin", "team.tasks.dispatch", map[string]any{"teamId": "team", "clientMutationId": "draft-1", "goal": "交付报告", "assignments": tc.input})
			var failure *actionError
			if !errors.As(err, &failure) || failure.Code != tc.code || len(f.events.entries) != 0 {
				t.Fatalf("unexpected dispatch result %v, events %v", err, f.events.entries)
			}
		})
	}
}
