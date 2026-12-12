package main

import (
	"net/http"
	"testing"
)

func TestIntegrationCLINeverPolicyAuditsEveryRefusalWithoutSendingThePlan(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	t.Setenv("SIMO_BASE_URL", site.URL)
	const endpoint = "/api/actions/workflow.start/refusal?sessionId=main"
	set := func(policy string) {
		i95HTTP(t, site, http.MethodPost, "/api/permissions", map[string]string{"sessionId": "main", "approval": policy, "sandbox": "workspace-write"}, 200)
	}
	set("never")
	for range 2 {
		v := i95Command(t, "workflow", "start", "--plan", "Private notes", "--json")
		v.require(t, 4, "DENIED_NEVER")
		v.require(t, 4, "已记录拒绝审计")
	}
	i95HTTP(t, site, http.MethodGet, "/api/permissions?sessionId=main", nil, 200)
	i95HTTP(t, site, http.MethodPost, endpoint, map[string]string{"plan": "Private notes"}, 400)
	i95HTTP(t, site, http.MethodPost, endpoint+"&other=ignored", nil, 400)
	i95HTTP(t, site, http.MethodPost, "/api/actions/session.delete/refusal?sessionId=main", nil, 400)
	i95HTTP(t, site, http.MethodPost, "/api/actions/workflow.start/refusal?sessionId=gone", nil, 404)
	set("ask")
	i95HTTP(t, site, http.MethodPost, endpoint, nil, 409)
	var approvals, workflows, refusals int
	if err := site.db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM approvals), (SELECT count(*) FROM workflows),
	(SELECT count(*) FROM events WHERE type='action.executed' AND json_extract(payload,'$.reason')='DENIED_NEVER'
	AND json_extract(payload,'$.action')='workflow.start' AND json_extract(payload,'$.sessionId')='main'
	AND json_extract(payload,'$.decision')='deny' AND payload NOT LIKE '%Private notes%')`).Scan(&approvals, &workflows, &refusals); err != nil || approvals != 0 || workflows != 0 || refusals != 2 {
		t.Fatal(approvals, workflows, refusals, err)
	}
}
