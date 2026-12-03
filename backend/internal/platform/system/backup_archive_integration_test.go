package system

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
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

func TestIntegrationP8ImportRejectsBrokenEntriesWithoutRemovingTheOriginalArchive(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "current ledger and attachments")
	const route = "/api/system/backups"
	first := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, 201)).Backup
	download := route + "/" + first.ID + "/download"
	original := fixture.call(t, http.MethodGet, download, nil, 200).Body.Bytes()
	reader, err := zip.NewReader(bytes.NewReader(original), int64(len(original)))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, entry, cause string
		change             func(*zip.FileHeader)
	}{
		{"unsupported manifest compression", "manifest.json", "unsupported compression", func(header *zip.FileHeader) { header.Method = 99 }},
		{"invalid manifest checksum", "manifest.json", "checksum error", func(header *zip.FileHeader) { header.CRC32 ^= 1 }},
		{"unreasonable manifest size", "manifest.json", "无效的备份清单", func(header *zip.FileHeader) { header.UncompressedSize64 = maxManifest + 1 }},
		{"unsupported workspace compression", "workspace/value.txt", "unsupported compression", func(header *zip.FileHeader) { header.Method = 99 }},
		{"invalid workspace checksum", "workspace/value.txt", "checksum error", func(header *zip.FileHeader) { header.CRC32 ^= 1 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			var altered bytes.Buffer
			writer := zip.NewWriter(&altered)
			for _, file := range reader.File {
				if file.Name != test.entry {
					if err := writer.Copy(file); err != nil {
						t.Fatal(err)
					}
					continue
				}
				changed := file.FileHeader
				test.change(&changed)
				entry, err := writer.CreateRaw(&changed)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := file.OpenRaw()
				if err != nil {
					t.Fatal(err)
				}
				if _, err := io.Copy(entry, raw); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			response := fixture.call(t, http.MethodPost, route+"/import", altered.Bytes(), 400)
			if !strings.Contains(response.Body.String(), test.cause) {
				t.Fatalf("broken archive did not report the blocked entry: %s", response.Body.String())
			}
			state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, 200))
			if len(state.Backups) != 1 || state.Backups[0].ID != first.ID || !state.Backups[0].Available || state.Pending != nil {
				t.Fatalf("broken archive altered maintenance inventory: %+v", state)
			}
			assertSystemData(t, fixture, "current ledger and attachments")
		})
	}
	if preserved := fixture.call(t, http.MethodGet, download, nil, 200).Body.Bytes(); !bytes.Equal(preserved, original) {
		t.Fatal("failed imports changed the previously available download")
	}
	retry := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route+"/import", original, 201)).Backup
	if !retry.Available || retry.ID == first.ID {
		t.Fatalf("corrected upload did not publish a new independent archive: %+v", retry)
	}
}

func TestIntegrationP8ImportRejectsUnportableNamesBeforePublishing(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	const route = "/api/system/backups"
	writeSystemData(t, fixture, "unchanged data")
	backup := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, 201)).Backup
	download := route + "/" + backup.ID + "/download"
	archive := fixture.call(t, http.MethodGet, download, nil, 200).Body.Bytes()

	database := filepath.Join(t.TempDir(), "fixture.db")
	if err := fixture.db.Snapshot(t.Context(), database, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	image := mustRead(t, database)
	for _, path := range []string{"private/notes.txt", "workspace/trailing./report.txt", "workspace/control\u0007.txt"} {
		rejected := fixture.call(t, http.MethodPost, route+"/import", p8ArchiveWithNames(t, image, path), 400)
		if !strings.Contains(rejected.Body.String(), "invalid_backup") {
			t.Fatalf("unportable archive path %q was rejected for an unexpected reason: %s", path, rejected.Body)
		}
	}
	inventory := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, 200))
	if len(inventory.Backups) != 1 || inventory.Backups[0].ID != backup.ID || inventory.Pending != nil {
		t.Fatalf("invalid archives altered the public inventory: %+v", inventory)
	}
	if actual := fixture.call(t, http.MethodGet, download, nil, 200).Body.Bytes(); !bytes.Equal(archive, actual) {
		t.Fatal("invalid inputs changed the retained archive")
	}
	assertSystemData(t, fixture, "unchanged data")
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
