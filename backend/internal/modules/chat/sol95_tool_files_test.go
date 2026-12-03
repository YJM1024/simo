package chat

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreTask "simo/internal/core/task"
)

func writeToolFixture(t *testing.T, workspace, relative, content string) string {
	t.Helper()
	path := filepath.Join(workspace, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUnitSol95ToolSearchEnforcesScopedFileAndResultBudgets(t *testing.T) {
	m := unitToolModule(t)
	root := m.sandbox.Workspace
	for i := range 101 {
		writeToolFixture(t, root, fmt.Sprintf("docs/approved/note-%03d.md", i), "review notes")
	}
	writeToolFixture(t, root, "extras/note-000.md", "separate folder")
	writeToolFixture(t, root, "docs/.git/hidden.md", "internal metadata")
	summary := m.runTool(t.Context(), "owner", "glob", map[string]any{
		"path": "docs", "pattern": "docs/**/*.md",
	}, sandboxReadOnly)
	paths := strings.Split(summary, "\n")
	if len(paths) != 100 || paths[0] != "docs/approved/note-000.md" ||
		paths[len(paths)-1] != "docs/approved/note-099.md" || strings.Contains(summary, "extras/") || strings.Contains(summary, "/.git/") {
		t.Fatalf("scoped glob missed deterministic result budget: %d, first=%q last=%q", len(paths), paths[0], paths[len(paths)-1])
	}

	writeToolFixture(t, root, "grep/big.txt", "marker would be here\n"+strings.Repeat("x", 2<<20))
	writeToolFixture(t, root, "grep/matches.txt", strings.Repeat("marker\n", 251))
	writeToolFixture(t, root, "grep/mismatch.md", "marker in wrong format")
	writeToolFixture(t, root, "grep/next.txt", "marker after limit")
	result := m.runTool(t.Context(), "owner", "grep", map[string]any{
		"path": "grep", "pattern": "marker", "include": "*.txt",
	}, sandboxReadOnly)
	matches := strings.Split(strings.TrimSuffix(result, "\n"), "\n")
	if len(matches) != 250 || matches[0] != "grep/matches.txt:1: marker" ||
		matches[len(matches)-1] != "grep/matches.txt:250: marker" ||
		strings.Contains(result, "big.txt") || strings.Contains(result, "next.txt") || strings.Contains(result, "mismatch.md") {
		t.Fatalf("grep result escaped search budget or lost locations: %d, first=%q last=%q", len(matches), matches[0], matches[len(matches)-1])
	}
	result = m.runTool(t.Context(), "owner", "grep", map[string]any{"path": "missing", "pattern": "marker"}, sandboxReadOnly)
	if result != "（无匹配）" {
		t.Fatalf("unavailable subtree returned matches: %q", result)
	}
}

func TestUnitSol95ToolFileWriteFailuresPreserveExistingPathsAndReadVersion(t *testing.T) {
	m := unitToolModule(t)
	root := m.sandbox.Workspace
	const owner = "owner"
	const content = "quote draft\nneeds validation\n"
	path := writeToolFixture(t, root, "approved.txt", content)
	run := func(tool string, args map[string]any) string {
		return m.runTool(t.Context(), owner, tool, args, sandboxWorkspaceWrite)
	}
	if partial := run("read", map[string]any{"file_path": "approved.txt", "limit": 1}); partial != "quote draft" {
		t.Fatalf("read without explicit offset omitted first line: %q", partial)
	}
	for _, tc := range []struct {
		name, path, code string
	}{
		{"cannot make directory below file", "approved.txt/review.txt", "write_failed"},
		{"cannot write existing directory", "folder", "write_failed"},
		{"file path required", "", "path_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.MkdirAll(filepath.Join(root, "folder"), 0o700); err != nil {
				t.Fatal(err)
			}
			out := run("write", map[string]any{"file_path": tc.path, "content": "overwrite"})
			if !strings.Contains(out, "code="+tc.code) {
				t.Fatalf("refused path reported a write: %q", out)
			}
			body, err := os.ReadFile(path)
			if err != nil || string(body) != content {
				t.Fatalf("failed write altered observed source: %q (%v)", body, err)
			}
		})
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if r := run("edit", map[string]any{"file_path": "approved.txt", "old_string": "quote", "new_string": "invoice"}); !strings.Contains(r, "code=FS_STALE_VERSION") {
		t.Fatalf("file removed after reading still accepted a mutation: %q", r)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale edit recreated deleted source: %v", err)
	}
}

func TestUnitSol95EditReportsDeliveryRegistrationFailureWithoutIncompleteCopy(t *testing.T) {
	f := unitLoop(t)
	f.m.sandbox = unitToolModule(t).sandbox
	root := f.m.sandbox.Workspace
	const relative = "main/code/review.txt"
	const delivery = "main/tasks/task-one/output/review.txt"
	const name = "review.txt"
	source := writeToolFixture(t, root, relative, "review: draft")
	result := f.m.runTool(t.Context(), "main", "read", map[string]any{"file_path": relative}, sandboxWorkspaceWrite)
	if result != "review: draft" {
		t.Fatalf("read edit prerequisite = %q", result)
	}
	f.sql.ExpectBegin()
	f.sql.ExpectQuery("SELECT EXISTS").WithArgs(delivery, coreTask.ArtifactDeliveryKindUser, name, "task-one", "session:main", "main").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	id := &sol30GeneratedID{prefix: "artifact-"}
	f.sql.ExpectExec("INSERT INTO task_artifacts").
		WithArgs(id, "task-one", name, sqlmock.AnyArg(), mime.TypeByExtension(".txt"), len("review: accepted"), sqlmock.AnyArg(),
			coreTask.ArtifactDeliveryKindUser, coreTask.ArtifactStorageArtifacts).
		WillReturnError(errors.New("cannot register delivery"))
	f.sql.ExpectRollback()
	result = f.m.executeApprovedTool("edit", map[string]any{"file_path": relative, "old_string": "draft", "new_string": "accepted"},
		sandboxWorkspaceWrite, "main", "task-one")
	if !strings.Contains(result, "code=artifact_failed") || !strings.Contains(result, "cannot register delivery") {
		t.Fatalf("approved edit failed to report unavailable delivery: %q", result)
	}
	body, err := os.ReadFile(source)
	if err != nil || string(body) != "review: accepted" {
		t.Fatalf("source edit failed when separate delivery registration aborted: %q (%v)", body, err)
	}
	if _, err := os.Stat(filepath.Join(f.m.sandbox.Artifacts, filepath.Dir(filepath.FromSlash(delivery)), id.id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unregistered public copy remained on disk: %v", err)
	}
}

func TestUnitP4PublishedTaskArtifactAllowsReviewAndPreservesItsBytes(t *testing.T) {
	m := unitToolModule(t)
	snapshot := writeToolFixture(t, m.sandbox.Artifacts, "main/tasks/task-one/output/artifact-1", "reviewed")
	if got := m.runTool(t.Context(), "main", "read", map[string]any{"file_path": snapshot}, sandboxWorkspaceWrite); got != "reviewed" {
		t.Fatalf("snapshot review = %q", got)
	}
	for _, tool := range []string{"write", "edit"} {
		args := map[string]any{"file_path": snapshot, "content": "changed", "old_string": "reviewed", "new_string": "changed"}
		if got := m.runTool(t.Context(), "main", tool, args, sandboxWorkspaceWrite); !strings.Contains(got, "任务产物只读") {
			t.Fatalf("%s unexpectedly modified formal snapshot: %q", tool, got)
		}
	}
	if body, err := os.ReadFile(snapshot); err != nil || string(body) != "reviewed" {
		t.Fatalf("formal snapshot was modified: %q (%v)", body, err)
	}
}

func TestUnitSol95MissingWorkspaceBlocksReadAndInlineScriptPreparation(t *testing.T) {
	m := unitToolModule(t)
	root := m.sandbox.Workspace
	path := writeToolFixture(t, root, "review.txt", "Invoice 54")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m.pythonPath, m.sandbox = exe, nil
	m.launchTool = func(context.Context, toolCommand) toolProcess {
		t.Fatal("missing workspace did not prevent script launch")
		return nil
	}
	for _, name := range []string{"review.txt", path} {
		result := m.runTool(t.Context(), "owner", "read", map[string]any{"file_path": name}, sandboxReadOnly)
		if !strings.Contains(result, "code=path_denied") || strings.Contains(result, "Invoice 54") {
			t.Fatalf("workspace restriction was bypassed: %q", result)
		}
	}
	result := m.runTool(t.Context(), "owner", "run_python", map[string]any{"code": "print('Invoice 54')"}, sandboxWorkspaceWrite)
	if !strings.Contains(result, "code=io_error") || strings.Contains(result, "Invoice 54") {
		t.Fatalf("missing scratch workspace returned a script result: %q", result)
	}
}
