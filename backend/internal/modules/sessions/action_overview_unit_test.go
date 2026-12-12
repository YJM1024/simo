package sessions

import (
	"errors"
	"testing"

	coresession "simo/internal/core/session"
)

func TestUnitOverviewActionRetainsTheExistingSnapshotAndRejectsMissingSessions(t *testing.T) {
	f := newSessionUnit(t, Options{})
	_, child := rootAndChild()
	f.find(child.ID, child)
	f.readOverview(child.ID, Overview{Goal: "复核现有凭证", Version: 2, UpdatedAt: 80})
	read, err := f.OverviewForAction(t.Context(), child.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if current := read.(Overview); current.Version != 2 || current.Goal != "复核现有凭证" || current.UpdatedAt != 80 {
		t.Fatalf("action did not share the persisted overview: %+v", current)
	}
	for _, refresh := range []bool{false, true} {
		f.find("missing")
		if _, err := f.OverviewForAction(t.Context(), "missing", refresh); !errors.Is(err, coresession.ErrNotFound) {
			t.Fatalf("missing session was not reported by the action; refresh=%t: %v", refresh, err)
		}
	}
}
