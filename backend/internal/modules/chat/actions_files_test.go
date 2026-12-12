package chat

import (
	"context"
	"encoding/base64"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coretask "simo/internal/core/task"
	"simo/internal/platform/workspace"
)

type filesDeliverablesService struct {
	coretask.Service
	gotSession string
	gotTask    string
	gotLimit   int
	gotOffset  int
	gotGlobal  bool
	result     any
	err        error
}

type filesDomainError struct{}

func (filesDomainError) Error() string         { return "public domain message" }
func (filesDomainError) HTTPStatus() int       { return 404 }
func (filesDomainError) ErrorCode() string     { return "task_not_found" }
func (filesDomainError) PublicMessage() string { return "public domain message" }

func (s *filesDeliverablesService) ActionDeliverables(_ context.Context, sessionID, taskID string, limit, offset int, global bool) (any, error) {
	s.gotSession, s.gotTask, s.gotLimit, s.gotOffset, s.gotGlobal = sessionID, taskID, limit, offset, global
	return s.result, s.err
}

func TestUnitFilesActionIntegerRejectsMalformedPagination(t *testing.T) {
	tests := []struct {
		name  string
		value any
		valid bool
		want  int
	}{
		{"missing default", nil, true, 20},
		{"integer number", float64(7), true, 7},
		{"fraction", 1.5, false, 0},
		{"numeric string", "7", false, 0},
		{"null", nil, false, 0},
		{"integer int", int(4), true, 4},
		{"integer int64", int64(5), true, 5},
		{"fractional float", float64(2), true, 2},
		{"nan", math.NaN(), false, 0},
		{"infinite", math.Inf(1), false, 0},
		{"float positive overflow", 1e100, false, 0},
		{"float negative overflow", -1e100, false, 0},
	}
	if strconv.IntSize == 32 {
		tests = append(tests, struct {
			name  string
			value any
			valid bool
			want  int
		}{"int64 outside int range", int64(1) << 31, false, 0})
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{}
			if tc.name != "missing default" {
				args["limit"] = tc.value
			}
			got, valid := filesActionInteger(args, "limit", 20)
			if valid != tc.valid || got != tc.want {
				t.Fatalf("filesActionInteger = %d, %v; want %d, %v", got, valid, tc.want, tc.valid)
			}
		})
	}
}

func TestUnitDeliverablesActionRequiresTrustedGlobalScopeAndForwardsPage(t *testing.T) {
	f := unitLoop(t)
	service := &filesDeliverablesService{result: map[string]any{"items": []string{"task-a"}}}
	f.m.taskSvc = service
	ctx := context.WithValue(t.Context(), localDecisionKey{}, true)
	result, err := f.m.executeFilesAction(ctx, "", "file.deliverables", map[string]any{"limit": float64(7), "offset": float64(3)})
	page, ok := result.(map[string]any)
	if err != nil || !ok || len(page["items"].([]string)) != 1 || page["items"].([]string)[0] != "task-a" {
		t.Fatalf("trusted global page = %#v, %v", result, err)
	}
	if service.gotSession != "" || service.gotTask != "" || service.gotLimit != 7 || service.gotOffset != 3 || !service.gotGlobal {
		t.Fatalf("global query scope/page = %#v", service)
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		args map[string]any
		code string
	}{
		{"untrusted global", t.Context(), map[string]any{}, "FORBIDDEN"},
		{"global query cannot smuggle a session", ctx, map[string]any{"sessionId": "other"}, "INVALID_ACTION_ARGS"},
		{"fractional page", ctx, map[string]any{"limit": 1.5}, "INVALID_ACTION_ARGS"},
		{"page over maximum", ctx, map[string]any{"limit": 101}, "INVALID_ACTION_ARGS"},
		{"negative offset", ctx, map[string]any{"offset": -1}, "INVALID_ACTION_ARGS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.m.executeFilesAction(tc.ctx, "", "file.deliverables", tc.args)
			if !isActionCode(err, tc.code) {
				t.Fatalf("invalid global query error = %v, want %s", err, tc.code)
			}
		})
	}
}

func TestUnitSessionDeliverablesBindsCurrentSessionAndTask(t *testing.T) {
	f := unitLoop(t)
	service := &filesDeliverablesService{result: "session result"}
	f.m.taskSvc = service
	result, err := f.m.executeFilesAction(t.Context(), "owner", "session.deliverables", map[string]any{"id": "owner", "taskId": "task-7", "limit": 4})
	if err != nil || result != service.result || service.gotSession != "owner" || service.gotTask != "task-7" || service.gotLimit != 4 || service.gotOffset != 0 || service.gotGlobal {
		t.Fatalf("scoped deliverables = %#v, %v; service=%#v", result, err, service)
	}
	for _, tc := range []struct {
		session string
		args    map[string]any
		code    string
	}{
		{"", map[string]any{}, "INVALID_ACTION_ARGS"},
		{"../other", map[string]any{}, "INVALID_ACTION_ARGS"},
		{"owner", map[string]any{"id": "another"}, "FORBIDDEN"},
	} {
		if _, err := f.m.executeFilesAction(t.Context(), tc.session, "session.deliverables", tc.args); !isActionCode(err, tc.code) {
			t.Fatalf("session scope %q / %#v error=%v, want %s", tc.session, tc.args, err, tc.code)
		}
	}
}

func TestUnitFileActionsFailClosedOnUnavailableServicesAndBadUploadRecords(t *testing.T) {
	f := unitLoop(t)
	if _, err := f.m.executeFilesAction(t.Context(), "owner", "file.deliverables", map[string]any{}); !isActionCode(err, "ACTION_UNSUPPORTED") {
		t.Fatalf("missing deliverable adapter error = %v", err)
	}
	if _, err := f.m.executeFilesAction(t.Context(), "owner", "file.upload-get", map[string]any{}); !isActionCode(err, "INVALID_ACTION_ARGS") {
		t.Fatalf("missing upload ID error = %v", err)
	}
	if _, err := f.m.executeFilesAction(t.Context(), "owner", "unknown.file-action", map[string]any{}); !isActionCode(err, "ACTION_UNSUPPORTED") {
		t.Fatalf("unknown file action error = %v", err)
	}
	f.sql.ExpectQuery("FROM uploads WHERE id =").WithArgs("bad").WillReturnRows(sqlmockRowsUpload("bad", "owner", "x.txt", "uploads/other/x.txt", "text/plain", 1, 1))
	if _, err := f.m.executeFilesAction(t.Context(), "owner", "file.upload-get", map[string]any{"id": "bad"}); !isActionCode(err, "FILE_NOT_FOUND") {
		t.Fatalf("foreign upload record path error = %v", err)
	}
	f.sql.ExpectQuery("FROM uploads WHERE id =").WithArgs("db-error").WillReturnError(errors.New("database unavailable"))
	if _, err := f.m.executeFilesAction(t.Context(), "owner", "file.upload-meta", map[string]any{"id": "db-error"}); err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatalf("upload lookup storage error was hidden: %v", err)
	}
}

func TestUnitFileActionAdapterPreservesTypedErrorsAndHidesStorageInternals(t *testing.T) {
	f := unitLoop(t)
	ctx := context.WithValue(t.Context(), localDecisionKey{}, true)
	service := &filesDeliverablesService{err: filesDomainError{}}
	f.m.taskSvc = service
	_, err := f.m.executeFilesAction(ctx, "", "file.deliverables", map[string]any{})
	var actionErr *actionError
	if !errors.As(err, &actionErr) || actionErr.Status != 404 || actionErr.Code != "task_not_found" || actionErr.Message != "public domain message" {
		t.Fatalf("domain error did not retain its public API projection: %v", err)
	}
	service.err = errors.New("private database path/credentials")
	_, err = f.m.executeFilesAction(ctx, "", "file.deliverables", map[string]any{})
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError || actionErr.Code != "ACTION_INTERNAL" || strings.Contains(err.Error(), "credentials") {
		t.Fatalf("internal failure was not safely adapted: %v", err)
	}
	service.err = &actionError{Code: "FILE_ACCESS_REVOKED", Message: "permission revoked", Status: http.StatusForbidden}
	_, err = f.m.executeFilesAction(ctx, "", "file.deliverables", map[string]any{})
	if !errors.As(err, &actionErr) || actionErr.Code != "FILE_ACCESS_REVOKED" || actionErr.Status != http.StatusForbidden {
		t.Fatalf("existing action error was overwritten: %v", err)
	}
}

func TestUnitSessionFilesRejectsUnsupportedKindBeforeStorageQuery(t *testing.T) {
	f := unitLoop(t)
	_, err := f.m.executeFilesAction(t.Context(), "owner", "session.files", map[string]any{"kind": "anything"})
	if !isActionCode(err, "INVALID_ACTION_ARGS") || !strings.Contains(err.Error(), "artifact|upload|workspace") {
		t.Fatalf("unsupported file kind error = %v", err)
	}
}

func TestUnitFileUploadGetHidesMissingContentAndNonRegularEntries(t *testing.T) {
	f := unitLoop(t)
	home := t.TempDir()
	root := filepath.Join(home, "workspace")
	if err := os.MkdirAll(filepath.Join(root, "uploads", "owner", "folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.m.sandbox = &workspace.Policy{Home: home, Workspace: root}
	for _, tc := range []struct{ id, relPath string }{
		{"missing-content", "uploads/owner/missing.txt"},
		{"directory-entry", "uploads/owner/folder"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			f.sql.ExpectQuery("FROM uploads WHERE id =").WithArgs(tc.id).
				WillReturnRows(sqlmockRowsUpload(tc.id, "owner", "file.txt", tc.relPath, "text/plain", 1, 1))
			_, err := f.m.executeFilesAction(t.Context(), "owner", "file.upload-get", map[string]any{"id": tc.id})
			if !isActionCode(err, "FILE_NOT_FOUND") {
				t.Fatalf("non-regular/missing content was exposed: %v", err)
			}
		})
	}
}

func TestUnitFileUploadActionsReadOnlyWithinCurrentSession(t *testing.T) {
	f := unitLoop(t)
	home := t.TempDir()
	root := filepath.Join(home, "workspace")
	if err := os.MkdirAll(filepath.Join(root, "uploads", "owner"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.m.sandbox = &workspace.Policy{Home: home, Workspace: root}
	const content = "selected draft\n"
	if err := os.WriteFile(filepath.Join(root, "uploads", "owner", "upload-a-draft.txt"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	query := func(id string) {
		f.sql.ExpectQuery("FROM uploads WHERE id =").WithArgs(id).
			WillReturnRows(sqlmockRowsUpload("upload-a", "owner", "draft.txt", "uploads/owner/upload-a-draft.txt", "text/plain", len(content), 42))
	}
	query("upload-a")
	meta, err := f.m.executeFilesAction(t.Context(), "owner", "file.upload-meta", map[string]any{"id": "upload-a"})
	if err != nil {
		t.Fatal(err)
	}
	metadata := meta.(map[string]any)["upload"].(map[string]any)
	if metadata["id"] != "upload-a" || metadata["name"] != "draft.txt" || metadata["size"] != int64(len(content)) {
		t.Fatalf("upload metadata = %#v", metadata)
	}
	for _, hidden := range []string{"sessionId", "relPath", "path"} {
		if _, exists := metadata[hidden]; exists {
			t.Fatalf("private location/scope field %q leaked: %#v", hidden, metadata)
		}
	}
	query("upload-a")
	read, err := f.m.executeFilesAction(t.Context(), "owner", "file.upload-get", map[string]any{"id": "upload-a"})
	if err != nil {
		t.Fatal(err)
	}
	payload := read.(map[string]any)
	if payload["content"] != content || payload["encoding"] != "utf-8" {
		t.Fatalf("text upload content = %#v", payload)
	}

	query("upload-a")
	if _, err := f.m.executeFilesAction(t.Context(), "another-session", "file.upload-get", map[string]any{"id": "upload-a"}); !isActionCode(err, "FILE_NOT_FOUND") {
		t.Fatalf("foreign session upload was not hidden: %v", err)
	}
	f.sql.ExpectQuery("FROM uploads WHERE id =").WithArgs("missing").WillReturnError(errUploadNotFound)
	if _, err := f.m.executeFilesAction(t.Context(), "owner", "file.upload-meta", map[string]any{"id": "missing"}); !isActionCode(err, "FILE_NOT_FOUND") {
		t.Fatalf("missing upload error = %v", err)
	}
}

func TestUnitFileUploadGetPreservesSmallBinaryAndRejectsOversizeWithoutTruncating(t *testing.T) {
	f := unitLoop(t)
	home := t.TempDir()
	root := filepath.Join(home, "workspace")
	if err := os.MkdirAll(filepath.Join(root, "uploads", "owner"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.m.sandbox = &workspace.Policy{Home: home, Workspace: root}
	binary := []byte{0x00, 0xff, 0x07, 0x80}
	if err := os.WriteFile(filepath.Join(root, "uploads", "owner", "upload-b-image.bin"), binary, 0o600); err != nil {
		t.Fatal(err)
	}
	f.sql.ExpectQuery("FROM uploads WHERE id =").WithArgs("upload-b").
		WillReturnRows(sqlmockRowsUpload("upload-b", "owner", "image.bin", "uploads/owner/upload-b-image.bin", "application/octet-stream", len(binary), 50))
	data, err := f.m.executeFilesAction(t.Context(), "owner", "file.upload-get", map[string]any{"id": "upload-b"})
	if err != nil {
		t.Fatal(err)
	}
	result := data.(map[string]any)
	decoded, err := base64.StdEncoding.DecodeString(result["contentBase64"].(string))
	if err != nil || result["encoding"] != "base64" || string(decoded) != string(binary) {
		t.Fatalf("binary upload was not returned losslessly: %#v (%v)", result, err)
	}

	large := strings.Repeat("x", maxUploadActionContentBytes+1)
	if err := os.WriteFile(filepath.Join(root, "uploads", "owner", "upload-c-large.txt"), []byte(large), 0o600); err != nil {
		t.Fatal(err)
	}
	f.sql.ExpectQuery("FROM uploads WHERE id =").WithArgs("upload-c").
		WillReturnRows(sqlmockRowsUpload("upload-c", "owner", "large.txt", "uploads/owner/upload-c-large.txt", "text/plain", len(large), 51))
	_, err = f.m.executeFilesAction(t.Context(), "owner", "file.upload-get", map[string]any{"id": "upload-c"})
	if !isActionCode(err, "FILE_CONTENT_TOO_LARGE") || !strings.Contains(err.Error(), "/api/uploads/upload-c") {
		t.Fatalf("oversize upload did not point to the full download: %v", err)
	}
}

func TestUnitSessionFilesUsesOnlyCurrentSessionProjection(t *testing.T) {
	f := unitLoop(t)
	f.sql.ExpectQuery("FROM task_artifacts a").WithArgs("owner", "session:owner", "").
		WillReturnRows(sqlmock.NewRows([]string{"id", "task_id", "name", "rel_path", "mime", "size", "created_at", "storage_scope", "workspace_rel_path"}).
			AddRow("artifact-a", "task-a", "report.md", "reports/report.md", "text/markdown", 7, 10, "legacy_artifacts", "")).RowsWillBeClosed()
	f.sql.ExpectQuery("FROM uploads u WHERE u.session_id").WithArgs("owner").
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "rel_path", "mime", "size", "created_at", "message_id"}).
			AddRow("upload-a", "draft.txt", "uploads/owner/draft.txt", "text/plain", 4, 11, "message-a")).RowsWillBeClosed()
	data, err := f.m.executeFilesAction(t.Context(), "owner", "session.files", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	payload := data.(map[string]any)
	files := payload["files"].([]sessionFile)
	if payload["total"] != 2 || len(files) != 2 || files[0].ID != "file-artifact-artifact-a" || files[1].ID != "file-upload-upload-a" {
		t.Fatalf("session files projection = %#v", payload)
	}
	if _, err := f.m.executeFilesAction(t.Context(), "../outside", "session.files", map[string]any{}); !isActionCode(err, "INVALID_ACTION_ARGS") {
		t.Fatalf("invalid session scope was accepted: %v", err)
	}
}

func sqlmockRowsUpload(id, sessionID, name, relPath, mime string, size, createdAt int) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "session_id", "name", "rel_path", "mime", "size", "created_at"}).
		AddRow(id, sessionID, name, relPath, mime, size, createdAt)
}

func isActionCode(err error, code string) bool {
	var action *actionError
	return errors.As(err, &action) && action.Code == code
}
