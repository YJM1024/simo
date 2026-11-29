package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"simo/internal/core/eventlog"
	corespec "simo/internal/core/spec"
	coretask "simo/internal/core/task"
)

func TestUnitSol30SessionOverviewRebuildsDamagedCacheAndPreservesTaskLabels(t *testing.T) {
	for _, entry := range []struct {
		name string
		view Overview
	}{
		{"broken constraints", Overview{Constraints: []string{"需同时保留行�"}}},
		{"broken task with current prefix", Overview{Completed: []string{"完成：汇总�"}}},
		{"detached list", Overview{Pending: []string{"」、复核账单"}}},
		{"legacy summary", Overview{Pending: []string{"还需要启动核对"}}},
		{"long history entry", Overview{Timeline: []TimelineItem{{At: 21, Text: strings.Repeat("核对", 30)}}}},
	} {
		t.Run(entry.name, func(t *testing.T) {
			if !overviewNeedsRebuild(entry.view) {
				t.Fatalf("stale cache treated as readable: %+v", entry.view)
			}
		})
	}
	view := Overview{
		Completed: []string{"完成：「库存」、复核后签字"},
		Pending:   []string{"", "待办：余额；签收", "进行中：付款", "待确认：税项"},
		Timeline:  []TimelineItem{{At: 26, Text: "已写入核对意见。"}},
	}
	if overviewNeedsRebuild(view) {
		t.Fatalf("readable task labels requested a rebuild: %+v", view)
	}
}

func TestUnitSol30SessionOverviewNormalizesUnicodeAndStorageArrays(t *testing.T) {
	long := "审核文件与票据，" + strings.Repeat("另见相关凭证", 10)
	timeline := []TimelineItem{
		{At: 30, Text: ""}, {At: 20, Text: "已检查！"}, {At: 10, Text: strings.Repeat("票", overviewMaxTimeRunes+10)},
	}
	result := normalizeOverview(Overview{Completed: []string{"", "已收款！", strings.Repeat("账", overviewMaxItemRunes), long}, Timeline: timeline})
	want := []string{"已收款！", strings.Repeat("账", overviewMaxItemRunes-1) + "。", "审核文件与票据。"}
	if !slices.Equal(result.Completed, want) || result.Constraints == nil || result.Pending == nil {
		t.Fatalf("normalized overview = %+v, want completed %q and empty arrays", result, want)
	}
	if len(result.Timeline) != 2 || result.Timeline[0].At != 10 || result.Timeline[1] != timeline[1] ||
		!utf8.ValidString(result.Timeline[0].Text) || utf8.RuneCountInString(result.Timeline[0].Text) != overviewMaxTimeRunes {
		t.Fatalf("timeline changed order or produced unreadable truncation: %+v", result.Timeline)
	}
	if actual := decodeTimeline(encodeTimeline(result.Timeline), 99); !slices.Equal(actual, result.Timeline) {
		t.Errorf("stored timestamp fallback replaced persisted timeline: %+v", actual)
	}
	if actual := decodeTimeline("  ", 9); actual == nil || len(actual) != 0 {
		t.Errorf("empty timeline should be a JSON array: %#v", actual)
	}
	if actual := decodeList("  ", 9); actual == nil || len(actual) != 0 {
		t.Errorf("empty task list should be a JSON array: %#v", actual)
	}
}

func TestUnitSol30SessionOverviewSeparatesPendingFromFailuresAndNamesTheRecoveredTask(t *testing.T) {
	view := composeOverview(Session{CreatedAt: 1}, corespec.Spec{Status: corespec.StatusVerifying}, []coretask.Task{
		{Title: "请帮我处理：\n 缺失凭证！", Status: coretask.StatusBlocked, CreatedAt: 5},
		{Title: "  准备年报  ", Status: coretask.StatusPending},
		{Title: "复核合计", Status: coretask.StatusDone},
	}, []string{"  保留往来对账单  "})
	if !strings.Contains(view.Goal, "当前会话") || !strings.Contains(view.Constraints[0], "验收") || !strings.Contains(view.Current, "1 个已经完成，0 个正在进行，2 个还在等待") {
		t.Fatalf("overview summary = %+v", view)
	}
	if !slices.Equal(view.Pending, []string{"待办：准备年报。", "待确认：缺失凭证。"}) || !slices.Equal(view.Completed, []string{"完成：复核合计。"}) {
		t.Fatalf("task groups lost labels: pending=%q done=%q", view.Pending, view.Completed)
	}
	if !strings.Contains(view.Notes, "没有顺利完成") || !strings.HasSuffix(view.Notes, "保留往来对账单。") {
		t.Fatalf("notes lost risk or memory: %s", view.Notes)
	}
	if len(view.Timeline) != 3 || view.Timeline[0].Text != "完成：复核合计。" || view.Timeline[2].At != 5 || !strings.Contains(view.Timeline[2].Text, "未完成：缺失凭证") {
		t.Fatalf("completion with missing update did not use creation fallback: %+v", view.Timeline)
	}
	clean := composeOverview(Session{Title: "月报", CreatedAt: 1}, corespec.Spec{}, nil, []string{"按月归档？"})
	if clean.Notes != "有几条之前的经验仍然适用：按月归档？" || len(clean.Timeline) != 1 || clean.Timeline[0].At != 1 {
		t.Fatalf("empty overview lost note or creation: %+v", clean)
	}
}

func TestUnitSol30SessionProjectionLabelsRespectPublicStatesAndFileKinds(t *testing.T) {
	for specStatus, want := range map[string]string{
		corespec.StatusDraft: "draft", corespec.StatusVerified: "completed", corespec.StatusArchived: "archived", corespec.StatusExecuting: "active",
	} {
		if got := projectionStatus(specStatus); got != want {
			t.Errorf("spec status %s = %s, want %s", specStatus, got, want)
		}
	}
	for _, tc := range []struct{ media, name, want string }{
		{" Image/PNG  ", "sample.bin", "image"},
		{"TEXT/CSV", "sample.bin", "text"},
		{"application/octet-stream", "Report.MD", "text"},
		{"", "export.PDF", "file"},
	} {
		if got := artifactKind(tc.media, tc.name); got != tc.want {
			t.Errorf("artifact %q (%s) = %q, want %q", tc.name, tc.media, got, tc.want)
		}
	}
}

func TestUnitSol30SessionTaskEvidenceMustCoverEveryAcceptanceKey(t *testing.T) {
	keys := []string{"task:reconcile", "approved-by-owner"}
	for _, tc := range []struct {
		evidence []string
		ready    bool
	}{
		{nil, false},
		{[]string{"task:reconcile", "task:reconcile", "unrelated"}, false},
		{[]string{"approved-by-owner", "task:reconcile"}, true},
	} {
		if got := allKeysEvidenced(keys, tc.evidence); got != tc.ready {
			t.Errorf("acceptance of %q = %v, want %v", tc.evidence, got, tc.ready)
		}
	}
	if !contains(keys, "approved-by-owner") || contains(keys, "task:reconcil") {
		t.Fatalf("task evidence IDs use exact membership: %q", keys)
	}
}

type sol30UnreadSource func(context.Context) (map[string]bool, error)

func (source sol30UnreadSource) UnreadSessionIDs(ctx context.Context) (map[string]bool, error) {
	return source(ctx)
}

func TestUnitSol30SessionUnreadDependencyFailureDoesNotLeakStaleBadges(t *testing.T) {
	m := sol30SessionModule(Options{})
	tree := []Session{{ID: "main", Children: []Session{{ID: "child"}}}}
	m.SetUnreadSource(sol30UnreadSource(func(ctx context.Context) (map[string]bool, error) {
		if ctx != t.Context() {
			t.Error("unread source did not receive request context")
		}
		return map[string]bool{"child": true, "unrelated": true}, nil
	}))
	applyUnread(tree, m.unreadFlags(t.Context()))
	if tree[0].HasUnread || !tree[0].Children[0].HasUnread {
		t.Fatalf("unread changed the wrong scope: %+v", tree)
	}
	m.SetUnreadSource(sol30UnreadSource(func(context.Context) (map[string]bool, error) {
		return map[string]bool{"child": true}, errors.New("source unavailable")
	}))
	applyUnread(tree, m.unreadFlags(t.Context()))
	if tree[0].HasUnread || tree[0].Children[0].HasUnread {
		t.Fatalf("unread source failure retained stale badges: %+v", tree)
	}
}

func TestUnitSol30SessionPinnedOrderingStaysWithinEachSubtree(t *testing.T) {
	sessions := []Session{
		{ID: "a", CreatedAt: 30},
		{ID: "b", CreatedAt: 20},
		{ID: "c", CreatedAt: 20},
		{ID: "p", Pinned: true, CreatedAt: 10, Children: []Session{
			{ID: "nested-new", ParentID: "p", CreatedAt: 25},
			{ID: "nested-pin", ParentID: "p", Pinned: true, CreatedAt: 1},
		}},
	}
	sortSessions(sessions)
	got := flattenSessionViews(toSessionViewTree(sessions, nil))
	out := make([]string, 0, len(got))
	for _, item := range got {
		out = append(out, fmt.Sprintf("%s:%s", item.ID, item.ParentID))
	}
	if !slices.Equal(out, []string{"p:", "nested-pin:p", "nested-new:p", "a:", "c:", "b:"}) {
		t.Fatalf("view reordered or promoted a child: %q", out)
	}
}

func TestUnitSol30SessionInvalidTaskEventsNeverOpenSpecStorage(t *testing.T) {
	m := sol30SessionModule(Options{})
	frames := []eventlog.Event{
		{Type: eventlog.TypeTaskCreated, Payload: json.RawMessage(`{`)},
		{Type: eventlog.TypeTaskCreated, Payload: json.RawMessage(`{"id":"task-1"}`)},
		{Type: eventlog.TypeTaskUpdated, Payload: json.RawMessage(`{"sessionId":"main","status":"done"}`)},
		{Type: "unrelated", Payload: json.RawMessage(`{"id":"task-1","sessionId":"main"}`)},
	}
	input := make(chan eventlog.Event, len(frames))
	for _, frame := range frames {
		input <- frame
	}
	close(input)
	// No store is attached. A routing regression would attempt a spec write and fail here.
	m.wg.Add(1)
	m.consumeEvents(input)
	if err := m.Stop(t.Context()); err != nil {
		t.Fatalf("stop after draining invalid events: %v", err)
	}
}
