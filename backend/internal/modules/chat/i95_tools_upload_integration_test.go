package chat

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationI95ToolsAttachmentRangeArchiveAndStorageLoss(t *testing.T) {
	site := newFollowupSite(t, nil)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.sessions.Register(mux)

	base := "/api/uploads?sessionId=" + site.work
	upload := func(filename, content string, wantStatus int) map[string]any {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, err := form.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", base, &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return decodeUploadResponse(t, rec, wantStatus)
	}

	invalid := upload("../unscoped.txt", "local-only input", http.StatusBadRequest)
	sol30ErrorCode(t, invalid, "invalid_path")
	oversized := upload("ledger.txt", strings.Repeat("x", int(maxUploadFileBytes)+1), http.StatusRequestEntityTooLarge)
	sol30ErrorCode(t, oversized, "file_too_large")
	if uploads := site.scalar(t, "SELECT COUNT(*) FROM uploads WHERE session_id=?", site.work); uploads != 0 {
		t.Fatalf("invalid batch left %d uploads", uploads)
	}

	const content = "0123456789 closing ledger"
	storageDir := filepath.Join(site.chat.sandbox.Workspace, uploadsRoot, site.work)
	if err := os.MkdirAll(filepath.Dir(storageDir), 0o755); err != nil {
		t.Fatal(err)
	}
	const existing = "existing workspace entry"
	if err := os.WriteFile(storageDir, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	failed := upload(" .audit?ledger.txt", content, http.StatusInternalServerError)
	sol30ErrorCode(t, failed, "internal")
	if uploads := site.scalar(t, "SELECT COUNT(*) FROM uploads WHERE session_id=?", site.work); uploads != 0 {
		t.Fatalf("failed storage left %d user-visible uploads", uploads)
	}
	if saved, err := os.ReadFile(storageDir); err != nil || string(saved) != existing {
		t.Fatalf("failed upload changed the existing workspace entry: %q (%v)", saved, err)
	}
	if err := os.Rename(storageDir, storageDir+".preserved"); err != nil {
		t.Fatal(err)
	}
	// Resubmitting the same selection should work as soon as storage is available.
	file := upload(" .audit?ledger.txt", content, http.StatusOK)["attachments"].([]any)[0].(map[string]any)
	id := file["id"].(string)
	if file["name"] != "audit_ledger.txt" || file["size"] != float64(len(content)) {
		t.Fatalf("invalid attachment name or size: %v", file)
	}
	route := "/api/uploads/" + id
	rangeRequest := httptest.NewRequest("GET", route+"?preview=1", nil)
	rangeRequest.Header.Set("Range", "bytes=2-5")
	partial := httptest.NewRecorder()
	mux.ServeHTTP(partial, rangeRequest)
	if partial.Code != http.StatusPartialContent || partial.Body.String() != "2345" ||
		partial.Header().Get("Content-Range") != "bytes 2-5/25" ||
		!strings.HasPrefix(partial.Header().Get("Content-Disposition"), "inline") ||
		partial.Header().Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
		t.Fatalf("invalid range delivery: %d %q %v", partial.Code, partial.Body.String(), partial.Header())
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "DELETE", route, nil, http.StatusForbidden), "R4_CONFIRM_REQUIRED")
	if got := generationHTTP(t, mux, route).Body.String(); got != content {
		t.Fatalf("denied deletion changed file: %q", got)
	}

	fiveHTTP(t, mux, "POST", "/api/sessions/"+site.work+"/archive", nil, http.StatusOK)
	archived := upload("new-after-archive.txt", "not writable", http.StatusConflict)
	sol30ErrorCode(t, archived, codeSessionArchived)
	if got := generationHTTP(t, mux, route).Body.String(); got != content {
		t.Fatalf("archived input must remain readable: %q", got)
	}

	var storedPath string
	if err := site.store.QueryRow(t.Context(), "SELECT rel_path FROM uploads WHERE id=?", id).Scan(&storedPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(site.chat.sandbox.Workspace, storedPath)); err != nil {
		t.Fatal(err)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "GET", route, nil, http.StatusNotFound), "upload_not_found")
	metadata := fiveHTTP(t, mux, "GET", route+"/meta", nil, http.StatusOK)["upload"].(map[string]any)
	if metadata["id"] != id || metadata["size"] != float64(len(content)) ||
		site.scalar(t, "SELECT COUNT(*) FROM uploads WHERE session_id=?", site.work) != 1 {
		t.Fatalf("storage read failure changed durable upload history: %v", metadata)
	}
}

func TestIntegrationI95ToolsAttachmentCatalogRecoveryPreservesPendingMessageAndReadableHistory(t *testing.T) {
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已核对附件索引。"}})
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const contents = "closing balance 43"
	file := i95ChatUpload(t, mux, site.work, map[string]string{"ledger.txt": contents}, 200)["attachments"].([]any)[0].(map[string]any)
	id := file["id"].(string)
	download := "/api/uploads/" + id
	thread := "/api/messages?sessionId=" + site.work
	request := map[string]any{
		"sessionId": site.work, "text": "可以核对附件索引吗？",
		"attachments": []string{id}, "clientMutationId": "attachment-catalog-retry",
	}

	i95ChatExec(t, site.chat, "ALTER TABLE uploads RENAME TO unavailable_uploads")
	for _, path := range []string{download, download + "/meta"} {
		sol30ErrorCode(t, fiveHTTP(t, mux, "GET", path, nil, 500), "internal")
	}
	if response := fiveHTTP(t, mux, "POST", "/api/chat", request, 500); response["messageId"] != nil {
		t.Fatalf("unreadable attachment created a visible message: %v", response)
	}
	i95ChatExec(t, site.chat, "ALTER TABLE unavailable_uploads RENAME TO uploads")
	i95ChatExec(t, site.chat, "UPDATE uploads SET size='unreadable legacy size' WHERE id=?", id)
	if response := fiveHTTP(t, mux, "POST", "/api/chat", request, 500); response["messageId"] != nil {
		t.Fatalf("invalid attachment metadata created a visible message: %v", response)
	}
	if count := site.scalar(t, "SELECT COUNT(*) FROM messages WHERE session_id=?", site.work); count != 0 || len(model.Requests()) != 0 {
		t.Fatalf("unreadable attachment started a partial turn: messages=%d requests=%d", count, len(model.Requests()))
	}
	i95ChatExec(t, site.chat, "UPDATE uploads SET size=? WHERE id=?", len(contents), id)

	response := fiveHTTP(t, mux, "POST", "/api/chat", request, 202)
	site.chat.wg.Wait()
	message := response["messageId"].(string)
	if message == "" || response["idempotent"] == true {
		t.Fatalf("the restored request did not start a fresh turn: %v", response)
	}
	confirmHistory := func() {
		t.Helper()
		rows := fiveHTTP(t, mux, "GET", thread+"&limit=10", nil, 200)["messages"].([]any)
		if len(rows) != 2 {
			t.Fatalf("restoring metadata duplicated or hid the conversation: %v", rows)
		}
		user := rows[0].(map[string]any)
		attachments := user["attachments"].([]any)
		if user["id"] != message || len(attachments) != 1 || attachments[0].(map[string]any)["id"] != id {
			t.Fatalf("message lost its original attachment identity: %v", user)
		}
		answer := rows[1].(map[string]any)
		if answer["text"] != "已核对附件索引。" || answer["status"] != StatusDone {
			t.Fatalf("restored reply was not persisted: %v", answer)
		}
	}
	confirmHistory()
	i95ChatExec(t, site.chat, "UPDATE message_attachments SET size='stale snapshot' WHERE message_id=?", message)
	for _, read := range []string{thread, thread + "&limit=10"} {
		if fail := fiveHTTP(t, mux, "GET", read, nil, 500); fail["messages"] != nil {
			t.Fatalf("broken attachment snapshot exposed partial thread: %v", fail)
		}
	}
	i95ChatExec(t, site.chat, "UPDATE message_attachments SET size=? WHERE message_id=?", len(contents), message)
	confirmHistory()
	if body := generationHTTP(t, mux, download).Body.String(); body != contents {
		t.Fatalf("repairing metadata rewrote the user's original file: %q", body)
	}
}

func TestIntegrationI95ToolsUploadStorageInterruptsOnlyTheNewBatch(t *testing.T) {
	for _, phase := range []string{"create", "write", "close"} {
		t.Run(phase, func(t *testing.T) {
			site := newFollowupSite(t, nil)
			mux := http.NewServeMux()
			site.chat.Register(mux)
			const previousContents = "previous statement remains available"
			saved := i95ChatUpload(t, mux, site.work, map[string]string{"previous.txt": previousContents}, 200)["attachments"].([]any)[0].(map[string]any)
			original := "/api/uploads/" + saved["id"].(string)
			dir := filepath.Join(site.chat.sandbox.Workspace, uploadsRoot, site.work)
			site.chat.openUploads = func(root, relative string) (uploadDirectory, error) {
				local, err := openLocalUploads(root, relative)
				if err != nil {
					return nil, err
				}
				return &i95InterruptedUploadDirectory{uploadDirectory: local, phase: phase}, nil
			}
			files := map[string]string{"first.txt": "closing balance one", "second.txt": "closing balance two"}
			failed := i95ChatUpload(t, mux, site.work, files, 500)
			sol30ErrorCode(t, failed, "internal")
			if failed["attachments"] != nil || site.scalar(t, "SELECT COUNT(*) FROM uploads WHERE session_id=?", site.work) != 1 {
				t.Fatalf("interrupted upload exposed part of the new batch: %v", failed)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), "-previous.txt") {
				t.Fatalf("old file was removed or a partial file survived: %v (%v)", entries, err)
			}
			if body := generationHTTP(t, mux, original).Body.String(); body != previousContents {
				t.Fatalf("an interrupted batch changed the previous readback: %q", body)
			}
			site.chat.openUploads = nil
			recovered := i95ChatUpload(t, mux, site.work, files, 200)["attachments"].([]any)
			if len(recovered) != len(files) || site.scalar(t, "SELECT COUNT(*) FROM uploads WHERE session_id=?", site.work) != 3 {
				t.Fatalf("resubmitting the batch returned inconsistent records: %v", recovered)
			}
			for _, raw := range recovered {
				file := raw.(map[string]any)
				name, id := file["name"].(string), file["id"].(string)
				if body := generationHTTP(t, mux, "/api/uploads/"+id).Body.String(); body != files[name] {
					t.Fatalf("recovered %q returned wrong bytes: %q", name, body)
				}
				delete(files, name)
			}
			if len(files) != 0 {
				t.Fatalf("retry omitted some inputs: %v", files)
			}
		})
	}
}

// Keep actual directory creation, writes, deletion and metadata transactions.
// Only the second writer simulates the storage failure after the first file landed.
type i95InterruptedUploadDirectory struct {
	uploadDirectory
	phase  string
	opened int
}

var i95InterruptedUpload = errors.New("local storage operation interrupted")

func (d *i95InterruptedUploadDirectory) OpenFile(name string, flags int, mode os.FileMode) (io.WriteCloser, error) {
	d.opened++
	if d.opened == 2 && d.phase == "create" {
		return nil, i95InterruptedUpload
	}
	file, err := d.uploadDirectory.OpenFile(name, flags, mode)
	if err == nil && d.opened == 2 {
		file = i95InterruptedUploadFile{WriteCloser: file, phase: d.phase}
	}
	return file, err
}

type i95InterruptedUploadFile struct {
	io.WriteCloser
	phase string
}

func (f i95InterruptedUploadFile) Write(data []byte) (int, error) {
	if f.phase != "write" {
		return f.WriteCloser.Write(data)
	}
	n, err := f.WriteCloser.Write(data[:min(3, len(data))])
	return n, errors.Join(err, i95InterruptedUpload)
}

func (f i95InterruptedUploadFile) Close() error {
	err := f.WriteCloser.Close()
	if f.phase == "close" {
		return errors.Join(err, i95InterruptedUpload)
	}
	return err
}
