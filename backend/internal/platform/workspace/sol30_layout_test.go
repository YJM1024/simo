package workspace

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func sol30LayoutPolicy() Policy {
	root := "fixture-workspace"
	return Policy{Workspace: root, Artifacts: "fixture-artifacts", Main: filepath.Join(root, "main"), Specs: filepath.Join(root, "specs"), Work: filepath.Join(root, "work")}
}

func TestUnitSol30WorkspaceLayoutKeepsBranchesAndTaskAreasDistinct(t *testing.T) {
	p := sol30LayoutPolicy()
	location := []string{"main", "payments", "tax-review"}
	tree := filepath.Join("conversations", "payments", "conversations", "tax-review")
	for _, tc := range []struct {
		label string
		call  func() (string, error)
		path  string
	}{
		{"main defaults", func() (string, error) { return p.SessionArea(nil, "code") }, filepath.Join(p.Main, "code")},
		{"nested data", func() (string, error) { return p.SessionArea(location, " data ") }, filepath.Join(p.Main, tree, "data")},
		{"own task output", func() (string, error) { return p.TaskArea(location, "reconcile", "output") }, filepath.Join(p.Main, tree, "tasks", "reconcile", "output")},
		{"own task metadata", func() (string, error) { return p.TaskArea(location, "reconcile", " _internal ") }, filepath.Join(p.Main, tree, "tasks", "reconcile", "_internal")},
		{"main spec mirror", func() (string, error) { return p.SpecFile(nil) }, filepath.Join(p.Specs, "main", "spec.md")},
		{"nested spec mirror", func() (string, error) { return p.SpecFile(location) }, filepath.Join(p.Specs, "main", tree, "spec.md")},
		{"branch work root", func() (string, error) { return p.WorkPath(location, " ") }, filepath.Join(p.Work, tree)},
		{"branch work file", func() (string, error) { return p.WorkPath(location, "staging/./memo.md") }, filepath.Join(p.Work, tree, "staging", "memo.md")},
		{"public output", func() (string, error) { return p.ResolveOutput(location, "tables/./summary.csv") }, filepath.Join(p.Main, tree, "output", "tables", "summary.csv")},
		{"legacy workspace root", func() (string, error) { return p.ResolveWorkspace(".") }, p.Workspace},
		{"legacy artifact root", func() (string, error) { return p.ResolveArtifact("nested/../receipt.csv") }, filepath.Join(p.Artifacts, "receipt.csv")},
	} {
		t.Run(tc.label, func(t *testing.T) {
			got, err := tc.call()
			if err != nil || got != tc.path {
				t.Fatalf("path=%q error=%v, want %q", got, err, tc.path)
			}
		})
	}
}

func TestUnitSol30WorkspaceLayoutRejectsInvalidPoliciesBeforeOpeningAFile(t *testing.T) {
	p := sol30LayoutPolicy()
	depth := make([]string, MaxSessionDepth+1)
	depth[0] = "main"
	for i := 1; i < len(depth); i++ {
		depth[i] = "s"
	}
	if path, err := p.SessionArea(depth, "data"); path != "" || !errors.Is(err, ErrInvalidSessionPath) || !strings.Contains(err.Error(), "深度") {
		t.Fatalf("depth was not rejected before flattening: %q %v", path, err)
	}
	for _, item := range []string{"", ".", "..", "/other", `child\peer`, "host/other", "child\x01"} {
		if got, err := p.SessionArea([]string{"main", item}, "code"); got != "" || !errors.Is(err, ErrInvalidSessionPath) {
			t.Errorf("invalid segment %q returned %q, %v", item, got, err)
		}
		if got, err := p.TaskArea([]string{"main"}, item, "code"); got != "" || !errors.Is(err, ErrInvalidTaskPath) {
			t.Errorf("invalid task id %q returned %q, %v", item, got, err)
		}
	}
	for _, tc := range []struct {
		call func() (string, error)
		want error
	}{
		{func() (string, error) { return p.TaskArea([]string{"other"}, "t", "output") }, ErrInvalidSessionPath},
		{func() (string, error) { return p.SpecFile([]string{"other"}) }, ErrInvalidSessionPath},
		{func() (string, error) { return p.WorkPath([]string{"other"}, "x") }, ErrInvalidSessionPath},
		{func() (string, error) { return p.ResolveOutput([]string{"other"}, "x") }, ErrInvalidSessionPath},
		{func() (string, error) { return p.SessionArea(nil, "_internal") }, ErrInvalidSessionPath},
		{func() (string, error) { return p.TaskArea(nil, "t", "conversations") }, ErrInvalidTaskPath},
		{func() (string, error) { return p.ResolveOutput(nil, "  ") }, ErrEscape},
		{func() (string, error) { return p.ResolveOutput(nil, "../data/record.csv") }, ErrEscape},
		{func() (string, error) { return p.WorkPath(nil, "/shared/record.csv") }, ErrEscape},
		{func() (string, error) { return p.ResolveArtifact(`\shared\record.csv`) }, ErrEscape},
	} {
		if got, err := tc.call(); got != "" || !errors.Is(err, tc.want) {
			t.Errorf("expected %v, got %q, %v", tc.want, got, err)
		}
	}
	if policy, err := New(" ", p.Workspace, p.Artifacts); policy != nil || err == nil || !strings.Contains(err.Error(), "SIMO_HOME") {
		t.Fatalf("missing home policy = %v, error = %v", policy, err)
	}
}

func TestUnitSol30WorkspacePathLimitCountsUTF8Bytes(t *testing.T) {
	p := sol30LayoutPolicy()
	root, err := p.SessionArea(nil, "output")
	if err != nil {
		t.Fatal(err)
	}
	remaining := MaxLayoutPathBytes - len(root) - 1
	exact := strings.Repeat("账", remaining/len("账")) + strings.Repeat("a", remaining%len("账"))
	if got, err := p.ResolveOutput(nil, exact); got != filepath.Join(root, exact) || len(got) != MaxLayoutPathBytes || err != nil {
		t.Fatalf("exact byte boundary should pass: bytes=%d error=%v", len(got), err)
	}
	if got, err := p.ResolveOutput(nil, exact+"a"); got != "" || !errors.Is(err, ErrPathTooLong) {
		t.Fatalf("oversize UTF-8 file admitted: %q %v", got, err)
	}
	if _, err := p.SpecFile([]string{"main", strings.Repeat("账", MaxLayoutPathBytes/3)}); !errors.Is(err, ErrPathTooLong) {
		t.Fatalf("oversize branch accepted as a spec path: %v", err)
	}
}

func TestUnitP4ArtifactDirectoryValidatesBothConfiguredRoots(t *testing.T) {
	owner := []string{"main", "review"}
	p := sol30LayoutPolicy()
	if got, err := p.TaskArtifactDir(owner, "task-a", "output"); err != nil || got != filepath.Join("main", "conversations", "review", "tasks", "task-a", "output") {
		t.Fatalf("valid formal artifact directory = %q (%v)", got, err)
	}
	for _, row := range []struct {
		area, taskID string
		change       func(*Policy)
		want         error
	}{
		{"data", "task-a", nil, ErrInvalidTaskPath},
		{"output", "..", nil, ErrInvalidTaskPath},
		{"_internal", "task-a", func(p *Policy) { p.Artifacts = strings.Repeat("a", MaxLayoutPathBytes) }, ErrPathTooLong},
		{"output", "task-a", func(p *Policy) { p.Main = filepath.Join("somewhere-else", "main") }, ErrEscape},
	} {
		p := sol30LayoutPolicy()
		if row.change != nil {
			row.change(&p)
		}
		if got, err := p.TaskArtifactDir(owner, row.taskID, row.area); got != "" || !errors.Is(err, row.want) {
			t.Errorf("invalid artifact directory = %q (%v), want %v", got, err, row.want)
		}
	}
}

func TestUnitSol30WorkspaceLexicalContainmentDoesNotTreatSiblingAsChild(t *testing.T) {
	root := filepath.Join("storage-fixture", "reports")
	if !IsInsideRoot(root, root) || !IsInsideRoot(root, filepath.Join(root, "2025", "receipt.csv")) || IsInsideRoot(root, filepath.Join("storage-fixture", "reports-import", "receipt.csv")) {
		t.Fatal("workspace containment confused a sibling prefix with the selected root")
	}
	for _, rel := range []string{"", "../archives", "reports/../reports", "/outside"} {
		if opened, err := OpenStorageDir(root, filepath.FromSlash(rel), true); opened != nil || !errors.Is(err, ErrEscape) {
			if opened != nil {
				opened.Close()
			}
			t.Errorf("noncanonical storage path %q returned %v", rel, err)
		}
	}
	for _, file := range []string{root, filepath.Join("storage-fixture", "reports-import", "receipt.csv")} {
		if opened, err := OpenStoredFile(root, file); opened != nil || !errors.Is(err, ErrEscape) {
			if opened != nil {
				opened.Close()
			}
			t.Errorf("non-file or outside path %q returned %v", file, err)
		}
	}
}
