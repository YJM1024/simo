package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestIntegrationWorkspaceSessionAndTaskArtifactsUseThePersistedDirectoryLayout(t *testing.T) {
	home := t.TempDir()
	workspaceRoot := filepath.Join(home, "workspace")
	artifactRoot := filepath.Join(home, "artifacts")
	policy, err := New(home, workspaceRoot, artifactRoot)
	if err != nil {
		t.Fatal(err)
	}
	session := []string{"main", "release-review"}

	conversationOutput, err := policy.SessionArea(session, " output ")
	if err != nil || conversationOutput != filepath.Join(policy.Main, "conversations", "release-review", "output") {
		t.Fatalf("session output area = %q, %v", conversationOutput, err)
	}
	if err := os.MkdirAll(conversationOutput, 0o700); err != nil {
		t.Fatal(err)
	}
	outputPath, err := policy.ResolveOutput(session, filepath.Join("reports", "summary.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outputPath, []byte("release review output"), 0o600); err != nil {
		t.Fatal(err)
	}
	readback, err := os.ReadFile(outputPath)
	if err != nil || string(readback) != "release review output" {
		t.Fatalf("session output readback = %q, %v", readback, err)
	}
	if got, err := policy.ResolveOutput(session, filepath.Join("..", "data", "private.txt")); got != "" || !errors.Is(err, ErrEscape) {
		t.Fatalf("session output traversal = %q, %v", got, err)
	}

	workRoot, err := policy.WorkPath(session, " ")
	if err != nil || workRoot != filepath.Join(policy.Work, "conversations", "release-review") {
		t.Fatalf("session work root = %q, %v", workRoot, err)
	}
	workFile, err := policy.WorkPath(session, filepath.Join("staging", "draft.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(workFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(workFile, []byte("unpublished draft"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(workFile); err != nil || string(got) != "unpublished draft" {
		t.Fatalf("worktree readback = %q, %v", got, err)
	}
	taskArea, err := policy.TaskArea(session, "task-482", "output")
	if err != nil || taskArea != filepath.Join(policy.Main, "conversations", "release-review", "tasks", "task-482", "output") {
		t.Fatalf("task output area = %q, %v", taskArea, err)
	}
	artifactRel, err := policy.TaskArtifactDir(session, "task-482", "output")
	if err != nil {
		t.Fatal(err)
	}
	artifactPath := filepath.Join(artifactRoot, artifactRel)
	if !IsInsideRoot(artifactRoot, artifactPath) {
		t.Fatalf("artifact escaped its configured root: %q", artifactPath)
	}
	if err := os.MkdirAll(filepath.Dir(artifactPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(artifactPath, []byte("task-owned artifact"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(artifactPath); err != nil || string(got) != "task-owned artifact" {
		t.Fatalf("task artifact readback = %q, %v", got, err)
	}
	specPath, err := policy.SpecFile(session)
	if err != nil || specPath != filepath.Join(policy.Specs, "main", "conversations", "release-review", "spec.md") {
		t.Fatalf("nested session spec mirror = %q, %v", specPath, err)
	}
	if err := os.MkdirAll(filepath.Dir(specPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(specPath, []byte("review acceptance criteria"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(specPath); err != nil || string(got) != "review acceptance criteria" {
		t.Fatalf("session spec readback = %q, %v", got, err)
	}
}
