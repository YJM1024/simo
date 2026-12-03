package tasks

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/platform/workspace"
)

func sol95ArtifactContentRow(u *taskUnit, name, kind, scope, rel string) {
	workspaceRel, legacyRel := "", rel
	if scope == coretask.ArtifactStorageWorkspace {
		workspaceRel, legacyRel = rel, ""
	}
	u.mock.ExpectQuery("FROM task_artifacts WHERE id").WithArgs("file-a").
		WillReturnRows(unitRows("id task name mime size created kind scope workspace_path legacy_path",
			[]driver.Value{"file-a", "task-a", name, "application/octet-stream", 6, 1, kind, scope, workspaceRel, legacyRel}))
}

func TestUnitArtifactContentUsesRecordedStorageAndSafeResponseHeaders(t *testing.T) {
	for _, tc := range []struct {
		title, name, reference, scope, kind      string
		query, requestRange, wantRange           string
		content, wantBody, wantType, disposition string
		status                                   int
	}{
		{
			title: "workspace inline", name: "盘点.csv", reference: "main/conversations/owner/tasks/task-a/output/check.csv",
			scope: coretask.ArtifactStorageWorkspace, kind: coretask.ArtifactDeliveryKindUser,
			content: "item,done\n", wantBody: "item,done\n", wantType: "text/csv; charset=utf-8", disposition: "inline", status: 200,
		},
		{
			title: "ranged download", name: "report.txt", reference: "main/conversations/owner/tasks/task-a/output/check.txt",
			scope: coretask.ArtifactStorageWorkspace, kind: coretask.ArtifactDeliveryKindUser,
			query: "?download=1", requestRange: "bytes=2-4", wantRange: "bytes 2-4/6",
			content: "abcdef", wantBody: "cde", wantType: "text/plain; charset=utf-8", disposition: "attachment", status: 206,
		},
		{
			title: "formal report range", name: "正式记录.txt", reference: "main/conversations/owner/tasks/task-a/output/artifact-1",
			scope: coretask.ArtifactStorageArtifacts, kind: coretask.ArtifactDeliveryKindUser,
			query: "?download=1", requestRange: "bytes=2-4", wantRange: "bytes 2-4/6",
			content: "abcdef", wantBody: "cde", wantType: "text/plain; charset=utf-8", disposition: "attachment", status: 206,
		},
		{
			title: "legacy content sniff", name: "report", reference: "kept.bin",
			scope: coretask.ArtifactStorageLegacy, kind: coretask.ArtifactDeliveryKindUser,
			content: "%PDF-1.7\n", wantBody: "%PDF-1.7\n", wantType: "application/pdf", disposition: "inline", status: 200,
		},
		{
			title: "internal file view", name: "过程报告.md", reference: "main/conversations/owner/tasks/task-a/_internal/report.md",
			scope: coretask.ArtifactStorageWorkspace, kind: coretask.ArtifactDeliveryKindInternal, query: "?source=files",
			content: "# 结果\n", wantBody: "# 结果\n", wantType: "text/markdown; charset=utf-8", disposition: "inline", status: 200,
		},
	} {
		t.Run(tc.title, func(t *testing.T) {
			u := taskUnitFixture(t)
			p := sol95TaskSandbox(t)
			u.sandbox = p
			root := p.Workspace
			if tc.scope != coretask.ArtifactStorageWorkspace {
				root = p.Artifacts
			}
			sol95PutArtifact(t, filepath.Join(root, filepath.FromSlash(tc.reference)), tc.content)
			sol95ArtifactContentRow(u, tc.name, tc.kind, tc.scope, tc.reference)
			req := httptest.NewRequest("GET", "/api/artifacts/file-a/content"+tc.query, nil)
			if tc.requestRange != "" {
				req.Header.Set("Range", tc.requestRange)
			}
			rec := httptest.NewRecorder()
			mux := http.NewServeMux()
			u.Register(mux)
			mux.ServeHTTP(rec, req)
			if rec.Code != tc.status || rec.Body.String() != tc.wantBody ||
				rec.Header().Get("Content-Type") != tc.wantType || rec.Header().Get("Content-Range") != tc.wantRange {
				t.Fatalf("response = %d %q, headers = %v", rec.Code, rec.Body.String(), rec.Header())
			}
			if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
				t.Errorf("artifact security headers = %v", rec.Header())
			}
			kind, params, err := mime.ParseMediaType(rec.Header().Get("Content-Disposition"))
			if err != nil || kind != tc.disposition || params["filename"] != tc.name {
				t.Errorf("disposition = %q, params = %v, err = %v", kind, params, err)
			}
			u.quiet(t)
		})
	}
}

func TestUnitP4FormalArtifactRecordRejectsOtherTaskAreasAndSessionOnlyRows(t *testing.T) {
	u := taskUnitFixture(t)
	u.sandbox = sol95TaskSandbox(t)
	for _, row := range []struct {
		id, relative string
		user         bool
		expected     error
	}{
		{"session:owner", "main/conversations/owner/output/artifact-1", true, workspace.ErrEscape},
		{"task-a", "main/conversations/owner/tasks/task-b/output/artifact-1", true, workspace.ErrEscape},
		{"task-a", "main/conversations/owner/tasks/task-a/data/artifact-1", true, workspace.ErrEscape},
		{"task-a", "main/conversations/owner/tasks/task-a/output/artifact-1", false, ErrArtifactNotFound},
	} {
		record := coretask.Artifact{TaskID: row.id, StorageScope: coretask.ArtifactStorageArtifacts, UserDelivery: row.user}
		if path, err := u.artifactPath(record, row.relative, true); path != "" || !errors.Is(err, row.expected) {
			t.Errorf("formal artifact path %q = %q (%v), want %v", row.relative, path, err, row.expected)
		}
	}
}

func TestUnitArtifactContentReturnsStructuredErrorsWhenRecordedFileIsUnavailable(t *testing.T) {
	for _, name := range []string{"missing", "directory", "link"} {
		t.Run(name, func(t *testing.T) {
			if name == "link" && runtime.GOOS == "windows" {
				t.Skip("creating symbolic links requires Windows privileges")
			}
			u := taskUnitFixture(t)
			p := sol95TaskSandbox(t)
			u.sandbox = p
			relative := "main/conversations/owner/tasks/task-a/output/report.txt"
			path := filepath.Join(p.Workspace, filepath.FromSlash(relative))
			message := "产物不存在"
			switch name {
			case "directory":
				if err := os.MkdirAll(path, 0o755); err != nil {
					t.Fatal(err)
				}
			case "link":
				sol95PutArtifact(t, filepath.Join(filepath.Dir(path), "other.txt"), "separate record")
				if err := os.Symlink("other.txt", path); err != nil {
					t.Fatal(err)
				}
				message = "产物路径非法"
			}
			sol95ArtifactContentRow(u, "report.txt", coretask.ArtifactDeliveryKindUser, coretask.ArtifactStorageWorkspace, relative)
			got := sol30HTTP[sol30ArtifactResponse](t, u.Module, "GET", "/api/artifacts/file-a/content", "", 404)
			var detail struct{ Code, Message string }
			if err := json.Unmarshal(got.Error, &detail); err != nil || got.OK || got.Code != "not_found" ||
				detail.Code != got.Code || got.Message != message || detail.Message != message {
				t.Fatalf("artifact error = %+v, detail = %+v", got, detail)
			}
			u.quiet(t)
		})
	}
}
