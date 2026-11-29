package chat

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"mime/multipart"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strings"
	"testing"

	coresession "simo/internal/core/session"
	platformlog "simo/internal/platform/log"
)

func TestUnitUploadHeaderContract(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		size      int64
		code      string
	}{
		{"表格.XLSX", "表格.XLSX", maxUploadFileBytes, ""}, {"笔记.md", "笔记.md", 1, ""},
		{"app.exe", "app.exe", 2, "unsupported_type"}, {"empty.txt", "empty.txt", 0, "empty_file"},
		{"large.bin", "large.bin", maxUploadFileBytes + 1, "file_too_large"}, {"note.txt", "folder/note.txt", 1, "invalid_path"},
	} {
		h := &multipart.FileHeader{Filename: tc.name, Size: tc.size, Header: make(textproto.MIMEHeader)}
		h.Header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "file", "filename": tc.raw}))
		code, msg, status := validateUploadHeader(h)
		if code != tc.code || (code != "" && (status < 400 || status >= 500 || msg == "")) {
			t.Errorf("%s: got %d %q %q", tc.name, status, code, msg)
		}
	}
}

func TestUnitReadableUploadNamesAndTypes(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{{" 笔记.md ", "笔记.md"}, {"folder/note.txt", "note.txt"}, {"...", "file"}, {"a:b?.txt", "a_b_.txt"}, {"a\x01b\ufffd.txt", "ab.txt"}, {"/", "file"}, {strings.Repeat("字", 130) + ".txt", strings.Repeat("字", 116) + ".txt"}} {
		if got := sanitizeUploadName(tc.raw); got != tc.want {
			t.Errorf("sanitizeUploadName(%q) = %q", tc.raw, got)
		}
	}
	for _, tc := range []struct{ given, name, want string }{{"text/plain; charset=UTF-8", "a.txt", "text/plain"}, {"application/octet-stream", "a.png", "image/png"}, {"", "a.unknown-simo-type", "application/octet-stream"}} {
		if got := safeMime(tc.given, tc.name); got != tc.want {
			t.Errorf("safeMime(%s) = %s", tc.name, got)
		}
	}
}

func TestUnitMessageAttachmentProjection(t *testing.T) {
	m := &Module{}
	ctx := context.Background()
	for _, name := range []string{" ", ".", "..", "a/b"} {
		if _, err := m.safeUploadSession(ctx, name); err == nil {
			t.Errorf("bad session accepted %q", name)
		}
	}
	if session, err := m.safeUploadSession(ctx, " s "); session != "s" || err != nil {
		t.Fatal(session, err)
	}
	if list, err := m.listUploadsByIDs(ctx, []string{" ", ""}, "s"); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	if _, err := m.listUploadsByIDs(ctx, []string{"1", "2", "3", "4", "5", "6"}, "s"); err == nil {
		t.Fatal("excessive attachments accepted")
	}
	if err := m.attachUploads(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(uniqueStrings([]string{" b ", "a", " ", "a", "b"}), []string{"b", "a"}) {
		t.Fatal("attachment identifiers must preserve first-seen order")
	}
	attachment := Attachment{ID: "1", Name: "a.txt", Size: 2, Mime: "text/plain", RelPath: "uploads/main/a.txt"}
	if got := attachmentModelText(Message{Text: "plain"}); got != "plain" {
		t.Fatal(got)
	}
	if got := attachmentModelText(Message{Text: "hello", Attachments: []Attachment{attachment}}); got != "hello\n\n[附件] a.txt (text/plain, 2) → workspace/uploads/main/a.txt" {
		t.Fatal(got)
	}
	attachment.RelPath = "workspace/uploads/main/a.txt"
	if got := attachmentModelText(Message{Attachments: []Attachment{attachment}}); got != "[附件] a.txt (text/plain, 2) → workspace/uploads/main/a.txt" {
		t.Fatal(got)
	}
}

type p4SessionReader struct {
	coresession.Service
	current coresession.Session
	err     error
}

func (f p4SessionReader) Get(context.Context, string) (coresession.Session, error) {
	return f.current, f.err
}

func TestUnitFileRequestsHonorSessionFailures(t *testing.T) {
	tests := []struct {
		name, path, method string
		reader             p4SessionReader
		want               int
		message            string
	}{
		{"missing files", "/api/sessions/id/files", "GET", p4SessionReader{err: coresession.ErrNotFound}, 404, "会话不存在"},
		{"unavailable files", "/api/sessions/id/files", "GET", p4SessionReader{err: errors.New("unavailable")}, 500, "读取文件失败"},
		{"invalid filter", "/api/sessions/id/files?kind=docx", "GET", p4SessionReader{}, 400, "kind 只支持 artifact|upload|workspace"},
		{"archived write", "/api/uploads?sessionId=id", "POST", p4SessionReader{current: coresession.Session{Archived: 1}}, 409, "会话已归档（只读）"},
		{"session storage down", "/api/uploads?sessionId=id", "POST", p4SessionReader{err: errors.New("unavailable")}, 500, "读取会话失败"},
		{"missing session id", "/api/uploads", "POST", p4SessionReader{}, 400, "sessionId 不能为空"},
		{"on-demand session", "/api/uploads?sessionId=id", "POST", p4SessionReader{err: coresession.ErrNotFound}, 400, "不是合法 multipart/form-data"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := &Module{sessions: tc.reader, log: platformlog.Discard()}
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.SetPathValue("id", "id")
			w := httptest.NewRecorder()
			if tc.method == "POST" {
				m.handleUpload(w, req)
			} else {
				m.handleSessionFiles(w, req)
			}
			var res struct{ Error struct{ Message string } }
			if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != tc.want || res.Error.Message != tc.message {
				t.Fatal(w.Code, w.Body.String(), err)
			}
		})
	}
}
