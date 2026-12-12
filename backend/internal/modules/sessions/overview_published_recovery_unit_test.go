package sessions

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestUnitP1PublishedOverviewUsesEmptyArraysAndPreservesLegacyText(t *testing.T) {
	persisted := Overview{
		Notes:     "旧版验收备注",
		Completed: decodeList("[]", 11),
		Pending:   decodeList("", 11),
		Timeline:  decodeTimeline("[]", 11),
		Version:   4,
	}
	normalized := normalizeOverview(persisted)
	var wire struct {
		Completed, Pending, Constraints []string
		Timeline                        []TimelineItem
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(wire.Completed, []string{}) || !reflect.DeepEqual(wire.Pending, []string{}) ||
		!reflect.DeepEqual(wire.Constraints, []string{}) || !reflect.DeepEqual(wire.Timeline, []TimelineItem{}) ||
		normalized.Notes != persisted.Notes || normalized.Version != persisted.Version {
		t.Fatalf("normalization lost legacy metadata or substituted null for an empty list: %s", raw)
	}
	if list, timeline := encodeList(nil), encodeTimeline(nil); list != "[]" || timeline != "[]" {
		t.Fatalf("legacy nil arrays would persist missing values: %s / %s", list, timeline)
	}
	if text := decodeList("null", 11); !reflect.DeepEqual(text, []string{"null"}) {
		t.Fatalf("an original plaintext entry was mistaken for a typed empty list: %v", text)
	}
}

func TestUnitP1PublishedOverviewCompactsALegacyEntryWithoutDroppingItsText(t *testing.T) {
	raw := "，" + strings.Repeat("凭证验收", 32)
	got := normalizeOverview(Overview{Timeline: []TimelineItem{{At: 17, Text: raw}}})
	if len(got.Timeline) != 1 || got.Timeline[0].At != 17 || !strings.Contains(got.Timeline[0].Text, "凭证验收") ||
		!strings.HasSuffix(got.Timeline[0].Text, "。") || utf8.RuneCountInString(got.Timeline[0].Text) != overviewMaxTimeRunes {
		t.Fatalf("legacy punctuation removed the meaningful timeline observation: %+v", got.Timeline)
	}
}
