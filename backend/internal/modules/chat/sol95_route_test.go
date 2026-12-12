package chat

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/platform/llm"
)

func TestUnitSol95RouteExplicitMainRequestBypassesModelAndDatabase(t *testing.T) {
	for _, tc := range []struct {
		label, env, scope, text string
		explicit                bool
	}{
		{"disabled by configuration", " OFF ", "main", "新需求", false},
		{"selected child session", "1", "child", "新需求", false},
		{"explicitly selected main", "1", "main", "新需求", true},
		{"plain language requests main", "1", "main", "新需求，留在主会话回答。", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Setenv("SIMO_AUTO_ROUTE", tc.env)
			f := unitLoop(t)
			f.m.provider = loopProvider{func(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
				t.Fatal("explicit scope unexpectedly invoked model routing")
				return nil, nil
			}}
			r, ok, attempted := f.m.classifyRouteIntent(t.Context(), tc.scope, tc.text, "", tc.explicit)
			if !ok || attempted || r.Route != "main" || r.Confidence != 1 {
				t.Fatalf("explicit routing = %+v (ok=%v attempted=%v)", r, ok, attempted)
			}
		})
	}
	for _, tc := range []struct {
		raw  string
		want float64
	}{
		{"", 0.6}, {"unknown", 0.6}, {"0", 0.6}, {"1.01", 0.6}, {" 0.72 ", 0.72},
	} {
		t.Setenv("SIMO_AUTO_ROUTE_CONFIDENCE", tc.raw)
		if got := routeConfidenceThreshold(); got != tc.want {
			t.Fatalf("routing confidence %q = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestUnitSol95RouteCreatesExplicitSessionWithCleanUnicodeTitle(t *testing.T) {
	for _, tc := range []struct {
		text, want string
		ok         bool
	}{
		{"", "", false},
		{"请浏览报价清单", "", false},
		{"继续复核这个子会话", "", false},
		{"请解释「新建一个子会话」这句话", "", false},
		{"不要新建子会话", "", false},
		{"新建了一个子会话，后来继续原任务", "", false},
		{"请帮我新建一个子会话", "新会话", true},
		{"请创建一个名为「报价核对」子会话", "报价核对", true},
		{"新建子会话：季度复核", "季度复核", true},
		{"开设会话", "新会话", true},
		{"建立一个" + strings.Repeat("章", 64) + "子会话", strings.Repeat("章", 60), true},
	} {
		if title, ok := parseCreateSessionRequest(tc.text); title != tc.want || ok != tc.ok {
			t.Errorf("%q resolved title %q (%v), want %q (%v)", tc.text, title, ok, tc.want, tc.ok)
		}
	}
	if got := normalizeRouteText(" Project · A（报价） #%"); got != "projecta报价" {
		t.Fatalf("normalized quote text = %q", got)
	}
	if grams := routeBigrams("今天"); len(grams) != 0 {
		t.Fatalf("phatic phrase creates relevance: %v", grams)
	}
	if grams := routeBigrams("欧"); !reflect.DeepEqual(grams, map[string]bool{"欧": true}) {
		t.Fatalf("single-glyph title could never match: %v", grams)
	}
}

func routeChildSnapshot(f loopFixture, child, goal, current, notes string, messages ...string) {
	f.sql.ExpectQuery("SELECT goal,current,notes FROM session_overviews").WithArgs(child).
		WillReturnRows(sqlmock.NewRows([]string{"goal", "current", "notes"}).AddRow(goal, current, notes))
	rows := sqlmock.NewRows([]string{"text"})
	for _, text := range messages {
		rows.AddRow(text)
	}
	f.sql.ExpectQuery(regexp.QuoteMeta("WHERE session_id=? AND role='user' AND internal = 0")).
		WithArgs(child).WillReturnRows(rows).RowsWillBeClosed()
}

func TestUnitSol95MockRouteSeparatesExistingNewAndOrdinaryMessages(t *testing.T) {
	for _, tc := range []struct {
		label, input, wantRoute, reason string
		candidates                      bool
	}{
		{"strong title beats a matching context", "供应商复核：新增报价", "existing:a", "mock relevance", true},
		{"context matches otherwise distinct title", "核对折扣发票", "existing:b", "mock relevance", true},
		{"explicit create", "请创建名为预算对照的子会话", "new:预算对照", "mock explicit create", false},
		{"legacy create delegated to turn", "新建需求：更新预算", "main", "mock legacy new session", false},
		{"clear new goal", "我现在有个需求：季度预算校对", "new:季度预算校对", "mock new goal", false},
		{"plain greeting", "你好，可以聊聊今天的天气吗", "main", "mock main", true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := unitLoop(t)
			t.Setenv("SIMO_AUTO_ROUTE", "1")
			rows := sqlmock.NewRows([]string{"id", "title"})
			if tc.candidates {
				rows.AddRow("b", "票据清单").AddRow(nil, "invalid row").AddRow("a", "供应商复核")
			}
			if tc.reason != "mock explicit create" {
				f.sql.ExpectQuery("SELECT id,title FROM sessions WHERE parent_id=").WithArgs("main").
					WillReturnRows(rows).RowsWillBeClosed()
			}
			if tc.candidates {
				routeChildSnapshot(f, "b", "折扣发票", "折扣票据", "", "供应商复核附件")
				routeChildSnapshot(f, "a", "", "", "", "供应商已同意核对")
			}
			out, ok, attempted := f.m.classifyRouteIntent(t.Context(), "main", tc.input, "", false)
			if !ok || attempted || out.Route != tc.wantRoute || out.Reason != tc.reason {
				t.Fatalf("route = %+v (ok=%v attempted=%v), want %s/%s", out, ok, attempted, tc.wantRoute, tc.reason)
			}
		})
	}
}

func TestUnitSol95ModelRouteReceivesOnlyChildContextAndBoundsTitles(t *testing.T) {
	f := unitLoop(t)
	f.sql.ExpectQuery("SELECT id,title FROM sessions WHERE parent_id=").WithArgs("main").
		WillReturnRows(sqlmock.NewRows([]string{"id", "title"}).AddRow("z", "旧事项").AddRow("a", "报价核对")).
		RowsWillBeClosed()
	f.sql.ExpectQuery("SELECT goal,current,notes FROM session_overviews").WithArgs("z").WillReturnError(sql.ErrNoRows)
	f.sql.ExpectQuery("SELECT text FROM messages WHERE session_id=").WithArgs("z").
		WillReturnError(errors.New("historic rows unavailable"))
	routeChildSnapshot(f, "a", "准备季度报告", "报价整理", "", strings.Repeat("条", 245))
	f.m.provider = loopProvider{func(_ context.Context, r llm.ChatRequest) (<-chan llm.Event, error) {
		prompt := r.Messages[1].Content
		if r.MaxTokens != 200 || len(r.Messages) != 2 || !strings.Contains(prompt, "准备季度报告") ||
			!strings.Contains(prompt, "近期/目标=") || strings.Contains(prompt, strings.Repeat("条", 245)) ||
			strings.Index(prompt, "id=a") >= strings.Index(prompt, "id=z") ||
			!strings.Contains(prompt, "季度对比") {
			t.Fatalf("routing prompt was not scoped to sorted direct children: %q", prompt)
		}
		longTitle := "「" + strings.Repeat("节", 23) + "」"
		return loopStream(loopDelta("JSON: {\"route\":\" existing:a \", "),
			loopDelta(`"title":"`+longTitle+`"}`),
			llm.Event{Kind: llm.KindError}, llm.Event{Kind: llm.KindDone}), nil
	}}
	got, err := f.m.modelRouteIntent(t.Context(), "main", "季度对比")
	if err != nil || got.Route != "existing:a" || got.Confidence != 0.5 ||
		utf8.RuneCountInString(got.Title) != 20 || strings.Contains(got.Title, "「") {
		t.Fatalf("model split JSON normalization result = %+v (%v)", got, err)
	}
	for _, malformed := range []string{"plain text", "prefix {broken} suffix"} {
		if _, err := parseRouteIntentJSON(malformed); err == nil {
			t.Fatalf("model text %q accepted as route", malformed)
		}
	}
}

func TestUnitSol95ModelRouteFailureKeepsCurrentSession(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "1")
	for _, tc := range []string{"startup", "stream error", "context canceled while streaming", "unstructured output"} {
		t.Run(tc, func(t *testing.T) {
			f := unitLoop(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.sql.ExpectQuery("SELECT id,title FROM sessions WHERE parent_id=").WithArgs("main").
				WillReturnError(errors.New("no child context"))
			f.m.provider = loopProvider{func(_ context.Context, _ llm.ChatRequest) (<-chan llm.Event, error) {
				switch tc {
				case "startup":
					return nil, errors.New("model unavailable")
				case "stream error":
					return loopStream(llm.Event{Kind: llm.KindError, Err: errors.New("stream failed")}), nil
				case "context canceled while streaming":
					cancel()
					return make(chan llm.Event), nil
				default:
					return loopStream(loopDelta("plain text")), nil
				}
			}}
			reply, ok, attempted := f.m.classifyRouteIntent(ctx, "main", "需要复核报价", "", false)
			if ok || !attempted || reply.Route != "main" || reply.Confidence != 1 {
				t.Fatalf("failed route moved conversation: %+v (ok=%v, attempted=%v)", reply, ok, attempted)
			}
		})
	}
}
