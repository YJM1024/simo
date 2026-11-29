package chat

import (
	"bytes"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreSession "simo/internal/core/session"
)

type sol30UploadSample struct{ name, contents string }

func sol30UploadRequest(t *testing.T, m *Module, files ...sol30UploadSample) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, file := range files {
		part, err := form.CreateFormFile("file", file.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(file.contents)); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/uploads?sessionId=owner", &body).WithContext(t.Context())
	req.Header.Set("Content-Type", form.FormDataContentType())
	mux := http.NewServeMux()
	m.Register(mux)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, req)
	return response
}

type sol30UploadPath struct {
	id   *sol30GeneratedID
	name string
}

func (p sol30UploadPath) Match(value driver.Value) bool {
	return value == "uploads/owner/"+p.id.id+"-"+p.name
}

func TestUnitSol30UploadBatchRoundTripsOrCleansFilesOnRollback(t *testing.T) {
	for _, failCommit := range []bool{false, true} {
		label := "success"
		if failCommit {
			label = "second insert fails"
		}
		t.Run(label, func(t *testing.T) {
			f := unitLoop(t)
			f.m.sandbox = unitToolModule(t).sandbox
			f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "owner"}}}
			files := []sol30UploadSample{{"quote.txt", "报价表"}, {"review.txt", "已复核"}}
			ids := []*sol30GeneratedID{{prefix: "att-"}, {prefix: "att-"}}
			f.sql.ExpectBegin()
			prepared := f.sql.ExpectPrepare("INSERT INTO uploads").WillBeClosed()
			for i, file := range files {
				insert := prepared.ExpectExec().WithArgs(ids[i], "owner", file.name, sol30UploadPath{id: ids[i], name: file.name},
					"text/plain", len(file.contents), sqlmock.AnyArg())
				if i == 1 && failCommit {
					insert.WillReturnError(errors.New("upload metadata unavailable"))
				} else {
					insert.WillReturnResult(sqlmock.NewResult(1, 1))
				}
			}
			if failCommit {
				f.sql.ExpectRollback()
			} else {
				f.sql.ExpectCommit()
			}

			response := sol30UploadRequest(t, f.m, files...)
			var payload map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(f.m.sandbox.Workspace, "uploads", "owner")
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if failCommit {
				if response.Code != 500 || payload["code"] != "internal" || payload["attachments"] != nil || len(entries) != 0 {
					t.Fatalf("rolled back upload leaked partial state: %s, files=%v", response.Body, entries)
				}
				return
			}
			if response.Code != 200 || payload["ok"] != true || len(entries) != len(files) {
				t.Fatalf("committed batch did not retain file records: %s, files=%v", response.Body, entries)
			}
			attachments := payload["attachments"].([]any)
			for i, file := range files {
				att := sol30Object(t, attachments[i])
				data, err := os.ReadFile(filepath.Join(dir, ids[i].id+"-"+file.name))
				if err != nil || string(data) != file.contents || att["id"] != ids[i].id ||
					att["size"] != float64(len(file.contents)) || att["relPath"] != nil || att["sessionId"] != nil {
					t.Fatalf("attachment projection=%v, content=%q (%v)", att, data, err)
				}
			}
		})
	}
}

func TestUnitSol30UploadRejectsEntireBatchBeforeSaving(t *testing.T) {
	for _, tc := range []struct {
		label, code string
		status      int
		files       []sol30UploadSample
	}{
		{"required file field", "missing_file", 400, nil},
		{"empty second upload", "empty_file", 400, []sol30UploadSample{{"good.txt", "review"}, {"empty.txt", ""}}},
		{"unsupported second upload", "unsupported_type", 415, []sol30UploadSample{{"good.txt", "review"}, {"unsupported.bin", "contents"}}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := unitLoop(t)
			f.m.sandbox = unitToolModule(t).sandbox
			response := sol30UploadRequest(t, f.m, tc.files...)
			var payload map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || response.Code != tc.status {
				t.Fatalf("HTTP %d: %s (%v)", response.Code, response.Body, err)
			}
			if payload["code"] != tc.code {
				t.Fatalf("legacy error code differs: %v", payload)
			}
			sol30ErrorCode(t, payload, tc.code)
			if _, err := os.Stat(filepath.Join(f.m.sandbox.Workspace, "uploads", "owner")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("rejected upload created a session directory: %v", err)
			}
		})
	}
}

func sol30UploadRow(f loopFixture, relative string) {
	f.sql.ExpectQuery("FROM uploads WHERE id =").WithArgs("att-fixture").
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "name", "rel_path", "mime", "size", "created_at"}).
			AddRow("att-fixture", "owner", "报价?.txt", relative, "text/html", len("approved quote"), 300))
}

func TestUnitSol30UploadAccessUsesSafeMetadataAndRejectsOutsidePaths(t *testing.T) {
	f := unitLoop(t)
	f.m.sandbox = unitToolModule(t).sandbox
	const path = "/api/uploads/att-fixture"
	const rel = "uploads/owner/attached.txt"
	const content = "approved quote"
	actual := filepath.Join(f.m.sandbox.Workspace, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(actual), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(actual, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	sol30UploadRow(f, rel)
	meta := sol30Request(t, f.m, "GET", path+"/meta", "", "", 200)
	upload := sol30Object(t, meta["upload"])
	if upload["id"] != "att-fixture" || upload["relPath"] != nil || upload["sessionId"] != nil ||
		sol30Object(t, meta["attachment"])["id"] != "att-fixture" {
		t.Fatalf("metadata download exposed storage details: %v", meta)
	}
	mux := http.NewServeMux()
	f.m.Register(mux)
	for _, query := range []string{"", "?preview=1"} {
		sol30UploadRow(f, rel)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest("GET", path+query, nil))
		disposition, args, err := mime.ParseMediaType(response.Header().Get("Content-Disposition"))
		want := "attachment"
		if query != "" {
			want = "inline"
		}
		if err != nil || response.Code != 200 || response.Body.String() != content || disposition != want ||
			args["filename"] != "报价_.txt" || response.Header().Get("X-Content-Type-Options") != "nosniff" ||
			!strings.HasPrefix(response.Header().Get("Content-Security-Policy"), "sandbox") ||
			!strings.HasPrefix(response.Header().Get("Content-Type"), "text/plain") {
			t.Fatalf("download response = %d %s %v, disposition=%s, params=%v, err=%v",
				response.Code, response.Body, response.Header(), disposition, args, err)
		}
	}
	sol30UploadRow(f, "uploads/another/attached.txt")
	sol30ErrorCode(t, sol30Request(t, f.m, "GET", path, "", "", 404), "invalid_path")
	sol30UploadRow(f, "uploads/owner/missing.txt")
	sol30ErrorCode(t, sol30Request(t, f.m, "GET", path, "", "", 404), "upload_not_found")
	f.sql.ExpectQuery("FROM uploads WHERE id =").WithArgs("missing").WillReturnError(sql.ErrNoRows)
	sol30ErrorCode(t, sol30Request(t, f.m, "GET", "/api/uploads/missing/meta", "", "", 404), "upload_not_found")
	sol30ErrorCode(t, sol30Request(t, f.m, "DELETE", path, "", "", 403), "R4_CONFIRM_REQUIRED")
}

func TestUnitSol30WorkspaceFileProjectionKeepsOnlyPublicOwnedOutput(t *testing.T) {
	f := unitLoop(t)
	const valid = "main/conversations/owner/tasks/task-1/output/quote.md"
	buildRows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "task_id", "name", "rel_path", "mime", "size", "created_at", "storage_scope", "workspace_rel_path"})
	}
	f.sql.ExpectQuery("FROM task_artifacts a").WithArgs("owner", "session:owner", "workspace").
		WillReturnRows(buildRows().
			AddRow("valid", "task-1", "quote.md", "", "text/markdown", 30, 100, "workspace", valid).
			AddRow("duplicate", "task-1", "Quote.md", "", "text/markdown", 31, 101, "workspace", strings.ReplaceAll(valid, "quote.md", "Quote.md")).
			AddRow("private", "task-1", "private.md", "", "text/markdown", 32, 102, "workspace", "main/conversations/owner/tasks/task-1/_internal/private.md").
			AddRow("foreign", "task-1", "other.md", "", "text/markdown", 33, 103, "workspace", "main/conversations/outside/tasks/task-1/output/other.md").
			AddRow("unknown-area", "task-1", "unknown.md", "", "text/markdown", 34, 104, "unknown-storage", "")).
		RowsWillBeClosed()
	req := sol30Request(t, f.m, "GET", "/api/sessions/owner/files?kind=workspace", "", "", 200)
	files := req["files"].([]any)
	if req["total"] != float64(1) || len(files) != 1 {
		t.Fatalf("workspace list included private, foreign, or duplicate files: %v", req)
	}
	file := sol30Object(t, files[0])
	source := sol30Object(t, file["source"])
	if file["kind"] != "workspace" || file["id"] != "file-artifact-valid" || file["name"] != "quote.md" ||
		source["path"] != "workspace/"+valid || file["previewUrl"] != "/api/artifacts/valid/content?source=files" {
		t.Fatalf("workspace result lost the correct source path: %v", file)
	}
	f.sql.ExpectQuery("FROM task_artifacts a").WithArgs("owner", "session:owner", "artifact").
		WillReturnRows(buildRows().AddRow("bad", "task-1", "bad.md", "", "text/markdown", "bad size", 100, "legacy_artifacts", "")).
		RowsWillBeClosed()
	sol30ErrorCode(t, sol30Request(t, f.m, "GET", "/api/sessions/owner/files?kind=artifact", "", "", 500), "internal")
}
