package chat

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitViewReadActionsKeepTheRequestedPageAndRejectBadVersions(t *testing.T) {
	f := unitLoop(t)
	const id = "view-my-page"
	const read = "SELECT schema_json,created_at,created_by,reason,base_version"
	for _, invalid := range []map[string]any{{}, {"pageId": id, "version": -1}, {"pageId": id, "version": 1.2}} {
		if _, err := f.m.executeAction(t.Context(), "owner", "ui.view.version", invalid); err == nil {
			t.Fatalf("accepted invalid version: %v", invalid)
		}
	}
	execute := func(name string) map[string]any {
		t.Helper()
		raw, err := f.m.executeAction(t.Context(), "owner", name, map[string]any{"pageId": id, "version": 1})
		if err != nil {
			t.Fatal(err)
		}
		return raw.(map[string]any)
	}
	f.sql.ExpectQuery("SELECT id,title,current_version,status,created_at,updated_at").WithArgs("owner").WillReturnRows(slotMetricRows("id title version status created updated").AddRow(id, "test", 2, "active", 12, 15))
	if list := execute("ui.list_views"); list["total"] != 1 {
		t.Fatal(list)
	}
	sol30ViewRow(t, f, id, "owner", "active", 2, workbenchSchema())
	f.sql.ExpectQuery("SELECT version,created_by,created_at,base_version,reason,schema_hash").WithArgs(id).WillReturnRows(slotMetricRows("v by at base reason hash").AddRow(2, "owner", 15, 1, "update", "abc"))
	if list := execute("ui.view.versions"); list["total"] != 1 {
		t.Fatal(list)
	}
	sol30ViewRow(t, f, id, "owner", "active", 2, workbenchSchema())
	f.sql.ExpectQuery(read).WithArgs(id, 1).WillReturnRows(slotMetricRows("schema created by reason base").AddRow(`{"title":"original"}`, 12, "owner", "create", 0))
	if got := execute("ui.view.version"); got["version"] != 1 || got["schema"].(map[string]any)["title"] != "original" {
		t.Fatal(got)
	}
}

func TestUnitActionMetricsHideForeignRowsAndKeepStableTieOrder(t *testing.T) {
	f := unitLoop(t)
	now := time.Now().UnixMilli() - 1
	for _, session := range []string{"owner", ""} {
		q := func(query string) *sqlmock.ExpectedQuery {
			return slotMetricQuery(f, query, sqlmock.AnyArg(), sqlmock.AnyArg())
		}
		q(slotTurnMetrics).WillReturnRows(slotMetricRows("status started ttft elapsed prompt completion reasoning total model source session reply").
			AddRow("done", now, 1, 2, 1, 2, 0, 3, "peer-model", "live", "peer", "peer-reply"))
		q(slotUsageEvents).WillReturnRows(slotMetricRows("at payload").
			AddRow(now, `{"sessionId":"owner","usage":{"totalTokens":2,"model":"allowed"}}`).
			AddRow(now, `{"sessionId":"peer","usage":{"totalTokens":20,"model":"peer-model"}}`))
		q(slotMessageMetrics).WillReturnRows(slotMetricRows("session role at").AddRow("peer", "user", now))
		q(slotTaskMetrics).WillReturnRows(slotMetricRows("id session status attempt at updated").AddRow("foreign", "peer", "done", 1, now, now))
		slotMetricQuery(f, slotSessionMetrics).WillReturnRows(slotMetricRows("id title archived created").AddRow("owner", "Allowed", 0, now).AddRow("peer", "Private", 0, now))
		result, err := f.m.executeAction(t.Context(), session, "system.metrics", map[string]any{"window": "7d", "timezone": "UTC"})
		if err != nil {
			t.Fatal(err)
		}
		data := result.(metricsPayload)
		raw, _ := json.Marshal(result)
		if strings.Contains(string(raw), "Private") || strings.Contains(string(raw), "peer-model") || data.Totals.Tasks != 0 || data.Totals.Messages != 0 || data.Totals.Turns != 0 || (session == "owner" && data.Totals.TotalTokens != 2) {
			t.Fatalf("out-of-scope data: %+v", data)
		}
	}
	slotMetricQuery(f, slotTurnMetrics, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnError(errors.New("private detail"))
	if _, err := f.m.executeAction(t.Context(), "owner", "system.metrics", nil); err == nil || strings.Contains(err.Error(), "private detail") {
		t.Fatalf("wrong error: %v", err)
	}
	tables := buildMetricsTables(nil, []tokenSample{{model: "z", sessionID: "z", total: 3}, {model: "a", sessionID: "a", total: 3}}, map[string]*metricsMessageRow{"z": {SessionID: "z", Total: 1}, "a": {SessionID: "a", Total: 1}}, nil, []metricTaskRow{{sessionID: "z"}, {sessionID: "a"}}, 0)
	if tables.TokensByModel[0].Model != "a" || tables.TokensBySession[0].SessionID != "a" || tables.TasksBySession[0].SessionID != "a" || tables.MessagesBySession[0].SessionID != "a" {
		t.Fatal(tables)
	}
}
