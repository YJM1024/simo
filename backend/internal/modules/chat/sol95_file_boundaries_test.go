package chat

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreSession "simo/internal/core/session"
)

func decodeUploadResponse(t *testing.T, r *httptest.ResponseRecorder, status int) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(r.Body.Bytes(), &payload); err != nil || r.Code != status {
		t.Fatalf("upload response = %d %s (%v), want HTTP %d", r.Code, r.Body, err, status)
	}
	return payload
}

func TestUnitSol95UploadExactBytesRoundTripAndAppearInOwningFiles(t *testing.T) {
	f := unitLoop(t)
	f.m.sandbox = unitToolModule(t).sandbox
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "owner", Title: "Quotes"}}}
	id := &sol30GeneratedID{prefix: "att-"}
	const name, mime = "quote.txt", "text/plain"
	content := strings.Repeat("quote accepted\n", 68) + "done"
	if len(content) != 1024 {
		t.Fatalf("fixture must be 1024 bytes, got %d", len(content))
	}
	f.sql.ExpectBegin()
	insert := f.sql.ExpectPrepare("INSERT INTO uploads").WillBeClosed()
	insert.ExpectExec().WithArgs(id, "owner", name, sol30UploadPath{id: id, name: name}, mime, len(content), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectCommit()

	receipt := decodeUploadResponse(t, sol30UploadRequest(t, f.m, sol30UploadSample{name, content}), http.StatusOK)
	attachments := receipt["attachments"].([]any)
	if len(attachments) != 1 || sol30Object(t, attachments[0])["id"] != id.id {
		t.Fatalf("upload receipt does not identify persisted file: %v", receipt)
	}
	relative := "uploads/owner/" + id.id + "-" + name
	f.sql.ExpectQuery("FROM uploads WHERE id =").WithArgs(id.id).
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "name", "rel_path", "mime", "size", "created_at"}).
			AddRow(id.id, "owner", name, relative, mime, len(content), 1))
	response := httptest.NewRecorder()
	mux := http.NewServeMux()
	f.m.Register(mux)
	mux.ServeHTTP(response, httptest.NewRequest("GET", "/api/uploads/"+id.id, nil).WithContext(t.Context()))
	if response.Code != http.StatusOK || response.Header().Get("Content-Length") != strconv.Itoa(len(content)) || response.Body.String() != content {
		t.Fatalf("download did not preserve exact bytes: HTTP %d, length %s, body length %d",
			response.Code, response.Header().Get("Content-Length"), response.Body.Len())
	}

	f.sql.ExpectQuery("FROM uploads u WHERE u.session_id").WithArgs("owner").
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "rel_path", "mime", "size", "created_at", "message_id"}).
			AddRow(id.id, name, relative, mime, len(content), 1, "")).RowsWillBeClosed()
	files := sol30Request(t, f.m, "GET", "/api/sessions/owner/files?kind=upload", "", "", 200)
	want := map[string]any{
		"id": "file-upload-" + id.id, "kind": "upload", "name": name, "mime": mime, "size": float64(1024), "createdAt": float64(1),
		"source":     map[string]any{"messageId": "", "uploadId": id.id, "path": "workspace/" + relative},
		"previewUrl": "/api/uploads/" + id.id + "?preview=1", "downloadUrl": "/api/uploads/" + id.id,
	}
	if files["total"] != float64(1) || !reflect.DeepEqual(files["files"], []any{want}) {
		t.Fatalf("owning file list lost upload metadata: %v", files)
	}
}

func TestUnitSol95SessionFileAggregationReturnsCompleteRowsAndEmptyList(t *testing.T) {
	f := unitLoop(t)
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "owner", Title: "Quotes"}}}
	const artifacts = "FROM task_artifacts a"
	const uploads = "FROM uploads u WHERE u.session_id"
	artifactRows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "task_id", "name", "rel_path", "mime", "size", "created_at", "storage_scope", "workspace_rel_path"})
	}
	uploadRows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "name", "rel_path", "mime", "size", "created_at", "message_id"})
	}
	relative := "main/conversations/owner/tasks/task-1/output/review.md"
	formal := "main/conversations/owner/tasks/task-1/output/artifact-a"
	f.sql.ExpectQuery(artifacts).WithArgs("owner", "session:owner", "").
		WillReturnRows(artifactRows().
			AddRow("legacy", "task-1", "quote.txt", "task-1/quote.txt", "text/plain", 45, 12, "legacy_artifacts", "").
			AddRow("formal", "task-1", "approval.md", formal, "text/markdown", 22, 14, "artifacts", "").
			AddRow("other-owner", "task-1", "different.md", "main/conversations/different/tasks/task-1/output/artifact-b", "text/markdown", 22, 14, "artifacts", "").
			AddRow("workspace", "task-1", "review.md", "", "text/markdown", 55, 15, "workspace", relative)).
		RowsWillBeClosed()
	f.sql.ExpectQuery(uploads).WithArgs("owner").
		WillReturnRows(uploadRows().AddRow("att-7", "evidence.png", "uploads/owner/att-7-evidence.png", "image/png", 64, 16, "msg-proof")).
		RowsWillBeClosed()
	out := sol30Request(t, f.m, "GET", "/api/sessions/owner/files", "", "", 200)
	rows := out["files"].([]any)
	if out["total"] != float64(4) || len(rows) != 4 {
		t.Fatalf("aggregate file endpoint returned unexpected count: %v", out)
	}
	for i, tc := range []struct {
		id, kind, name, mime, path, url string
		size, at                        float64
	}{
		{"file-artifact-legacy", "artifact", "quote.txt", "text/plain", "artifacts/task-1/quote.txt", "/api/artifacts/legacy/content", 45, 12},
		{"file-artifact-formal", "artifact", "approval.md", "text/markdown", "artifacts/" + formal, "/api/artifacts/formal/content", 22, 14},
		{"file-artifact-workspace", "artifact", "review.md", "text/markdown", "workspace/" + relative, "/api/artifacts/workspace/content", 55, 15},
		{"file-upload-att-7", "upload", "evidence.png", "image/png", "workspace/uploads/owner/att-7-evidence.png", "/api/uploads/att-7", 64, 16},
	} {
		record := sol30Object(t, rows[i])
		if len(record) != 9 || record["id"] != tc.id || record["kind"] != tc.kind || record["name"] != tc.name ||
			record["mime"] != tc.mime || record["size"] != tc.size || record["createdAt"] != tc.at ||
			!strings.HasPrefix(stringArg(record, "previewUrl"), tc.url) || !strings.HasPrefix(stringArg(record, "downloadUrl"), tc.url) ||
			sol30Object(t, record["source"])["path"] != tc.path {
			t.Fatalf("file row %d has incorrect metadata: %v", i, record)
		}
	}
	f.sql.ExpectQuery(artifacts).WithArgs("owner", "session:owner", "").WillReturnRows(artifactRows()).RowsWillBeClosed()
	f.sql.ExpectQuery(uploads).WithArgs("owner").WillReturnRows(uploadRows()).RowsWillBeClosed()
	empty := sol30Request(t, f.m, "GET", "/api/sessions/owner/files", "", "", 200)
	if empty["total"] != float64(0) || !reflect.DeepEqual(empty["files"], []any{}) {
		t.Fatalf("empty file drawer response = %v", empty)
	}
}

func TestUnitSol95UploadBatchSizeAndCountFailBeforeStorage(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		status     int
		files      func() []sol30UploadSample
	}{
		{"one oversized file rejects valid peer", "file_too_large", 413, func() []sol30UploadSample {
			return []sol30UploadSample{{"quote.txt", "included only if entire batch succeeds"}, {"too-large.txt", strings.Repeat("a", int(maxUploadFileBytes)+1)}}
		}},
		{"more than five files", "too_many_attachments", 400, func() []sol30UploadSample {
			files := make([]sol30UploadSample, 0, maxMessageAttachments+1)
			for i := 0; i <= maxMessageAttachments; i++ {
				files = append(files, sol30UploadSample{fmt.Sprintf("quote-%d.txt", i), "price evidence"})
			}
			return files
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			f.m.sandbox = unitToolModule(t).sandbox
			r := sol30UploadRequest(t, f.m, tc.files()...)
			info := sol30ErrorCode(t, decodeUploadResponse(t, r, tc.status), tc.code)
			if tc.code == "file_too_large" && info["message"] != "单文件超过 20 MiB" {
				t.Fatalf("reason did not identify file-size limit: %v", info)
			}
			if _, err := os.Stat(filepath.Join(f.m.sandbox.Workspace, "uploads", "owner")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("rejected batch created an attachment path: %v", err)
			}
			f.sql.ExpectQuery("FROM uploads u WHERE u.session_id").WithArgs("owner").
				WillReturnRows(sqlmock.NewRows([]string{"id", "name", "rel_path", "mime", "size", "created_at", "message_id"})).
				RowsWillBeClosed()
			list := sol30Request(t, f.m, "GET", "/api/sessions/owner/files?kind=upload", "", "", 200)
			if list["total"] != float64(0) || !reflect.DeepEqual(list["files"], []any{}) {
				t.Fatalf("rejected upload was visible as a partial file: %v", list)
			}
		})
	}
}

func TestUnitSol95UploadStorageFailureLeavesExistingContentUntouched(t *testing.T) {
	const path = "/api/uploads/att-fixture"
	const rel = "uploads/owner/fixture.txt"
	f := unitLoop(t)
	f.m.sandbox = nil
	sample := sol30UploadSample{"quote.txt", "quotation"}
	sol30ErrorCode(t, decodeUploadResponse(t, sol30UploadRequest(t, f.m, sample), 500), "internal")
	sol30UploadRow(f, rel)
	sol30ErrorCode(t, sol30Request(t, f.m, "GET", path, "", "", 500), "internal")

	f.m.sandbox = unitToolModule(t).sandbox
	blocked := filepath.Join(f.m.sandbox.Workspace, "uploads")
	const preserved = "this existing file must not be changed"
	if err := os.WriteFile(blocked, []byte(preserved), 0o600); err != nil {
		t.Fatal(err)
	}
	rejected := sol30ErrorCode(t, decodeUploadResponse(t, sol30UploadRequest(t, f.m, sample), 500), "internal")
	data, err := os.ReadFile(blocked)
	if err != nil || string(data) != preserved || rejected["message"] != "保存附件失败" {
		t.Fatalf("failed storage (err=%v) changed existing content or error response: %q, %v", err, data, rejected)
	}

	for _, tc := range []struct {
		label, suffix, code string
		queryErr            error
		status              int
	}{
		{"missing content record", "", "upload_not_found", sql.ErrNoRows, 404},
		{"metadata lookup failed", "/meta", "internal", errors.New("database unavailable"), 500},
		{"content lookup failed", "", "internal", errors.New("database unavailable"), 500},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f.sql.ExpectQuery("FROM uploads WHERE id =").WithArgs("att-fixture").WillReturnError(tc.queryErr)
			result := sol30Request(t, f.m, "GET", path+tc.suffix, "", "", tc.status)
			sol30ErrorCode(t, result, tc.code)
			if result["upload"] != nil || result["attachment"] != nil {
				t.Fatalf("failed lookup returned attachment metadata: %v", result)
			}
		})
	}
}

func TestUnitSol95AttachmentSelectionKeepsUserOrderAndRejectsPartialRows(t *testing.T) {
	ids := []string{"second", " first ", "second", ""}
	const query = "FROM uploads WHERE id IN (?,?) AND session_id = ?"
	rows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "session_id", "name", "rel_path", "mime", "size", "created_at"})
	}
	valid := func() *sqlmock.Rows {
		return rows().AddRow("first", "owner", "first.txt", "uploads/owner/first", "text/plain", 32, 55)
	}
	f := unitLoop(t)
	expect := func() *sqlmock.ExpectedQuery {
		return f.sql.ExpectQuery(regexp.QuoteMeta(query)).WithArgs("second", "first", "owner")
	}
	expect().WillReturnRows(valid().AddRow("second", "owner", "second.txt", "uploads/owner/second", "text/plain", 35, 56)).
		RowsWillBeClosed()
	list, err := f.m.listUploadsByIDs(t.Context(), ids, "owner")
	if err != nil || len(list) != 2 || list[0].ID != "second" || list[1].ID != "first" || list[1].Size != 32 {
		t.Fatalf("resolved attachment order or metadata = %v (%v)", list, err)
	}
	queryErr := errors.New("storage unavailable")
	cursorErr := errors.New("attachment cursor closed early")
	for _, tc := range []struct {
		name, reason string
		rows         *sqlmock.Rows
		err          error
	}{
		{"storage offline", "", nil, queryErr},
		{"foreign or missing attachment", "", valid(), errInvalidAttachment},
		{"row shape invalid", "size", valid().AddRow("second", "owner", "bad.txt", "uploads/owner/bad", "text/plain", "n/a", 56), nil},
		{"cursor interrupted", "", valid().AddRow("second", "owner", "second.txt", "uploads/owner/second", "text/plain", 35, 56).RowError(1, cursorErr), cursorErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.rows == nil {
				expect().WillReturnError(tc.err)
			} else {
				expect().WillReturnRows(tc.rows).RowsWillBeClosed()
			}
			selected, err := f.m.listUploadsByIDs(t.Context(), ids, "owner")
			if selected != nil || err == nil ||
				(tc.err != nil && !errors.Is(err, tc.err)) ||
				(tc.reason != "" && !strings.Contains(err.Error(), tc.reason)) {
				t.Fatalf("partial attachment resolution = %v (%v)", selected, err)
			}
		})
	}
}

func TestUnitSol95FileDrawerRejectsUnreadableSourcesWithoutPartialRows(t *testing.T) {
	for _, failed := range []string{"artifact cursor", "upload query", "upload scan", "upload cursor"} {
		t.Run(failed, func(t *testing.T) {
			f := unitLoop(t)
			artifactRows := sqlmock.NewRows([]string{"id", "task_id", "name", "rel_path", "mime", "size", "created_at", "storage_scope", "workspace_rel_path"}).
				AddRow("legacy", "task-1", "quote.txt", "task-1/quote.txt", "text/plain", 5, 1, "legacy_artifacts", "")
			failure := errors.New("file source unavailable")
			if failed == "artifact cursor" {
				artifactRows.AddRow("new", "task-1", "later.txt", "task-1/later.txt", "text/plain", 6, 2, "legacy_artifacts", "").RowError(1, failure)
			}
			f.sql.ExpectQuery("FROM task_artifacts a").WithArgs("owner", "session:owner", "").WillReturnRows(artifactRows).RowsWillBeClosed()
			if failed != "artifact cursor" {
				query := f.sql.ExpectQuery("FROM uploads u WHERE u.session_id").WithArgs("owner")
				if failed == "upload query" {
					query.WillReturnError(failure)
				} else {
					rows := sqlmock.NewRows([]string{"id", "name", "rel_path", "mime", "size", "created_at", "message_id"}).
						AddRow("ok", "invoice.txt", "uploads/owner/ok-invoice.txt", "text/plain", 5, 4, "msg1")
					var size any = 7
					if failed == "upload scan" {
						size = "invalid size"
					}
					rows.AddRow("later", "later.txt", "uploads/owner/later-later.txt", "text/plain", size, 8, "msg2")
					if failed == "upload cursor" {
						rows.RowError(1, failure)
					}
					query.WillReturnRows(rows).RowsWillBeClosed()
				}
			}
			got := sol30Request(t, f.m, "GET", "/api/sessions/owner/files", "", "", 500)
			errorData := sol30ErrorCode(t, got, "internal")
			if errorData["message"] != "读取文件失败" || got["files"] != nil || got["total"] != nil {
				t.Fatalf("file drawer returned a misleading total from incomplete sources: %v", got)
			}
		})
	}
	f := unitLoop(t)
	out := sol30Request(t, f.m, "GET", "/api/sessions/%20%20/files", "", "", 400)
	if sol30ErrorCode(t, out, "bad_request")["message"] != "sessionId 非法" {
		t.Fatalf("missing owner was accepted for file listing: %v", out)
	}
}

func TestUnitSol95FileDrawerDeduplicatesUploadPathsAndDropsInvalidLegacyRecords(t *testing.T) {
	f := unitLoop(t)
	const owner = "owner"
	f.sql.ExpectQuery("FROM task_artifacts a").WithArgs(owner, "session:owner", "").
		WillReturnRows(sqlmock.NewRows([]string{"id", "task_id", "name", "rel_path", "mime", "size", "created_at", "storage_scope", "workspace_rel_path"}).
			AddRow("unusable", "task-1", "unavailable.txt", "", "text/plain", 8, 1, "legacy_artifacts", "")).
		RowsWillBeClosed()
	f.sql.ExpectQuery("FROM uploads u WHERE u.session_id").WithArgs(owner).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "rel_path", "mime", "size", "created_at", "message_id"}).
			AddRow("original", "quote.txt", "uploads/owner/original-quote.txt", "text/plain", 8, 16, "first").
			AddRow("legacy-copy", "quote copy.txt", "uploads/owner/original-quote.txt", "text/plain", 8, 17, "second")).
		RowsWillBeClosed()
	out := sol30Request(t, f.m, "GET", "/api/sessions/owner/files", "", "", 200)
	rows := out["files"].([]any)
	if out["total"] != float64(1) || len(rows) != 1 {
		t.Fatalf("invalid or duplicate storage record became a drawer row: %v", out)
	}
	row := sol30Object(t, rows[0])
	if row["id"] != "file-upload-original" || sol30Object(t, row["source"])["messageId"] != "first" ||
		row["previewUrl"] != "/api/uploads/original?preview=1" {
		t.Fatalf("file deduplication changed chosen upload reference: %v", row)
	}
}

type failingUploadDirectory struct {
	failureStage string
	fault        error
	opened       []*failingUploadFile
	removed      []string
	closed       bool
	current      map[string]*failingUploadFile
}

type failingUploadFile struct {
	name               string
	stored             strings.Builder
	writeErr, closeErr error
	closed             bool
}

func (f *failingUploadFile) Write(content []byte) (int, error) {
	if f.writeErr != nil {
		n := min(2, len(content))
		f.stored.Write(content[:n])
		return n, f.writeErr
	}
	return f.stored.Write(content)
}

func (f *failingUploadFile) Close() error {
	f.closed = true
	return f.closeErr
}

func (d *failingUploadDirectory) OpenFile(name string, flags int, mode os.FileMode) (io.WriteCloser, error) {
	if d.closed || d.current[name] != nil || flags != os.O_CREATE|os.O_EXCL|os.O_WRONLY || mode.Perm() != 0o600 {
		return nil, errors.New("invalid storage flags or duplicate file")
	}
	f := &failingUploadFile{name: name}
	if strings.HasSuffix(name, "-second.txt") {
		switch d.failureStage {
		case "create":
			return nil, d.fault
		case "write":
			f.writeErr = d.fault
		case "close":
			f.closeErr = d.fault
		}
	}
	d.current[name] = f
	d.opened = append(d.opened, f)
	return f, nil
}

func (d *failingUploadDirectory) Remove(name string) error {
	d.removed = append(d.removed, name)
	delete(d.current, name)
	return nil
}

func (d *failingUploadDirectory) Close() error {
	d.closed = true
	return nil
}

func TestUnitSol95UploadBatchRemovesEveryWrittenFileAfterStorageError(t *testing.T) {
	for _, stage := range []string{"create", "write", "close", "prepare metadata"} {
		t.Run(stage, func(t *testing.T) {
			f := unitLoop(t)
			f.m.sandbox = unitToolModule(t).sandbox
			dir := &failingUploadDirectory{
				failureStage: stage,
				fault:        errors.New("attachment storage unavailable"),
				current:      map[string]*failingUploadFile{},
			}
			f.m.openUploads = func(root, relative string) (uploadDirectory, error) {
				if root != f.m.sandbox.Workspace || relative != filepath.Join("uploads", "owner") {
					t.Fatalf("upload batch opened wrong owner root: %q/%q", root, relative)
				}
				return dir, nil
			}
			if stage == "prepare metadata" {
				f.sql.ExpectBegin()
				f.sql.ExpectPrepare("INSERT INTO uploads").WillReturnError(dir.fault)
				f.sql.ExpectRollback()
			}
			samples := []sol30UploadSample{{"first.txt", "first document"}, {"second.txt", "second document"}}
			result := decodeUploadResponse(t, sol30UploadRequest(t, f.m, samples...), 500)
			if sol30ErrorCode(t, result, "internal")["message"] != "保存附件失败" || result["attachments"] != nil ||
				len(dir.current) != 0 || !dir.closed {
				t.Fatalf("failed upload left partial result or open directory: %v, stored=%v closed=%v", result, dir.current, dir.closed)
			}
			wantFiles := 2
			if stage == "create" {
				wantFiles = 1
			}
			if len(dir.opened) != wantFiles || len(dir.removed) != wantFiles {
				t.Fatalf("cleanup handled wrong files: opens=%d removals=%v", len(dir.opened), dir.removed)
			}
			for i, file := range dir.opened {
				if !file.closed || !slices.Contains(dir.removed, file.name) {
					t.Fatalf("temporary upload was not closed and removed: %+v", file)
				}
				want := samples[i].contents
				if i == 1 && stage == "write" {
					want = want[:2]
				}
				if file.stored.String() != want {
					t.Fatalf("unexpected bytes before error: %q want %q", file.stored.String(), want)
				}
			}
		})
	}
}
