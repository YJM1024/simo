package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestUnitP8ModelSelectionValidationRoundTripAndAtomicPermissions(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value ModelSelection
		valid bool
	}{
		{"mock", ModelSelection{Mode: ModelMock, Name: "mock-v2"}, true},
		{"real", ModelSelection{Mode: ModelReal, Name: "provider/model:v1"}, true},
		{"invalid mode", ModelSelection{Mode: "automatic", Name: "model"}, false},
		{"empty name", ModelSelection{Mode: ModelMock, Name: ""}, false},
		{"unsafe name", ModelSelection{Mode: ModelMock, Name: "../secret"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.value.Validate()
			if tc.valid && err != nil {
				t.Fatal(err)
			}
			if !tc.valid && err == nil {
				t.Fatal("invalid selection accepted")
			}
		})
	}
	home := t.TempDir()
	want := ModelSelection{Mode: ModelReal, Name: "vendor/model-7"}
	if err := SaveModelSelection(home, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadModelSelection(home)
	if err != nil || got != want {
		t.Fatalf("roundtrip = %+v, %v", got, err)
	}
	info, err := os.Stat(filepath.Join(home, ModelSelectionFile))
	if err != nil {
		t.Fatalf("stat selection: %v", err)
	}
	if runtime.GOOS == "windows" {
		// Windows does not expose the file DACL through FileMode.Perm; its
		// chmod semantics are limited to the read-only attribute. This model
		// selection contains no provider secret, so Windows checks the normal
		// non-executable settings file semantics here; privacy is inherited
		// from the operator's SIMO_HOME ACL and is not asserted by this test.
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 != 0 {
			t.Fatalf("Windows settings file has unexpected mode: %v", info.Mode())
		}
		if _, err := os.ReadFile(filepath.Join(home, ModelSelectionFile)); err != nil {
			t.Fatalf("settings file is not readable: %v", err)
		}
	} else if info.Mode().Perm() != 0o600 {
		t.Fatalf("selection mode = %v, want private 0600, %v", info.Mode().Perm(), err)
	}
	want = ModelSelection{Mode: ModelMock, Name: "replacement"}
	if err := SaveModelSelection(home, want); err != nil {
		t.Fatalf("atomic replacement: %v", err)
	}
	got, err = ReadModelSelection(home)
	if err != nil || got != want {
		t.Fatalf("replacement = %+v, %v", got, err)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 1 || entries[0].Name() != ModelSelectionFile {
		t.Fatalf("temporary atomic-write file left behind: %v, %v", entries, err)
	}
}

func TestUnitP8LoadModelSelectionKeepsDefaultsAndRejectsCorruptFiles(t *testing.T) {
	home := t.TempDir()
	cfg := Config{Home: home, ModelMode: ModelMock, LLM: LLMConfig{Model: "default"}}
	if err := loadModelSelection(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.ModelMode != ModelMock || cfg.LLM.Model != "default" {
		t.Fatalf("missing selection changed defaults: %+v", cfg)
	}
	if err := SaveModelSelection(home, ModelSelection{Mode: ModelReal, Name: "configured"}); err != nil {
		t.Fatal(err)
	}
	if err := loadModelSelection(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.ModelMode != ModelReal || cfg.LLM.Model != "configured" {
		t.Fatalf("selection not applied: %+v", cfg)
	}
	if err := os.WriteFile(filepath.Join(home, ModelSelectionFile), []byte(`{"mode":"mock","name":"legacy-model","provider":"deepseek"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := loadModelSelection(&cfg); err != nil || cfg.ModelMode != ModelMock || cfg.LLM.Model != "legacy-model" {
		t.Fatalf("legacy-compatible selection: %+v (%v)", cfg, err)
	}
	if err := os.WriteFile(filepath.Join(home, ModelSelectionFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := loadModelSelection(&cfg); err == nil {
		t.Fatal("corrupt selection accepted")
	}
}

func TestUnitP8AtomicWriteFailureLeavesOldFileAndCleansTemporaryFile(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "occupied")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WritePrivateFile(target, []byte("new value")); err == nil {
		t.Fatal("replacing an existing directory with a file unexpectedly succeeded")
	}
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		t.Fatalf("failed replace damaged existing directory: %v, %v", info, err)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 1 || entries[0].Name() != "occupied" {
		t.Fatalf("atomic replace left temporary files: %v, %v", entries, err)
	}
	if err := WritePrivateFile(filepath.Join(home, "missing", "selection"), []byte("x")); err == nil {
		t.Fatal("unavailable settings directory accepted")
	}
	if err := SaveModelSelection(home, ModelSelection{Mode: "unsafe", Name: "x"}); err == nil {
		t.Fatal("invalid model selection was persisted")
	}
}
