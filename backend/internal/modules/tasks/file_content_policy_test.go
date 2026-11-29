package tasks

import (
	"errors"
	"mime"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/platform/workspace"
)

func TestUnitStoredArtifactLayout(t *testing.T) {
	policy := &workspace.Policy{Artifacts: filepath.Join("test", "artifacts"), Workspace: filepath.Join("test", "workspace")}
	m := &Module{sandbox: policy}
	for _, tc := range []struct {
		name, scope, path string
		user, files       bool
		want              error
	}{
		{"legacy", "legacy_artifacts", "readme.txt", true, false, nil}, {"legacy-private", "legacy_artifacts", "draft.txt", false, false, ErrArtifactNotFound},
		{"legacy-private-read", "", "draft.txt", false, true, nil}, {"workspace-output", "workspace", "main/output/a.txt", true, false, nil},
		{"task-output", "workspace", "main/conversations/child/tasks/t/output/report.txt", true, false, nil},
		{"task-work", "workspace", "main/tasks/t/_internal/report.txt", false, true, nil},
		{"task-private", "workspace", "main/tasks/t/_internal/report.txt", false, false, ErrArtifactNotFound},
		{"data-is-not-output", "workspace", "main/data/report.txt", true, true, workspace.ErrEscape},
		{"unrecognized-scope", "unexpected", "report.txt", true, true, workspace.ErrEscape},
		{"empty", "workspace", "", true, true, workspace.ErrEscape}, {"directory", "workspace", "main/output", true, true, workspace.ErrEscape},
		{"unsupported-root", "workspace", "work/output/note.txt", true, true, workspace.ErrEscape},
		{"task-record-without-task", "workspace", "main/_internal/report.txt", false, true, ErrArtifactNotFound},
	} {
		art := coretask.Artifact{StorageScope: tc.scope, WorkspacePath: tc.path, UserDelivery: tc.user}
		got, err := m.artifactPath(art, tc.path, tc.files)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s = %q, %v; want %v", tc.name, got, err, tc.want)
		}
		if err == nil {
			root := policy.Artifacts
			if tc.scope == coretask.ArtifactStorageWorkspace {
				root = policy.Workspace
			}
			if got != filepath.Join(root, filepath.FromSlash(tc.path)) {
				t.Errorf("%s: wrong storage path %s", tc.name, got)
			}
		}
	}
	if _, err := (&Module{}).artifactPath(coretask.Artifact{}, "doc.md", false); !errors.Is(err, workspace.ErrEscape) {
		t.Fatal(err)
	}
}

func TestUnitArtifactResponseHeaders(t *testing.T) {
	for _, tc := range []struct{ name, typ string }{{"code.ts", "text/plain"}, {"book.md", "text/markdown"}, {"notes.csv", "text/csv"}, {"doc.pdf", "application/pdf"}, {"photo.png", "image/png"}, {"book.xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"}, {"doc.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"}, {"unknown", "application/octet-stream"}} {
		if got := contentTypeFor(tc.name, nil); !strings.HasPrefix(got, tc.typ) {
			t.Errorf("%s = %s", tc.name, got)
		}
	}
	for _, download := range []bool{true, false} {
		header := contentDisposition("folder/季度报告.md", download)
		mode, params, err := mime.ParseMediaType(header)
		wantMode := "inline"
		if download {
			wantMode = "attachment"
		}
		if err != nil || mode != wantMode || params["filename"] != "季度报告.md" {
			t.Fatal(header, err)
		}
	}
	for _, q := range []string{"1", "true", "on", "yes"} {
		if !isDownloadRequest(httptest.NewRequest("GET", "/?download="+q, nil)) {
			t.Error(q)
		}
	}
}
