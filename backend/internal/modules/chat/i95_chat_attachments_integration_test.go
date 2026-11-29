package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/platform/llm"
)

type i95AttachmentBody struct {
	name string
	size int64
	tail string
}

type i95RepeatedAttachment byte

func (r i95RepeatedAttachment) Read(data []byte) (int, error) {
	for i := range data {
		data[i] = byte(r)
	}
	return len(data), nil
}

func i95StreamMultipart(t *testing.T, ctx context.Context, server *httptest.Server, owner string, files []i95AttachmentBody, want int) map[string]any {
	t.Helper()
	reader, writer := io.Pipe()
	defer reader.Close()
	form := multipart.NewWriter(writer)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/api/uploads?sessionId="+owner, reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", form.FormDataContentType())
	sent := make(chan error, 1)
	go func() {
		encode := func() error {
			for _, file := range files {
				part, err := form.CreateFormFile("file", file.name)
				if err != nil {
					return err
				}
				if _, err := io.CopyN(part, i95RepeatedAttachment('x'), file.size-int64(len(file.tail))); err != nil {
					return err
				}
				if _, err := io.WriteString(part, file.tail); err != nil {
					return err
				}
			}
			return form.Close()
		}
		err := encode()
		_ = writer.CloseWithError(err)
		sent <- err
	}()
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil || response.StatusCode != want {
		t.Fatalf("native upload status %d, wanted %d: %v (%v)", response.StatusCode, want, body, err)
	}
	_ = reader.Close()
	if err := awaitChatTest(t, sent, "multipart sender finished after response"); want == 200 && err != nil {
		t.Fatal(err)
	}
	return body
}

func TestIntegrationI95MultipartAggregateLimitKeepsPreviousBoundaryUploadReadable(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Archive a large statement")
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const tail = "ledger trailer 2026"
	first := i95StreamMultipart(t, ctx, server, owner, []i95AttachmentBody{{"boundary-ledger.txt", maxUploadFileBytes, tail}}, 200)
	stored := sol30Object(t, i95ChatItems(t, first["attachments"], 1)[0])
	id := stringArg(stored, "id")
	if id == "" || stored["size"] != float64(maxUploadFileBytes) || stored["mime"] != "text/plain" {
		t.Fatal(stored)
	}
	batch := make([]i95AttachmentBody, 0, 6)
	for i := 1; i <= 6; i++ {
		batch = append(batch, i95AttachmentBody{fmt.Sprintf("ledger-volume-%d.txt", i), 18 << 20, ""})
	}
	failed := i95StreamMultipart(t, ctx, server, owner, batch, 413)
	sol30ErrorCode(t, failed, "body_too_large")
	if failed["attachments"] != nil {
		t.Fatal(failed)
	}
	dir := filepath.Join(m.sandbox.Workspace, uploadsRoot, owner)
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), "-boundary-ledger.txt") {
		t.Fatalf("aggregate failure changed the previous upload directory: %v (%v)", entries, err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM uploads WHERE session_id=? AND id=? AND size=?", 1, owner, id, maxUploadFileBytes)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM uploads WHERE session_id=?", 1, owner)
	request, err := http.NewRequestWithContext(ctx, "GET", server.URL+"/api/uploads/"+id, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Range", fmt.Sprintf("bytes=-%d", len(tail)))
	ranged, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer ranged.Body.Close()
	bytes, err := io.ReadAll(io.LimitReader(ranged.Body, int64(len(tail)+1)))
	if err != nil || ranged.StatusCode != 206 || string(bytes) != tail {
		t.Fatalf("durable boundary file range returned %d %q (%v)", ranged.StatusCode, bytes, err)
	}
}

func TestIntegrationI95AttachmentOnlyMessageRecoveryKeepsIdentitiesAndModelEvidence(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Review uploaded records without a caption")
	m.taskSvc = nil
	provider := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已读取录入记录。"}})
	m.provider = provider
	t.Cleanup(m.wg.Wait)
	chat := "/api/chat"
	const longSuffix = ".txt"
	longName := strings.Repeat("r", maxUploadNameRunes+24) + longSuffix
	shortName := strings.Repeat("r", maxUploadNameRunes-len(longSuffix)) + longSuffix
	source := i95ChatUpload(t, mux, owner, map[string]string{longName: "Authorized imported statement"}, 200)
	first := sol30Object(t, i95ChatItems(t, source["attachments"], 1)[0])
	firstID := stringArg(first, "id")
	if firstID == "" || first["name"] != shortName || first["relPath"] != nil {
		t.Fatal(first)
	}
	var firstPath string
	if err := m.store.QueryRow(t.Context(), "SELECT rel_path FROM uploads WHERE id=? AND session_id=?", firstID, owner).Scan(&firstPath); err != nil || firstPath == "" {
		t.Fatalf("durable upload lacks its disk location: %q (%v)", firstPath, err)
	}
	i95ChatExec(t, m, "ALTER TABLE uploads RENAME TO temporarily_unavailable_incoming_uploads")
	sol30ErrorCode(t, i95ChatUpload(t, mux, owner, map[string]string{"second.txt": "Second authorized source"}, 500), "internal")
	dir := filepath.Join(m.sandbox.Workspace, uploadsRoot, owner)
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(firstPath) {
		t.Fatalf("failed upload metadata statement did not roll back the file: %v (%v)", entries, err)
	}
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_incoming_uploads RENAME TO uploads")
	second := sol30Object(t, i95ChatItems(t, i95ChatUpload(t, mux, owner, map[string]string{"second.txt": "Second authorized source"}, 200)["attachments"], 1)[0])
	secondID := stringArg(second, "id")
	if secondID == "" {
		t.Fatal(second)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM uploads WHERE session_id=?", 2, owner)
	request := map[string]any{"sessionId": owner, "attachments": []string{secondID, firstID}, "clientMutationId": "attachment-only-recovery"}
	badRow := max(firstID, secondID)
	i95ChatExec(t, m, "ALTER TABLE uploads RENAME TO original_upload_import_metadata")
	i95ChatExec(t, m, "CREATE INDEX fixture_upload_import_order ON original_upload_import_metadata(id)")
	i95ChatExec(t, m, `CREATE VIEW uploads AS SELECT id,session_id,name,rel_path,mime,created_at,
		CASE WHEN id='`+badRow+`' THEN json_extract('invalid import metadata','$.size') ELSE size END AS size
		FROM original_upload_import_metadata INDEXED BY fixture_upload_import_order`)
	if failed := fiveHTTP(t, mux, "POST", chat, request, 500); failed["messageId"] != nil {
		t.Fatal(failed)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, owner)
	i95ChatExec(t, m, "DROP VIEW uploads")
	i95ChatExec(t, m, "ALTER TABLE original_upload_import_metadata RENAME TO uploads")
	accepted := fiveHTTP(t, mux, "POST", chat, request, 202)
	message := stringArg(accepted, "messageId")
	if message == "" {
		t.Fatal(accepted)
	}
	m.wg.Wait()
	if replay := fiveHTTP(t, mux, "POST", chat, request, 202); replay["idempotent"] != true || replay["messageId"] != message {
		t.Fatal(replay)
	}
	rows := i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+owner, nil, 200)["messages"], 2)
	user := sol30Object(t, rows[0])
	files := i95ChatItems(t, user["attachments"], 2)
	fileNames := map[string]any{}
	for _, raw := range files {
		file := sol30Object(t, raw)
		fileNames[stringArg(file, "id")] = file["name"]
	}
	if user["id"] != message || user["text"] != "" || fileNames[firstID] != shortName || fileNames[secondID] != "second.txt" {
		t.Fatal(user)
	}
	if reply := sol30Object(t, rows[1]); reply["text"] != "已读取录入记录。" || reply["status"] != "done" {
		t.Fatal(reply)
	}
	requests := provider.Requests()
	if len(requests) != 1 {
		t.Fatalf("expected one model turn with restored attachments, got %d", len(requests))
	}
	content := requests[0].Messages[len(requests[0].Messages)-1].Content
	if !strings.HasPrefix(content, "[附件] ") || !strings.Contains(content, "[附件] second.txt ") || !strings.Contains(content, "[附件] "+shortName+" ") || !strings.Contains(content, "workspace/"+firstPath) {
		t.Fatalf("the attachment-only model turn lost a durable reference: %q", content)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM message_attachments WHERE message_id=?", 2, message)
}

func TestIntegrationI95UploadSpoolLossRollsBackOnlyTheInterruptedBatch(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Import the revised ledger bundle")
	const existingBody = "original ledger already imported"
	initial := sol30Object(t, i95ChatItems(t, i95ChatUpload(t, mux, owner, map[string]string{"earlier.txt": existingBody}, 200)["attachments"], 1)[0])
	id := stringArg(initial, "id")
	if id == "" {
		t.Fatal(initial)
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TEMP", tmp)
	t.Setenv("TMP", tmp)
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	storageErr := make(chan error, 1)
	m.openUploads = func(root, relative string) (uploadDirectory, error) {
		storage, err := openLocalUploads(root, relative)
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(tmp)
		if err != nil {
			_ = storage.Close()
			return nil, err
		}
		for _, temporary := range entries {
			if strings.HasPrefix(temporary.Name(), "multipart-") {
				storageErr <- os.Remove(filepath.Join(tmp, temporary.Name()))
				return storage, nil
			}
		}
		storageErr <- fmt.Errorf("native multipart parser did not spool the oversized in-memory part")
		return storage, nil
	}
	files := []i95AttachmentBody{{"new-small-ledger.txt", 24, "small"}, {"new-large-ledger.txt", 9 << 20, "large"}}
	response := i95StreamMultipart(t, ctx, server, owner, files, 400)
	if err := awaitChatTest(t, storageErr, "native multipart spool was released before storage reopened it"); err != nil {
		t.Fatal(err)
	}
	sol30ErrorCode(t, response, "invalid_multipart")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM uploads WHERE session_id=?", 1, owner)
	if entries, err := os.ReadDir(filepath.Join(m.sandbox.Workspace, uploadsRoot, owner)); err != nil || len(entries) != 1 {
		t.Fatalf("failed spool left partial output: %v (%v)", entries, err)
	}
	if got := generationHTTP(t, mux, "/api/uploads/"+id).Body.String(); got != existingBody {
		t.Fatalf("failed spool changed earlier user file: %q", got)
	}
	m.openUploads = nil
	ready := i95ChatItems(t, i95StreamMultipart(t, ctx, server, owner, files, 200)["attachments"], 2)
	for i, raw := range ready {
		view := sol30Object(t, raw)
		if view["name"] != files[i].name || view["size"] != float64(files[i].size) || stringArg(view, "id") == "" {
			t.Fatal(view)
		}
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM uploads WHERE session_id=?", 3, owner)
}

func TestIntegrationI95LegacyUploadKeepsSafeDownloadAfterMetadataIsRepaired(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Restore an imported attachment record")
	const content = "An older review can still be downloaded"
	sol30ErrorCode(t, i95ChatUpload(t, mux, "", map[string]string{"unassigned.txt": content}, 400), codeBadRequest)
	sol30ErrorCode(t, i95ChatUpload(t, mux, ".", map[string]string{"unassigned.txt": content}, 400), codeBadRequest)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM uploads", 0)
	var form bytes.Buffer
	manifest := multipart.NewWriter(&form)
	part, err := manifest.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="file"; filename="earlier�-review.md"`},
		"Content-Type":        {"text/markdown; charset=utf-8"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, content); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Close(); err != nil {
		t.Fatal(err)
	}
	upload := httptest.NewRequestWithContext(t.Context(), "POST", "/api/uploads?sessionId="+owner, &form)
	upload.Header.Set("Content-Type", manifest.FormDataContentType())
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, upload)
	stored := decodeUploadResponse(t, response, 200)
	first := sol30Object(t, i95ChatItems(t, stored["attachments"], 1)[0])
	id := stringArg(first, "id")
	if id == "" || first["name"] != "earlier-review.md" || first["mime"] != "text/markdown" {
		t.Fatal(first)
	}
	base := "/api/uploads/" + id
	var rel string
	if err := m.store.QueryRow(t.Context(), "SELECT rel_path FROM uploads WHERE id=?", id).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	const legacyName = "earlier-review.legacyfixtureformat"
	i95ChatExec(t, m, "UPDATE uploads SET name=?,rel_path=? WHERE id=?", legacyName, "old-archive/"+filepath.Base(rel), id)
	sol30ErrorCode(t, fiveHTTP(t, mux, "GET", base, nil, 404), "invalid_path")
	meta := sol30Object(t, fiveHTTP(t, mux, "GET", base+"/meta", nil, 200)["upload"])
	if meta["id"] != id || meta["name"] != legacyName || meta["size"] != float64(len(content)) {
		t.Fatal(meta)
	}
	i95ChatExec(t, m, "UPDATE uploads SET rel_path=? WHERE id=?", rel, id)
	download := generationHTTP(t, mux, base)
	disposition, parameters, err := mime.ParseMediaType(download.Header().Get("Content-Disposition"))
	if err != nil || download.Code != 200 || download.Body.String() != content || download.Header().Get("Content-Type") != "application/octet-stream" || disposition != "attachment" || parameters["filename"] != legacyName {
		t.Fatalf("incorrect legacy content response: status=%d headers=%v bytes=%q, %v", download.Code, download.Header(), download.Body, err)
	}
	i95ChatExec(t, m, "UPDATE uploads SET name='' WHERE id=?", id)
	unknownName := generationHTTP(t, mux, base)
	_, fields, err := mime.ParseMediaType(unknownName.Header().Get("Content-Disposition"))
	if err != nil || fields["filename"] != "file" || unknownName.Code != 200 || unknownName.Body.String() != content {
		t.Fatalf("legacy upload without a label returned %d %v %q (%v)", unknownName.Code, unknownName.Header(), unknownName.Body, err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM uploads WHERE session_id=? AND id=? AND rel_path=?", 1, owner, id, rel)
}
