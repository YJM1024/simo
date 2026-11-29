package agent

import (
	"slices"
	"testing"
)

func TestUnitCatalogToolListsAreIndependentAcrossListAndFind(t *testing.T) {
	before, ok := Find(DefaultID)
	if !ok || len(before.Tools) == 0 {
		t.Fatalf("default catalog entry = %+v, %v", before, ok)
	}
	want := slices.Clone(before.Tools)
	listed := List()
	entry := slices.IndexFunc(listed, func(info Info) bool { return info.ID == DefaultID })
	if entry < 0 {
		t.Fatal("default entry is absent from the catalog list")
	}
	listed[entry].Tools[0] = "caller changed list"
	found, ok := Find(DefaultID)
	if !ok || !slices.Equal(found.Tools, want) || !slices.Equal(before.Tools, want) {
		t.Fatalf("editing list changed other entries: prior %v fresh %v", before.Tools, found.Tools)
	}
	found.Tools[0] = "caller changed lookup"
	again, ok := Find(DefaultID)
	if !ok || !slices.Equal(again.Tools, want) || !slices.Equal(List()[entry].Tools, want) {
		t.Fatalf("editing a lookup changed catalog: %+v", again)
	}
}
