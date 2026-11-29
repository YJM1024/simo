package memory

import (
	"database/sql"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	corememory "simo/internal/core/memory"
)

// Covers: AC-MEM-001-01, AC-MEM-003-01, AC-MEM-003-02
func TestUnitMemoryPreferenceMeaning(t *testing.T) {
	for _, tt := range []struct {
		original, updated string
		contradiction     bool
	}{
		{"我喜欢喝咖啡", "我不喜欢喝咖啡", true},
		{"我喜欢喝咖啡", "我喜欢喝茶", false},
		{"我喜欢喝咖啡", "我更喜欢咖啡。", false},
		{"我喜欢喝茶", "我不喜欢喝咖啡", false},
		{"我喜欢", "我不喜欢", false},
	} {
		if got := isPreferenceContradiction(tt.original, tt.updated); got != tt.contradiction {
			t.Errorf("%q -> %q: contradiction %t, want %t", tt.original, tt.updated, got, tt.contradiction)
		}
	}
}

// Covers: AC-MEM-001-01, AC-MEM-004-01
func TestUnitMemorySearchRankingAndShortQueries(t *testing.T) {
	now := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC).UnixMilli()
	item := corememory.Item{Importance: 10, Strength: 12, UpdatedAt: now}
	score := scoreItem(item, 0, now, true)
	if math.Abs(score.Total-1) > 1e-10 || score.Strength != 1 || score.Recency != 1 {
		t.Fatalf("expected strongest recent exact match, got %+v", score)
	}
	item.UpdatedAt = now - 30*24*time.Hour.Milliseconds()
	item.Importance = 3
	ranked := scoreItem(item, 0, now, false)
	if ranked.Total >= score.Total || math.Abs(ranked.Recency-math.Exp(-1)) > 1e-10 {
		t.Errorf("old fallback row = %+v, fresh = %+v", ranked, score)
	}
	for input, want := range map[string]string{"甲乙": "", " 甲乙丙 ": `"甲乙丙"`, `a"b`: `"a""b"`} {
		if got := queryMatch(input); got != want {
			t.Errorf("queryMatch(%q) = %q, want %q", input, got, want)
		}
	}
}

func contractSubmit(t *testing.T, m *Module, c corememory.Candidate, want string) corememory.Item {
	t.Helper()
	r, err := m.Submit(t.Context(), c)
	if err != nil || r.Outcome != want || (want != "ignored" && r.Item.ID == "") {
		t.Fatalf("submit %q: outcome %q want %q, item %q, err %v", c.Content, r.Outcome, want, r.Item.ID, err)
	}
	return r.Item
}

func contractIDs(items []corememory.Item) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	slices.Sort(ids)
	return ids
}

// Covers: AC-MEM-001-01, AC-MEM-001-02, AC-MEM-004-01
func TestIntegrationMemorySearchScopeAndUsage(t *testing.T) {
	m := newTestMemory(t)
	var ids []string
	for i, scope := range []string{"global", "task:atlas", "task:boreal", "domain:team"} {
		row := contractSubmit(t, m, corememory.Candidate{Scope: scope, Content: "atlas 海棠计划 " + scope, Importance: i + 1}, "accepted")
		ids = append(ids, row.ID)
	}
	for _, tt := range []struct {
		name, query string
		scopes      []string
		want        []string
	}{
		{"full text union", "海棠计划", []string{"global", "task:atlas"}, []string{ids[0], ids[1]}},
		{"two character fallback", "海棠", []string{"task:atlas"}, []string{ids[1]}},
		{"task family", "", []string{"task:"}, []string{ids[1], ids[2]}},
		{"unrepresented scope", "atlas", []string{"task:unrepresented"}, []string{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := m.Search(t.Context(), corememory.SearchRequest{Query: tt.query, Scopes: tt.scopes})
			slices.Sort(tt.want)
			if err != nil || !slices.Equal(contractIDs(got.Items), tt.want) {
				t.Fatalf("ids %v, want %v, err %v", contractIDs(got.Items), tt.want, err)
			}
			for _, item := range got.Items {
				if item.Score == nil || item.Score.Total <= 0 {
					t.Errorf("missing score for %s", item.ID)
				}
			}
		})
	}
	for i, scope := range []string{"task:atlas", "domain:team"} {
		items, err := m.Items(t.Context(), corememory.ItemFilter{Scope: scope})
		if err != nil || len(items) != 1 || (i == 0 && items[0].Strength < 1) || (i == 1 && items[0].Strength != 0) {
			t.Errorf("usage after search for %s: %+v, err %v", scope, items, err)
		}
	}
}

// Covers: AC-MEM-001-01, AC-MEM-003-01
func TestIntegrationMemoryPreferenceHistoryAndRetraction(t *testing.T) {
	m := newTestMemory(t)
	c := corememory.Candidate{Kind: "preference", Scope: "domain:drinks", Key: "drink", Content: "喜欢喝咖啡", Refs: []string{"msg-1"}, Confidence: .6, Importance: 2}
	first := contractSubmit(t, m, c, "accepted")
	c.Confidence = .9
	c.Importance = 9
	dup := contractSubmit(t, m, c, "merged")
	if dup.ID != first.ID || dup.Version != 2 || dup.Confidence != .9 || dup.Importance != 9 {
		t.Fatalf("duplicate changed identity or lost evidence: %+v", dup)
	}
	c.Mode = "replace"
	c.Content = "喜欢喝茶"
	c.Refs = []string{"msg-2"}
	replaced := contractSubmit(t, m, c, "merged")
	if replaced.ID != first.ID || replaced.Version != 3 || replaced.Content != c.Content {
		t.Fatalf("preference replacement %+v", replaced)
	}
	detail := contractGet(t, m, "/api/memory/items/"+first.ID)
	history := contractRows(t, detail, "history")
	if len(history) != 2 || history[0]["version"] != float64(1) || history[1]["version"] != float64(2) || history[1]["content"] != first.Content {
		t.Fatalf("version history: %v", history)
	}
	contractSubmit(t, m, corememory.Candidate{Scope: c.Scope, Mode: "retract", TargetID: first.ID}, "retracted")
	visible, err := m.Items(t.Context(), corememory.ItemFilter{Scope: c.Scope})
	if err != nil || len(visible) != 0 {
		t.Fatalf("active after retract: %+v, %v", visible, err)
	}
	items, err := m.Items(t.Context(), corememory.ItemFilter{Scope: c.Scope, Status: "all"})
	if err != nil || len(items) != 1 || items[0].Status != "retracted" || items[0].Version != 4 {
		t.Fatalf("audit after retract: %+v, %v", items, err)
	}
	contractSubmit(t, m, corememory.Candidate{Mode: "retract", TargetID: "absent-id"}, "ignored")
}

// Covers: AC-MEM-003-01, AC-MEM-003-02
func TestIntegrationMemoryDisputedPairAgreesAcrossReaders(t *testing.T) {
	m := newTestMemory(t)
	c := corememory.Candidate{Kind: "preference", Scope: "domain:drinks", Key: "drink", Content: "喜欢喝咖啡"}
	a := contractSubmit(t, m, c, "accepted")
	c.Content = "不喜欢喝咖啡"
	b := contractSubmit(t, m, c, "disputed")
	pairs, err := m.Conflicts(t.Context())
	if err != nil || len(pairs) != 1 {
		t.Fatalf("conflicts %+v %v", pairs, err)
	}
	pair := pairs[0]
	want := []string{a.ID, b.ID}
	slices.Sort(want)
	if !slices.Equal(contractIDs(pair.Items), want) || !pair.Deferred || pair.AskCount != 0 || pair.Status != "disputed" {
		t.Fatalf("pair: %+v", pair)
	}
	for _, item := range pair.Items {
		if item.Status != "disputed" {
			t.Fatalf("legacy status %s: %s", item.ID, item.Status)
		}
	}
	for _, id := range want {
		got := contractGet(t, m, "/api/memory/items/"+id)
		if got["item"].(map[string]any)["status"] != "disputed" {
			t.Errorf("detail %s still active", id)
		}
	}
	got := contractGet(t, m, "/api/memory/items?type=norm&scope=domain:drinks")
	if rows := contractRows(t, got, "items"); len(rows) != 0 {
		t.Errorf("normal list included disputed memories: %+v", rows)
	}
}

// Covers: AC-MEM-001-02, AC-MEM-003-02
func TestIntegrationMemoryInvalidCandidatesLeaveStoreEmpty(t *testing.T) {
	m := newTestMemory(t)
	for _, c := range []corememory.Candidate{{Content: "   "}, {Content: "valid content", Scope: "domain:"}, {Mode: "typo", Content: "valid content"}, {Content: strings.Repeat("记", 2001)}, {Assertion: "opinion", Content: "熟桂花香味最适合秋茶"}} {
		if _, err := m.Submit(t.Context(), c); err == nil {
			t.Errorf("accepted invalid candidate, mode=%q, scope=%q, assertion=%q, chars=%d", c.Mode, c.Scope, c.Assertion, len([]rune(c.Content)))
		}
	}
	for _, table := range []string{"memory_items", "memories", "memory_candidates"} {
		var count int
		if err := m.store.QueryRow(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&count); err != nil || count != 0 {
			t.Errorf("%s has %d rows, err %v", table, count, err)
		}
	}
}

// Covers: AC-MEM-001-01, AC-MEM-003-01
func TestIntegrationMemoryConfirmedFactSupersedesInferredFact(t *testing.T) {
	m := newTestMemory(t)
	c := corememory.Candidate{Key: "opening", Scope: "domain:branch", Content: "营业始于 8 时", Authority: "inferred"}
	old := contractSubmit(t, m, c, "accepted")
	c.Content = "营业始于 9 时"
	c.Authority = "user_confirmed"
	current := contractSubmit(t, m, c, "accepted")
	if old.ID == current.ID {
		t.Fatal("authority replacement erased original identity")
	}
	all, err := m.Items(t.Context(), corememory.ItemFilter{Status: "all", Scope: c.Scope})
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, item := range all {
		states[item.ID] = item.Status
	}
	if !reflect.DeepEqual(states, map[string]string{old.ID: "retracted", current.ID: "active"}) {
		t.Fatalf("legacy projection %v", states)
	}
	rows := contractRows(t, contractGet(t, m, "/api/memory/items?type=semantic&scope=domain:branch"), "items")
	if len(rows) != 1 || rows[0]["id"] != current.ID {
		t.Fatalf("active v3 projection %v", rows)
	}
}

// Covers: AC-MEM-001-02, AC-MEM-006-02
func TestIntegrationMemoryCandidateFailureRollsBackAllIndexes(t *testing.T) {
	m, db := newTestMemoryWithDB(t)
	ctx := t.Context()
	setTrigger := func(query string) error {
		return db.Write(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, query); return err })
	}
	err := setTrigger(`CREATE TRIGGER reject_memory_projection BEFORE INSERT ON memories BEGIN SELECT RAISE(ABORT, 'projection unavailable'); END`)
	if err != nil {
		t.Fatal(err)
	}
	c := corememory.Candidate{Scope: "task:manifest", Content: "会议登记真实人数", Refs: []string{"msg-rol"}}
	if _, err = m.Submit(ctx, c); err == nil {
		t.Fatal("candidate committed while its projection was unavailable")
	}
	for _, table := range []string{"memories", "memory_items", "memory_fts", "memory_fts_v3", "memory_candidates", "canonical_units"} {
		var count int
		if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM "+table).Scan(&count); err != nil || count != 0 {
			t.Errorf("after rejection %s count=%d, err %v", table, count, err)
		}
	}
	if err = setTrigger("DROP TRIGGER reject_memory_projection"); err != nil {
		t.Fatal(err)
	}
	item := contractSubmit(t, m, c, "accepted")
	rows, err := m.Search(ctx, corememory.SearchRequest{Scopes: []string{c.Scope}, Query: "真实人数"})
	if err != nil || len(rows.Items) != 1 || rows.Items[0].ID != item.ID {
		t.Fatalf("retry didn't restore searchable item %+v, %v", rows, err)
	}
}

// Covers: AC-MEM-001-01, AC-MEM-003-01
func TestUnitMemoryCandidateIdentityAndAuthority(t *testing.T) {
	if !(authorityRank(corememory.AuthorityUserConfirmed) > authorityRank(corememory.AuthoritySystemVerified) && authorityRank(corememory.AuthoritySystemVerified) > authorityRank(corememory.AuthorityInferred)) {
		t.Fatal("authority hierarchy changed")
	}
	original := corememory.Candidate{Mode: " REPLACE ", Kind: " fact ", Scope: " domain:places ", Key: " hours ", Content: " 开放时间 ", Refs: []string{"event-one"}}
	c := normalizeCandidate(original)
	if c.Mode != "replace" || c.Scope != "domain:places" || c.Key != "hours" || c.Content != "开放时间" {
		t.Fatalf("normalized candidate: %+v", c)
	}
	c.Refs[0] = "event-two"
	if original.Refs[0] != "event-one" {
		t.Fatal("normalizing a candidate mutated original provenance")
	}
	a := newItem(c, 42)
	b := newItem(c, 42)
	if a.ID == "" || a.ID == b.ID || a.Scope != c.Scope || a.Content != c.Content || a.Version != 1 || a.Status != "active" || a.CreatedAt != 42 || a.UpdatedAt != 42 {
		t.Fatalf("new item identity/lifecycle: %+v vs %+v", a, b)
	}
	canonical := canonicalIDFor(a.Content, a.Refs)
	if canonical != canonicalIDFor(a.Content, a.Refs) || canonical == canonicalIDFor(a.Content, original.Refs) || contentHash(a.Content) == contentHash("改变的开放时间") {
		t.Fatal("content and canonical source identity diverged")
	}
}

// Covers: AC-MEM-001-02, AC-MEM-006-02
func TestIntegrationMemoryDerivedWriteFailureLeavesNoCandidate(t *testing.T) {
	for _, failure := range []struct{ name, statement string }{
		{"search index", "DROP TABLE memory_fts_v3"},
		{"entity link", `CREATE TRIGGER unavailable BEFORE INSERT ON memory_entities BEGIN SELECT RAISE(ABORT, 'entity link unavailable'); END`},
		{"source link", `CREATE TRIGGER unavailable BEFORE INSERT ON pyramid_sources BEGIN SELECT RAISE(ABORT, 'pyramid source unavailable'); END`},
	} {
		t.Run(failure.name, func(t *testing.T) {
			m, db := newTestMemoryWithDB(t)
			ctx := t.Context()
			if err := db.Write(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, failure.statement); return err }); err != nil {
				t.Fatal(err)
			}
			if got, err := m.Submit(ctx, corememory.Candidate{Content: "馆藏来源已核对"}); err == nil || got.Item.ID != "" {
				t.Fatalf("failed %s write returned %+v, %v", failure.name, got, err)
			}
			for _, table := range []string{"memory_items", "memories", "canonical_units", "memory_candidates"} {
				var n int
				if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil || n != 0 {
					t.Fatalf("%s has %d rows, err %v", table, n, err)
				}
			}
		})
	}
}
