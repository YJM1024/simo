package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestIntegrationWorkspaceRejectsInvalidRecoveredPathsWithoutLosingExistingOutput(t *testing.T) {
	home := t.TempDir()
	policy, err := New(home, filepath.Join(home, "workspace"), filepath.Join(home, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	validSession := []string{"main", "finance-review"}
	const taskID, content = "task-retained", "approved review output"
	relative, err := policy.TaskArtifactDir(validSession, taskID, "output")
	if err != nil {
		t.Fatal(err)
	}
	actual := filepath.Join(policy.Artifacts, relative, "ledger.txt")
	if err := os.MkdirAll(filepath.Dir(actual), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(actual, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	notMain := []string{"archived", "finance-review"}
	badChild := []string{"main", "old\x00review"}
	for _, scenario := range []struct {
		name string
		path func() (string, error)
		want error
	}{
		{"foreign session root", func() (string, error) { return policy.SessionArea(notMain, "output") }, ErrInvalidSessionPath},
		{"invalid session area", func() (string, error) { return policy.SessionArea(validSession, "workspace") }, ErrInvalidSessionPath},
		{"task in corrupt conversation", func() (string, error) { return policy.TaskArea(badChild, taskID, "output") }, ErrInvalidSessionPath},
		{"absolute task identifier", func() (string, error) { return policy.TaskArea(validSession, actual, "output") }, ErrInvalidTaskPath},
		{"unrecognized task area", func() (string, error) { return policy.TaskArea(validSession, taskID, "elsewhere") }, ErrInvalidTaskPath},
		{"raw task data as a delivery", func() (string, error) { return policy.TaskArtifactDir(validSession, taskID, "data") }, ErrInvalidTaskPath},
		{"empty child in artifact owner", func() (string, error) { return policy.TaskArtifactDir([]string{"main", ""}, taskID, "output") }, ErrInvalidSessionPath},
		{"temporary work for a corrupt session", func() (string, error) { return policy.WorkPath(badChild, "retry.txt") }, ErrInvalidSessionPath},
		{"temporary work outside session", func() (string, error) { return policy.WorkPath(validSession, filepath.Join("..", "secret.txt")) }, ErrEscape},
		{"output with missing session root", func() (string, error) { return policy.ResolveOutput(notMain, "ledger.txt") }, ErrInvalidSessionPath},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			resolved, err := scenario.path()
			if resolved != "" || !errors.Is(err, scenario.want) {
				t.Fatalf("recovered path resolved outside its contract: %q (%v)", resolved, err)
			}
		})
	}
	if retained, err := os.ReadFile(actual); err != nil || string(retained) != content {
		t.Fatalf("rejected paths changed the retained user artifact: %q (%v)", retained, err)
	}
	if restored, err := policy.TaskArtifactDir(validSession, taskID, "output"); err != nil || restored != relative {
		t.Fatalf("a corrected record no longer resolves to the original artifact: %q (%v)", restored, err)
	}
}
