package chat

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestIntegrationAttachmentMetadataSurvivesUnavailableWorkspaceAndLegacyNames(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Attachment storage owner")
	const original = "retained ledger content"
	uploaded := i95ChatUpload(t, mux, owner, map[string]string{"ledger.txt": original}, http.StatusOK)
	entry := sol30Object(t, i95ChatItems(t, uploaded["attachments"], 1)[0])
	id := stringArg(entry, "id")
	if id == "" {
		t.Fatal(uploaded)
	}
	route := "/api/uploads/" + id
	policy := m.sandbox
	m.sandbox = nil
	t.Cleanup(func() { m.sandbox = policy })

	failed := i95ChatUpload(t, mux, owner, map[string]string{"new.pdf": "new selection"}, http.StatusInternalServerError)
	sol30ErrorCode(t, failed, "internal")
	unavailable := fiveHTTP(t, mux, http.MethodGet, route, nil, http.StatusInternalServerError)
	sol30ErrorCode(t, unavailable, "internal")
	i95ChatItems(t, i95ChatAction(t, mux, "file.list", nil), 0)
	meta := sol30Object(t, fiveHTTP(t, mux, http.MethodGet, route+"/meta", nil, http.StatusOK)["upload"])
	if meta["id"] != id || meta["name"] != "ledger.txt" || meta["size"] != float64(len(original)) {
		t.Fatalf("missing workspace adapter changed the durable attachment identity: %v", meta)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM uploads WHERE session_id=?", 1, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM uploads WHERE session_id=? AND id=?", 1, owner, id)

	m.sandbox = policy
	displaced := policy.Workspace + "-storage-paused"
	if err := os.Rename(policy.Workspace, displaced); err != nil {
		t.Fatal(err)
	}
	i95ChatItems(t, i95ChatAction(t, mux, "file.list", nil), 0)
	if err := os.Rename(displaced, policy.Workspace); err != nil {
		t.Fatal(err)
	}
	list := i95ChatAction(t, mux, "file.list", nil)
	rows, ok := list.([]any)
	if !ok || len(rows) == 0 {
		t.Fatalf("workspace catalogue did not recover after remounting: %v", list)
	}

	for _, tc := range []struct{ imported, expected string }{
		{"ledger\u007f.txt", "ledger.txt"},
		{"...", "file"},
		{"x." + strings.Repeat("界", maxUploadNameRunes+5), "x." + strings.Repeat("界", maxUploadNameRunes-2)},
	} {
		i95ChatExec(t, m, "UPDATE uploads SET name=? WHERE id=?", tc.imported, id)
		receipt := generationHTTP(t, mux, route)
		disposition, params, err := mime.ParseMediaType(receipt.Header().Get("Content-Disposition"))
		if err != nil || disposition != "attachment" || params["filename"] != tc.expected ||
			!utf8.ValidString(params["filename"]) || receipt.Body.String() != original {
			t.Fatalf("legacy attachment name was not delivered safely: %q, %q (%v)", receipt.Header().Get("Content-Disposition"), receipt.Body.String(), err)
		}
	}
}

func TestIntegrationAttachmentSpoolGrowthFailsTheLiveCopyLimitWithoutPublishing(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Operator importing a closing ledger")
	const original = "original retained ledger"
	stored := i95ChatUpload(t, mux, owner, map[string]string{"prior-ledger.txt": original}, http.StatusOK)
	id := stringArg(sol30Object(t, i95ChatItems(t, stored["attachments"], 1)[0]), "id")

	scratch := t.TempDir()
	t.Setenv("TMPDIR", scratch)
	t.Setenv("TEMP", scratch)
	t.Setenv("TMP", scratch)
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	appended := make(chan error, 1)
	m.openUploads = func(root, relative string) (uploadDirectory, error) {
		storage, err := openLocalUploads(root, relative)
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(scratch)
		if err == nil {
			err = errors.New("native multipart parser did not provide the file spool")
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), "multipart-") {
					var temp *os.File
					temp, err = os.OpenFile(filepath.Join(scratch, entry.Name()), os.O_APPEND|os.O_WRONLY, 0600)
					if err == nil {
						_, writeErr := temp.WriteString("extra byte after intake")
						err = errors.Join(writeErr, temp.Close())
					}
					break
				}
			}
		}
		appended <- err
		return storage, nil
	}
	part := []i95AttachmentBody{{"bounded-ledger.txt", maxUploadFileBytes, "retained tail"}}
	failed := i95StreamMultipart(t, ctx, server, owner, part, http.StatusRequestEntityTooLarge)
	if err := awaitChatTest(t, appended, "native multipart file changed after intake"); err != nil {
		t.Fatal(err)
	}
	sol30ErrorCode(t, failed, "file_too_large")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM uploads WHERE session_id=?", 1, owner)
	if entries, err := os.ReadDir(filepath.Join(m.sandbox.Workspace, uploadsRoot, owner)); err != nil || len(entries) != 1 {
		t.Fatalf("the live copy size limit left a partial attachment: %v (%v)", entries, err)
	}
	if got := generationHTTP(t, mux, "/api/uploads/"+id).Body.String(); got != original {
		t.Fatalf("a failing new upload discarded previously retained content: %q", got)
	}

	m.openUploads = nil
	accepted := i95ChatUpload(t, mux, owner, map[string]string{part[0].name: part[0].tail}, http.StatusOK)
	newFile := sol30Object(t, i95ChatItems(t, accepted["attachments"], 1)[0])
	if newFile["id"] == id || newFile["size"] != float64(len(part[0].tail)) {
		t.Fatalf("repaired upload reused the original identity or reported an invalid size: %v", newFile)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM uploads WHERE session_id=?", 2, owner)
}
