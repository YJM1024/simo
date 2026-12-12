package sessions

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestIntegrationP1PublishedOverviewReopensLegacyListsAndRefreshesFromTheSession(t *testing.T) {
	home := t.TempDir()
	app := i95OpenSessions(t, home)
	session := app.create(t, "main", "月度凭证", false)
	path := "/api/sessions/" + session.ID + "/overview"
	read := func(site *i95SessionApp, method, suffix string) Overview {
		t.Helper()
		var reply struct {
			OK       bool
			Overview Overview
		}
		site.request(t, method, path+suffix, "", http.StatusOK, &reply)
		if !reply.OK {
			t.Fatalf("overview not available through its public route: %+v", reply)
		}
		return reply.Overview
	}
	first := read(app, http.MethodGet, "")
	if first.Version != 0 || first.Completed == nil || first.Pending == nil || first.Constraints == nil || first.Timeline == nil {
		t.Fatalf("first read did not return a complete empty overview: %+v", first)
	}
	app.exec(t, `INSERT INTO session_overviews(session_id,goal,constraints,current,completed,pending,notes,timeline,version,updated_at)
		VALUES(?, '旧版目标','暂不对外；等待原件','保留验收记录','[]','','旧说明','[]',13,42)`, session.ID)
	app.server.Close()
	app.journal.Close()
	if err := app.db.Close(); err != nil {
		t.Fatal(err)
	}
	app = i95OpenSessions(t, home)
	legacy := read(app, http.MethodGet, "")
	if legacy.Goal != "旧版目标" || legacy.Notes != "旧说明" || legacy.Version != 13 || legacy.UpdatedAt != 42 ||
		!reflect.DeepEqual(legacy.Completed, []string{}) || !reflect.DeepEqual(legacy.Pending, []string{}) ||
		!reflect.DeepEqual(legacy.Constraints, []string{"暂不对外", "等待原件"}) || !reflect.DeepEqual(legacy.Timeline, []TimelineItem{}) {
		t.Fatalf("legacy empty lists or original constraints were lost or silently refreshed: %+v", legacy)
	}
	app.exec(t, "UPDATE sessions SET title='' WHERE id=?", session.ID)
	fresh := read(app, http.MethodPost, "/refresh")
	if fresh.Version != 14 || !strings.Contains(fresh.Goal, "当前会话") || fresh.UpdatedAt <= legacy.UpdatedAt ||
		!reflect.DeepEqual(fresh, read(app, http.MethodGet, "")) {
		t.Fatalf("refresh did not replace the cache from the same real session: %+v", fresh)
	}
	app.request(t, http.MethodPost, "/api/actions/session.overview.refresh", `{"sessionId":"missing-overview-owner","id":"missing-overview-owner"}`, http.StatusNotFound, nil)
	var count int
	if err := app.db.QueryRow(t.Context(), "SELECT COUNT(*) FROM session_overviews WHERE session_id=?", session.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("refresh duplicated or lost the session overview: %d / %v", count, err)
	}
}
