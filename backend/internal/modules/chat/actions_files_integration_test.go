package chat

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationFileActionsReadPersistedUploadAndKeepSessionScope(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Uploaded draft owner")
	other := i95ChatSession(t, mux, "main", "Separate uploaded draft")
	const name = "approved-draft.txt"
	const contents = "Pending amount: 24\nApproval: not yet granted\n"
	upload := i95ChatUpload(t, mux, owner, map[string]string{name: contents}, 200)
	attachments := upload["attachments"].([]any)
	if len(attachments) != 1 {
		t.Fatalf("upload receipt = %v", upload)
	}
	uploadID := stringArg(sol30Object(t, attachments[0]), "id")
	if uploadID == "" {
		t.Fatalf("upload receipt has no ID: %v", upload)
	}
	path := filepath.Join(m.sandbox.Workspace, "uploads", owner, uploadID+"-"+name)
	stored, err := os.ReadFile(path)
	if err != nil || string(stored) != contents {
		t.Fatalf("uploaded bytes not durably stored: %q (%v)", stored, err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM uploads WHERE id=? AND session_id=? AND name=? AND size=?", 1, uploadID, owner, name, len(contents))

	meta := i95ChatObjectAction(t, mux, "file.upload-meta", map[string]any{"sessionId": owner, "id": uploadID})
	if metadata := sol30Object(t, meta["upload"]); metadata["id"] != uploadID || metadata["name"] != name || metadata["size"] != float64(len(contents)) {
		t.Fatalf("metadata did not match the stored upload: %v", meta)
	}
	read := i95ChatObjectAction(t, mux, "file.upload-get", map[string]any{"sessionId": owner, "id": uploadID})
	if read["encoding"] != "utf-8" || read["content"] != contents {
		t.Fatalf("file upload read differs from original bytes: %v", read)
	}
	filesData := i95ChatObjectAction(t, mux, "session.files", map[string]any{"sessionId": owner})
	files := filesData["files"].([]any)
	if filesData["total"] != float64(1) || len(files) != 1 {
		t.Fatalf("owner file list = %v", filesData)
	}
	file := sol30Object(t, files[0])
	if file["id"] != "file-upload-"+uploadID || file["name"] != name {
		t.Fatalf("session.files hid or changed the stored upload: %v", file)
	}
	for _, action := range []string{"file.upload-get", "file.upload-meta"} {
		response := i95ChatRaw(t, mux, "POST", "/api/actions/"+action,
			strings.NewReader(sol30JSON(t, map[string]any{"sessionId": other, "id": uploadID})), true, 404)
		sol30ErrorCode(t, response, "FILE_NOT_FOUND")
	}
	otherFiles := i95ChatObjectAction(t, mux, "session.files", map[string]any{"sessionId": other})
	if otherFiles["total"] != float64(0) || len(otherFiles["files"].([]any)) != 0 {
		t.Fatalf("another session saw the upload: %v", otherFiles)
	}
}

func TestIntegrationFileUploadActionRejectsDamagedRowsAndRecoversSameUpload(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Repair uploaded evidence")
	const name = "review-source.txt"
	const contents = "Retained source bytes: 53\n"
	upload := i95ChatUpload(t, mux, owner, map[string]string{name: contents}, 200)
	attachments := upload["attachments"].([]any)
	if len(attachments) != 1 {
		t.Fatalf("upload receipt = %v", upload)
	}
	id := stringArg(sol30Object(t, attachments[0]), "id")
	if id == "" {
		t.Fatalf("upload ID missing: %v", upload)
	}
	storedPath := filepath.Join(m.sandbox.Workspace, "uploads", owner, id+"-"+name)
	setPath := func(rel string) {
		t.Helper()
		if err := m.store.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE uploads SET rel_path=? WHERE id=?`, rel, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	setPath("uploads/other/secret.txt")
	corrupt := i95ChatRaw(t, mux, http.MethodPost, "/api/actions/file.upload-get",
		strings.NewReader(sol30JSON(t, map[string]any{"sessionId": owner, "id": id})), true, http.StatusNotFound)
	sol30ErrorCode(t, corrupt, "FILE_NOT_FOUND")
	setPath(filepath.ToSlash(filepath.Join("uploads", owner, id+"-"+name)))
	if err := os.Remove(storedPath); err != nil {
		t.Fatal(err)
	}
	missing := i95ChatRaw(t, mux, http.MethodPost, "/api/actions/file.upload-get",
		strings.NewReader(sol30JSON(t, map[string]any{"sessionId": owner, "id": id})), true, http.StatusNotFound)
	sol30ErrorCode(t, missing, "FILE_NOT_FOUND")
	if err := os.WriteFile(storedPath, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	repaired := i95ChatObjectAction(t, mux, "file.upload-get", map[string]any{"sessionId": owner, "id": id})
	if repaired["upload"].(map[string]any)["id"] != id || repaired["encoding"] != "utf-8" || repaired["content"] != contents {
		t.Fatalf("repair did not restore the exact original upload: %#v", repaired)
	}
	var relPath string
	if err := m.store.QueryRow(t.Context(), `SELECT rel_path FROM uploads WHERE id=? AND session_id=?`, id, owner).Scan(&relPath); err != nil || relPath != filepath.ToSlash(filepath.Join("uploads", owner, id+"-"+name)) {
		t.Fatalf("upload row no longer points to its same owner after repair: %v", err)
	}
}

func TestIntegrationFileActionsEnforceKindAndContentLimitsWithDownloadFallback(t *testing.T) {
	_, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Bounded file action")
	badKind := i95ChatRaw(t, mux, http.MethodPost, "/api/actions/session.files",
		strings.NewReader(sol30JSON(t, map[string]any{"sessionId": owner, "kind": "all"})), true, http.StatusBadRequest)
	sol30ErrorCode(t, badKind, "INVALID_ACTION_ARGS")
	unknownSession := i95ChatRaw(t, mux, http.MethodPost, "/api/actions/session.files",
		strings.NewReader(`{"sessionId":"missing-session","kind":"upload"}`), true, http.StatusNotFound)
	sol30ErrorCode(t, unknownSession, "NOT_FOUND")

	content := strings.Repeat("a", maxUploadActionContentBytes+1)
	upload := i95ChatUpload(t, mux, owner, map[string]string{"large-input.txt": content}, 200)
	id := stringArg(sol30Object(t, upload["attachments"].([]any)[0]), "id")
	if id == "" {
		t.Fatalf("large upload ID missing: %v", upload)
	}
	tooLarge := i95ChatRaw(t, mux, http.MethodPost, "/api/actions/file.upload-get",
		strings.NewReader(sol30JSON(t, map[string]any{"sessionId": owner, "id": id})), true, http.StatusRequestEntityTooLarge)
	errorData := sol30ErrorCode(t, tooLarge, "FILE_CONTENT_TOO_LARGE")
	if !strings.Contains(errorData["message"].(string), "/api/uploads/"+id) {
		t.Fatalf("oversize response omitted the full-content endpoint: %v", tooLarge)
	}
	full := generationHTTP(t, mux, "/api/uploads/"+id).Body.Bytes()
	if string(full) != content {
		t.Fatalf("download fallback changed original bytes: size=%d", len(full))
	}
	filtered := i95ChatObjectAction(t, mux, "session.files", map[string]any{"sessionId": owner, "kind": "upload"})
	if filtered["total"] != float64(1) || len(filtered["files"].([]any)) != 1 {
		t.Fatalf("upload filter did not return the same large upload row: %v", filtered)
	}
}
