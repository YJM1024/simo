package sessions

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"simo/internal/platform/workspace"
)

func unitSessionWorkspace(t *testing.T) *workspace.Policy {
	t.Helper()
	root := t.TempDir()
	work := filepath.Join(root, "work")
	policy, err := workspace.New(root, work, filepath.Join(root, "files"))
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

const mirrorSpecRead = "SELECT status, version, COALESCE(goal,''), COALESCE(constraints,''), COALESCE(evidence,'')"
const mirrorParentRead = "SELECT COALESCE(parent_id,'') FROM sessions WHERE id = ?"

func (f sessionUnit) mirrorSpec(id, status string, version int, goal, constraints, evidence string) {
	f.query(mirrorSpecRead, id).WillReturnRows(sol30SingleRow("status version goal constraints evidence", status, version, goal, constraints, evidence))
}

func (f sessionUnit) mirrorParent(id, parent string) {
	f.query(mirrorParentRead, id).WillReturnRows(sol30SingleRow("parent", parent))
}

func TestUnitSpecMirrorMaterialsUseScopedPathsAndCurrentDatabaseData(t *testing.T) {
	policy := unitSessionWorkspace(t)
	f := newSessionUnit(t, Options{Workspace: policy})
	f.query("SELECT id FROM sessions ORDER BY created_at, id").WillReturnRows(sol30EmptyRow("id").AddRow("main").AddRow(nil).AddRow("tax").AddRow("old-schema")).RowsWillBeClosed()
	f.mirrorSpec("main", "draft", 1, "", "", "")
	f.mirrorSpec("tax", "verified", 10, "核验证据", `["仅限本季度"]`, `["receipt:2025-11"]`)
	f.mirrorParent("tax", "payments")
	f.mirrorParent("payments", "main")
	f.query(mirrorSpecRead, "old-schema").WillReturnError(sql.ErrNoRows)
	f.materializeSpecFiles(t.Context())
	rootPath := filepath.Join(policy.Specs, "main", "spec.md")
	main, err := os.ReadFile(rootPath)
	if err != nil || !strings.Contains(string(main), "- 状态：draft\n- 版本：1") || strings.Contains(string(main), "核验证据") || strings.Contains(string(main), "## 目标") {
		t.Fatalf("main mirror includes wrong scope: %s / %v", main, err)
	}
	childPath := filepath.Join(policy.Specs, "main", "conversations", "payments", "conversations", "tax", "spec.md")
	child, err := os.ReadFile(childPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"会话：`tax`", "状态：verified", "版本：10", "## 目标\n\n核验证据", "## 约束\n\n[\"仅限本季度\"]", "```json\n[\"receipt:2025-11\"]\n```", "DB 是权威源"} {
		if !strings.Contains(string(child), required) {
			t.Errorf("child spec mirror missing %q: %s", required, child)
		}
	}
	if _, err := os.Stat(filepath.Join(policy.Specs, "main", "conversations", "old-schema", "spec.md")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing spec created an empty mirror: %v", err)
	}

	// Regeneration overwrites local edits without asking the store for a write.
	if err := os.WriteFile(childPath, []byte("本地临时编辑"), 0600); err != nil {
		t.Fatal(err)
	}
	f.mirrorSpec("tax", "confirmed", 11, "重开核验", "", "")
	f.mirrorParent("tax", "payments")
	f.mirrorParent("payments", "main")
	f.writeSpecMirror(t.Context(), "tax")
	restored, err := os.ReadFile(childPath)
	if err != nil || !strings.Contains(string(restored), "重开核验") || strings.Contains(string(restored), "本地临时编辑") || strings.Contains(string(restored), "receipt:2025-11") {
		t.Fatalf("mirror did not regenerate solely from durable spec: %s / %v", restored, err)
	}
}

func TestUnitSpecMirrorReadAndFilesystemFailuresKeepWorkspaceBoundaries(t *testing.T) {
	for _, mode := range []string{"failed list", "unsafe scope", "parent is file", "target is directory"} {
		t.Run(mode, func(t *testing.T) {
			policy := unitSessionWorkspace(t)
			f := newSessionUnit(t, Options{Workspace: policy})
			target := filepath.Join(policy.Specs, "main", "spec.md")
			switch mode {
			case "failed list":
				f.query("SELECT id FROM sessions ORDER BY created_at, id").WillReturnError(errors.New("spec directory unavailable"))
				f.materializeSpecFiles(t.Context())
			case "unsafe scope":
				id := "invalid/child"
				f.mirrorSpec(id, "draft", 1, "private fixture", "", "")
				f.mirrorParent(id, "main")
				f.writeSpecMirror(t.Context(), id)
			case "parent is file":
				if err := os.WriteFile(policy.Specs, []byte("parent placeholder"), 0600); err != nil {
					t.Fatal(err)
				}
				f.mirrorSpec("main", "draft", 1, "private fixture", "", "")
				f.writeSpecMirror(t.Context(), "main")
				fixture, err := os.ReadFile(policy.Specs)
				if err != nil || string(fixture) != "parent placeholder" {
					t.Fatalf("mirror destroyed existing non-directory: %s / %v", fixture, err)
				}
			case "target is directory":
				if err := os.MkdirAll(target, 0700); err != nil {
					t.Fatal(err)
				}
				f.mirrorSpec("main", "draft", 1, "private fixture", "", "")
				f.writeSpecMirror(t.Context(), "main")
				if info, err := os.Stat(target); err != nil || !info.IsDir() {
					t.Fatalf("mirror replaced existing directory: %v / %v", info, err)
				}
			}
			found := []string{}
			if err := filepath.WalkDir(policy.Workspace, func(path string, entry fs.DirEntry, err error) error {
				if err == nil && !entry.IsDir() && filepath.Base(path) == "spec.md" {
					found = append(found, path)
				}
				return err
			}); err != nil || len(found) != 0 {
				t.Fatalf("mirror failure created actual content unexpectedly: %v / %v", found, err)
			}
		})
	}
}

func TestUnitSpecMirrorLineageClosesCycleAndHandlesImportedOrphan(t *testing.T) {
	f := newSessionUnit(t, Options{})
	f.mirrorParent("child", "parent")
	f.mirrorParent("parent", "child")
	if got := f.sessionWorkspaceSegments(t.Context(), " child "); !slices.Equal(got, []string{"main", "parent", "child"}) {
		t.Fatalf("cyclic legacy records produced unsafe repeated segments: %v", got)
	}
	f.mirrorParent("imported", "lost-parent")
	f.query(mirrorParentRead, "lost-parent").WillReturnError(sql.ErrNoRows)
	if got := f.sessionWorkspaceSegments(t.Context(), "imported"); !slices.Equal(got, []string{"main", "lost-parent", "imported"}) {
		t.Fatalf("imported session lost its recorded path: %v", got)
	}
}

func TestUnitSessionStopCancelsWorkersEvenIfCallerCannotWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := sol30SessionModule(Options{})
		m.ctx, m.cancel = context.WithCancel(context.Background())
		var unsubscribed bool
		m.unsub = func() { unsubscribed = true }
		m.wg.Add(1)
		caller, cancel := context.WithCancel(t.Context())
		cancel()
		got := m.Stop(caller)
		m.wg.Done()
		synctest.Wait()
		if !errors.Is(got, context.Canceled) || !errors.Is(m.ctx.Err(), context.Canceled) || !unsubscribed {
			t.Fatalf("caller cancellation leaked workers: stop=%v worker=%v unsubscribed=%v", got, m.ctx.Err(), unsubscribed)
		}
	})
}
