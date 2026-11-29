package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/platform/config"
	platformlog "simo/internal/platform/log"
)

type p4Site struct {
	*app
	t *testing.T
}

func newP4Site(t *testing.T) p4Site {
	t.Helper()
	t.Setenv("SIMO_HOME", t.TempDir())
	cfg, err := config.Parse([]string{"-model", "mock"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := buildApp(context.Background(), cfg, platformlog.Discard())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })
	return p4Site{a, t}
}

func (s p4Site) call(method, path, contentType string, body io.Reader) *httptest.ResponseRecorder {
	s.t.Helper()
	req := httptest.NewRequest(method, path, body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	s.handler.ServeHTTP(w, req)
	return w
}
func (s p4Site) get(path string) *httptest.ResponseRecorder {
	return s.call(http.MethodGet, path, "", nil)
}
func (s p4Site) decode(w *httptest.ResponseRecorder, status int, out any) {
	s.t.Helper()
	if w.Code != status {
		s.t.Fatalf("status %d want %d: %s", w.Code, status, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		s.t.Fatal(err)
	}
}
func (s p4Site) fail(w *httptest.ResponseRecorder, status int, code, msg string) {
	s.t.Helper()
	var resp struct {
		OK    bool
		Error struct{ Code, Message string }
	}
	s.decode(w, status, &resp)
	if resp.OK || resp.Error.Code != code || (msg != "" && resp.Error.Message != msg) || resp.Error.Message == "" {
		s.t.Fatalf("invalid error: %s", w.Body.String())
	}
}
func (s p4Site) upload(session string, parts ...p4Upload) *httptest.ResponseRecorder {
	s.t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, p := range parts {
		w, err := writer.CreateFormFile("file", p.name)
		if err != nil {
			s.t.Fatal(err)
		}
		if _, err = w.Write(p.data); err != nil {
			s.t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		s.t.Fatal(err)
	}
	return s.call(http.MethodPost, "/api/uploads?sessionId="+session, writer.FormDataContentType(), &body)
}

type p4Upload struct {
	name string
	data []byte
}
type p4List struct {
	Total int
	Files []struct {
		ID, Name, Kind, Mime, PreviewURL, DownloadURL string
		Size, CreatedAt                               int64
		Source                                        map[string]string
	}
}

func (s p4Site) files(session, filter string) p4List {
	var r p4List
	s.decode(s.get("/api/sessions/"+session+"/files?kind="+filter), 200, &r)
	return r
}
func (s p4Site) addArtifact(id, session, name, relative, scope, kind string, data []byte, at int) {
	s.t.Helper()
	root := s.sandbox.Artifacts
	legacyPath := relative
	workspacePath := ""
	if scope == "workspace" {
		root = s.sandbox.Workspace
		workspacePath = relative
		legacyPath = ""
	}
	if data != nil {
		path := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			s.t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			s.t.Fatal(err)
		}
	}
	if err := s.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path) VALUES(?,?,?,?,?,?,?,?,?,?)`, id, "session:"+session, name, legacyPath, "text/markdown", len(data), at, kind, scope, workspacePath)
		return err
	}); err != nil {
		s.t.Fatal(err)
	}
}

func TestIntegrationP4UploadAndFiles(t *testing.T) {
	s := newP4Site(t)
	if empty := s.files("main", ""); empty.Total != 0 || empty.Files == nil {
		t.Fatal(empty)
	}
	content := bytes.Repeat([]byte("a"), 1024)
	var uploaded struct {
		Attachments []struct {
			ID, Name string
			Size     int
		}
	}
	s.decode(s.upload("main", p4Upload{"笔记.txt", content}), 200, &uploaded)
	if len(uploaded.Attachments) != 1 || uploaded.Attachments[0].Size != 1024 {
		t.Fatal(uploaded)
	}
	id := uploaded.Attachments[0].ID
	files := s.files("main", "upload")
	if files.Total != 1 || len(files.Files) != 1 {
		t.Fatal(files)
	}
	f := files.Files[0]
	if f.ID == "" || f.Source["uploadId"] != id || f.Kind != "upload" || f.Size != 1024 || f.CreatedAt <= 0 || f.Name != "笔记.txt" || f.Mime != "text/plain" || f.Source["path"] == "" {
		t.Fatalf("file metadata: %+v", f)
	}
	for _, tc := range []struct{ url, mode string }{{f.PreviewURL, "inline"}, {f.DownloadURL, "attachment"}} {
		res := s.get(tc.url)
		mode, params, e := mime.ParseMediaType(res.Header().Get("Content-Disposition"))
		if res.Code != 200 || res.Header().Get("Content-Length") != "1024" || !bytes.Equal(res.Body.Bytes(), content) || e != nil || mode != tc.mode || params["filename"] != "笔记.txt" {
			t.Errorf("upload response: %d %v", res.Code, res.Header())
		}
	}
	var meta struct{ Upload struct{ ID string } }
	s.decode(s.get("/api/uploads/"+id+"/meta"), 200, &meta)
	if meta.Upload.ID != id {
		t.Fatal(meta)
	}
	s.fail(s.get("/api/sessions/main/files?kind=docx"), 400, "bad_request", "kind 只支持 artifact|upload|workspace")
	s.fail(s.get("/api/sessions/unknown/files"), 404, "not_found", "会话不存在")
	var child struct{ Session struct{ ID string } }
	s.decode(s.call("POST", "/api/sessions", "application/json", strings.NewReader(`{"parentId":"main","title":"另一个会话","draft":false}`)), 201, &child)
	if got := s.files(child.Session.ID, "upload"); got.Total != 0 {
		t.Fatal(got)
	}
	s.addArtifact("public", "main", "交付.md", "public/交付.md", "legacy_artifacts", "user_delivery", []byte("# report"), 2)
	s.addArtifact("workspace", "main", "工作记录.md", "main/output/notes.md", "workspace", "user_delivery", []byte("# note"), 3)
	s.addArtifact("private", "main", "过程.md", "main/tasks/task-a/_internal/trace.md", "workspace", "internal", []byte("note"), 4)
	if r := s.files("main", ""); r.Total != 3 || len(r.Files) != 3 {
		t.Fatal(r)
	}
	if r := s.files("main", "workspace"); r.Total != 1 || r.Files[0].Kind != "workspace" || r.Files[0].Name != "工作记录.md" {
		t.Fatal(r)
	}
	s.addArtifact("same-source", "main", "工作记录.md", "main/output/notes.md", "workspace", "user_delivery", nil, 8)
	if got := s.files("main", ""); got.Total != 3 {
		t.Fatalf("duplicate storage path: %+v", got)
	}
	for _, filter := range []string{"", "artifact", "workspace"} {
		for _, f := range s.files("main", filter).Files {
			if f.Name == "过程.md" {
				t.Fatalf("private file in %s", filter)
			}
		}
	}
}

func TestIntegrationP4UploadsRejectInvalidBatches(t *testing.T) {
	s := newP4Site(t)
	for _, tc := range []struct {
		name   string
		data   []byte
		status int
		code   string
	}{{"empty.txt", []byte{}, 400, "empty_file"}, {"not-a-document.exe", []byte("test"), 415, "unsupported_type"}, {"large.txt", make([]byte, (20<<20)+1), 413, "file_too_large"}, {"folder/note.txt", []byte("note"), 400, "invalid_path"}} {
		s.fail(s.upload("main", p4Upload{"valid.txt", []byte("first")}, p4Upload{tc.name, tc.data}), tc.status, tc.code, "")
		if got := s.files("main", "upload"); got.Total != 0 {
			t.Fatalf("database contains half a batch: %+v", got)
		}
		stored, err := filepath.Glob(filepath.Join(s.sandbox.Workspace, "uploads", "main", "*"))
		if err != nil || len(stored) != 0 {
			t.Fatalf("uncommitted files %v, %v", stored, err)
		}
	}
	s.fail(s.call("POST", "/api/uploads?sessionId=main", "text/plain", strings.NewReader("not multipart")), 400, "invalid_multipart", "")
	s.fail(s.upload("main"), 400, "missing_file", "")
	s.fail(s.get("/api/uploads/missing"), 404, "upload_not_found", "附件不存在")
	s.fail(s.get("/api/uploads/missing/meta"), 404, "upload_not_found", "附件不存在")
	parts := make([]p4Upload, 6)
	for i := range parts {
		parts[i] = p4Upload{fmt.Sprintf("%d.txt", i), []byte("note")}
	}
	s.fail(s.upload("main", parts...), 400, "too_many_attachments", "")
}

func TestIntegrationP4DeliverableListsAndContent(t *testing.T) {
	s := newP4Site(t)
	const endpoint = "/api/deliverables"
	type page struct {
		Total        int
		HasMore      bool
		Deliverables []struct {
			ID, Name, SessionID, PreviewURL, DownloadURL string
			CreatedAt, Size                              int64
			UserDelivery                                 bool
		}
	}
	s.fail(s.get("/api/artifacts/unregistered/content"), 404, "not_found", "产物不存在")
	var empty page
	s.decode(s.get(endpoint), 200, &empty)
	if empty.Total != 0 || empty.Deliverables == nil {
		t.Fatal(empty)
	}
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("季度报告%d.md", i)
		s.addArtifact(fmt.Sprintf("a%d", i), "main", name, "files/"+name, "legacy_artifacts", "user_delivery", []byte("# file"), 42)
	}
	s.addArtifact("internal", "main", "note.txt", "main/tasks/a/_internal/note.txt", "workspace", "internal", []byte("private note"), 43)
	var seen = map[string]bool{}
	for _, offset := range []int{0, 3} {
		var p page
		s.decode(s.get(fmt.Sprintf("%s?limit=3&offset=%d", endpoint, offset)), 200, &p)
		if p.Total != 6 || len(p.Deliverables) != 3 || p.HasMore != (offset == 0) {
			t.Fatal(p)
		}
		for _, d := range p.Deliverables {
			if seen[d.ID] || !d.UserDelivery || d.SessionID != "main" || d.Size != 6 || d.CreatedAt != 42 {
				t.Fatal(d)
			}
			seen[d.ID] = true
			for _, tc := range []struct{ url, mode string }{{d.PreviewURL, "inline"}, {d.DownloadURL, "attachment"}} {
				res := s.get(tc.url)
				mode, params, err := mime.ParseMediaType(res.Header().Get("Content-Disposition"))
				if res.Code != 200 || res.Body.String() != "# file" || res.Header().Get("Content-Type") != "text/markdown; charset=utf-8" || err != nil || mode != tc.mode || params["filename"] != d.Name {
					t.Fatal(d, res.Code, res.Header(), res.Body.String())
				}
			}
		}
	}
	for _, tc := range []struct{ query, code string }{{"limit=0", "invalid_limit"}, {"limit=101", "invalid_limit"}, {"offset=-1", "invalid_offset"}, {"foo=1", "invalid_argument"}} {
		s.fail(s.get(endpoint+"?"+tc.query), 400, tc.code, "")
	}
	for _, suffix := range []string{"", "?source=other"} {
		s.fail(s.get("/api/artifacts/internal/content"+suffix), 404, "not_found", "产物路径非法或不可作为用户交付物")
	}
	if w := s.get("/api/artifacts/internal/content?source=files"); w.Code != 200 || w.Body.String() != "private note" {
		t.Fatal(w.Code, w.Body.String())
	}
	s.addArtifact("missing", "main", "gone.md", "main/output/missing.md", "workspace", "user_delivery", nil, 44)
	s.fail(s.get("/api/artifacts/missing/content"), 404, "not_found", "产物不存在")
	s.addArtifact("wrong-owner", "another", "wrong.md", "main/output/missing.md", "workspace", "user_delivery", nil, 43)
	s.fail(s.get("/api/artifacts/wrong-owner/content?source=files"), 404, "not_found", "产物路径非法")
	s.addArtifact("invalid", "main", "invalid.md", "main/data/notes.md", "workspace", "user_delivery", nil, 45)
	s.fail(s.get("/api/artifacts/invalid/content?source=files"), 404, "not_found", "产物路径非法")
}

func TestIntegrationP4ChatAttachmentOwnershipAndDiskFailures(t *testing.T) {
	s := newP4Site(t)
	run, cancel := context.WithCancel(context.Background())
	if err := s.registry.Start(run); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		if err := s.registry.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	const attachmentName = "记录.txt"
	var uploaded struct{ Attachments []struct{ ID string } }
	s.decode(s.upload("main", p4Upload{attachmentName, []byte("source document")}), 200, &uploaded)
	id := uploaded.Attachments[0].ID
	var child struct{ Session struct{ ID string } }
	s.decode(s.call("POST", "/api/sessions", "application/json", strings.NewReader(`{"parentId":"main","title":"另外的工作","draft":false}`)), 201, &child)
	send := func(session string, attachments []string) *httptest.ResponseRecorder {
		b, err := json.Marshal(map[string]any{"text": "请记录这份附件", "attachments": attachments, "sessionId": session})
		if err != nil {
			t.Fatal(err)
		}
		return s.call("POST", "/api/chat", "application/json", bytes.NewReader(b))
	}
	if w := send(child.Session.ID, []string{id}); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := send("main", []string{id, id}); w.Code != 200 && w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	var messages struct {
		Messages []struct {
			ID, Text    string
			Attachments []struct{ ID string }
		}
	}
	s.decode(s.get("/api/messages?sessionId=main"), 200, &messages)
	file := s.files("main", "upload").Files[0]
	var found bool
	for _, m := range messages.Messages {
		if m.ID == file.Source["messageId"] && len(m.Attachments) == 1 && m.Attachments[0].ID == id {
			found = true
		}
	}
	if !found {
		t.Fatalf("attached message absent from actual conversation: %+v", messages)
	}
	if w := s.call("DELETE", "/api/uploads/"+id, "", nil); w.Code != 403 {
		t.Fatalf("delete without confirmation: %d", w.Code)
	}
	if err := os.Remove(filepath.Join(s.sandbox.Home, filepath.FromSlash(file.Source["path"]))); err != nil {
		t.Fatal(err)
	}
	s.fail(s.get(file.DownloadURL), 404, "upload_not_found", "附件文件不存在")
}

func TestIntegrationP4StorageFailuresAndCanonicalNames(t *testing.T) {
	s := newP4Site(t)
	s.addArtifact("source-code", "main", "源码.ts", "main/output/review.ts", "workspace", "user_delivery", []byte("export const ready = true"), 1)
	path := "/api/artifacts/source-code/content"
	res := s.get(path)
	if res.Code != 200 || !strings.HasPrefix(res.Header().Get("Content-Type"), "text/plain") || res.Body.String() != "export const ready = true" {
		t.Fatal(res.Header(), res.Body.String())
	}
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("Range", "bytes=0-5")
	rr := httptest.NewRecorder()
	s.handler.ServeHTTP(rr, req)
	if rr.Code != 206 || rr.Body.String() != "export" {
		t.Fatal(rr.Code, rr.Body.String())
	}
	s.addArtifact("name", "main", "folder/笔记.md", "main/output/note.md", "workspace", "user_delivery", []byte("# note"), 2)
	nameRes := s.get("/api/artifacts/name/content?download=1")
	_, params, err := mime.ParseMediaType(nameRes.Header().Get("Content-Disposition"))
	if nameRes.Code != 200 || err != nil || params["filename"] != "笔记.md" {
		t.Fatal(nameRes.Header(), err)
	}
	// A database failure must roll back files successfully copied for the request.
	if err := s.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec(`CREATE TRIGGER reject_test_upload BEFORE INSERT ON uploads BEGIN SELECT RAISE(ABORT, 'fixture'); END`)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	s.fail(s.upload("main", p4Upload{"one.txt", []byte("one")}, p4Upload{"two.txt", []byte("two")}), 500, "internal", "保存附件失败")
	if files := s.files("main", "upload"); files.Total != 0 {
		t.Fatal(files)
	}
	entries, e := os.ReadDir(filepath.Join(s.sandbox.Workspace, "uploads", "main"))
	if e != nil || len(entries) != 0 {
		t.Fatalf("upload rollback: %v %v", entries, e)
	}
}

func TestIntegrationP4ScopedFileApproval(t *testing.T) {
	s := newP4Site(t)
	if err := s.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec(`INSERT INTO approvals(id,tool,args,status,session_id,created_at) VALUES ('p4-main','make_pdf','{"filename":"计划.pdf"}','pending','main',1),('p4-child','make_xlsx','{"filename":"计划.xlsx"}','pending','child',2)`)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:4567"
		w := httptest.NewRecorder()
		s.handler.ServeHTTP(w, req)
		return w
	}
	type response struct {
		Approvals []struct{ ID, SessionID, Status string }
	}
	var main, all response
	s.decode(call("GET", "/api/approvals?sessionId=main", ""), 200, &main)
	s.decode(call("GET", "/api/approvals", ""), 200, &all)
	if len(main.Approvals) != 1 || main.Approvals[0].ID != "p4-main" || len(all.Approvals) != 2 {
		t.Fatal(main, all)
	}
	if w := call("POST", "/api/approvals/p4-child?sessionId=main", `{"decision":"deny"}`); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("POST", "/api/approvals/p4-child?sessionId=child", `{"decision":"deny"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var child response
	s.decode(call("GET", "/api/approvals?sessionId=child", ""), 200, &child)
	if len(child.Approvals) != 1 || child.Approvals[0].Status != "denied" {
		t.Fatal(child)
	}
}

func TestIntegrationP4FilePageReportsStoreFailure(t *testing.T) {
	s := newP4Site(t)
	// Close the isolated fixture to reproduce a real storage outage through the
	// application entry points. In particular an outage must never look like 404.
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	s.fail(s.get("/api/sessions/main/files"), 500, "internal", "读取文件失败")
	s.fail(s.upload("main", p4Upload{"note.txt", []byte("note")}), 500, "internal", "读取会话失败")
	s.fail(s.get("/api/uploads/unknown/meta"), 500, "internal", "读取附件失败")
	s.fail(s.get("/api/uploads/unknown"), 500, "internal", "读取附件失败")
	s.fail(s.get("/api/artifacts/unknown/content"), 500, "internal", "读取产物失败")
}
