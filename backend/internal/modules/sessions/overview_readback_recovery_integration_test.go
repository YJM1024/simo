package sessions

import (
	"context"
	"database/sql"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

type overviewReadbackFault struct {
	sessionStore
	armed  atomic.Bool
	faults atomic.Int32
}

func (s *overviewReadbackFault) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "FROM session_overviews WHERE session_id = ?") && s.armed.CompareAndSwap(true, false) {
		s.faults.Add(1)
		// Fail this read on the same SQLite connection. Leave the just-committed cache intact.
		return s.sessionStore.QueryRow(ctx, "SELECT * FROM missing_overview_reader")
	}
	return s.sessionStore.QueryRow(ctx, query, args...)
}

func TestIntegrationP1PublicOverviewSurvivesInitialReadbackFailure(t *testing.T) {
	home := t.TempDir()
	app := i95OpenSessions(t, home)
	fault := &overviewReadbackFault{sessionStore: app.session.store}
	app.session.store = fault
	owner := app.create(t, "main", "月报校对", false)
	unrelated := app.create(t, "main", "无关归档", false)
	path := "/api/sessions/" + owner.ID + "/overview"
	read := func(site *i95SessionApp, method, endpoint string) Overview {
		t.Helper()
		var receipt struct {
			OK       bool
			Overview Overview
		}
		site.request(t, method, endpoint, "", http.StatusOK, &receipt)
		if !receipt.OK {
			t.Fatalf("overview request did not produce a usable receipt: %+v", receipt)
		}
		return receipt.Overview
	}
	fault.armed.Store(true)
	published := read(app, http.MethodPost, path+"/refresh")
	if fault.faults.Load() != 1 || published.Version != 1 || published.UpdatedAt == 0 || !strings.Contains(published.Goal, owner.Title) ||
		len(published.Timeline) != 1 || published.Timeline[0].At != owner.CreatedAt {
		t.Fatalf("readback failure lost the first committed overview or its owning session: %+v, failures=%d", published, fault.faults.Load())
	}
	if fromCache := read(app, http.MethodGet, path); !reflect.DeepEqual(fromCache, published) {
		t.Fatalf("the recovered read returned a different version or contents: %+v", fromCache)
	}
	app.server.Close()
	app.journal.Close()
	if err := app.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := i95OpenSessions(t, home)
	if afterRestart := read(reopened, http.MethodGet, path); !reflect.DeepEqual(afterRestart, published) {
		t.Fatalf("SQLite restart lost the receipt returned while readback was unavailable: %+v", afterRestart)
	}
	if unrelatedOverview := read(reopened, http.MethodGet, "/api/sessions/"+unrelated.ID+"/overview"); unrelatedOverview.Goal != "" || unrelatedOverview.Version != 0 {
		t.Fatalf("an unrelated session inherited the published contents: %+v", unrelatedOverview)
	}
}
