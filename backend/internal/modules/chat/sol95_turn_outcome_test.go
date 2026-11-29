package chat

import (
	"context"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	coreSession "simo/internal/core/session"
	"simo/internal/platform/llm"
)

func TestUnitSol95OwnerHandoffTurnPersistsProgressAndSkipsAnotherModelResponse(t *testing.T) {
	f := unitLoop(t)
	active := f.registerActive(t.Context(), "reply")
	user := Message{ID: "u", SessionID: "child", Role: RoleUser,
		Text: "我授权你在子会话跟进。发现独立事项：支出复核。新增凭证 HT-9。"}
	target := &executionFollowupPort{}
	f.m.taskSvc = target
	f.m.provider = llm.NewMockWithScripts()
	f.sql.ExpectQuery("FROM sessions s LEFT JOIN").WithArgs("child", "child").
		WillReturnRows(followupCandidateRows().AddRow("next-child", "支出复核", "支出差额")).RowsWillBeClosed()
	message := "已交给子会话跟进：支出复核。进度与结果可在该会话查看。"
	f.category(CategoryProgress)
	for _, delta := range splitRunes(message, 8) {
		f.delta(delta)
	}
	f.terminalWrites("reply", "turn", StatusDone, "ended", true)
	f.m.runTurn(active, user, DecisionEnvelope{Kind: DecisionAnswer}, user.Text)
	var visible strings.Builder
	finished := false
	for _, ev := range f.events.entries {
		switch ev.typ {
		case eventlog.TypeReplyDelta:
			visible.WriteString(ev.data.(deltaPayload).Delta)
		case eventlog.TypeReplyDone:
			terminal := ev.data.(donePayload)
			finished = terminal.ID == "reply" && terminal.SessionID == "child" && terminal.Status == StatusDone
		}
	}
	if visible.String() != message || !finished || target.request.SourceMessageID != user.ID ||
		target.request.ExistingChildID != "next-child" || !target.request.Authorized {
		t.Fatalf("handoff receipt did not finish user turn in its original session: text=%q finished=%v proposal=%+v", visible.String(), finished, target.request)
	}
}

func TestUnitSol95BudgetSummaryRejectsAProviderToolCall(t *testing.T) {
	f := unitLoop(t)
	sessions := &sol30SessionPort{rows: []coreSession.Session{{ID: "owner", Title: "Reviews"}}}
	f.m.sessions = sessions
	active := &activeTurn{ReplyID: "reply", SessionID: "owner"}
	prefix := &replyPrefix{}
	const note = "工具步数用尽且收尾失败：收尾请求仍要求调用已禁用的工具"
	f.m.provider = loopProvider{func(_ context.Context, r llm.ChatRequest) (<-chan llm.Event, error) {
		if len(r.Tools) != 0 || r.Messages[len(r.Messages)-1].Content != stepBudgetFinalInstruction {
			t.Fatalf("summary did not issue a tools-disabled request: %+v", r)
		}
		return loopStream(taskTool("late-tool", "session.get", `{"id":"owner"}`)), nil
	}}
	f.write("UPDATE messages SET reasoning_content", "", "reply")
	f.category(CategoryProgress)
	f.delta(note)
	err := f.m.finishWithToolsDisabled(t.Context(), active, nil, prefix)
	if err == nil || !strings.Contains(err.Error(), "返回了工具调用") || len(sessions.calls) != 0 {
		t.Fatalf("unexpected provider call was treated as successful summary: error=%v, sessions=%v", err, sessions.calls)
	}
	var visible string
	for _, ev := range f.events.entries {
		if ev.typ == eventlog.TypeReplyDelta {
			visible += ev.data.(deltaPayload).Delta
		}
	}
	if visible != note {
		t.Fatalf("budget failure diagnostic = %q", visible)
	}
}
