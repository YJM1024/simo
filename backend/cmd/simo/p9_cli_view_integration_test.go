package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationP9CLIViewFileAndBodyRespectVersionsAndSessionOwnership(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	t.Setenv("SIMO_BASE_URL", site.URL)
	const page = "view-cli-review"
	input := filepath.Join(t.TempDir(), "review.json")
	writeInput := func(payload any) {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(input, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	schema := func(title string) map[string]any {
		return map[string]any{
			"id": page, "schemaVersion": 1, "title": title, "layout": map[string]string{"kind": "rows"},
			"meta":   map[string]string{"createdBy": "user"},
			"blocks": []any{map[string]any{"id": "summary", "type": "text", "props": map[string]string{"text": title}}},
		}
	}
	submit := func(session, mode string, baseVersion int, view map[string]any) i95CLIResult {
		t.Helper()
		writeInput(map[string]any{
			"sessionId": session, "pageId": page, "mode": mode, "baseVersion": baseVersion,
			"reason": "Update the verified local review", "schema": view,
		})
		return i95Command(t, "ui", "set-view", "--body", input, "--json")
	}
	versions := func(want int) {
		t.Helper()
		body := i95HTTP(t, site, http.MethodGet, "/api/views/"+page+"/versions?sessionId=main", nil, http.StatusOK)
		if count := i95Decode[struct{ Total int }](t, body).Total; count != want {
			t.Fatalf("view has the wrong durable revision count: %s", body)
		}
	}
	original := schema("现有核对页面")
	fileArgs := []string{"ui", "set-view", "--session", "main", "--file", input, "--json"}
	missing := i95Command(t, fileArgs...)
	missing.require(t, 1, "ACTION_TRANSPORT")
	missing.require(t, 1, "读取 --file 失败")
	if err := os.WriteFile(input, []byte(`{"schemaVersion":`), 0600); err != nil {
		t.Fatal(err)
	}
	invalid := i95Command(t, fileArgs...)
	invalid.require(t, 2, "ACTION_INVALID_ARGS")
	invalid.require(t, 2, "不是合法 JSON")
	writeInput(original)
	ambiguous := i95Command(t, append(fileArgs, "--body", input)...)
	ambiguous.require(t, 2, "ACTION_INVALID_ARGS")
	ambiguous.require(t, 2, "--file 与 --body")
	i95HTTP(t, site, http.MethodGet, "/api/views/"+page+"?sessionId=main", nil, http.StatusNotFound)
	invalidSchema := schema("缺少创建者数据")
	delete(invalidSchema, "meta")
	writeInput(invalidSchema)
	i95Command(t, fileArgs...).require(t, 2, "VIEW_SCHEMA_INVALID")
	i95HTTP(t, site, http.MethodGet, "/api/views/"+page+"?sessionId=main", nil, http.StatusNotFound)
	writeInput(original)
	i95Command(t, fileArgs...).require(t, 0, `"version":1`)
	duplicate := submit("main", "create", 0, original)
	duplicate.require(t, 0, `"version":1`)
	duplicate.require(t, 0, `"idempotent":true`)
	versions(1)

	submit("main", "replace", 1, schema("最新核对页面")).require(t, 0, `"version":2`)
	const refreshedTitle = "重新核对后才能确认的变更"
	refreshed := schema(refreshedTitle)
	stale := submit("main", "replace", 1, refreshed)
	stale.require(t, 1, "VIEW_BASE_CONFLICT")
	if strings.Contains(stale.stdout+stale.stderr, "approvalId") {
		t.Fatalf("the CLI expressed a version conflict as an approval: %s", stale.stdout)
	}
	other := i95Decode[struct{ Session struct{ ID string } }](t, i95HTTP(t, site, http.MethodPost, "/api/sessions",
		map[string]any{"parentId": "main", "title": "独立协作会话", "draft": false}, http.StatusCreated)).Session.ID
	if other == "" || other == "main" {
		t.Fatalf("isolated conversation was not provisioned: %q", other)
	}
	submit(other, "replace", 2, schema("其他会话不能修改页面")).require(t, 4, "VIEW_CROSS_SESSION_DENIED")
	current := i95HTTP(t, site, http.MethodGet, "/api/views/"+page+"?sessionId=main", nil, http.StatusOK)
	if !strings.Contains(string(current), "最新核对页面") || strings.Contains(string(current), refreshedTitle) {
		t.Fatalf("a refused edit changed the current view: %s", current)
	}
	versions(2)
	submit("main", "replace", 2, refreshed).require(t, 0, `"version":3`)
	versions(3)
	current = i95HTTP(t, site, http.MethodGet, "/api/views/"+page+"?sessionId=main", nil, http.StatusOK)
	if !strings.Contains(string(current), refreshedTitle) {
		t.Fatalf("the fresh version did not persist the previously rejected edit: %s", current)
	}
	i95Command(t, "ui", "set-view", "--base-url", "http://%", "--body", input, "--json").require(t, 1, "ACTION_TRANSPORT")
}
