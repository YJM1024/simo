package chat

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
)

type conversationOverviewProbe struct {
	coresession.Service
	sessionID string
	refresh   bool
	err       error
}

type conversationReadProbe struct {
	coresession.Service
	childrenFor string
	err         error
}

func (p *conversationReadProbe) Get(_ context.Context, id string) (coresession.Session, error) {
	return coresession.Session{ID: id}, p.err
}

func (p *conversationReadProbe) ChildrenForAction(_ context.Context, id string) (map[string]any, error) {
	p.childrenFor = id
	if p.err != nil {
		return nil, p.err
	}
	return map[string]any{"ok": true, "count": 0, "sessionId": id, "children": []coresession.Session{}}, nil
}

type followupReadProbe struct {
	coretask.Service
	requested string
	err       error
}

func (p *followupReadProbe) FollowupsForAction(_ context.Context, id string) ([]coretask.Followup, error) {
	p.requested = id
	return []coretask.Followup{}, p.err
}

func TestUnitP1ChildrenAndFollowupActionsRejectForeignAndMissingScopes(t *testing.T) {
	sessions, tasks := &conversationReadProbe{}, &followupReadProbe{}
	m := &Module{sessions: sessions, taskSvc: tasks}
	run := func(name, id string) (any, error) {
		t.Helper()
		return m.executeConversationAction(t.Context(), "owner", name, map[string]any{"id": id})
	}
	for _, name := range []string{"session.followups", "session.children"} {
		var denied *actionError
		if _, err := run(name, "foreign"); !errors.As(err, &denied) || denied.Status != http.StatusNotFound {
			t.Fatalf("%s disclosed another scope: %v", name, err)
		}
	}
	if sessions.childrenFor != "" || tasks.requested != "" {
		t.Fatalf("a foreign action reached its read provider: %q / %q", sessions.childrenFor, tasks.requested)
	}
	if children, err := run("session.children", "owner"); err != nil || sessions.childrenFor != "owner" || children.(map[string]any)["count"] != 0 {
		t.Fatalf("current session empty children differs from the read provider: %v / %v", children, err)
	}
	if relations, err := run("session.followups", "owner"); err != nil || tasks.requested != "owner" || relations.(map[string]any)["followups"] == nil {
		t.Fatalf("current session empty followups differs from the read provider: %v / %v", relations, err)
	}
	tasks.requested = ""
	sessions.err = coresession.ErrNotFound
	for _, name := range []string{"session.followups", "session.children"} {
		var denied *actionError
		if _, err := run(name, "owner"); !errors.As(err, &denied) || denied.Status != http.StatusNotFound {
			t.Fatalf("%s returned an empty result for a missing session: %v", name, err)
		}
	}
	if tasks.requested != "" {
		t.Fatalf("missing session reached the followup provider for %q", tasks.requested)
	}
	sessions.err = nil
	tasks.err = errors.New("followup storage unavailable")
	if result, err := run("session.followups", "owner"); result != nil || !errors.Is(err, tasks.err) {
		t.Fatalf("storage failure produced an empty successful response: %v / %v", result, err)
	}
}

func TestUnitP1CardReadActionDoesNotPersistAnExpiredCard(t *testing.T) {
	f := unitLoop(t)
	load := func(owner string) *sqlmock.ExpectedQuery {
		return f.sql.ExpectQuery(`FROM message_cards WHERE id=\? AND session_id=\?`).WithArgs("card", owner)
	}
	load("owner").WillReturnRows(sqlmock.NewRows([]string{
		"id", "session_id", "message_id", "schema_json", "fallback_text", "version", "status", "expires_at", "created_at", "updated_at",
	}).AddRow("card", "owner", "message", `{"title":"旧报价"}`, "已提交原件", 2, "submitted", time.Now().Add(-time.Hour).UnixMilli(), 1, 2))
	result, err := f.m.executeConversationAction(t.Context(), "owner", "ui.card.get", map[string]any{"id": "card"})
	if err != nil {
		t.Fatal(err)
	}
	card := result.(map[string]any)["card"].(Card)
	if card.Status != "expired" || card.SessionID != "owner" || card.Version != 2 || card.UpdatedAt != 2 || len(f.events.entries) != 0 {
		t.Fatalf("read-only action changed card storage or lost its derived state: card=%+v events=%v", card, f.events.entries)
	}
	load("unrelated").WillReturnError(sql.ErrNoRows)
	var denied *actionError
	if result, err := f.m.executeConversationAction(t.Context(), "unrelated", "ui.card.versions", map[string]any{"id": "card"}); result != nil || !errors.As(err, &denied) || denied.Status != http.StatusNotFound || denied.Code != "CARD_NOT_FOUND" {
		t.Fatalf("read returned version history from another session: %v / %v", result, err)
	}
}

func TestUnitP1ConversationHistoryRejectsAnInvalidSourceAndAnInterruptedRead(t *testing.T) {
	f := unitLoop(t)
	ctx := t.Context()
	var failure *actionError
	for _, tc := range []struct{ id, scope, errorCode string }{
		{"other", "all", "NOT_FOUND"}, {"owner", "ancestors", "invalid_scope"},
	} {
		result, err := f.m.executeConversationAction(ctx, "owner", "chat.history", map[string]any{"id": tc.id, "scope": tc.scope})
		if result != nil || !errors.As(err, &failure) || failure.Code != tc.errorCode {
			t.Fatalf("read did not preserve rejection %s: %v / %v", tc.errorCode, result, err)
		}
	}
	f.sql.ExpectQuery(`SELECT COUNT\(\*\) FROM messages`).WithArgs("owner").WillReturnError(errors.New("disk interrupted"))
	result, err := f.m.executeConversationAction(ctx, "owner", "chat.history", map[string]any{"id": "owner"})
	if result != nil || !errors.As(err, &failure) || failure.Status != http.StatusInternalServerError || failure.Message != "读取消息失败" {
		t.Fatalf("storage failure produced a fabricated history: %v / %v", result, err)
	}
}

func TestUnitP1ScopedRetractConfirmsTheStoppedReplyAndDoesNotCancelItsSibling(t *testing.T) {
	const query = `SELECT status FROM messages WHERE id=\? AND session_id=\?`
	for _, tc := range []struct {
		name, status string
		readError    error
	}{
		{"durably retracted", StatusRetracted, nil},
		{"reply finished while stopping", StatusDone, nil},
		{"failed receipt read", "", errors.New("temporarily unreadable status")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			joint := make(chan struct{})
			f.m.active["selected"] = &activeTurn{SessionID: "owner", ReplyID: "chosen", done: joint, cancel: func() { close(joint) }}
			otherStopped := false
			f.m.active["unrelated"] = &activeTurn{SessionID: "owner", ReplyID: "other", cancel: func() { otherStopped = true }}
			lookup := f.sql.ExpectQuery(query).WithArgs("chosen", "owner")
			if tc.readError == nil {
				lookup.WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(tc.status))
			} else {
				lookup.WillReturnError(tc.readError)
			}
			value, err := f.m.executeConversationAction(t.Context(), "owner", "chat.retract", map[string]any{"id": "chosen"})
			if otherStopped || len(f.events.entries) != 0 {
				t.Fatal("retract touched the sibling stream or fabricated an event")
			}
			if tc.readError != nil {
				if value != nil || !errors.Is(err, tc.readError) {
					t.Fatalf("failed durable read was treated as a valid retraction: %v %v", value, err)
				}
				return
			}
			if tc.status == StatusDone {
				var change *actionError
				if value != nil || !errors.As(err, &change) || change.Status != http.StatusConflict {
					t.Fatalf("finished reply was treated as retracted: %v %v", value, err)
				}
				return
			}
			if err != nil || value.(map[string]any)["status"] != StatusRetracted {
				t.Fatalf("stored retraction was not returned: %v %v", value, err)
			}
		})
	}
}

func (p *conversationOverviewProbe) OverviewForAction(_ context.Context, id string, refresh bool) (any, error) {
	p.sessionID, p.refresh = id, refresh
	return map[string]string{"goal": "核对凭证"}, p.err
}

func TestUnitP1ConversationActionsUseOnlyTheOwningSession(t *testing.T) {
	probe := &conversationOverviewProbe{}
	m := &Module{sessions: probe}
	ctx := t.Context()
	run := func(name, id string) (any, error) {
		return m.executeConversationAction(ctx, "owner", name, map[string]any{"id": id})
	}
	if _, err := run("session.overview.refresh", "other"); err == nil || probe.sessionID != "" {
		t.Fatalf("cross-session request reached the owner port: %q / %v", probe.sessionID, err)
	}
	value, err := run("session.overview.get", "owner")
	if err != nil || probe.sessionID != "owner" || probe.refresh ||
		value.(map[string]any)["overview"].(map[string]string)["goal"] != "核对凭证" {
		t.Fatalf("get did not use the actual overview: %+v / %v", value, err)
	}
	if _, err := run("session.overview.refresh", "owner"); err != nil || !probe.refresh {
		t.Fatalf("refresh did not reach the owner port: %v", err)
	}
	probe.err = coresession.ErrNotFound
	var denied *actionError
	if _, err := run("session.overview.get", "owner"); !errors.As(err, &denied) || denied.Status != http.StatusNotFound {
		t.Fatalf("missing overview session not mapped: %v", err)
	}
	probe.err = errors.New("storage unavailable")
	if _, err := run("session.overview.get", "owner"); !errors.Is(err, probe.err) {
		t.Fatalf("storage failure was reported as success: %v", err)
	}
	m.sessions = nil
	if _, err := run("session.overview.get", "owner"); !errors.As(err, &denied) || denied.Status != http.StatusNotImplemented {
		t.Fatalf("missing overview provider not mapped: %v", err)
	}
	if _, err := run("chat.retract", "historic"); !errors.As(err, &denied) || denied.Status != http.StatusNotFound {
		t.Fatalf("action allowed retracting an inactive reply: %v", err)
	}
}
