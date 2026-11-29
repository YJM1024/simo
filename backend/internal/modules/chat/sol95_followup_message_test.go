package chat

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coreSession "simo/internal/core/session"
	coreTask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func TestUnitSol95MessageFollowupIgnoresUnownedAndLocallyScopedInput(t *testing.T) {
	f := unitLoop(t)
	target := &executionFollowupPort{}
	f.m.taskSvc = target
	f.m.provider = loopProvider{func(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
		t.Fatal("ineligible message reached follow-up provider")
		return nil, nil
	}}
	const proposed = "发现独立事项：账目复核"
	for _, message := range []Message{
		{Internal: true, Role: RoleUser, Text: proposed},
		{Role: RoleAgent, Text: proposed},
		{Role: RoleUser, RoutedFrom: "other", Text: proposed},
		{Role: RoleUser, Text: ""},
		{Role: RoleUser, Text: "只在本会话核对。发现独立事项：账目复核"},
	} {
		message.SessionID = "owner"
		if note, consumed := f.m.followupFromMessage(t.Context(), nil, message); note != "" || consumed {
			t.Fatalf("ineligible input began handoff: %+v result %q/%v", message, note, consumed)
		}
	}
	if target.request.SourceSessionID != "" || len(f.events.entries) != 0 {
		t.Fatalf("ineligible message reached submission: %+v, events=%v", target.request, f.events.kinds())
	}
}

func TestUnitSol95MessageFollowupPreservesOwnerEvidenceAndParentWork(t *testing.T) {
	const input = "我授权你在子会话跟进。发现独立事项：支出复核。新凭证 HT-9。"
	user := Message{ID: "msg-review", SessionID: "owner", Role: RoleUser, Text: input}
	owner := coreSession.Session{ID: "owner", Title: "Annual review", OwnerAgentID: "reviewer"}
	decision := followupDecision{
		IssueKey: "支出差额", Title: "支出复核", Summary: "新凭证 HT-9",
		ExistingChildID: "child", GrantQuote: input, ContinueWithinScope: true, ParentWork: true,
	}
	for _, tc := range []struct {
		name, wantNote                       string
		mock, providerError, submissionError bool
		wantSubmit, wantConsumed             bool
	}{
		{"owner retains independent parent work", "已交给子会话跟进：支出复核。", false, false, false, true, false},
		{"offline decision consumes delegated turn", "已交给子会话跟进：支出复核。", true, false, false, true, true},
		{"provider failure leaves normal turn", "", false, true, false, false, false},
		{"submission failure gives truthful handoff notice", "当前会话未交接这项跟进。", false, false, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			target := &executionFollowupPort{}
			f.m.taskSvc = target
			f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{owner}}
			f.sql.ExpectQuery("FROM sessions s LEFT JOIN").WithArgs("owner", "owner").
				WillReturnRows(followupCandidateRows().AddRow("child", "支出复核", "支出差额")).RowsWillBeClosed()
			if tc.submissionError {
				target.followupRecorder.err = errors.New("handoff unavailable")
			}
			active := &activeTurn{ReplyID: "reply-review", SessionID: "owner"}
			calls := 0
			if tc.mock {
				f.m.provider = llm.NewMockWithScripts()
			} else {
				f.m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
					calls++
					if len(req.Messages) != 2 || req.MaxTokens != 450 {
						t.Fatalf("owner follow-up request = %+v", req)
					}
					var parsed struct {
						Owner    string
						Children []followupChild
						Message  string
					}
					if err := json.Unmarshal([]byte(req.Messages[1].Content), &parsed); err != nil || parsed.Owner != "reviewer" ||
						parsed.Message != input || !reflect.DeepEqual(parsed.Children, []followupChild{{ID: "child", Title: "支出复核", IssueKey: "支出差额"}}) {
						t.Fatalf("request did not use bounded owner input: %+v (%v)", parsed, err)
					}
					if tc.providerError {
						return nil, errors.New("provider unavailable")
					}
					raw := sol30JSON(t, decision)
					return loopStream(
						llm.Event{Kind: llm.KindUsage, Usage: &llm.Usage{PromptTokens: 15, CompletionTokens: 8, TotalTokens: 23, Model: "owner"}},
						loopDelta(raw[:len(raw)/2]), loopDelta(raw[len(raw)/2:]), llm.Event{Kind: llm.KindDone},
					), nil
				}}
			}

			note, consumed := f.m.followupFromMessage(t.Context(), active, user)
			if !strings.HasPrefix(note, tc.wantNote) || (tc.wantNote == "" && note != "") || consumed != tc.wantConsumed {
				t.Fatalf("handoff result %q/%v, want %q/%v", note, consumed, tc.wantNote, tc.wantConsumed)
			}
			if !tc.mock && calls != 1 {
				t.Fatalf("follow-up model calls = %d", calls)
			}
			got := target.request
			if tc.wantSubmit {
				if got.SourceSessionID != "owner" || got.SourceMessageID != user.ID || got.EventID != user.ID ||
					got.IssueKey != "支出差额" || got.ExistingChildID != "child" || !got.Authorized ||
					got.AuthorizationText != input || !strings.Contains(got.Summary, "HT-9") || !got.ContinueWithinScope {
					t.Fatalf("handoff lost ownership, deduplication, or evidence: %+v", got)
				}
			} else if got.SourceMessageID != "" {
				t.Fatalf("provider failure submitted an issue: %+v", got)
			}
			if !tc.mock && !tc.providerError {
				if active.totalTokens.Load() != 23 || !reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeUsageRecorded}) {
					t.Fatalf("model usage was not counted with handoff decision: tokens=%d events=%v", active.totalTokens.Load(), f.events.kinds())
				}
			}
		})
	}
}

func TestUnitSol95FollowupCandidateReadFailuresDoNotDispatch(t *testing.T) {
	user := Message{ID: "msg-review", SessionID: "owner", Role: RoleUser, Text: "核对本季度记录"}
	const candidateQuery = "FROM sessions s LEFT JOIN"
	failure := errors.New("candidate storage unavailable")
	for _, tc := range []struct {
		label string
		rows  *sqlmock.Rows
	}{
		{"query failed", nil},
		{"candidate cannot be read", followupCandidateRows().AddRow("child", nil, "issue")},
		{"cursor failed after first candidate", followupCandidateRows().AddRow("child", "Review", "issue").
			AddRow("other", "Plan", "").RowError(1, failure)},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := unitLoop(t)
			target := &executionFollowupPort{}
			f.m.taskSvc = target
			f.m.provider = loopProvider{func(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
				t.Fatal("partial child list was passed to model")
				return nil, nil
			}}
			q := f.sql.ExpectQuery(candidateQuery).WithArgs("owner", "owner")
			if tc.rows == nil {
				q.WillReturnError(failure)
			} else {
				q.WillReturnRows(tc.rows).RowsWillBeClosed()
			}
			note, consumed := f.m.followupFromMessage(t.Context(), nil, user)
			if note != "" || consumed || target.request.SourceMessageID != "" {
				t.Fatalf("candidate scan failure produced a handoff: note=%q consumed=%v request=%+v", note, consumed, target.request)
			}
		})
	}
}

func TestUnitSol95TaskFollowupAuthorityAndClosePropagateStoreFailures(t *testing.T) {
	f := unitLoop(t)
	task := coreTask.Task{ID: "task-review", SessionID: "child", Attempt: 2}
	failure := errors.New("store interrupted")
	candidates := func() *sqlmock.ExpectedQuery {
		return f.sql.ExpectQuery("FROM sessions s LEFT JOIN").WithArgs("child", "child")
	}
	candidates().WillReturnError(failure)
	authority, allowed, err := f.m.prepareTaskFollowup(t.Context(), task)
	if authority != "" || allowed != nil || !errors.Is(err, failure) {
		t.Fatalf("candidate lookup failure authorized task handoff: %q, %v, %v", authority, allowed, err)
	}
	candidates().WillReturnRows(followupCandidateRows().AddRow("subchild", "Receipt", "receipt")).RowsWillBeClosed()
	f.sql.ExpectQuery("SELECT p.request_text FROM task_plans").WithArgs(task.SessionID, task.ID).WillReturnError(failure)
	authority, allowed, err = f.m.prepareTaskFollowup(t.Context(), task)
	if authority != "" || allowed != nil || !errors.Is(err, failure) {
		t.Fatalf("authority lookup failure retained handoff scope: %q, %v, %v", authority, allowed, err)
	}

	f.sql.ExpectBegin()
	f.sql.ExpectQuery("SELECT EXISTS.*FROM session_followup_inputs").WithArgs(task.SessionID, task.ID, 4).WillReturnError(failure)
	f.sql.ExpectRollback()
	if _, err := f.m.closeFollowupInput(t.Context(), task, 4); !errors.Is(err, failure) {
		t.Fatalf("cannot confirm follow-up cursor without current evidence, got %v", err)
	}
}
