package system

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationP8ImportRejectsNamesThatShareAWindowsDirectory(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "safe current generation")
	const route = "/api/system/backups"
	image := filepath.Join(t.TempDir(), "backup.db")
	if err := fixture.db.Snapshot(t.Context(), image, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	database, err := os.ReadFile(image)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, first, second string
	}{
		{"differently cased directory", "workspace/Reports/spend.csv", "workspace/reports/budget.csv"},
		{"different spelling in nested path", "workspace/data/Invoices/2024/one.csv", "workspace/data/invoices/2025/two.csv"},
		{"file also used as a directory", "workspace/dept", "workspace/dept/quarter.csv"},
		{"directory also used as a file", "workspace/dept/quarter.csv", "workspace/dept"},
	} {
		t.Run(test.name, func(t *testing.T) {
			archive := p8ArchiveWithNames(t, database, test.first, "workspace/dept-older", test.second)
			response := fixture.call(t, http.MethodPost, route+"/import", archive, 400)
			if !strings.Contains(response.Body.String(), errArchivePathConflict.Error()) {
				t.Fatalf("invalid layout did not return a portable path error: %s", response.Body)
			}
			state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, 200))
			if len(state.Backups) != 0 || state.Pending != nil || state.LastResult != nil {
				t.Fatalf("rejected archive changed maintenance state: %+v", state)
			}
			if entries, err := os.ReadDir(backupDir(fixture.cfg)); err != nil || len(entries) != 0 {
				t.Fatalf("rejected archive left partial files: %v (%v)", entries, err)
			}
			assertSystemData(t, fixture, "safe current generation")
		})
	}
	// Common directory spelling and uppercase file names are portable. The
	// same component under a separate root is also a different path.
	repaired := p8ArchiveWithNames(t, database, "workspace/Reports/Spend.csv", "workspace/Reports/Budget.csv", "artifacts/reports/One.md")
	imported := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route+"/import", repaired, 201)).Backup
	fixture.call(t, http.MethodPost, route+"/"+imported.ID+"/restore", []byte(`{"confirm":true}`), 202)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := openSystemFixture(t, fixture.cfg.Home, true)
	state := decodeSystem[systemBackupResponse](t, restarted.call(t, http.MethodGet, route, nil, 200))
	if state.Pending != nil || state.LastResult == nil || !state.LastResult.Success || state.LastResult.ID != imported.ID {
		t.Fatalf("repaired backup did not restore through the startup path: %+v", state)
	}
	for index, path := range []string{
		filepath.Join(restarted.cfg.WorkspaceDir, "Reports", "Spend.csv"),
		filepath.Join(restarted.cfg.WorkspaceDir, "Reports", "Budget.csv"),
		filepath.Join(restarted.cfg.ArtifactsDir, "reports", "One.md"),
	} {
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(data, []byte{byte(index)}) {
			t.Fatalf("restored file %s had data %q (%v)", path, data, err)
		}
	}
}

func TestIntegrationP8ImportRejectsIncompatibleSQLitePlatformMetadata(t *testing.T) {
	current := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, current, "operator database stays available")
	const route = "/api/system/backups"
	for _, test := range []struct{ name, change, cause string }{
		{"missing registry", `DROP TABLE schema_migrations`, "schema_migrations"},
		{"newer version", `UPDATE schema_migrations SET version=2 WHERE module='__platform__'`, "平台版本不兼容"},
		{"missing platform entry", `DELETE FROM schema_migrations WHERE module='__platform__'`, "平台版本不兼容"},
	} {
		t.Run(test.name, func(t *testing.T) {
			other := openSystemFixture(t, t.TempDir(), false)
			writeSystemData(t, other, "foreign platform image")
			if err := other.db.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.ExecContext(t.Context(), test.change)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "verified-physical-image.db")
			if err := other.db.Snapshot(t.Context(), path, func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			candidate, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			response := current.call(t, http.MethodPost, route+"/import", p8ArchiveWithNames(t, candidate), 400)
			if !strings.Contains(response.Body.String(), `"code":"invalid_backup"`) || !strings.Contains(response.Body.String(), test.cause) {
				t.Fatalf("wrong SQLite compatibility response: %s", response.Body)
			}
			assertSystemData(t, current, "operator database stays available")
		})
	}
	state := decodeSystem[systemBackupResponse](t, current.call(t, http.MethodGet, route, nil, 200))
	if len(state.Backups) != 0 || state.Pending != nil || state.LastResult != nil {
		t.Fatalf("incompatible database produced a recovery candidate: %+v", state)
	}
	valid := decodeSystem[systemBackupResponse](t, current.call(t, http.MethodPost, route, nil, 201)).Backup
	archive := current.call(t, http.MethodGet, route+"/"+valid.ID+"/download", nil, 200).Body.Bytes()
	imported := decodeSystem[systemBackupResponse](t, current.call(t, http.MethodPost, route+"/import", archive, 201)).Backup
	if !imported.Available {
		t.Fatalf("compatible SQLite snapshot did not import: %+v", imported)
	}
}

func p8ArchiveWithNames(t *testing.T, database []byte, names ...string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	manifest := backupManifest{Format: backupFormat, CreatedAt: 1, Version: "fixture"}
	add := func(path string, data []byte) {
		t.Helper()
		file, err := writer.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(data); err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(data)
		manifest.Files = append(manifest.Files, backupFile{Path: path, Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:])})
	}
	add("simo.db", database)
	for index, name := range names {
		add(name, []byte{byte(index)})
	}
	file, err := writer.Create("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(file).Encode(manifest); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
