package sessions

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	coretask "simo/internal/core/task"
)

func TestIntegrationI95ProjectionArchivedOverviewRetainsLegacySnapshotUntilAutomaticRepairCommits(t *testing.T) {
	home := t.TempDir()
	service := i95OpenSessions(t, home)
	owner := service.create(t, "main", "北侧交付档案", false)
	other := service.create(t, "main", "南侧独立交付", false)
	base := "/api/sessions/" + owner.ID
	var submitted struct{ Tasks []coretask.Task }
	service.request(t, http.MethodPost, base+"/tasks", `{"mode":"plan","title":"已撤回的北侧报表","payload":"保留这张原任务作为历史"}`, http.StatusCreated, &submitted)
	if len(submitted.Tasks) != 1 {
		t.Fatalf("real historical task is missing: %+v", submitted)
	}
	id := submitted.Tasks[0].ID
	var ignored struct{ Tasks []coretask.Task }
	service.request(t, http.MethodPost, "/api/sessions/"+other.ID+"/tasks", `{"mode":"plan","title":"南侧资料绝不属于此处"}`, http.StatusCreated, &ignored)
	service.request(t, http.MethodPost, base+"/tasks/"+id+"/cancel", "", http.StatusOK, nil)
	service.request(t, http.MethodPost, base+"/archive", "", http.StatusOK, nil)

	// A legacy mixed-format cache still contains good observations. Its old
	// synthesized completion prose requires rebuilding from current history.
	const originalGoal = "上次归档前的确认目标"
	const originalPending = "等待接收纸质凭证"
	const completion = "已经完成「仍待核对的历史描述」"
	long := "，" + strings.Repeat("库存复核", 20)
	timeline, err := json.Marshal([]TimelineItem{{At: 24, Text: long}, {At: 12, Text: "已保存旧档案"}})
	if err != nil {
		t.Fatal(err)
	}
	service.exec(t, `INSERT INTO session_overviews(session_id,goal,constraints,current,completed,pending,notes,timeline,version,updated_at)
		VALUES(?,?,?,'等纸质记录',?,?,'历史注记',?,7,42)`, owner.ID, originalGoal, "暂不发布\r\n独立复核", completion, originalPending, string(timeline))
	service.exec(t, `CREATE TRIGGER no_archive_overview_repair BEFORE UPDATE ON session_overviews
		BEGIN SELECT RAISE(ABORT,'archived synopsis cannot be saved'); END`)
	read := func(app *i95SessionApp) Overview {
		t.Helper()
		var result struct {
			OK       bool
			Overview Overview
		}
		app.request(t, http.MethodGet, base+"/overview", "", http.StatusOK, &result)
		if !result.OK {
			t.Fatal("failed to read the archived conversation overview")
		}
		return result.Overview
	}
	fallback := read(service)
	if fallback.Version != 7 || fallback.UpdatedAt != 42 || fallback.Goal != originalGoal ||
		!reflect.DeepEqual(fallback.Pending, []string{originalPending + "。"}) ||
		!reflect.DeepEqual(fallback.Constraints, []string{"暂不发布", "独立复核"}) || len(fallback.Timeline) != 2 ||
		fallback.Timeline[0] != (TimelineItem{At: 12, Text: "已保存旧档案。"}) || fallback.Timeline[1].At != 24 ||
		!strings.Contains(fallback.Timeline[1].Text, "库存复核") || utf8.RuneCountInString(fallback.Timeline[1].Text) != 50 {
		t.Fatalf("automatic repair failure hid readable history or returned a new version: %+v", fallback)
	}
	service.request(t, http.MethodPost, base+"/overview/refresh", "", http.StatusInternalServerError, nil)
	var rawCompletion, rawTimeline string
	if err := service.db.QueryRow(t.Context(), "SELECT completed,timeline FROM session_overviews WHERE session_id=?", owner.ID).Scan(&rawCompletion, &rawTimeline); err != nil || rawCompletion != completion || rawTimeline != string(timeline) {
		t.Fatalf("unsuccessful repair rewrote the legacy record: completed=%q timeline=%q (%v)", rawCompletion, rawTimeline, err)
	}
	service.exec(t, "DROP TRIGGER no_archive_overview_repair")
	repaired := read(service)
	if repaired.Version != 8 || !strings.Contains(repaired.Goal, owner.Title) || !strings.Contains(repaired.Goal, "已经归档") ||
		len(repaired.Constraints) != 1 || !strings.Contains(repaired.Constraints[0], "只能查看") ||
		len(repaired.Completed) != 0 || len(repaired.Pending) != 1 || !strings.Contains(repaired.Pending[0], "北侧报表") ||
		len(repaired.Timeline) != 1 || !strings.Contains(repaired.Timeline[0].Text, "北侧报表") {
		t.Fatalf("archived cache did not rebuild from owned persisted work: %+v", repaired)
	}
	service.server.Close()
	service.journal.Close()
	if err := service.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := i95OpenSessions(t, home)
	if durable := read(reopened); !reflect.DeepEqual(repaired, durable) {
		t.Fatalf("reopening did not keep the committed archival view: %+v", durable)
	}
	var prior struct{ Task coretask.Task }
	reopened.request(t, http.MethodGet, base+"/tasks/"+id, "", http.StatusOK, &prior)
	if prior.Task.ID != id || prior.Task.SessionID != owner.ID || prior.Task.Status != coretask.StatusCancelled {
		t.Fatalf("cache repair changed the real archived task identity or state: %+v", prior)
	}
}
