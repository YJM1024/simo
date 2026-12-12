package tasks

import (
	"database/sql/driver"
	"errors"
	"testing"
)

func TestUnitActionDeliverablesRequiresOperatorForGlobalScope(t *testing.T) {
	u := taskUnitFixture(t)
	_, err := u.ActionDeliverables(u.ctx, "", "", 20, 0, false)
	var convErr *ConvError
	if !errors.As(err, &convErr) || convErr.Status != 403 || convErr.Code != "forbidden" {
		t.Fatalf("untrusted global scope error = %#v", err)
	}
	u.quiet(t)
}

func TestUnitActionDeliverablesReturnsOperatorPageAndValidatesBounds(t *testing.T) {
	u := taskUnitFixture(t)
	u.mock.ExpectQuery(sol30DeliveryCount).WithoutArgs().WillReturnRows(unitRows("count", []driver.Value{2}))
	u.mock.ExpectQuery(sol30DeliveryPage).WithArgs(1, 1).WillReturnRows(unitRows("id name mime size created session title kind",
		[]driver.Value{"deliverable-b", "Report.pdf", "application/pdf", 48, 20, "session-a", "Review", "user_delivery"}))
	result, err := u.ActionDeliverables(u.ctx, "", "", 1, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	page := result.(map[string]any)
	items := page["deliverables"].([]userDeliverable)
	if page["ok"] != true || page["total"] != 2 || page["limit"] != 1 || page["offset"] != 1 || page["hasMore"] != false ||
		len(items) != 1 || items[0].ID != "deliverable-b" || items[0].SessionID != "session-a" || items[0].DownloadURL != "/api/artifacts/deliverable-b/content?download=1" {
		t.Fatalf("operator page = %#v", page)
	}
	for _, tc := range []struct{ limit, offset int }{{101, 0}, {1, -1}} {
		_, err := u.ActionDeliverables(u.ctx, "", "", tc.limit, tc.offset, true)
		var convErr *ConvError
		if !errors.As(err, &convErr) || convErr.Status != 400 {
			t.Errorf("bounds (%d,%d) error = %#v", tc.limit, tc.offset, err)
		}
	}
	u.quiet(t)
}
