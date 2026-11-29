package workspace

import "testing"

func TestUnitArtifactRecordOwnership(t *testing.T) {
	for _, c := range []struct {
		name, relative, session, task, want string
		taskScoped, ok                      bool
	}{
		{"session output", "main/output/note.txt", "main", "session:main", "output", false, true},
		{"deep child", "main/conversations/c1/conversations/c2/tasks/t/output/sub/file.txt", "c2", "t", "output", true, true},
		{"internal report", "main/tasks/t/_internal/note.md", "main", "t", "_internal", true, true},
		{"old Windows separators", `main\output\report.txt`, "main", "session:main", "output", false, true},
		{"mismatched session", "main/output/note.md", "other", "session:main", "", false, false},
		{"mismatched task", "main/tasks/one/output/note.md", "main", "two", "", false, false},
		{"mismatched task directory", "main/output/note.md", "main", "two", "", false, false},
		{"mismatched session record", "main/output/note.md", "main", "session:c1", "", false, false},
		{"missing leaf", "main/output", "main", "session:main", "", false, false},
		{"nested internal", "main/output/_internal/note.md", "main", "session:main", "", false, false},
		{"wrong root", "data/output/note.md", "main", "session:main", "", false, false},
		{"empty record", "", "main", "session:main", "", false, false},
	} {
		area, task, err := ArtifactArea(c.relative, c.session, c.task)
		if (err == nil) != c.ok || area != c.want || task != c.taskScoped {
			t.Errorf("%s: %q %t %v", c.name, area, task, err)
		}
	}
}
