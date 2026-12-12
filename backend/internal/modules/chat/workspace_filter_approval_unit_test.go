package chat

import (
	"path/filepath"
	"testing"
)

func TestUnitGlobShorthandKeepsExplicitRootsAndLegacyFiltersSeparate(t *testing.T) {
	native := filepath.Join(t.TempDir(), "*.md")
	for _, tc := range []struct{ raw, pattern, root, filter string }{
		{"*.md", "", ".", "*.md"},
		{"notes/*.md", "", "notes", "notes/*.md"},
		{"notes/**/*.html", "", "notes", "notes/**/*.html"},
		{"notes/2026-??.csv", "", "notes", "notes/2026-??.csv"},
		{"reports", "*.csv", "reports", "*.csv"},
		{"plain", "", "plain", "plain"},
		{native, "", native, native},
	} {
		args := map[string]any{"path": tc.raw}
		if tc.pattern != "" {
			args["pattern"] = tc.pattern
		}
		normalizeToolArgs("glob", args)
		normalizeToolArgs("glob", args)
		if args["path"] != tc.root || args["pattern"] != tc.filter {
			t.Errorf("input=%v result=%v", tc, args)
		}
	}
}
