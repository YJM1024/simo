package tasks_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/modules/tasks"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionGalleryRefusesInterruptedReadOfActuallyPublishedFiles(t *testing.T) {
	const firstName = "preliminary-balance.txt"
	const firstText = "preliminary balance 38"
	const secondName = "confirmed-balance.csv"
	const secondText = "item,total\nfinal,52\n"
	write := func(id, args string) llm.MockScript {
		return llm.MockScript{ToolCalls: []llm.ToolCall{{ID: id, Type: "function", Function: llm.FunctionCall{
			Name: "write_file", Arguments: args,
		}}}}
	}
	model := llm.NewMockWithScripts(
		write("prepare-balance", `{"path":"preliminary-balance.txt","content":"preliminary balance 38"}`),
		llm.MockScript{Deltas: []string{"初核报表已交付。"}},
		write("confirm-balance", `{"path":"confirmed-balance.csv","content":"item,total\nfinal,52\n"}`),
		llm.MockScript{Deltas: []string{"复核报表已交付。"}},
	)
	site := newTaskSiteWithProvider(t, nil, model)
	parent := site.child("交付件父层")
	child, err := site.sessions.Create(t.Context(), parent, "实际交付件")
	if err != nil {
		t.Fatal(err)
	}
	owner := child.ID
	base := "/api/sessions/" + owner
	publish := func(title, name, content string) tasks.DeliverableFile {
		t.Helper()
		created := convStoreRequest[coretask.BatchCreateResult](t, site, "POST", base+"/tasks", coretask.BatchCreateInput{
			Mode: "react", Title: title, Payload: "提交已按用户确认的文件 " + name,
		}, http.StatusCreated)
		id := created.Tasks[0].ID
		taskPath := base + "/tasks/" + id
		site.awaitTask(id, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
		site.request("POST", taskPath+"/confirmation", map[string]string{"decision": "confirm"}, http.StatusOK)
		saved := site.awaitTask(id, func(task coretask.Task) bool { return task.EndMessageID != "" })
		detail := convStoreRequest[tasks.ConvDetail](t, site, "GET", taskPath, nil, http.StatusOK)
		if saved.Status != coretask.StatusDone || len(detail.Deliverables) != 1 || detail.Deliverables[0].TaskID != id || detail.Deliverables[0].Name != name {
			t.Fatalf("real task did not publish one approved file: task=%+v files=%+v", saved, detail.Deliverables)
		}
		file := detail.Deliverables[0]
		if response := i95TaskHTTP(t, site, "GET", file.DownloadURL, "", http.StatusOK, nil); response.Body.String() != content {
			t.Fatalf("published bytes differ from the approved result: %q", response.Body.String())
		}
		return file
	}
	first := publish("保存初核报表", firstName, firstText)
	second := publish("保存复核报表", secondName, secondText)
	type item struct{ ID, Name, SessionID, DownloadURL string }
	type page struct {
		Deliverables []item
		Total        int
		HasMore      bool
	}
	read := func() page { return convStoreRequest[page](t, site, "GET", "/api/deliverables", nil, 200) }
	before := read()
	if len(before.Deliverables) != 2 || before.Total != 2 || before.HasMore || before.Deliverables[0].ID != second.ID || before.Deliverables[1].ID != first.ID {
		t.Fatalf("gallery did not expose the two approved deliveries: %+v", before)
	}
	for _, file := range before.Deliverables {
		if file.SessionID != owner || file.DownloadURL == "" {
			t.Fatalf("gallery lost owning session or working download: %+v", file)
		}
	}
	// The persisted rows and bytes remain intact, but iteration over an
	// older catalogue cannot evaluate one record after the other was valid.
	planSQL(t, site, "ALTER TABLE task_artifacts RENAME TO retained_delivery_catalogue")
	planSQL(t, site, `CREATE VIEW task_artifacts AS SELECT CASE WHEN id='`+first.ID+`'
		THEN json_extract('corrupt archived value','$') ELSE size END AS size,
		retained_delivery_catalogue.* FROM retained_delivery_catalogue`)
	for _, path := range []string{"/api/deliverables", base + "/deliverables"} {
		failure := convStoreRequest[map[string]json.RawMessage](t, site, "GET", path, nil, http.StatusInternalServerError)
		if failure["error"] == nil || failure["deliverables"] != nil || failure["groups"] != nil || failure["total"] != nil {
			t.Fatalf("%s presented a partial gallery or count: %v", path, failure)
		}
	}
	if kept := i95TaskHTTP(t, site, "GET", second.DownloadURL, "", http.StatusOK, nil); kept.Body.String() != secondText {
		t.Fatalf("unavailable sibling metadata hid a readable authorized file: %q", kept.Body.String())
	}
	planSQL(t, site, "DROP VIEW task_artifacts")
	planSQL(t, site, "ALTER TABLE retained_delivery_catalogue RENAME TO task_artifacts")
	after := read()
	if !slices.Equal(after.Deliverables, before.Deliverables) || after.Total != before.Total || len(model.Requests()) != 4 {
		t.Fatalf("gallery recovery changed original records or replayed published work: before=%+v after=%+v", before, after)
	}
	// The parent scope still exists when the independently loaded child tree
	// becomes unreadable. A local-only empty result remains available, while a
	// recursive request must report that the real owned files cannot be listed.
	local := "/api/artifacts?sessionId=" + parent
	recursive := local + "&includeChildren=true"
	type legacyGallery struct{ Artifacts []coretask.Artifact }
	assertTree := func() {
		t.Helper()
		result := convStoreRequest[legacyGallery](t, site, "GET", recursive, nil, 200)
		if len(result.Artifacts) != 2 || result.Artifacts[0].ID != first.ID || result.Artifacts[1].ID != second.ID {
			t.Fatalf("recursive gallery lost the original child ownership: %+v", result)
		}
	}
	assertTree()
	planSQL(t, site, "ALTER TABLE sessions RENAME TO retained_gallery_scopes")
	planSQL(t, site, `CREATE VIEW sessions AS SELECT
		CASE WHEN id='`+owner+`' THEN NULL ELSE title END AS title, retained_gallery_scopes.* FROM retained_gallery_scopes`)
	unreadableTree := convStoreRequest[map[string]json.RawMessage](t, site, "GET", recursive, nil, 500)
	if unreadableTree["error"] == nil || unreadableTree["artifacts"] != nil {
		t.Fatalf("recursive gallery reported an incomplete tree as success: %v", unreadableTree)
	}
	if direct := convStoreRequest[legacyGallery](t, site, "GET", local, nil, 200); direct.Artifacts == nil || len(direct.Artifacts) != 0 {
		t.Fatalf("the parent's independent empty file list changed: %+v", direct)
	}
	planSQL(t, site, "DROP VIEW sessions")
	planSQL(t, site, "ALTER TABLE retained_gallery_scopes RENAME TO sessions")
	assertTree()

	if recovered := i95TaskHTTP(t, site, "GET", first.DownloadURL, "", http.StatusOK, nil); recovered.Body.String() != firstText {
		t.Fatalf("original delivery bytes changed after catalogue repair: %q", recovered.Body.String())
	}
}
