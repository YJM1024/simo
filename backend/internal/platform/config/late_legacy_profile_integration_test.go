package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIntegrationRestartKeepsTheActiveProfileWhenAnOlderHomeAppears(t *testing.T) {
	sol30ConfigEnv(t)
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	t.Setenv("SIMO_HOME", "")

	args := []string{"-model", "mock", "-addr", "127.0.0.1:0"}
	current, err := Parse(args)
	if err != nil {
		t.Fatal(err)
	}
	if current.Home != filepath.Join(userHome, ".simo") {
		t.Fatalf("first launch chose a different home: %q", current.Home)
	}
	writeArchiveReceipt(t, current.DBPath, "current project")
	currentDocument := filepath.Join(current.WorkspaceDir, "minutes.txt")
	if err := os.WriteFile(currentDocument, []byte("current meeting"), 0600); err != nil {
		t.Fatal(err)
	}

	// A restored old profile appears after this installation has already been used.
	archived := filepath.Join(userHome, legacyHomeDirName)
	oldWorkspace := filepath.Join(archived, "workspace")
	if err := os.MkdirAll(oldWorkspace, 0700); err != nil {
		t.Fatal(err)
	}
	oldDocument := filepath.Join(oldWorkspace, filepath.Base(currentDocument))
	if err := os.WriteFile(oldDocument, []byte("archived meeting"), 0600); err != nil {
		t.Fatal(err)
	}
	oldDatabase := filepath.Join(archived, legacyDBName)
	writeArchiveReceipt(t, oldDatabase, "archived project")

	reopened, err := Parse(args)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Home != current.Home || reopened.DBPath != current.DBPath || reopened.WorkspaceDir != current.WorkspaceDir {
		t.Fatalf("restart selected a different installation: home=%q db=%q workspace=%q", reopened.Home, reopened.DBPath, reopened.WorkspaceDir)
	}
	checkArchiveReceipt(t, reopened.DBPath, "current project")
	checkArchiveReceipt(t, oldDatabase, "archived project")
	for filename, want := range map[string]string{currentDocument: "current meeting", oldDocument: "archived meeting"} {
		got, err := os.ReadFile(filename)
		if err != nil || string(got) != want {
			t.Fatalf("document at %s after restart = %q, %v; want %q", filename, got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(reopened.Home, legacyDBName)); !os.IsNotExist(err) {
		t.Fatalf("restart copied an unrelated old database into the active home: %v", err)
	}
}
