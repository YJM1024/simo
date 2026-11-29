package tokenmeter

import (
	"sync"
	"testing"
)

type sol30UsageSource struct {
	usage     ProviderUsage
	available bool
	calls     int
}

func (s *sol30UsageSource) LastUsage() (ProviderUsage, bool) {
	s.calls++
	return s.usage, s.available
}

func TestUnitTokenEstimateUsesAsciiBatchesAndUnicodeCharacters(t *testing.T) {
	for _, tc := range []struct {
		text string
		want int64
	}{
		{"", 0}, {"a", 1}, {"abcd", 1}, {"abcde", 2}, {"账目", 2}, {"账目 abc😀", 4},
	} {
		if got := Estimate(tc.text); got != tc.want {
			t.Errorf("Estimate(%q) = %d, want %d", tc.text, got, tc.want)
		}
	}
}

func TestUnitTokenMeterUsesProviderUsageWithoutDoubleSettlement(t *testing.T) {
	m := New()
	provider := &sol30UsageSource{
		available: true,
		usage:     ProviderUsage{InputTokens: 20, OutputTokens: 8, CachedInputTokens: 17, ReasoningTokens: 3, Model: "test-model"},
	}
	want := Usage{PromptTokens: 20, CompletionTokens: 8, ReasoningTokens: 3, TotalTokens: 28, Model: "test-model"}
	got := m.Resolve(provider, "long input for fallback", "long completion for fallback")
	if got != want || provider.calls != 1 || m.Calls() != 0 {
		t.Fatalf("resolution = %+v, provider calls = %d, settled = %d", got, provider.calls, m.Calls())
	}
	m.RecordProvider("reviewer", got)
	m.RecordProvider("reviewer", Usage{PromptTokens: 5, CompletionTokens: 1, TotalTokens: 6})
	m.RecordProvider("", Usage{PromptTokens: 3, CompletionTokens: 4, ReasoningTokens: 2, TotalTokens: 7, Model: "other"})
	report := m.Report()
	if report.Calls != 3 || report.Total != (Usage{PromptTokens: 28, CompletionTokens: 13, ReasoningTokens: 5, TotalTokens: 41}) ||
		report.ByRole["reviewer"] != (Usage{PromptTokens: 25, CompletionTokens: 9, ReasoningTokens: 3, TotalTokens: 34, Model: "test-model"}) ||
		report.ByRole["unknown"] != (Usage{PromptTokens: 3, CompletionTokens: 4, ReasoningTokens: 2, TotalTokens: 7, Model: "other"}) ||
		m.Snapshot() != report.Total {
		t.Fatalf("report = %+v", report)
	}
	delete(report.ByRole, "reviewer")
	report.ByRole["unknown"] = Usage{}
	if kept := m.Report(); len(kept.ByRole) != 2 || kept.ByRole["reviewer"].TotalTokens != 34 || kept.ByRole["unknown"].TotalTokens != 7 {
		t.Fatalf("report exposed the meter's role map: %+v", kept)
	}
}

func TestUnitTokenMeterEstimatesWhenUsageIsUnavailableAndCountsConcurrentSettlements(t *testing.T) {
	m := New()
	missing := &sol30UsageSource{usage: ProviderUsage{InputTokens: 999}}
	want := Usage{PromptTokens: 2, CompletionTokens: 2, TotalTokens: 4, Estimated: true}
	if got := m.Resolve(missing, "abcde", "完成"); got != want || missing.calls != 1 || m.Calls() != 1 ||
		m.Snapshot() != want || len(m.Report().ByRole) != 0 {
		t.Fatalf("fallback = %+v, report = %+v", got, m.Report())
	}
	const count = 20
	var wg sync.WaitGroup
	for range count {
		wg.Go(func() { m.Resolve(nil, "abcd", "好") })
		wg.Go(func() {
			m.RecordProvider("worker", Usage{PromptTokens: 3, CompletionTokens: 4, ReasoningTokens: 1, TotalTokens: 7})
		})
	}
	wg.Wait()
	report := m.Report()
	if report.Calls != 2*count+1 || m.Calls() != report.Calls ||
		report.Total != (Usage{PromptTokens: 4*count + 2, CompletionTokens: 5*count + 2, ReasoningTokens: count, TotalTokens: 9*count + 4}) ||
		report.ByRole["worker"] != (Usage{PromptTokens: 3 * count, CompletionTokens: 4 * count, ReasoningTokens: count, TotalTokens: 7 * count}) ||
		m.Snapshot() != report.Total {
		t.Fatalf("concurrent total = %+v", report)
	}
}
