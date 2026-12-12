package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationProfileLocationAndModelSelectionRecoverWithoutUsingTheWorkingDirectory(t *testing.T) {
	home := sol30ConfigEnv(t)
	t.Setenv("SIMO_HOME", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	if cfg, err := Parse([]string{"-model", "mock"}); err == nil || cfg.Home != "" || !strings.Contains(err.Error(), "SIMO_HOME") {
		t.Fatalf("missing profile opened an unintended home: %q / %v", cfg.Home, err)
	}
	if fallback := Default(); fallback.Home != ".simo" {
		t.Fatalf("unexpected tool default: %q", fallback.Home)
	}
	if _, err := os.Stat(".simo"); !os.IsNotExist(err) {
		t.Fatalf("failed startup created a working-directory profile: %v", err)
	}
	// An external profile may be mounted later. A failed save must not
	// create a replacement tree or make a bad selection the active model.
	active := filepath.Join(home, "external")
	t.Setenv("SIMO_HOME", active)
	valid := ModelSelection{Mode: ModelMock, Name: "offline-2026"}
	if err := SaveModelSelection(active, valid); err == nil {
		t.Fatal("saved to an absent volume")
	}
	if _, err := Parse([]string{"-model", "mock"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveModelSelection(active, valid); err != nil {
		t.Fatal(err)
	}
	if err := SaveModelSelection(active, ModelSelection{Mode: "unsupported", Name: "invalid"}); err == nil {
		t.Fatal("invalid mode replaced existing model")
	}
	cfg, err := Parse(nil)
	if err != nil || cfg.ModelMode != ModelMock || cfg.LLM.Model != valid.Name {
		t.Fatalf("stored mode did not survive repair: %v / %v", cfg.ModelMode, err)
	}
	t.Setenv("SIMO_LLM", "mock")
	if cfg, err := Parse(nil); err != nil || !cfg.ModelModeLocked || cfg.LLM.Model != valid.Name {
		t.Fatalf("environment lock lost saved selection: %v / %v", cfg.ModelModeLocked, err)
	}
}

func TestIntegrationLegacyHomeCopyRefusesConflictingArchiveEntriesBeforePublishing(t *testing.T) {
	for _, directory := range []bool{false, true} {
		root := t.TempDir()
		old := filepath.Join(root, legacyHomeDirName)
		current := filepath.Join(root, ".simo")
		locate := func() (string, error) { return root, nil }
		if err := os.Mkdir(old, 0700); err != nil {
			t.Fatal(err)
		}
		openLegacyFixture(t, filepath.Join(old, legacyDBName))
		const name = "workspace"
		source := filepath.Join(old, name)
		if directory {
			if err := os.Mkdir(source, 0700); err != nil {
				t.Fatal(err)
			}
			source = filepath.Join(source, "notes.txt")
		}
		if err := os.WriteFile(source, []byte("retained"), 0600); err != nil {
			t.Fatal(err)
		}
		err := migrateLegacyHomeWithSnapshot(current, locate, func(src, dst string) error {
			if err := copySQLiteSnapshot(src, dst); err != nil {
				return err
			}
			block := filepath.Join(filepath.Dir(dst), name)
			if directory {
				return os.WriteFile(block, []byte("volume collision"), 0600)
			}
			return os.Mkdir(block, 0700)
		})
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("conflicting entry was not reported: %v", err)
		}
		if _, err := os.Stat(current); !os.IsNotExist(err) {
			t.Fatalf("partial home published: %v", err)
		}
		if err := migrateLegacyHome(current, locate); err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(old, source)
		if err != nil {
			t.Fatal(err)
		}
		if text, err := os.ReadFile(filepath.Join(current, rel)); err != nil || string(text) != "retained" || notesCount(t, filepath.Join(current, legacyDBName)) != 2 {
			t.Fatalf("retry lost workspace or committed WAL: %q / %v", text, err)
		}
	}
}
