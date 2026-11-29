package tasks_test

import (
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	coretask "simo/internal/core/task"
)

func TestIntegrationI95ProjectionRestoredDownloadsOfferPortableNamesAndOriginalBytes(t *testing.T) {
	site := newTaskSite(t, nil)
	scope := site.child("历史中文凭证")
	task := site.launch(scope)
	// A stale link can outlive its metadata while other deliveries remain readable.
	missing := i95TaskHTTP(t, site, "GET", "/api/artifacts/no-longer-listed", "", http.StatusNotFound, nil)
	if !strings.Contains(missing.Body.String(), "产物不存在") {
		t.Fatalf("missing metadata did not return the artifact receipt: %s", missing.Body.String())
	}
	longPrefix := strings.Repeat("核", 52) + strings.Repeat("a", 68)
	type historical struct{ name, offered, fallback string }
	for ix, record := range []historical{
		{longPrefix + "-final.txt", longPrefix, "download"},
		{"月结.凭证", "月结.凭证", "download"},
		{"月结.reconciliation", "月结.reconciliation", "download"},
		{"2024:月结.txt", "2024月结.txt", "download.txt"},
		{"", "download", "download"},
	} {
		id := fmt.Sprintf("historical-name-%d", ix)
		rel := id + ".txt"
		bytes := "原始单据编号：" + id + "\n"
		vault := filepath.Join(filepath.Dir(site.workspace), "artifacts")
		if err := os.WriteFile(filepath.Join(vault, rel), []byte(bytes), 0600); err != nil {
			t.Fatal(err)
		}
		// Older snapshots recorded names separately from the stored path, so
		// the original file remains readable even if its label is not portable.
		planSQL(t, site, `INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path)
			VALUES(?,?,?,?,'text/plain',?,?,'user_delivery','legacy_artifacts','')`, id, task.ID, record.name, rel, len(bytes), ix+1)
		metadata := convStoreRequest[struct{ Artifact coretask.Artifact }](t, site, "GET", "/api/artifacts/"+id, nil, http.StatusOK).Artifact
		if metadata.TaskID != task.ID || metadata.Name != record.name || metadata.Size != int64(len(bytes)) {
			t.Fatalf("restored metadata lost original name or ownership: %+v", metadata)
		}
		for _, request := range []struct{ query, mode string }{{"", "inline"}, {"?download=yes", "attachment"}} {
			reply := i95TaskHTTP(t, site, "GET", "/api/artifacts/"+id+"/content"+request.query, "", http.StatusOK, nil)
			header := reply.Header().Get("Content-Disposition")
			mode, params, err := mime.ParseMediaType(header)
			if err != nil || mode != request.mode || params["filename"] != record.offered || !utf8.ValidString(params["filename"]) ||
				!strings.Contains(header, `filename="`+record.fallback+`"`) || reply.Body.String() != bytes {
				t.Fatalf("%q restored %s response changed display name, fallback or bytes: %q (%v) body=%q", id, request.mode, header, err, reply.Body.String())
			}
		}
	}
}
