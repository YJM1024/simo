package memory

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestUnitConsolidationExtractsGroundedCandidates(t *testing.T) {
	sources := []consolidationSourceMessage{
		{id: "first", role: "user", text: "记住，项目代号是蓝鹭"},
		{id: "repeat", role: "agent", text: "记住，项目代号是蓝鹭"},
		{id: "opinion", role: "user", text: "我认为每周完成交付是足够的"},
		{id: "rule", role: "user", text: "我们约定每周检查一次进度"},
		{id: "pref", role: "user", text: "我有每天记录计划的习惯"},
		{id: "question", role: "user", text: "这次是什么项目进展？"},
		{id: "mock", role: "agent", text: "Mock: 记住这个项目代号"},
		{id: "long", role: "agent", text: strings.Repeat("记住", 501)},
		{id: "short", role: "user", text: "好"},
	}
	out := buildConsolidationCandidates("catalog", "agent:keeper", sources)
	if len(out) != 4 {
		t.Fatalf("%d %+v", len(out), out)
	}
	expected := map[string]string{"raw:first": "fact", "raw:opinion": "progress", "raw:rule": "rule", "raw:pref": "preference"}
	for _, c := range out {
		if c.OwnerAgent != "agent:keeper" || c.Scope != "domain:session-catalog" || !reflect.DeepEqual(c.Refs, []string{c.Refs[0], "session:catalog"}) || c.SubType != expected[c.Refs[0]] {
			t.Fatal(c)
		}
		delete(expected, c.Refs[0])
		if strings.Contains(c.Content, "我认为") && (c.Assertion != "opinion" || c.AttributedTo != "user" || c.FactKey != "") {
			t.Fatal(c)
		}
	}
	if len(expected) != 0 {
		t.Fatal(expected)
	}
	if consolidationIdempotency("s", []string{"a", "b"}) == consolidationIdempotency("s", []string{"a", "c"}) {
		t.Fatal("different source batches collide")
	}
	for text, key := range map[string]string{"项目代号为鹤": "project|code|{}", "项目名称是鹭": "project|name|{}", "住址为北市": "profile|address|{}", "生日是周六": "profile|birthday|{}", "单位是司墨": "profile|company|{}", "无主观槽位": ""} {
		if got := consolidationFactKey(text); got != key {
			t.Errorf("%s %s", text, got)
		}
	}
}

func TestUnitRecallRouteSelectionAndBudgets(t *testing.T) {
	for _, flag := range []string{"0", "false", "off", "no", "r1", "v1"} {
		t.Setenv("SIMO_RECALL_R2", flag)
		var m Module
		trace := map[string]any{}
		if got := m.applyRecallAgentic(t.Context(), &RecallResult{}, trace, RecallRequest{}, "indigo", nil, time.Time{}); got.ask != nil || len(trace) != 0 {
			t.Fatal(flag, got, trace)
		}
	}
	t.Setenv("SIMO_RECALL_R2", "")
	for _, tc := range []struct {
		entities, items int
		op, ask         string
	}{{1, 1, "assess", ""}, {2, 0, "refine", "ambiguous"}, {0, 0, "refine", "missing_entity_or_relation"}} {
		var m Module
		r := RecallResult{Entities: make([]RecallEntity, tc.entities), Items: make([]RecallItem, tc.items)}
		trace := map[string]any{}
		result := m.applyRecallAgentic(t.Context(), &r, trace, RecallRequest{}, "indigo", nil, time.Now())
		steps := trace["steps"].([]map[string]any)
		if len(steps) != 3 || steps[2]["action"] != tc.op {
			t.Fatal(steps)
		}
		if tc.ask != "" && result.ask.(map[string]any)["kind"] != tc.ask {
			t.Fatal(result)
		}
	}
	for _, val := range []any{0, -1, "5", nil} {
		if budgetInt(map[string]any{"limit": val}, "limit", 12) != 12 {
			t.Fatal(val)
		}
	}
	for _, val := range []any{2, float64(2)} {
		if budgetInt(map[string]any{"limit": val}, "limit", 12) != 2 {
			t.Fatal(val)
		}
	}
}

type testVectorRetriever struct {
	q   string
	k   int
	err error
}

func (v *testVectorRetriever) SearchVector(ctx context.Context, q string, k int) ([]VectorHit, error) {
	v.q, v.k = q, k
	return []VectorHit{{ItemID: "mineral", Score: 1}}, v.err
}
func TestUnitVectorDelegationAndCharacterNGrams(t *testing.T) {
	if got := recallNGrams(" 甲乙丙 "); !reflect.DeepEqual(got, []string{"2:甲乙", "2:乙丙", "3:甲乙丙"}) {
		t.Fatal(got)
	}
	if got := recallNGrams(" 　"); len(got) != 0 {
		t.Fatal(got)
	}
	var m Module
	v := &testVectorRetriever{}
	m.SetVectorRetriever(v)
	t.Setenv("SIMO_RECALL_VECTOR", "off")
	if _, err := m.SearchVector(t.Context(), "pigment", 4); !errors.Is(err, ErrVectorUnavailable) || v.q != "" {
		t.Fatal(err, v)
	}
	t.Setenv("SIMO_RECALL_VECTOR", "yes")
	out, err := m.SearchVector(t.Context(), "pigment", 4)
	if err != nil || len(out) != 1 || math.Abs(out[0].Score-1) > 1e-6 || v.q != "pigment" || v.k != 4 {
		t.Fatal(err, out, v)
	}
	v.err = errors.New("source unavailable")
	if _, err := m.SearchVector(t.Context(), "q", 1); !errors.Is(err, v.err) {
		t.Fatal(err)
	}
}

func TestUnitConsolidationSwitches(t *testing.T) {
	for _, val := range []string{"0", "OFF", "false", "no"} {
		t.Setenv("SIMO_MEMORY_CONSOLIDATE", val)
		if consolidationEnabled() {
			t.Error(val)
		}
	}
	for _, val := range []string{"", "on", "true"} {
		t.Setenv("SIMO_MEMORY_CONSOLIDATE", val)
		if !consolidationEnabled() {
			t.Error(val)
		}
	}
	for val, want := range map[string]int{"6": 6, "-5": 8, "0": 8, "x": 8} {
		t.Setenv("SIMO_MEMORY_CONSOLIDATE_THRESHOLD", val)
		if got := consolidationThreshold(); got != want {
			t.Fatal(val, got)
		}
	}
}

func TestUnitRecallEndpointsRespectDebugRegistrationAndValidateBeforeQuery(t *testing.T) {
	m := &Module{}
	t.Setenv("SIMO_DEBUG", "0")
	for _, path := range []string{"/api/debug/recall", "/api/debug/recall/seed", "/api/debug/recall/rebuild", "/api/debug/memory/consolidate"} {
		w, _ := memoryRequest(t, m, "POST", path, "{}")
		if w.Code != 404 {
			t.Fatalf("%s exposed (%d)", path, w.Code)
		}
	}
	t.Setenv("SIMO_DEBUG", "1")
	for _, path := range []string{"/api/debug/recall", "/api/debug/recall/seed", "/api/debug/memory/consolidate", "/api/maintenance/memory/consolidate"} {
		w, body := memoryRequest(t, m, "POST", path, "{")
		if w.Code != 400 || body["ok"] != false {
			t.Fatalf("%s: %d %v", path, w.Code, body)
		}
	}
	over := strings.Repeat("x", 2001)
	for _, q := range []string{"", over} {
		w, body := memoryRequest(t, m, "GET", "/api/memory/recall?q="+q, "")
		if w.Code != 400 || body["ok"] != false {
			t.Fatal(w.Code, body)
		}
	}
}

func TestUnitScopeFilterSeparatesLiteralAndFamilyNames(t *testing.T) {
	for _, tc := range []struct {
		scopes []string
		filter string
		args   []any
	}{
		{nil, "", nil},
		{[]string{" ", " task: ", "domain:"}, "m.scope LIKE ? OR m.scope LIKE ?", []any{"task:%", "domain:%"}},
		{[]string{"global", "domain:paint_%"}, "m.scope=? OR m.scope=?", []any{"global", "domain:paint_%"}},
	} {
		filter, args := scopePredicate("m.scope", tc.scopes)
		if filter != tc.filter || !reflect.DeepEqual(args, tc.args) {
			t.Fatal(filter, args)
		}
	}
}

func TestUnitKeywordExpressionsQuoteUserTextAndBoundChineseAlternatives(t *testing.T) {
	if got := recallMatchExpression("颜料"); got != "" {
		t.Fatal(got)
	}
	if got := recallMatchExpression("pigment"); got != `"pigment"` {
		t.Fatal(got)
	}
	if got := recallMatchExpression(`blue "ink"`); !strings.HasPrefix(got, `"blue ""ink"""`) || !strings.Contains(got, ` OR "blue"`) {
		t.Fatal(got)
	}
	query := "请问我上次提到的绘画项目代号是什么"
	result := recallMatchExpression(query)
	if !strings.Contains(result, `"项目代"`) || !strings.Contains(result, `"目代号"`) {
		t.Fatal(result)
	}
	var runes []rune
	for ch := '一'; ch < '一'+100; ch++ {
		runes = append(runes, ch)
	}
	if alternatives := strings.Split(recallMatchExpression(string(runes)), " OR "); len(alternatives) != 32 {
		t.Fatal(len(alternatives))
	}
}

func TestUnitTFIDFWeightsRepeatedAndRareTokens(t *testing.T) {
	weights, norm := tfidfWeights([]string{"a", "a", "b"}, map[string]int{"a": 3, "b": 1}, 3)
	expectedA := 2.0 / 3
	expectedB := (1 + math.Log(2)) / 3
	if math.Abs(weights["a"]-expectedA) > 1e-12 || math.Abs(weights["b"]-expectedB) > 1e-12 || math.Abs(norm-math.Hypot(expectedA, expectedB)) > 1e-12 {
		t.Fatal(weights, norm)
	}
	empty, norm := tfidfWeights(nil, nil, 0)
	if len(empty) != 0 || norm != 0 {
		t.Fatal(empty, norm)
	}
}
