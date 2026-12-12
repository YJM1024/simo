package chat

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationUploadActionsRecoverAfterSQLiteCatalogAndFileEntryFailures(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Recover upload reads")
	const name = "meeting-notes.txt"
	const contents = "Original meeting notes: keep exact bytes.\n"
	upload := i95ChatUpload(t, mux, owner, map[string]string{name: contents}, http.StatusOK)
	attachments := upload["attachments"].([]any)
	if len(attachments) != 1 {
		t.Fatalf("upload response = %#v", upload)
	}
	id := stringArg(sol30Object(t, attachments[0]), "id")
	if id == "" {
		t.Fatalf("upload response omitted the stable file ID: %#v", upload)
	}
	stored := filepath.Join(m.sandbox.Workspace, "uploads", owner, id+"-"+name)

	if err := m.store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`ALTER TABLE uploads RENAME TO unavailable_uploads`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	uploadsRenamed := true
	defer func() {
		if uploadsRenamed {
			if err := m.store.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.Exec(`ALTER TABLE unavailable_uploads RENAME TO uploads`)
				return err
			}); err != nil {
				t.Errorf("restore uploads table after injected outage: %v", err)
			}
		}
	}()
	if response := i95ChatRaw(t, mux, http.MethodPost, "/api/actions/file.upload-meta",
		strings.NewReader(sol30JSON(t, map[string]any{"sessionId": owner, "id": id})), true, http.StatusInternalServerError); response["ok"] != false {
		t.Fatalf("metadata lookup did not fail closed during catalog outage: %#v", response)
	}
	if err := m.store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`ALTER TABLE unavailable_uploads RENAME TO uploads`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	uploadsRenamed = false
	meta := i95ChatObjectAction(t, mux, "file.upload-meta", map[string]any{"sessionId": owner, "id": id})
	if got := stringArg(sol30Object(t, meta["upload"]), "id"); got != id {
		t.Fatalf("metadata retry changed upload identity: got %q, want %q", got, id)
	}

	if err := os.Remove(stored); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(stored, 0o700); err != nil {
		t.Fatal(err)
	}
	blocked := i95ChatRaw(t, mux, http.MethodPost, "/api/actions/file.upload-get",
		strings.NewReader(sol30JSON(t, map[string]any{"sessionId": owner, "id": id})), true, http.StatusNotFound)
	sol30ErrorCode(t, blocked, "FILE_NOT_FOUND")
	if err := os.Remove(stored); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stored, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	read := i95ChatObjectAction(t, mux, "file.upload-get", map[string]any{"sessionId": owner, "id": id})
	if read["encoding"] != "utf-8" || read["content"] != contents || stringArg(sol30Object(t, read["upload"]), "id") != id {
		t.Fatalf("file read did not recover with original ID and bytes: %#v", read)
	}
}

func TestIntegrationUploadActionUsesDownloadForOversizedEncodedText(t *testing.T) {
	_, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Large quoted source")
	// Raw input is at the supported 32 KiB limit, while JSON-escaping each quote
	// would exceed the model-action response budget. The user must still be able
	// to retrieve the original upload through the normal download endpoint.
	contents := strings.Repeat(`"`, maxUploadActionContentBytes)
	upload := i95ChatUpload(t, mux, owner, map[string]string{"quoted-notes.txt": contents}, http.StatusOK)
	attachments := upload["attachments"].([]any)
	if len(attachments) != 1 {
		t.Fatalf("upload response = %#v", upload)
	}
	id := stringArg(sol30Object(t, attachments[0]), "id")
	response := i95ChatRaw(t, mux, http.MethodPost, "/api/actions/file.upload-get",
		strings.NewReader(sol30JSON(t, map[string]any{"sessionId": owner, "id": id})), true, http.StatusRequestEntityTooLarge)
	errorData := sol30ErrorCode(t, response, "FILE_CONTENT_TOO_LARGE")
	if !strings.Contains(stringArg(errorData, "message"), "/api/uploads/"+id) {
		t.Fatalf("oversized action response omitted the real download endpoint: %#v", response)
	}
	if got := string(generationHTTP(t, mux, "/api/uploads/"+id).Body.Bytes()); got != contents {
		t.Fatalf("download fallback changed source bytes: got %d bytes, want %d", len(got), len(contents))
	}
}
