package chat

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestUnitGrepKeepsAuthorizedRootsAndSingleFileNames(t *testing.T) {
	m := unitToolModule(t)
	workspaceFile := writeToolFixture(t, m.sandbox.Workspace, "notes/report.txt", "summary\n预算合计")
	artifactFile := writeToolFixture(t, m.sandbox.Artifacts, "previous/report.txt", "历史预算")
	optInFile := writeToolFixture(t, m.sandbox.Home, "draft/report.txt", "草稿预算")
	for _, tc := range []struct {
		name, sandbox, file, want string
	}{
		{"workspace directory", sandboxReadOnly, "notes", "notes/report.txt:2: 预算合计\n"},
		{"workspace single file", sandboxWorkspaceWrite, workspaceFile, "notes/report.txt:2: 预算合计\n"},
		{"older artifact", sandboxReadOnly, artifactFile, "../artifacts/previous/report.txt:1: 历史预算\n"},
		{"explicit full access", sandboxFullAccess, optInFile, "../draft/report.txt:1: 草稿预算\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := m.toolGrep(map[string]any{"path": tc.file, "pattern": "预算", "include": "*.txt"}, tc.sandbox)
			if got != tc.want {
				t.Fatalf("search = %q, want %q", got, tc.want)
			}
		})
	}
	for _, sandbox := range []string{sandboxReadOnly, sandboxWorkspaceWrite} {
		got := m.toolGrep(map[string]any{"path": optInFile, "pattern": "预算"}, sandbox)
		if !strings.HasSuffix(got, "(code=path_denied)") || strings.Contains(got, "草稿预算") {
			t.Errorf("%s returned an unauthorized result: %q", sandbox, got)
		}
	}
}

func TestUnitGrepKeepsConfirmedFileAliasesWithinWorkspace(t *testing.T) {
	m := unitToolModule(t)
	writeToolFixture(t, m.sandbox.Workspace, "docs/source.txt", "预算明细")
	newLink := func(target, name string) {
		t.Helper()
		if err := os.Symlink(target, name); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("workspace file aliases require Windows link permission: %v", err)
			}
			t.Fatal(err)
		}
	}
	alias := filepath.Join(m.sandbox.Home, "shared-workspace")
	newLink(m.sandbox.Workspace, alias)
	m.sandbox.Workspace = alias
	docs := filepath.Join(alias, "docs")
	newLink("source.txt", filepath.Join(docs, "relative.txt"))
	newLink(filepath.Join(docs, "source.txt"), filepath.Join(docs, "absolute.txt"))
	got := m.toolGrep(map[string]any{"path": "docs", "pattern": "预算"}, sandboxReadOnly)
	want := "docs/absolute.txt:1: 预算明细\ndocs/relative.txt:1: 预算明细\ndocs/source.txt:1: 预算明细\n"
	if got != want {
		t.Fatalf("confirmed aliases = %q, want %q", got, want)
	}
}

type grepReadProbe struct {
	io.Reader
	bytes  int
	closed bool
}

func (f *grepReadProbe) Read(p []byte) (int, error) {
	n, err := f.Reader.Read(p)
	f.bytes += n
	return n, err
}

func (f *grepReadProbe) Close() error {
	f.closed = true
	return nil
}

type grepFailedRead struct{}

func (grepFailedRead) Read([]byte) (int, error) { return 0, fs.ErrPermission }

func TestUnitGrepSkipsUnconfirmedCandidatesWithoutReadingOtherContent(t *testing.T) {
	tree := fstest.MapFS{
		"docs/blocked.txt":      {Data: []byte("marker blocked fixture")},
		"docs/partial.txt":      {Data: []byte("marker partial fixture")},
		"docs/known.txt":        {Data: []byte("marker allowed fixture")},
		"docs/oversize.txt":     {},
		"docs/.git/private.txt": {},
		"elsewhere/file.txt":    {},
	}
	available := &grepReadProbe{Reader: strings.NewReader("marker allowed")}
	partial := &grepReadProbe{Reader: io.MultiReader(strings.NewReader("marker partial"), grepFailedRead{})}
	oversize := &grepReadProbe{Reader: strings.NewReader("marker oversized\n" + strings.Repeat("x", maxGrepFileBytes+32))}
	var opens []string
	open := func(name string) (io.ReadCloser, error) {
		opens = append(opens, name)
		switch name {
		case "docs/known.txt":
			return available, nil
		case "docs/partial.txt":
			return partial, nil
		case "docs/oversize.txt":
			return oversize, nil
		default:
			return nil, fs.ErrPermission
		}
	}
	got := searchGrepFiles(tree, open, "docs", ".", "*.txt", regexp.MustCompile("marker"))
	if got != "docs/known.txt:1: marker allowed\n" ||
		!slices.Equal(opens, []string{"docs/blocked.txt", "docs/known.txt", "docs/oversize.txt", "docs/partial.txt"}) {
		t.Fatalf("unconfirmed search returned %q, opened %v", got, opens)
	}
	if !available.closed || !partial.closed || !oversize.closed || oversize.bytes != maxGrepFileBytes+1 {
		t.Fatalf("search resources: allowed closed=%v partial closed=%v oversized closed=%v bytes=%d",
			available.closed, partial.closed, oversize.closed, oversize.bytes)
	}
	opens = nil
	got = searchGrepFiles(tree, open, "docs/blocked.txt", ".", "", regexp.MustCompile("marker"))
	if got != "（无匹配）" || !slices.Equal(opens, []string{"docs/blocked.txt"}) {
		t.Fatalf("rejected single file returned %q, opened %v", got, opens)
	}
}
