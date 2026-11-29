package tasks

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const sol30DeliveryCount = "SELECT COUNT.*FROM task_artifacts a.*WHERE a.delivery_kind = 'user_delivery'"
const sol30DeliveryPage = "LEFT JOIN sessions s ON s.id = CASE .*WHERE a.delivery_kind = 'user_delivery'.*ORDER BY a.created_at DESC, a.id DESC LIMIT . OFFSET ."

type sol30DeliveryResponse struct {
	OK                   bool
	Code                 string
	Error                json.RawMessage
	Deliverables         []userDeliverable
	Total, Limit, Offset int
	HasMore              bool
}

func TestUnitGlobalDeliverablesReturnOwnedFilesAndOverallTotal(t *testing.T) {
	u := taskUnitFixture(t)
	u.mock.ExpectQuery(sol30DeliveryCount).WithoutArgs().WillReturnRows(unitRows("count", []driver.Value{5}))
	u.mock.ExpectQuery(sol30DeliveryPage).WithArgs(2, 1).
		WillReturnRows(unitRows("id name mime size created session title kind",
			[]driver.Value{"current", "月报.pdf", "application/pdf", 512, 38, "owner", "月结", "user_delivery"},
			[]driver.Value{"child", "盘点.csv", "text/csv", 60, 32, "child-session", "盘点", "user_delivery"}))

	got := sol30HTTP[sol30DeliveryResponse](t, u.Module, "GET", "/api/deliverables?limit=%202%20&offset=1", "", 200)
	if !got.OK || !got.HasMore || got.Total != 5 || got.Limit != 2 || got.Offset != 1 || len(got.Deliverables) != 2 {
		t.Fatalf("deliverables page = %+v", got)
	}
	want := []userDeliverable{
		{ID: "current", Name: "月报.pdf", Mime: "application/pdf", Size: 512, CreatedAt: 38, SessionID: "owner", SessionTitle: "月结",
			PreviewURL: "/api/artifacts/current/content", DownloadURL: "/api/artifacts/current/content?download=1", UserDelivery: true, DeliveryKind: "user_delivery"},
		{ID: "child", Name: "盘点.csv", Mime: "text/csv", Size: 60, CreatedAt: 32, SessionID: "child-session", SessionTitle: "盘点",
			PreviewURL: "/api/artifacts/child/content", DownloadURL: "/api/artifacts/child/content?download=1", UserDelivery: true, DeliveryKind: "user_delivery"},
	}
	for i, item := range got.Deliverables {
		if item != want[i] {
			t.Errorf("deliverable = %+v, want %+v", item, want[i])
		}
	}
	u.quiet(t)
}

func TestUnitGlobalDeliverablesValidatePaginationBeforeReading(t *testing.T) {
	for _, tc := range []struct{ query, code, message string }{
		{"sessionId=owner", "invalid_argument", "未知参数: sessionId"},
		{"limit=zero", "invalid_limit", "limit 范围 1-100"},
		{"limit=0", "invalid_limit", "limit 范围 1-100"},
		{"limit=101", "invalid_limit", "limit 范围 1-100"},
		{"offset=bad", "invalid_offset", "offset 必须是 >=0 的整数"},
		{"offset=-1", "invalid_offset", "offset 必须是 >=0 的整数"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			u := taskUnitFixture(t)
			got := sol30HTTP[sol30DeliveryResponse](t, u.Module, "GET", "/api/deliverables?"+tc.query, "", 400)
			var detail struct{ Code, Message string }
			if err := json.Unmarshal(got.Error, &detail); err != nil || got.OK ||
				detail.Code != tc.code || detail.Message != tc.message || got.Deliverables != nil {
				t.Fatalf("validation response = %+v, error = %s", got, got.Error)
			}
			u.quiet(t)
		})
	}
}

func TestUnitGlobalDeliverablesDistinguishEmptyPageAndUnreadableResults(t *testing.T) {
	for _, tc := range []string{"empty", "count", "page", "bad row", "interrupted rows"} {
		t.Run(tc, func(t *testing.T) {
			u := taskUnitFixture(t)
			count := u.mock.ExpectQuery(sol30DeliveryCount).WithoutArgs()
			fault := errors.New("inaccessible results")
			if tc == "count" {
				count.WillReturnError(fault)
			} else {
				count.WillReturnRows(unitRows("count", []driver.Value{2}))
				page := u.mock.ExpectQuery(sol30DeliveryPage).WithArgs(20, 2)
				switch tc {
				case "page":
					page.WillReturnError(fault)
				case "bad row":
					page.WillReturnRows(unitRows("id name mime size created session title kind",
						[]driver.Value{"bad", "坏的记录", "text/plain", "non-numeric", 1, "owner", "会话", "user_delivery"}))
				case "interrupted rows":
					page.WillReturnRows(unitRows("id name mime size created session title kind",
						[]driver.Value{"partial", "部分结果", "text/plain", 2, 1, "owner", "会话", "user_delivery"}).RowError(0, fault))
				default:
					page.WillReturnRows(unitRows("id name mime size created session title kind"))
				}
			}
			status := 500
			if tc == "empty" {
				status = 200
			}
			got := sol30HTTP[sol30DeliveryResponse](t, u.Module, "GET", "/api/deliverables?offset=2", "", status)
			if tc == "empty" {
				if !got.OK || got.Deliverables == nil || len(got.Deliverables) != 0 || got.HasMore ||
					got.Total != 2 || got.Offset != 2 || got.Limit != 20 {
					t.Fatalf("empty page = %+v", got)
				}
			} else if got.OK || got.Code != "internal" || !strings.Contains(string(got.Error), "读取交付物失败") || got.Deliverables != nil {
				t.Fatalf("unreadable page = %+v", got)
			}
			u.quiet(t)
		})
	}
}

func TestUnitGlobalDeliverableServiceNormalizesBoundsForNonHTTPCallers(t *testing.T) {
	for _, tc := range []struct{ limit, offset, wantLimit, wantOffset int }{
		{0, -1, 20, 0}, {101, 2, 100, 2},
	} {
		u := taskUnitFixture(t)
		u.mock.ExpectQuery(sol30DeliveryCount).WithoutArgs().WillReturnRows(unitRows("count", []driver.Value{0}))
		u.mock.ExpectQuery(sol30DeliveryPage).WithArgs(tc.wantLimit, tc.wantOffset).
			WillReturnRows(unitRows("id name mime size created session title kind"))
		items, total, err := u.ListUserDeliverables(u.ctx, tc.limit, tc.offset)
		if err != nil || items == nil || len(items) != 0 || total != 0 {
			t.Fatalf("normalized list = %v, total = %d, err = %v", items, total, err)
		}
		u.quiet(t)
	}
}
