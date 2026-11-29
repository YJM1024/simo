package chat

import (
	"fmt"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionArchivedFileDrawerRestoresCanonicalAttachment(t *testing.T) {
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n回单已核对。"}})
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.sessions.Register(mux)
	const name = "月结回单.txt"
	const content = "posted 43\nclosing ledger\n"
	file := i95ChatUpload(t, mux, site.work, map[string]string{name: content}, http.StatusOK)["attachments"].([]any)[0].(map[string]any)
	id := file["id"].(string)
	sent := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{
		"sessionId": site.work, "text": "可以核对旧回单吗？", "attachments": []string{id}, "clientMutationId": "drawer-ledger",
	}, http.StatusAccepted)
	site.chat.wg.Wait()
	message := sent["messageId"].(string)

	var relative string
	if err := site.store.QueryRow(t.Context(), "SELECT rel_path FROM uploads WHERE id=?", id).Scan(&relative); err != nil {
		t.Fatal(err)
	}
	// The restored catalog contains two historical identifiers for the one physical attachment.
	i95ChatExec(t, site.chat, `INSERT INTO uploads(id,session_id,name,rel_path,mime,size,created_at)
		SELECT 'imported-duplicate',session_id,'Recovered Copy.txt',rel_path,mime,size,created_at+1 FROM uploads WHERE id=?`, id)
	fiveHTTP(t, mux, "POST", "/api/sessions/"+site.work+"/archive", nil, http.StatusOK)
	drawer := "/api/sessions/" + site.work + "/files"
	check := func() map[string]any {
		t.Helper()
		combined := fiveHTTP(t, mux, "GET", drawer, nil, http.StatusOK)
		filtered := fiveHTTP(t, mux, "GET", drawer+"?kind=upload", nil, http.StatusOK)
		for _, result := range []map[string]any{combined, filtered} {
			files := result["files"].([]any)
			if result["total"] != float64(1) || len(files) != 1 {
				t.Fatalf("archived drawer duplicated or hid the historical attachment: %v", result)
			}
			record := files[0].(map[string]any)
			source := record["source"].(map[string]any)
			if record["id"] != "file-upload-"+id || record["name"] != name || record["size"] != float64(len(content)) ||
				source["messageId"] != message || source["uploadId"] != id || source["path"] != "workspace/"+filepath.ToSlash(relative) {
				t.Fatalf("drawer lost the original message reference or metadata: %v", record)
			}
		}
		return filtered["files"].([]any)[0].(map[string]any)
	}
	record := check()
	if parent := fiveHTTP(t, mux, "GET", "/api/sessions/main/files?kind=upload", nil, http.StatusOK); parent["total"] != float64(0) {
		t.Fatalf("parent drawer included the child attachment: %v", parent)
	}

	path := filepath.Join(site.chat.sandbox.Workspace, relative)
	if err := os.Rename(path, path+".offline"); err != nil {
		t.Fatal(err)
	}
	fiveHTTP(t, mux, "GET", record["downloadUrl"].(string), nil, http.StatusNotFound)
	check()
	if err := os.Rename(path+".offline", path); err != nil {
		t.Fatal(err)
	}
	preview := httptest.NewRequest("GET", record["previewUrl"].(string), nil)
	preview.Header.Set("Range", "bytes=0-8")
	partial := httptest.NewRecorder()
	mux.ServeHTTP(partial, preview)
	if partial.Code != http.StatusPartialContent || partial.Body.String() != "posted 43" ||
		partial.Header().Get("Content-Range") != fmt.Sprintf("bytes 0-8/%d", len(content)) {
		t.Fatalf("restored attachment preview returned %d %q %v", partial.Code, partial.Body.String(), partial.Header())
	}
	download := generationHTTP(t, mux, record["downloadUrl"].(string))
	disposition, params, err := mime.ParseMediaType(download.Header().Get("Content-Disposition"))
	if err != nil || disposition != "attachment" || params["filename"] != name || download.Body.String() != content {
		t.Fatalf("restored attachment download lost its name or bytes: %q %v %q (%v)", disposition, params, download.Body.String(), err)
	}
	thread := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+site.work, nil, http.StatusOK)["messages"].([]any)
	if !slices.ContainsFunc(thread, func(item any) bool {
		row := item.(map[string]any)
		attachments, _ := row["attachments"].([]any)
		return row["id"] == message && len(attachments) == 1 && attachments[0].(map[string]any)["id"] == id
	}) {
		t.Fatalf("catalog recovery changed the original message attachment: %v", thread)
	}
}

func TestIntegrationI95ProjectionArchivedFileDrawerRejectsAnInterruptedHistoricalCatalog(t *testing.T) {
	site := newFollowupSite(t, nil)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.sessions.Register(mux)
	site.tasks.Register(mux)

	for _, name := range []string{"first.txt", "second.txt"} {
		i95ChatUpload(t, mux, site.work, map[string]string{name: "uploaded " + name}, http.StatusOK)
	}
	i95ChatExec(t, site.chat, "UPDATE uploads SET created_at=CASE WHEN name='first.txt' THEN 1 ELSE 2 END WHERE session_id=?", site.work)
	for index, name := range []string{"early.txt", "later.txt"} {
		content := "approved " + name
		if err := os.WriteFile(filepath.Join(site.chat.sandbox.Artifacts, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		i95ChatExec(t, site.chat, `INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path)
			VALUES(?,?,?,?,'text/plain',?,?,'user_delivery','legacy_artifacts','')`, name, "session:"+site.work, name, name, len(content), index+1)
	}
	fiveHTTP(t, mux, "POST", "/api/sessions/"+site.work+"/archive", nil, http.StatusOK)
	drawer := "/api/sessions/" + site.work + "/files"
	read := func(path string) []any {
		t.Helper()
		return fiveHTTP(t, mux, "GET", path, nil, http.StatusOK)["files"].([]any)
	}

	for _, source := range []struct {
		table         string
		indexColumns  string
		columns       string
		kind          string
		first         string
		last          string
		contentPrefix string
	}{
		{"uploads", "session_id,created_at,id", "id,session_id,name,rel_path,mime", "upload", "first.txt", "second.txt", "uploaded "},
		{"task_artifacts", "created_at,id", "id,task_id,name,rel_path,mime,delivery_kind,storage_scope,workspace_rel_path", "artifact", "early.txt", "later.txt", "approved "},
	} {
		t.Run(source.kind, func(t *testing.T) {
			// Model an old catalog adapter that can enumerate in timestamp order
			// but fails to decode the size of the last restored record.
			const saved = "restored_drawer_source"
			i95ChatExec(t, site.chat, "ALTER TABLE "+source.table+" RENAME TO "+saved)
			i95ChatExec(t, site.chat, "CREATE INDEX restored_drawer_order ON "+saved+"("+source.indexColumns+")")
			i95ChatExec(t, site.chat, fmt.Sprintf(`CREATE VIEW %s AS SELECT %s,created_at,
				CASE WHEN name='%s' THEN json_extract('unreadable historical file metadata','$.size') ELSE size END AS size
				FROM %s`, source.table, source.columns, source.last, saved))
			filtered := drawer + "?kind=" + source.kind
			for _, path := range []string{filtered, drawer} {
				failed := fiveHTTP(t, mux, "GET", path, nil, http.StatusInternalServerError)
				if failed["files"] != nil || failed["total"] != nil || failed["error"] == nil {
					t.Fatalf("interrupted catalog advertised partial success: %v", failed)
				}
			}

			i95ChatExec(t, site.chat, "DROP VIEW "+source.table)
			i95ChatExec(t, site.chat, "DROP INDEX restored_drawer_order")
			i95ChatExec(t, site.chat, "ALTER TABLE "+saved+" RENAME TO "+source.table)
			recovered := read(filtered)
			if len(recovered) != 2 || recovered[0].(map[string]any)["name"] != source.first || recovered[1].(map[string]any)["name"] != source.last {
				t.Fatalf("catalog recovery lost records or ordering: %v", recovered)
			}
			for _, value := range recovered {
				record := value.(map[string]any)
				if body := generationHTTP(t, mux, record["downloadUrl"].(string)).Body.String(); body != source.contentPrefix+record["name"].(string) {
					t.Fatalf("catalog recovery lost original bytes: %q for %v", body, record)
				}
			}
			if combined := read(drawer); len(combined) != 4 {
				t.Fatalf("catalog recovery lost another healthy source: %v", combined)
			}
		})
	}
}
