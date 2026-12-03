package system

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	"simo/internal/platform/config"
	"simo/internal/platform/httpserver"
	"simo/internal/platform/sqlite"
)

type systemFixture struct {
	cfg     config.Config
	db      *sqlite.DB
	service *Service
	mux     *http.ServeMux
}

func openSystemFixture(t *testing.T, home string, recover bool) systemFixture {
	t.Helper()
	cfg := config.Config{
		Home: home, DBPath: filepath.Join(home, "simo.db"), WorkspaceDir: filepath.Join(home, "workspace"),
		ArtifactsDir: filepath.Join(home, "artifacts"), Addr: "127.0.0.1:8787", ModelMode: config.ModelMock,
		LLM: config.LLMConfig{Model: "configured-model", APIKey: "do-not-export-test-key", MaxOutputTokens: 1024},
	}
	for _, dir := range []string{cfg.WorkspaceDir, cfg.ArtifactsDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	recovery := NewRecovery(cfg)
	var db *sqlite.DB
	var err error
	if recover {
		db, err = sqlite.OpenAfterLock(cfg.DBPath, func(path string) error { return recovery.Apply(t.Context(), path) })
	} else {
		db, err = sqlite.Open(cfg.DBPath)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	events := eventlog.New(store.New(db))
	if err := db.Migrate(t.Context(), "core/eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	if err := recovery.Record(t.Context(), events); err != nil {
		t.Fatal(err)
	}
	f := systemFixture{cfg: cfg, db: db, service: New(cfg, db, events), mux: http.NewServeMux()}
	f.service.Register(f.mux)
	return f
}

func (f systemFixture) call(t *testing.T, method, path string, body []byte, status int) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, "http://127.0.0.1:8787"+path, bytes.NewReader(body))
	request.RemoteAddr = "127.0.0.1:9329"
	out := httptest.NewRecorder()
	f.mux.ServeHTTP(out, request)
	if out.Code != status {
		message := out.Body.String()
		if len(message) > 1000 {
			message = message[:1000]
		}
		t.Fatalf("%s %s = %d, want %d, body=%s", method, path, out.Code, status, message)
	}
	return out
}

func decodeSystem[T any](t *testing.T, response *httptest.ResponseRecorder) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func writeSystemData(t *testing.T, f systemFixture, value string) {
	t.Helper()
	if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("CREATE TABLE IF NOT EXISTS notes (id INT PRIMARY KEY, body TEXT)"); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT OR REPLACE INTO notes VALUES (1, ?)", value)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{f.cfg.WorkspaceDir, f.cfg.ArtifactsDir} {
		if err := os.WriteFile(filepath.Join(dir, "value.txt"), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func assertSystemData(t *testing.T, f systemFixture, want string) {
	t.Helper()
	var value string
	if err := f.db.QueryRow(t.Context(), "SELECT body FROM notes WHERE id=1").Scan(&value); err != nil || value != want {
		t.Fatalf("SQLite value = %q instead of %q (%v)", value, want, err)
	}
	for _, root := range []string{f.cfg.WorkspaceDir, f.cfg.ArtifactsDir} {
		body, err := os.ReadFile(filepath.Join(root, "value.txt"))
		if err != nil || string(body) != want {
			t.Fatalf("%s content = %q instead of %q (%v)", root, body, want, err)
		}
	}
}

type systemBackupResponse struct {
	Backup     backupSummary   `json:"backup"`
	Backups    []backupSummary `json:"backups"`
	Pending    *pendingBackup  `json:"pending"`
	LastResult *recoveryResult `json:"lastResult"`
}

func TestIntegrationSystemHotBackupRestoreRollbackAndPortableMigration(t *testing.T) {
	home := t.TempDir()
	fixture := openSystemFixture(t, home, false)
	writeSystemData(t, fixture, "before")
	// The external credential file must never enter a transferable backup.
	if err := os.WriteFile(filepath.Join(home, "config.local.json"), []byte("credential-should-never-transfer"), 0o600); err != nil {
		t.Fatal(err)
	}
	backups := "/api/system/backups"
	result := decodeSystem[systemBackupResponse](t, fixture.call(t, "GET", backups, nil, 200))
	if len(result.Backups) != 0 || result.Pending != nil {
		t.Fatalf("expected a clean home, got %+v", result)
	}
	backup := decodeSystem[systemBackupResponse](t, fixture.call(t, "POST", backups, nil, 201)).Backup
	if backup.Kind != "manual" || backup.Size == 0 || !backupID.MatchString(backup.ID) {
		t.Fatalf("invalid backup: %+v", backup)
	}
	download := fixture.call(t, "GET", backups+"/"+backup.ID+"/download", nil, 200)
	archive := append([]byte{}, download.Body.Bytes()...)
	if !strings.Contains(download.Header().Get("Content-Disposition"), backup.ID) ||
		bytes.Contains(archive, []byte("credential-should-never-transfer")) {
		t.Fatal("unsafe or invalid backup download")
	}
	writeSystemData(t, fixture, "newer")
	restore := backups + "/" + backup.ID + "/restore"
	fixture.call(t, "POST", restore, []byte(`{"confirm":false}`), 400)
	fixture.call(t, "POST", restore, []byte(`{"confirm":true}`), 202)
	fixture.call(t, "POST", restore, []byte(`{"confirm":true}`), 202)
	assertSystemData(t, fixture, "newer")
	if _, err := sqlite.OpenAfterLock(fixture.cfg.DBPath, func(string) error { t.Error("live lock was bypassed"); return nil }); err == nil {
		t.Fatal("second process opened the active database")
	}
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	fixture = openSystemFixture(t, home, true)
	assertSystemData(t, fixture, "before")
	state := decodeSystem[systemBackupResponse](t, fixture.call(t, "GET", backups, nil, 200))
	if state.Pending != nil || state.LastResult == nil || !state.LastResult.Success || len(state.Backups) != 2 {
		t.Fatalf("recovery result = %+v", state)
	}
	var rollback backupSummary
	for _, candidate := range state.Backups {
		if candidate.Kind == "rollback" {
			rollback = candidate
		}
	}
	if rollback.ID == "" {
		t.Fatal("the earlier generation has no rollback archive")
	}
	fixture.call(t, "POST", backups+"/"+rollback.ID+"/rollback", []byte(`{"confirm":true}`), 202)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	fixture = openSystemFixture(t, home, true)
	assertSystemData(t, fixture, "newer")

	dest := t.TempDir()
	migrant := openSystemFixture(t, dest, false)
	migrant.call(t, "POST", backups+"/import", []byte("not a zip"), 400)
	imported := decodeSystem[systemBackupResponse](t, migrant.call(t, "POST", backups+"/import", archive, 201)).Backup
	if imported.Kind != "import" {
		t.Fatalf("import = %+v", imported)
	}
	migrant.call(t, "POST", backups+"/"+imported.ID+"/restore", []byte(`{"confirm":true}`), 202)
	migrant.call(t, "DELETE", backups+"/pending", nil, 200)
	migrant.call(t, "POST", backups+"/"+imported.ID+"/restore", []byte(`{"confirm":true}`), 202)
	if err := migrant.db.Close(); err != nil {
		t.Fatal(err)
	}
	migrant = openSystemFixture(t, dest, true)
	assertSystemData(t, migrant, "before")
	if _, err := os.Stat(filepath.Join(migrant.cfg.Home, "config.local.json")); !os.IsNotExist(err) {
		t.Fatalf("migration copied host credentials (%v)", err)
	}
}

func TestIntegrationSystemRecoveryRejectsDamagedStagedArchiveAndPreservesLiveData(t *testing.T) {
	for _, fault := range []struct {
		title  string
		change func(string) error
	}{
		{"corrupted confirmed archive", func(path string) error { return os.WriteFile(path, []byte("corrupted after staging"), 0600) }},
		{"removed confirmed archive", os.Remove},
	} {
		t.Run(fault.title, func(t *testing.T) {
			home := t.TempDir()
			fixture := openSystemFixture(t, home, false)
			writeSystemData(t, fixture, "old")
			backup := decodeSystem[systemBackupResponse](t, fixture.call(t, "POST", "/api/system/backups", nil, 201)).Backup
			url := "/api/system/backups/" + backup.ID + "/restore"
			fixture.call(t, "POST", url, []byte(`{"confirm":true}`), 202)
			writeSystemData(t, fixture, "new-current")
			if err := fixture.db.Close(); err != nil {
				t.Fatal(err)
			}
			if err := fault.change(filepath.Join(home, "backups", backup.ID+".zip")); err != nil {
				t.Fatal(err)
			}
			fixture = openSystemFixture(t, home, true)
			assertSystemData(t, fixture, "new-current")
			state := decodeSystem[systemBackupResponse](t, fixture.call(t, "GET", "/api/system/backups", nil, 200))
			if state.LastResult == nil || state.LastResult.ID != backup.ID || state.LastResult.Success || state.LastResult.Error == "" ||
				state.Pending != nil || len(state.Backups) > 1 {
				t.Fatalf("did not expose failed recovery without a new rollback: %+v", state)
			}
		})
	}
}

func TestIntegrationSystemModelAndAuditExposeOnlyOperatorProjection(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	modelURL := "/api/settings/model"
	projection := fixture.call(t, "GET", modelURL, nil, 200)
	if bytes.Contains(projection.Body.Bytes(), []byte(fixture.cfg.LLM.APIKey)) || !strings.Contains(projection.Body.String(), "mock-provider") {
		t.Fatal("model projection exposes credentials or loses mode")
	}
	updated := fixture.call(t, "PUT", modelURL, []byte(`{"mode":"real","name":"next-model"}`), 200)
	if !strings.Contains(updated.Body.String(), `"restartRequired":true`) || !strings.Contains(updated.Body.String(), "next-model") {
		t.Fatalf("model response did not expose pending state: %s", updated.Body)
	}
	if selection, err := config.ReadModelSelection(fixture.cfg.Home); err != nil || selection.Name != "next-model" {
		t.Fatalf("model not saved: %+v %v", selection, err)
	}
	fixture.call(t, "PUT", modelURL, []byte(`{"mode":"real","name":"bad model"}`), 400)
	fixture.call(t, "PUT", modelURL, []byte(`{"mode":"mock","name":"test","apiKey":"secret"}`), 400)
	fixture.service.cfg.ModelModeLocked = true
	fixture.service.cfg.ModelNameLocked = true
	locked := decodeSystem[struct{ Model modelState }](t, fixture.call(t, "GET", modelURL, nil, 200)).Model
	if locked.Editable || locked.ModeEditable || locked.NameEditable || locked.Pending != nil || locked.RestartRequired {
		t.Fatalf("saved model settings overrode active deployment defaults: %+v", locked)
	}
	fixture.call(t, "PUT", modelURL, []byte(`{"mode":"real","name":"next-model"}`), 409)
	fixture.service.cfg.ModelModeLocked = false
	fixture.service.cfg.ModelNameLocked = false
	fixture.service.cfg.LLM.APIKey = ""
	fixture.call(t, "PUT", modelURL, []byte(`{"mode":"real","name":"next-model"}`), 400)
	_, err := fixture.service.appendEvent(t.Context(), eventlog.TypeToolCall, map[string]any{
		"tool": "web_fetch", "sessionId": "user-workspace", "risk": "R2", "decision": "deny",
		"args": "credential-not-for-audit", "result": "unsafe input", "url": "https://example.test/?token=do-not-export",
	})
	if err != nil {
		t.Fatal(err)
	}
	response := fixture.call(t, "GET", "/api/system/audit?limit=1", nil, 200)
	if strings.Contains(response.Body.String(), "do-not-export") || strings.Contains(response.Body.String(), "unsafe input") {
		t.Fatalf("audit projection leaks tool secrets: %s", response.Body)
	}
	var page struct {
		Events     []auditEvent `json:"events"`
		NextBefore int64        `json:"nextBefore"`
	}
	page = decodeSystem[struct {
		Events     []auditEvent `json:"events"`
		NextBefore int64        `json:"nextBefore"`
	}](t, response)
	if len(page.Events) != 1 || page.Events[0].Tool != "web_fetch" || page.Events[0].Result != "deny" || page.NextBefore == 0 {
		t.Fatalf("audit page %+v", page)
	}
	_, err = fixture.service.appendEvent(t.Context(), eventlog.TypeToolCall, map[string]any{
		"tool": "web_fetch", "sessionId": strings.Repeat("x", 129), "action": "unexpected secret path",
		"decision": "private token", "risk": "invalid",
	})
	if err != nil {
		t.Fatal(err)
	}
	latest := decodeSystem[struct {
		Events     []auditEvent `json:"events"`
		NextBefore int64        `json:"nextBefore"`
	}](t, fixture.call(t, "GET", "/api/system/audit?limit=1", nil, 200))
	if len(latest.Events) != 1 || latest.Events[0].SessionID != "" || latest.Events[0].Action != "" ||
		latest.Events[0].Result != "" || latest.Events[0].Risk != "" || latest.NextBefore <= page.Events[0].ID {
		t.Fatalf("audit exposed fields outside its public contract: %+v", latest)
	}
	prior := decodeSystem[struct{ Events []auditEvent }](t, fixture.call(t, "GET",
		"/api/system/audit?limit=1&before="+strconv.FormatInt(latest.NextBefore, 10), nil, 200))
	if len(prior.Events) != 1 || prior.Events[0] != page.Events[0] {
		t.Fatalf("pagination did not preserve the real prior decision: %+v", prior.Events)
	}
	fixture.call(t, "GET", "/api/system/audit?before=invalid", nil, 400)
	fixture.call(t, "GET", "/api/system/audit?limit=101", nil, 400)
}

func TestUnitSystemPortableZipContainsByteVerifiedBinaryAndLauncher(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "simo")
	if err := os.WriteFile(binary, []byte("test runtime"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"windows", "darwin", "linux"} {
		t.Run(target, func(t *testing.T) {
			var archive bytes.Buffer
			if err := writePortableZip(t.Context(), &archive, packageInfo{Version: "x1", OS: target, Arch: "amd64"}, binary); err != nil {
				t.Fatal(err)
			}
			reader, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
			if err != nil {
				t.Fatal(err)
			}
			var manifest packageManifest
			sizes := map[string]backupFile{}
			for _, item := range reader.File {
				file, err := item.Open()
				if err != nil {
					t.Fatal(err)
				}
				raw, err := io.ReadAll(file)
				_ = file.Close()
				if err != nil {
					t.Fatal(err)
				}
				if item.Name == "manifest.json" {
					if err := json.Unmarshal(raw, &manifest); err != nil {
						t.Fatal(err)
					}
				} else {
					hash := sha256.Sum256(raw)
					sizes[item.Name] = backupFile{Path: item.Name, Size: int64(len(raw)), SHA256: hex.EncodeToString(hash[:])}
				}
			}
			if len(manifest.Files) != 4 || len(sizes) != 4 || manifest.OS != target {
				t.Fatalf("portable manifest: %+v, archive: %+v", manifest, sizes)
			}
			for _, entry := range manifest.Files {
				if sizes[entry.Path] != entry {
					t.Fatalf("manifest entry %+v doesn't match archive %+v", entry, sizes[entry.Path])
				}
			}
			expected := "start.sh"
			if target == "windows" {
				expected = "start.cmd"
			}
			if sizes[expected].Size == 0 {
				t.Fatal("launcher is absent")
			}
		})
	}
}

func TestUnitSystemArchivePathBoundaries(t *testing.T) {
	for _, name := range []string{"simo.db", "workspace/main/output/report.md", "artifacts/报告.md", "skills/test/SKILL.md"} {
		if !validArchiveName(name) {
			t.Errorf("valid path rejected: %q", name)
		}
	}
	for _, name := range []string{"../simo.db", "workspace/../x", "workspace//x", "/etc/passwd", `workspace/a\b`, "artifacts/CON.md", "skills/dir./x", "artifacts/test.php:stream", "workspace/data/"} {
		if validArchiveName(name) {
			t.Errorf("unsafe path accepted: %q", name)
		}
	}
}

func TestUnitSystemOperatorProtection(t *testing.T) {
	handler := httpserver.ProtectOperator(httpserver.RequireOperator(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), "test-operator-token")
	for _, row := range []struct {
		label, host, peer, origin, authorization string
		want                                     int
	}{
		{"local owner", "localhost:8787", "127.0.0.1:4200", "http://localhost:8787", "", 204},
		{"unowned host", "untrusted.example:8787", "127.0.0.1:4200", "", "", 401},
		{"off-machine no key", "localhost:8787", "192.0.2.9:4200", "", "", 401},
		{"authenticated same operator", "localhost:8787", "192.0.2.9:4200", "", "Bearer test-operator-token", 204},
		{"raw header rejected", "localhost:8787", "192.0.2.9:4200", "", "test-operator-token", 401},
		{"cross-origin", "localhost:8787", "127.0.0.1:4200", "https://other.example", "", 403},
	} {
		t.Run(row.label, func(t *testing.T) {
			request := httptest.NewRequest("POST", "http://"+row.host+"/api/system/settings", nil)
			request.RemoteAddr = row.peer
			request.Header.Set("Origin", row.origin)
			request.Header.Set("Authorization", row.authorization)
			output := httptest.NewRecorder()
			handler.ServeHTTP(output, request)
			if output.Code != row.want {
				t.Fatalf("status = %d instead of %d (%s)", output.Code, row.want, output.Body)
			}
		})
	}
}

func TestUnitSystemRecoveryCopySnapshotHonorsCancellation(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	if err := os.WriteFile(source, []byte("cancelled"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := copySnapshot(ctx, source, filepath.Join(dir, "target")); err == nil {
		t.Fatal("copy unexpectedly succeeded after cancellation")
	}
}

func TestIntegrationSystemOperatorPackagingAndMaintenanceErrors(t *testing.T) {
	f := openSystemFixture(t, t.TempDir(), false)
	info := decodeSystem[map[string]any](t, f.call(t, "GET", "/api/system/info", nil, 200))
	if info["dataDirectory"] != f.cfg.Home || info["databasePath"] != f.cfg.DBPath || info["localOnly"] != true {
		t.Fatalf("runtime projection = %v", info)
	}
	data := decodeSystem[struct {
		Package packageInfo `json:"package"`
	}](t, f.call(t, "GET", "/api/system/package", nil, 200))
	if !data.Package.Available || data.Package.Filename == "" {
		t.Fatalf("native package unavailable: %v", data)
	}
	f.service.mu.Lock()
	for _, endpoint := range []string{"/api/system/backups", "/api/system/backups/import", "/api/system/backups/manual-000000000000000000000000/restore"} {
		f.call(t, "POST", endpoint, []byte(`{"confirm":true}`), 409)
	}
	f.call(t, "DELETE", "/api/system/backups/pending", nil, 409)
	f.call(t, "PUT", "/api/settings/model", []byte(`{"mode":"mock","name":"configured-model"}`), 409)
	f.call(t, "GET", "/api/system/package/download", nil, 409)
	f.service.mu.Unlock()

	missing := "manual-000000000000000000000000"
	f.call(t, "GET", "/api/system/backups/invalid/download", nil, 404)
	f.call(t, "GET", "/api/system/backups/"+missing+"/download", nil, 404)
	f.call(t, "POST", "/api/system/backups/"+missing+"/unknown", []byte(`{"confirm":true}`), 404)
	f.call(t, "POST", "/api/system/backups/"+missing+"/restore", []byte(`{"confirm":true}`), 404)
	f.call(t, "POST", "/api/system/backups/"+missing+"/rollback", []byte(`{"confirm":true}`), 400)
	f.call(t, "POST", "/api/system/backups/import", nil, 400)
	archive := f.call(t, "GET", "/api/system/package/download", nil, 200)
	if archive.Header().Get("Content-Type") != "application/zip" || !strings.Contains(archive.Header().Get("Content-Disposition"), data.Package.Filename) {
		t.Fatal("download did not expose a portable zip")
	}
	if err := os.WriteFile(filepath.Join(backupDir(f.cfg), missing+".zip"), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.call(t, "GET", "/api/system/backups", nil, 200)
	f.call(t, "POST", "/api/system/backups/"+missing+"/restore", []byte(`{"confirm":true}`), 400)
	if err := os.WriteFile(filepath.Join(backupDir(f.cfg), "pending.json"), []byte("invalid JSON"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.call(t, "GET", "/api/system/backups", nil, 500)
	f.call(t, "DELETE", "/api/system/backups/pending", nil, 200)

	if err := os.WriteFile(filepath.Join(f.cfg.Home, config.ModelSelectionFile), []byte("broken setting"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.call(t, "GET", "/api/settings/model", nil, 500)
	f.call(t, "PUT", "/api/settings/model", []byte(`{"mode":"mock","name":"configured-model"} false`), 400)
	f.call(t, "PUT", "/api/settings/model", []byte(`{"mode":"mock","name":"mock-provider"}`), 200)
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	f.call(t, "POST", "/api/system/backups", nil, 500)
	f.call(t, "GET", "/api/system/audit", nil, 500)
}

func TestIntegrationSystemRejectsAValidArchiveFromANewerModuleSchema(t *testing.T) {
	migrate := func(f systemFixture, version int) {
		t.Helper()
		err := f.db.Migrate(t.Context(), "versioned/module", []sqlite.Migration{{
			Version: version, Name: "version fixture", Up: func(context.Context, *sql.Tx) error { return nil },
		}})
		if err != nil {
			t.Fatal(err)
		}
	}
	source := openSystemFixture(t, t.TempDir(), false)
	migrate(source, 1)
	migrate(source, 2)
	target := openSystemFixture(t, t.TempDir(), false)
	migrate(target, 1)
	backup := decodeSystem[systemBackupResponse](t, source.call(t, "POST", "/api/system/backups", nil, 201)).Backup
	archive := source.call(t, "GET", "/api/system/backups/"+backup.ID+"/download", nil, 200).Body.Bytes()
	imported := decodeSystem[systemBackupResponse](t, target.call(t, "POST", "/api/system/backups/import", archive, 201)).Backup
	target.call(t, "POST", "/api/system/backups/"+imported.ID+"/restore", []byte(`{"confirm":true}`), 409)
	state := decodeSystem[systemBackupResponse](t, target.call(t, "GET", "/api/system/backups", nil, 200))
	if state.Pending != nil {
		t.Fatal("an incompatible schema was queued for recovery")
	}
}

func TestUnitSystemRecoveryJournalRestoresOrFinalizesInterruptedFilesystemSwap(t *testing.T) {
	for _, commit := range []bool{false, true} {
		t.Run(map[bool]string{false: "interrupted", true: "committed"}[commit], func(t *testing.T) {
			home := t.TempDir()
			cfg := config.Config{Home: home, DBPath: filepath.Join(home, "simo.db"), WorkspaceDir: filepath.Join(home, "workspace"), ArtifactsDir: filepath.Join(home, "artifacts")}
			backup, err := ensureBackupDir(cfg)
			if err != nil {
				t.Fatal(err)
			}
			r := NewRecovery(cfg)
			items := r.restoreItems(cfg.DBPath)
			state := &recoveryJournal{
				Pending: pendingBackup{Kind: "restore", ID: operationID("manual"), DB: cfg.DBPath},
				Token:   operationID("manual"), Committed: commit,
				Existing: []bool{true, true, false, false, true, false, false},
			}
			for i, item := range items {
				prior := item.privatePath(state.Token, "old")
				stage := item.privatePath(state.Token, "new")
				if i == 0 {
					if err := os.WriteFile(prior, []byte("old database"), 0o600); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(item.target, []byte("new database"), 0o600); err != nil {
						t.Fatal(err)
					}
				} else if i == 1 {
					if err := os.WriteFile(prior, []byte("old WAL"), 0o600); err != nil {
						t.Fatal(err)
					}
				} else if i == 4 {
					if err := os.MkdirAll(item.target, 0o700); err != nil {
						t.Fatal(err)
					}
				} else if i == 5 {
					if err := os.MkdirAll(item.target, 0o700); err != nil {
						t.Fatal(err)
					}
				} else if i == 6 {
					if err := os.MkdirAll(stage, 0o700); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := writeLocalJSON(filepath.Join(backup, "recovery.json"), state); err != nil {
				t.Fatal(err)
			}
			if err := r.Apply(t.Context(), cfg.DBPath); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(cfg.DBPath)
			expected := "old database"
			if commit {
				expected = "new database"
			}
			if err != nil || string(raw) != expected || r.result == nil || r.result.Success != commit {
				t.Fatalf("journal cleanup produced %q, %v, %+v", raw, err, r.result)
			}
			if _, err := os.Stat(filepath.Join(backup, "recovery.json")); !os.IsNotExist(err) {
				t.Fatalf("journal was not removed: %v", err)
			}
		})
	}
}

func TestUnitSystemBackupManifestRejectsCorruptedZipEntries(t *testing.T) {
	real := openSystemFixture(t, t.TempDir(), false)
	path := filepath.Join(t.TempDir(), "real-image.db")
	if err := real.db.Snapshot(t.Context(), path, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	kind := hex.EncodeToString(digest[:])
	for _, row := range []struct {
		test, entry, declared, checksum string
	}{
		{"bad path", "workspace/../x", "workspace/../x", kind},
		{"name not in manifest", "workspace/extra", "simo.db", kind},
		{"invalid digest", "simo.db", "simo.db", "wont-parse"},
		{"wrong digest", "simo.db", "simo.db", strings.Repeat("0", 64)},
		{"missing sqlite", "workspace/text", "workspace/text", kind},
	} {
		t.Run(row.test, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "archive.zip")
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			arch := zip.NewWriter(file)
			entry, err := arch.Create(row.entry)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := entry.Write(data); err != nil {
				t.Fatal(err)
			}
			manifest, err := arch.Create("manifest.json")
			if err != nil {
				t.Fatal(err)
			}
			m := backupManifest{Format: backupFormat, CreatedAt: 1, Version: "fixture",
				Files: []backupFile{{Path: row.declared, Size: int64(len(data)), SHA256: row.checksum}}}
			if err := json.NewEncoder(manifest).Encode(m); err != nil {
				t.Fatal(err)
			}
			if err := arch.Close(); err != nil {
				t.Fatal(err)
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := verifyBackup(t.Context(), path, t.TempDir()); err == nil {
				t.Fatal("corrupt package must not verify")
			}
		})
	}
}

func TestIntegrationSystemFailedStartupRevertsPreparedImageBeforeUnlock(t *testing.T) {
	home := t.TempDir()
	site := openSystemFixture(t, home, false)
	writeSystemData(t, site, "candidate")
	b := decodeSystem[systemBackupResponse](t, site.call(t, "POST", "/api/system/backups", nil, 201)).Backup
	writeSystemData(t, site, "safe-current")
	site.call(t, "POST", "/api/system/backups/"+b.ID+"/restore", []byte(`{"confirm":true}`), 202)
	if err := site.db.Close(); err != nil {
		t.Fatal(err)
	}
	recovery := NewRecovery(site.cfg)
	image, err := sqlite.OpenWithMaintenance(site.cfg.DBPath, func(path string) error {
		return recovery.Prepare(t.Context(), path)
	}, recovery.RollbackUncommitted)
	if err != nil {
		t.Fatal(err)
	}
	var candidate string
	if err := image.QueryRow(t.Context(), "SELECT body FROM notes").Scan(&candidate); err != nil || candidate != "candidate" {
		t.Fatalf("the private startup image was not installed: %q %v", candidate, err)
	}
	if err := image.Close(); err != nil {
		t.Fatal(err)
	}
	site = openSystemFixture(t, home, true)
	assertSystemData(t, site, "safe-current")
	state := decodeSystem[systemBackupResponse](t, site.call(t, "GET", "/api/system/backups", nil, 200))
	if state.LastResult == nil || state.LastResult.Success || state.Pending != nil {
		t.Fatalf("failed startup was not recorded: %+v", state)
	}
}

func TestIntegrationSystemRuntimeLogIsBoundedAndRedactsConfiguredSecrets(t *testing.T) {
	f := openSystemFixture(t, t.TempDir(), false)
	registry := NewRuntimeLogs("fixture-only-secret")
	f.service.SetRuntimeLogs(registry)
	logger := registry.Attach(slog.New(slog.NewTextHandler(io.Discard, nil))).With("module", "fixture").WithGroup("request")
	for i := 0; i <= retainedRuntimeLogs; i++ {
		logger.Info("request fixture-only-secret", "method", "GET", "path", "/api/private", "status", 202, "secret", "unsafe-value")
	}
	page := decodeSystem[struct {
		Entries    []runtimeLogEntry `json:"entries"`
		NextBefore int64             `json:"nextBefore"`
	}](t, f.call(t, "GET", "/api/system/logs?limit=1", nil, 200))
	if len(page.Entries) != 1 || page.Entries[0].ID != retainedRuntimeLogs+1 ||
		page.Entries[0].Status != 202 || page.Entries[0].Message != "request [redacted]" || page.NextBefore == 0 {
		t.Fatalf("runtime log projection lost data or credentials: %+v", page)
	}
	oldest := f.call(t, "GET", "/api/system/logs?before=2", nil, 200)
	if !strings.Contains(oldest.Body.String(), `"entries":[]`) {
		t.Fatalf("log retention failed: %s", oldest.Body)
	}
	f.call(t, "GET", "/api/system/logs?limit=0", nil, 400)
	f.call(t, "GET", "/api/system/logs?before=NaN", nil, 400)
}

func TestIntegrationSystemMaintenanceRefusesUnreadableStorageAndOversizedImports(t *testing.T) {
	f := openSystemFixture(t, t.TempDir(), false)
	root := backupDir(f.cfg)
	if err := os.WriteFile(root, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	backup := "/api/system/backups"
	id := "manual-000000000000000000000000"
	f.call(t, "GET", backup, nil, 500)
	f.call(t, "POST", backup, nil, 500)
	f.call(t, "POST", backup+"/import", []byte("malformed"), 500)
	f.call(t, "POST", backup+"/"+id+"/restore", []byte(`{"confirm":true}`), 500)
	f.call(t, "GET", backup+"/"+id+"/download", nil, 500)
	f.call(t, "DELETE", backup+"/pending", nil, 500)
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("POST", "http://127.0.0.1:8787"+backup+"/import", http.NoBody)
	request.RemoteAddr = "127.0.0.1:3100"
	request.ContentLength = maxBackupBytes + maxManifest + 1
	output := httptest.NewRecorder()
	f.mux.ServeHTTP(output, request)
	if output.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized import accepted or read: %d", output.Code)
	}
	bodyPath := filepath.Join(f.cfg.Home, config.ModelSelectionFile)
	if err := os.Mkdir(bodyPath, 0o700); err != nil {
		t.Fatal(err)
	}
	f.call(t, "GET", "/api/settings/model", nil, 500)
	f.call(t, "PUT", "/api/settings/model", []byte(`{"mode":"mock","name":"configured-model"}`), 500)
	if info, err := os.Stat(bodyPath); err != nil || !info.IsDir() {
		t.Fatalf("rejected settings mutation replaced file path: %v %v", info, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	request = httptest.NewRequestWithContext(ctx, "POST", "http://127.0.0.1:8787"+backup, http.NoBody)
	request.RemoteAddr = "127.0.0.1:3100"
	output = httptest.NewRecorder()
	f.mux.ServeHTTP(output, request)
	if output.Code != http.StatusInternalServerError {
		t.Fatalf("cancelled backup request claimed success: %d", output.Code)
	}
	list := decodeSystem[systemBackupResponse](t, f.call(t, "GET", backup, nil, 200))
	if len(list.Backups) != 0 {
		t.Fatalf("failed attempts produced a published backup: %+v", list)
	}
}

func TestIntegrationSystemCannotScheduleTwoDifferentRecoveryRequests(t *testing.T) {
	f := openSystemFixture(t, t.TempDir(), false)
	first := decodeSystem[systemBackupResponse](t, f.call(t, "POST", "/api/system/backups", nil, 201)).Backup
	second := decodeSystem[systemBackupResponse](t, f.call(t, "POST", "/api/system/backups", nil, 201)).Backup
	confirm := []byte(`{"confirm":true}`)
	f.call(t, "POST", "/api/system/backups/"+first.ID+"/restore", confirm, 202)
	f.call(t, "POST", "/api/system/backups/"+second.ID+"/restore", confirm, 409)
	view := decodeSystem[systemBackupResponse](t, f.call(t, "GET", "/api/system/backups", nil, 200))
	if view.Pending == nil || view.Pending.ID != first.ID {
		t.Fatalf("second request replaced active recovery: %+v", view)
	}
	f.call(t, "DELETE", "/api/system/backups/pending", nil, 200)
	f.call(t, "POST", "/api/system/backups/"+second.ID+"/restore", confirm, 202)
}

type failedImportReader struct{}

func (failedImportReader) Read([]byte) (int, error) {
	return 0, io.ErrUnexpectedEOF
}

func TestIntegrationSystemAbortedImportAndUnsafeDatabaseLayoutLeaveCurrentData(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "protected current")
	base := "/api/system/backups"
	request := httptest.NewRequest("POST", "http://127.0.0.1:8787"+base+"/import", failedImportReader{})
	request.RemoteAddr = "127.0.0.1:3100"
	response := httptest.NewRecorder()
	fixture.mux.ServeHTTP(response, request)
	if response.Code != 500 {
		t.Fatalf("aborted import was reported as available: %d %s", response.Code, response.Body)
	}
	created := decodeSystem[systemBackupResponse](t, fixture.call(t, "POST", base, nil, 201)).Backup
	fixture.service.cfg.DBPath = filepath.Join(fixture.cfg.WorkspaceDir, "nested.db")
	fixture.call(t, "POST", base, nil, 500)
	fixture.call(t, "POST", base+"/"+created.ID+"/restore", []byte(`{"confirm":true}`), 409)
	set := decodeSystem[systemBackupResponse](t, fixture.call(t, "GET", base, nil, 200))
	if len(set.Backups) != 1 || set.Pending != nil {
		t.Fatalf("failed maintenance mutated shared settings: %+v", set)
	}
	assertSystemData(t, fixture, "protected current")
}

func TestIntegrationSystemRefusesDatabaseLeasedThroughAnAliasOfTheWorkspace(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "unaltered lease and working data")
	const route = "/api/system/backups"
	backup := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, http.StatusCreated)).Backup
	alias := filepath.Join(fixture.cfg.Home, "workspace-alias")
	if runtime.GOOS == "windows" {
		if output, err := exec.Command("cmd", "/c", "mklink", "/J", alias, fixture.cfg.WorkspaceDir).CombinedOutput(); err != nil {
			t.Fatalf("workspace junction: %v: %s", err, output)
		}
	} else if err := os.Symlink(fixture.cfg.WorkspaceDir, alias); err != nil {
		t.Fatal(err)
	}
	fixture.service.cfg.DBPath = filepath.Join(alias, "nested.db")
	failedBackup := fixture.call(t, http.MethodPost, route, nil, http.StatusInternalServerError)
	if !strings.Contains(failedBackup.Body.String(), "数据库必须位于工作区") {
		t.Fatalf("backup did not identify the physical overlap: %s", failedBackup.Body)
	}
	failedRestore := fixture.call(t, http.MethodPost, route+"/"+backup.ID+"/restore", []byte(`{"confirm":true}`), http.StatusConflict)
	if !strings.Contains(failedRestore.Body.String(), `"code":"backup_layout_incompatible"`) {
		t.Fatalf("recovery did not identify the unsafe physical layout: %s", failedRestore.Body)
	}
	inventory := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, http.StatusOK))
	if len(inventory.Backups) != 1 || inventory.Pending != nil {
		t.Fatalf("unsafe operation modified the backup collection: %+v", inventory)
	}
	assertSystemData(t, fixture, "unaltered lease and working data")
}

func TestIntegrationSystemLeasedRecoveryRejectsForeignAndInvalidJournalState(t *testing.T) {
	for _, row := range []struct {
		label string
		issue string
		write func(string, config.Config) error
	}{
		{"malformed pending state", "invalid character", func(dir string, _ config.Config) error {
			return os.WriteFile(filepath.Join(dir, "pending.json"), []byte("broken"), 0o600)
		}},
		{"different database", "属于其他数据库", func(dir string, cfg config.Config) error {
			return writeLocalJSON(filepath.Join(dir, "pending.json"), pendingBackup{ID: operationID("manual"), Kind: "restore", DB: cfg.DBPath + ".other"})
		}},
		{"invalid intent", "类型无效", func(dir string, cfg config.Config) error {
			return writeLocalJSON(filepath.Join(dir, "pending.json"), pendingBackup{ID: operationID("manual"), Kind: "unknown", DB: cfg.DBPath})
		}},
		{"malformed journal", "invalid character", func(dir string, _ config.Config) error {
			return os.WriteFile(filepath.Join(dir, "recovery.json"), []byte("broken"), 0o600)
		}},
		{"unknown transaction", "恢复日志与当前数据目录不匹配", func(dir string, cfg config.Config) error {
			return writeLocalJSON(filepath.Join(dir, "recovery.json"), recoveryJournal{
				Pending: pendingBackup{ID: operationID("manual"), Kind: "restore", DB: cfg.DBPath}, Token: "invalid",
			})
		}},
	} {
		t.Run(row.label, func(t *testing.T) {
			f := openSystemFixture(t, t.TempDir(), false)
			writeSystemData(t, f, "do not overwrite")
			dir, err := ensureBackupDir(f.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := row.write(dir, f.cfg); err != nil {
				t.Fatal(err)
			}
			if err := f.db.Close(); err != nil {
				t.Fatal(err)
			}
			_, err = sqlite.OpenAfterLock(f.cfg.DBPath, func(path string) error {
				return NewRecovery(f.cfg).Apply(t.Context(), path)
			})
			if err == nil || !strings.Contains(err.Error(), row.issue) {
				t.Fatalf("invalid state was silently accepted: %v", err)
			}
			// An operator can inspect the original data after clearing invalid state.
			original := openSystemFixture(t, f.cfg.Home, false)
			assertSystemData(t, original, "do not overwrite")
		})
	}
}

func TestIntegrationSystemOperatorAuthenticationWorksThroughRealHTTP(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	server := httptest.NewServer(httpserver.ProtectOperator(fixture.mux, "integration-operator-key"))
	defer server.Close()
	client := server.Client()
	send := func(host, origin, user, password, bearer, fetchSite string, code int) {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), "GET", server.URL+"/api/system/info", nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Host = host
		request.Header.Set("Origin", origin)
		request.Header.Set("Sec-Fetch-Site", fetchSite)
		if user != "" {
			request.SetBasicAuth(user, password)
		}
		if bearer != "" {
			request.Header.Set("Authorization", "Bearer "+bearer)
		}
		result, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer result.Body.Close()
		data, err := io.ReadAll(result.Body)
		if err != nil || result.StatusCode != code || bytes.Contains(data, []byte("integration-operator-key")) {
			t.Fatalf("operator boundary: status=%d, response=%s, err=%v", result.StatusCode, data, err)
		}
		if code == 401 && !strings.Contains(result.Header.Get("WWW-Authenticate"), "Basic realm") {
			t.Fatal("server did not emit the native operator authentication prompt")
		}
	}
	send("remote.fixture.test", "", "", "", "", "", 401)
	send("remote.fixture.test", "", "simo", "wrong", "", "", 401)
	send("remote.fixture.test", "", "simo", "integration-operator-key", "", "", 200)
	send("remote.fixture.test", "", "", "", "integration-operator-key", "", 200)
	send("remote.fixture.test", "https://untrusted.fixture.test", "simo", "integration-operator-key", "", "", 403)
	send("localhost", "", "", "", "", "cross-site", 403)
	send("localhost", "http://localhost", "", "", "", "same-origin", 200)
}

func TestIntegrationSystemImportRejectsMalformedArchiveWithoutPublishingFiles(t *testing.T) {
	f := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, f, "safe local")
	database := filepath.Join(t.TempDir(), "safe-image.db")
	if err := f.db.Snapshot(t.Context(), database, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(database)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(image)
	hash := hex.EncodeToString(digest[:])
	valid := backupFile{Path: "simo.db", Size: int64(len(image)), SHA256: hash}
	broken := []byte("not a SQLite database")
	brokenDigest := sha256.Sum256(broken)
	for _, item := range []struct {
		name           string
		presentFile    string
		fileMode       os.FileMode
		manifest       []backupFile
		writeManifest  bool
		manifestFormat int
		content        []byte
	}{
		{"empty archive", "", 0o600, nil, false, backupFormat, nil},
		{"missing manifest", "simo.db", 0o600, nil, false, backupFormat, image},
		{"incompatible manifest", "simo.db", 0o600, []backupFile{valid}, true, 100, image},
		{"checksum mismatch", "simo.db", 0o600, []backupFile{{Path: "simo.db", Size: int64(len(image)), SHA256: strings.Repeat("a", 64)}}, true, backupFormat, image},
		{"unlisted file", "workspace/document.txt", 0o600, []backupFile{valid}, true, backupFormat, image},
		{"link masquerading as database", "simo.db", os.ModeSymlink | 0o777, []backupFile{valid}, true, backupFormat, image},
		{"parent traversal", "workspace/../outside", 0o600, []backupFile{{Path: "workspace/../outside", Size: int64(len(image)), SHA256: hash}}, true, backupFormat, image},
		{"reserved Windows name", "workspace/CON.txt", 0o600, []backupFile{{Path: "workspace/CON.txt", Size: int64(len(image)), SHA256: hash}}, true, backupFormat, image},
		{"archive file length differs", "simo.db", 0o600, []backupFile{valid}, true, backupFormat, image[:64]},
		{"archive has no database", "workspace/some.txt", 0o600, []backupFile{{Path: "workspace/some.txt", Size: int64(len(image)), SHA256: hash}}, true, backupFormat, image},
		{"valid zip with unusable database", "simo.db", 0o600, []backupFile{{
			Path: "simo.db", Size: int64(len(broken)), SHA256: hex.EncodeToString(brokenDigest[:]),
		}}, true, backupFormat, broken},
	} {
		t.Run(item.name, func(t *testing.T) {
			var zipBytes bytes.Buffer
			writer := zip.NewWriter(&zipBytes)
			if item.presentFile != "" {
				header := &zip.FileHeader{Name: item.presentFile}
				header.SetMode(item.fileMode)
				file, err := writer.CreateHeader(header)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := file.Write(item.content); err != nil {
					t.Fatal(err)
				}
			}
			if item.writeManifest {
				entry, err := writer.Create("manifest.json")
				if err != nil {
					t.Fatal(err)
				}
				value := backupManifest{Format: item.manifestFormat, CreatedAt: 1, Version: "fixture", Files: item.manifest}
				if err := json.NewEncoder(entry).Encode(value); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			f.call(t, "POST", "/api/system/backups/import", zipBytes.Bytes(), 400)
			state := decodeSystem[systemBackupResponse](t, f.call(t, "GET", "/api/system/backups", nil, 200))
			if len(state.Backups) != 0 || state.Pending != nil {
				t.Fatalf("invalid archive altered recovery state: %+v", state)
			}
			assertSystemData(t, f, "safe local")
		})
	}
}

func TestIntegrationSystemBackupRetainsOnlyCompleteOutputsAcrossWorkspaceReadFailures(t *testing.T) {
	f := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, f, "current")
	base := "/api/system/backups"
	b := decodeSystem[systemBackupResponse](t, f.call(t, "POST", base, nil, 201)).Backup
	broken := filepath.Join(f.cfg.Home, "non-directory")
	if err := os.WriteFile(broken, []byte("unreadable storage"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.service.cfg.WorkspaceDir = broken
	f.call(t, "POST", base, nil, 500)
	list := decodeSystem[systemBackupResponse](t, f.call(t, "GET", base, nil, 200))
	if len(list.Backups) != 1 || list.Backups[0].ID != b.ID {
		t.Fatalf("failed backup left a new archive: %+v", list)
	}
	f.service.cfg.WorkspaceDir = f.cfg.WorkspaceDir
	f.call(t, "GET", base+"/"+b.ID+"/download", nil, 200)
	visited, err := os.ReadDir(backupDir(f.cfg))
	if err != nil || len(visited) != 1 {
		t.Fatalf("failed backup left intermediate files: %+v %v", visited, err)
	}
	assertSystemData(t, f, "current")
}

func TestIntegrationSystemBackupLeasePreventsCompetingOperationsBeforePublication(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "published only after snapshot")
	original := fixture.service.backupSnapshot
	started := make(chan struct{})
	release, cancel := context.WithCancel(t.Context())
	defer cancel()
	fixture.service.backupSnapshot = func(ctx context.Context, path string, consume func() error) error {
		close(started)
		<-release.Done()
		return original(ctx, path, consume)
	}
	const route = "/api/system/backups"
	const missing = "manual-0123456789abcdef01234567"
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787"+route, nil)
	request.RemoteAddr = "127.0.0.1:9329"
	out := httptest.NewRecorder()
	complete := make(chan struct{})
	go func() {
		defer close(complete)
		fixture.mux.ServeHTTP(out, request)
	}()
	select {
	case <-started:
	case <-complete:
		t.Fatalf("backup stopped before taking its SQLite image: %d %s", out.Code, out.Body)
	case <-time.After(5 * time.Second):
		t.Fatal("backup did not reach its snapshot operation")
	}
	for _, attempt := range []struct{ method, endpoint, body string }{
		{http.MethodPost, route, ""},
		{http.MethodPost, route + "/import", ""},
		{http.MethodPost, route + "/" + missing + "/restore", `{"confirm":true}`},
		{http.MethodDelete, route + "/pending", ""},
	} {
		conflict := fixture.call(t, attempt.method, attempt.endpoint, []byte(attempt.body), http.StatusConflict)
		if !strings.Contains(conflict.Body.String(), `"code":"backup_busy"`) {
			t.Fatalf("competing operation received the wrong conflict: %s", conflict.Body)
		}
	}
	if list := fixture.call(t, http.MethodGet, route, nil, http.StatusOK); !strings.Contains(list.Body.String(), `"backups":[]`) {
		t.Fatalf("an unfinished snapshot appeared in the operator inventory: %s", list.Body)
	}
	cancel()
	select {
	case <-complete:
	case <-time.After(5 * time.Second):
		t.Fatal("released SQLite snapshot did not publish")
	}
	if out.Code != http.StatusCreated {
		t.Fatalf("backup failed after releasing its operation: %d %s", out.Code, out.Body)
	}
	backup := decodeSystem[struct{ Backup backupSummary }](t, out).Backup
	fixture.call(t, http.MethodGet, route+"/"+backup.ID+"/download", nil, http.StatusOK)
	assertSystemData(t, fixture, "published only after snapshot")
}

func TestIntegrationSystemInventoryReportsDamagedArchivesAndAllowsExplicitCancellation(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "original operations receipt")
	const route = "/api/system/backups"
	created := fixture.call(t, http.MethodPost, route, nil, http.StatusCreated)
	backup := decodeSystem[struct{ Backup backupSummary }](t, created).Backup
	dir := backupDir(fixture.cfg)
	const damaged = "manual-0123456789abcdef01234567"
	if err := os.Mkdir(filepath.Join(dir, damaged+".zip"), 0o700); err != nil {
		t.Fatal(err)
	}
	listing := decodeSystem[struct{ Backups []backupSummary }](t, fixture.call(t, http.MethodGet, route, nil, http.StatusOK))
	if len(listing.Backups) != 2 || listing.Backups[0].ID != backup.ID || listing.Backups[1].ID != damaged ||
		listing.Backups[1].Available || listing.Backups[1].Reason == "" {
		t.Fatalf("operator lost the working backup or was not warned of the damaged one: %+v", listing.Backups)
	}
	fixture.call(t, http.MethodGet, route+"/"+damaged+"/download", nil, http.StatusNotFound)
	fixture.call(t, http.MethodPost, route+"/"+damaged+"/restore", []byte(`{"confirm":true}`), http.StatusNotFound)
	pending := filepath.Join(dir, "pending.json")
	if err := os.WriteFile(pending, []byte(`{"id":`), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture.call(t, http.MethodGet, route, nil, http.StatusInternalServerError)
	fixture.call(t, http.MethodPost, route+"/"+backup.ID+"/restore", []byte(`{"confirm":true}`), http.StatusInternalServerError)
	fixture.call(t, http.MethodDelete, route+"/pending", nil, http.StatusOK)
	fixture.call(t, http.MethodGet, route, nil, http.StatusOK)
	fixture.call(t, http.MethodPost, route+"/"+backup.ID+"/restore", []byte(`{"confirm":true}`), http.StatusAccepted)
	assertSystemData(t, fixture, "original operations receipt")
}
