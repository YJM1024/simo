package system

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/platform/config"
	"simo/internal/platform/sqlite"
)

func TestUnitP8BackupMetadataAndLayoutRejectInvalidInputs(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{Home: home, DBPath: filepath.Join(home, "simo.db"), WorkspaceDir: filepath.Join(home, "workspace"), ArtifactsDir: filepath.Join(home, "artifacts")}
	if err := checkBackupLayout(cfg); err != nil {
		t.Fatalf("safe layout rejected: %v", err)
	}
	cfg.DBPath = filepath.Join(cfg.WorkspaceDir, "simo.db")
	if err := checkBackupLayout(cfg); err == nil || !strings.Contains(err.Error(), "之外") {
		t.Fatalf("database nested in workspace must be rejected: %v", err)
	}

	file := filepath.Join(home, "backups")
	if err := os.WriteFile(file, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureBackupDir(config.Config{Home: home}); err == nil {
		t.Fatal("backup directory file was accepted")
	}
	if _, err := archiveMetadata(home, "../manual-aaaaaaaaaaaaaaaaaaaaaaaa"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid archive id error = %v", err)
	}
}

func TestUnitP8ArchiveWriterRejectsMissingAndNonRegularSources(t *testing.T) {
	home := t.TempDir()
	missing := filepath.Join(home, "missing.db")
	if _, err := writeBackup(context.Background(), filepath.Join(home, "missing.zip"), missing, nil); err == nil {
		t.Fatal("missing database source unexpectedly backed up")
	}

	source := filepath.Join(home, "source.db")
	if err := os.WriteFile(source, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(source, link); err != nil {
		t.Fatal(err)
	}
	err := func() error {
		_, err := writeBackup(context.Background(), filepath.Join(home, "symlink.zip"), source, []archiveRoot{{name: "workspace", path: link}})
		return err
	}()
	if err == nil || !strings.Contains(err.Error(), "普通目录") {
		t.Fatalf("symlink root error = %v", err)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := writeBackup(cancelled, filepath.Join(home, "cancelled.zip"), source, nil); err == nil {
		t.Fatal("cancelled archive build unexpectedly succeeded")
	}
}

func TestUnitP8ReadLocalJSONDistinguishesMissingMalformedAndValid(t *testing.T) {
	missing, err := readLocalJSON[recoveryJournal](filepath.Join(t.TempDir(), "missing.json"))
	if err != nil || missing != nil {
		t.Fatalf("missing JSON = %+v, %v", missing, err)
	}
	file := filepath.Join(t.TempDir(), "journal.json")
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readLocalJSON[recoveryJournal](file); err == nil {
		t.Fatal("malformed recovery JSON accepted")
	}
	body, _ := json.Marshal(recoveryJournal{Token: "manual-aaaaaaaaaaaaaaaaaaaaaaaa"})
	if err := os.WriteFile(file, body, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readLocalJSON[recoveryJournal](file)
	if err != nil || got == nil || got.Token != "manual-aaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("valid journal = %+v, %v", got, err)
	}
}

func TestUnitP8RecoveryRejectsMalformedAndMismatchedJournal(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{Home: home, DBPath: filepath.Join(home, "simo.db"), WorkspaceDir: filepath.Join(home, "workspace"), ArtifactsDir: filepath.Join(home, "artifacts")}
	if err := os.MkdirAll(backupDir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(backupDir(cfg), "recovery.json")
	if err := os.WriteFile(journalPath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := NewRecovery(cfg).Apply(context.Background(), cfg.DBPath); err == nil {
		t.Fatal("malformed journal accepted")
	}
	journal := recoveryJournal{Pending: pendingBackup{DB: filepath.Join(home, "another.db")}, Token: "bad", Existing: []bool{true}}
	body, _ := json.Marshal(journal)
	if err := os.WriteFile(journalPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := NewRecovery(cfg).Apply(context.Background(), cfg.DBPath); err == nil || !strings.Contains(err.Error(), "不匹配") {
		t.Fatalf("mismatched journal error = %v", err)
	}
}

func TestUnitP8PortableManifestEncodingRejectsCanceledContext(t *testing.T) {
	var output bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	info := packageInfo{Version: "1.0.0", OS: "linux", Arch: "amd64"}
	if err := writePortableZip(ctx, &output, info, os.Args[0]); err == nil {
		t.Fatal("cancelled portable packaging unexpectedly succeeded")
	}
	if output.Len() == 0 {
		t.Fatal("packaging should write enough to expose cancellation handling")
	}
	reader, err := zip.NewReader(bytes.NewReader(output.Bytes()), int64(output.Len()))
	if err == nil && len(reader.File) == 0 {
		t.Fatal("partial ZIP must not be empty")
	}
}

func TestUnitP8RecoveryMissingDirectoryAndMalformedPendingAreSafe(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{Home: home, DBPath: filepath.Join(home, "simo.db"), WorkspaceDir: filepath.Join(home, "workspace"), ArtifactsDir: filepath.Join(home, "artifacts")}
	recovery := NewRecovery(cfg)
	if err := recovery.Prepare(context.Background(), cfg.DBPath); err != nil {
		t.Fatalf("missing backup directory should be a no-op: %v", err)
	}
	if err := os.WriteFile(backupDir(cfg), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recovery.Prepare(context.Background(), cfg.DBPath); err == nil {
		t.Fatal("non-directory recovery path accepted")
	}
	if err := os.Remove(backupDir(cfg)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(backupDir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupDir(cfg), "pending.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recovery.Prepare(context.Background(), cfg.DBPath); err == nil {
		t.Fatal("malformed staged request accepted")
	}
	if err := os.Remove(filepath.Join(backupDir(cfg), "pending.json")); err != nil {
		t.Fatal(err)
	}
	if err := writeLocalJSON(filepath.Join(backupDir(cfg), "pending.json"), pendingBackup{ID: "manual-aaaaaaaaaaaaaaaaaaaaaaaa", Kind: "unexpected", DB: cfg.DBPath}); err != nil {
		t.Fatal(err)
	}
	if err := recovery.Prepare(context.Background(), cfg.DBPath); err == nil {
		t.Fatal("unsupported recovery operation accepted")
	}
	if err := writeLocalJSON(filepath.Join(backupDir(cfg), "pending.json"), pendingBackup{ID: "manual-aaaaaaaaaaaaaaaaaaaaaaaa", Kind: "restore", DB: cfg.DBPath}); err != nil {
		t.Fatal(err)
	}
	if err := recovery.Prepare(context.Background(), cfg.DBPath); err != nil {
		t.Fatalf("missing archive must be recorded as failed recovery: %v", err)
	}
	var result recoveryResult
	if err := json.Unmarshal(mustRead(t, filepath.Join(backupDir(cfg), "last-result.json")), &result); err != nil {
		t.Fatal(err)
	}
	if result.Success || result.ID != "manual-aaaaaaaaaaaaaaaaaaaaaaaa" || result.Error != "备份文件不存在" {
		t.Fatalf("missing archive result=%+v", result)
	}
	if _, err := os.Stat(filepath.Join(backupDir(cfg), "pending.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed pending request not cleared: %v", err)
	}
}

func TestUnitP8RecoveryCommitKeepsJournalWhenAtomicCommitWriteFails(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "backups")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "recovery.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := NewRecovery(config.Config{Home: home})
	r.active = &activeRecovery{dir: dir, items: nil, journal: &recoveryJournal{Pending: pendingBackup{ID: "manual-aaaaaaaaaaaaaaaaaaaaaaaa", Kind: "restore"}, Token: "manual-bbbbbbbbbbbbbbbbbbbbbbbb"}}
	if err := r.Commit(); err == nil {
		t.Fatal("atomic journal replacement onto a directory unexpectedly succeeded")
	}
	if r.active == nil {
		t.Fatal("failed commit forgot the active recovery transaction")
	}
	info, err := os.Stat(filepath.Join(dir, "recovery.json"))
	if err != nil || !info.IsDir() {
		t.Fatalf("commit failure damaged prior journal path: %v %v", info, err)
	}
}

func TestIntegrationP8RecoveryPrepareRollbackKeepsPreRestoreData(t *testing.T) {
	home := t.TempDir()
	f := openSystemFixture(t, home, false)
	writeSystemData(t, f, "before-restore")
	dir, err := ensureBackupDir(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := makeBackup(t.Context(), f.cfg, dir, "manual", func(image string, consume func() error) error {
		if err := sqlite.SnapshotLocked(t.Context(), f.cfg.DBPath, image); err != nil {
			return err
		}
		return consume()
	})
	if err != nil {
		t.Fatal(err)
	}
	writeSystemData(t, f, "keep-original")
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	pending := pendingBackup{ID: backup.ID, Kind: "restore", DB: f.cfg.DBPath}
	if err := writeLocalJSON(filepath.Join(dir, "pending.json"), pending); err != nil {
		t.Fatal(err)
	}
	recovery := NewRecovery(f.cfg)
	if err := recovery.Prepare(t.Context(), f.cfg.DBPath); err != nil {
		t.Fatalf("prepare recovery: %v", err)
	}
	installed, err := os.ReadFile(filepath.Join(f.cfg.WorkspaceDir, "value.txt"))
	if err != nil || string(installed) != "before-restore" {
		t.Fatalf("candidate not installed: %q %v", installed, err)
	}
	if err := recovery.RollbackUncommitted(); err != nil {
		t.Fatalf("rollback failed startup candidate: %v", err)
	}
	for _, root := range []string{f.cfg.WorkspaceDir, f.cfg.ArtifactsDir} {
		body, err := os.ReadFile(filepath.Join(root, "value.txt"))
		if err != nil || string(body) != "keep-original" {
			t.Fatalf("original %s not restored: %q %v", root, body, err)
		}
	}
	var result recoveryResult
	if err := json.Unmarshal(mustRead(t, filepath.Join(dir, "last-result.json")), &result); err != nil {
		t.Fatal(err)
	}
	if result.Success || !strings.Contains(result.Error, "未能启动") {
		t.Fatalf("failed startup result = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending intent not cleared: %v", err)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestUnitP8BackupHandlerUsesInjectedSnapshotAndPublishesOnlySuccessfulArchive(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{Home: home, DBPath: filepath.Join(home, "simo.db"), WorkspaceDir: filepath.Join(home, "workspace"), ArtifactsDir: filepath.Join(home, "artifacts")}
	for _, dir := range []string{cfg.WorkspaceDir, cfg.ArtifactsDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	events := 0
	s := &Service{cfg: cfg, backupSnapshot: func(ctx context.Context, image string, consume func() error) error {
		if err := os.WriteFile(image, []byte("minimal snapshot"), 0o600); err != nil {
			return err
		}
		return consume()
	}, appendEvent: func(_ context.Context, kind string, _ any) (eventlog.Event, error) {
		if kind == eventlog.TypeBackupCreated {
			events++
		}
		return eventlog.Event{}, nil
	}}
	call := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "http://127.0.0.1/api/system/backups", nil)
		req.RemoteAddr = "127.0.0.1:9876"
		out := httptest.NewRecorder()
		s.createBackup(out, req)
		return out
	}
	out := call()
	if out.Code != http.StatusCreated {
		t.Fatalf("create backup status=%d body=%s", out.Code, out.Body.String())
	}
	var response systemBackupResponse
	if err := json.Unmarshal(out.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Backup.ID == "" || !response.Backup.Available || response.Backup.Size == 0 || events != 1 {
		t.Fatalf("created response=%+v events=%d", response.Backup, events)
	}
	listed := httptest.NewRecorder()
	s.listBackups(listed, httptest.NewRequest("GET", "http://127.0.0.1/api/system/backups", nil))
	if listed.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", listed.Code, listed.Body.String())
	}
	var list systemBackupResponse
	if err := json.Unmarshal(listed.Body.Bytes(), &list); err != nil || len(list.Backups) != 1 || list.Backups[0].ID != response.Backup.ID {
		t.Fatalf("published archive list=%+v err=%v", list, err)
	}

	s.backupSnapshot = func(context.Context, string, func() error) error { return errors.New("snapshot unavailable") }
	failed := call()
	if failed.Code != http.StatusInternalServerError {
		t.Fatalf("failed snapshot claimed status=%d", failed.Code)
	}
	entries, err := os.ReadDir(backupDir(cfg))
	if err != nil {
		t.Fatal(err)
	}
	archives := 0
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".zip") {
			archives++
		}
	}
	if archives != 1 || events != 1 {
		t.Fatalf("failed snapshot published data: archives=%d events=%d", archives, events)
	}
}

func TestUnitP8PortableHandlerUsesInjectedSourceWriterAndClock(t *testing.T) {
	home := t.TempDir()
	binary := filepath.Join(home, "simo")
	binaryBytes := []byte("portable test executable")
	if err := os.WriteFile(binary, binaryBytes, 0o700); err != nil {
		t.Fatal(err)
	}
	info := packageInfo{Version: "5.2.1", OS: "linux", Arch: "amd64", Available: true, Filename: "simo-5.2.1-linux-amd64.zip", DownloadURL: "/api/system/package/download"}
	writes := 0
	s := &Service{portableSource: func() (packageInfo, string) { return info, binary }, writePortable: func(ctx context.Context, out io.Writer, got packageInfo, executable string) error {
		writes++
		return writePortableZip(ctx, out, got, executable)
	}}
	packageResponse := httptest.NewRecorder()
	s.packageInfo(packageResponse, httptest.NewRequest("GET", "http://127.0.0.1/api/system/package", nil))
	if packageResponse.Code != http.StatusOK || !strings.Contains(packageResponse.Body.String(), "simo-5.2.1-linux-amd64.zip") {
		t.Fatalf("package projection=%d %s", packageResponse.Code, packageResponse.Body.String())
	}
	download := httptest.NewRecorder()
	s.downloadPortable(download, httptest.NewRequest("GET", "http://127.0.0.1/api/system/package/download", nil))
	if download.Code != http.StatusOK || writes != 1 || download.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("package download=%d writes=%d headers=%v", download.Code, writes, download.Header())
	}
	archive, err := zip.NewReader(bytes.NewReader(download.Body.Bytes()), int64(download.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, file := range archive.File {
		if file.Name == "simo" {
			body, err := file.Open()
			if err != nil {
				t.Fatal(err)
			}
			actual, err := io.ReadAll(body)
			_ = body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(actual, binaryBytes) {
				t.Fatalf("binary bytes=%q", actual)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("portable archive has no executable")
	}

	s.portableSource = func() (packageInfo, string) {
		return packageInfo{Available: false, Reason: "package source unavailable"}, ""
	}
	unavailable := httptest.NewRecorder()
	s.downloadPortable(unavailable, httptest.NewRequest("GET", "http://127.0.0.1/api/system/package/download", nil))
	if unavailable.Code != http.StatusServiceUnavailable || writes != 1 {
		t.Fatalf("unavailable package status=%d writes=%d", unavailable.Code, writes)
	}
	s.portableSource = func() (packageInfo, string) { return info, binary }
	s.writePortable = func(context.Context, io.Writer, packageInfo, string) error { return errors.New("writer failure") }
	failed := httptest.NewRecorder()
	s.downloadPortable(failed, httptest.NewRequest("GET", "http://127.0.0.1/api/system/package/download", nil))
	if failed.Code != http.StatusInternalServerError {
		t.Fatalf("writer failure status=%d body=%s", failed.Code, failed.Body.String())
	}
	const target = "http://127.0.0.1/api/system/package/download"
	s.writePortable = func(_ context.Context, output io.Writer, _ packageInfo, _ string) error {
		return output.(*os.File).Close()
	}
	closed := httptest.NewRecorder()
	s.downloadPortable(closed, httptest.NewRequest(http.MethodGet, target, nil))
	if closed.Code != http.StatusInternalServerError || closed.Header().Get("Content-Disposition") != "" ||
		!strings.Contains(closed.Body.String(), "无法读取便携包") {
		t.Fatalf("unreadable package responded as a download: %d %+v %s", closed.Code, closed.Header(), closed.Body)
	}
	s.portableSource, s.writePortable = nil, nil
	s.mu.Lock()
	busy := httptest.NewRecorder()
	s.downloadPortable(busy, httptest.NewRequest(http.MethodGet, target, nil))
	s.mu.Unlock()
	if busy.Code != http.StatusConflict || !strings.Contains(busy.Body.String(), "package_busy") || busy.Header().Get("Content-Disposition") != "" {
		t.Fatalf("maintenance conflict exposed its temporary archive: %d %+v %s", busy.Code, busy.Header(), busy.Body)
	}
	metadata := httptest.NewRecorder()
	s.packageInfo(metadata, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/system/package", nil))
	if metadata.Code != http.StatusOK || !strings.Contains(metadata.Body.String(), `"available":true`) {
		t.Fatalf("default source did not report the installed binary: %d %s", metadata.Code, metadata.Body)
	}
	s.portableSource = func() (packageInfo, string) { return info, binary }
	retry := httptest.NewRecorder()
	s.downloadPortable(retry, httptest.NewRequest(http.MethodGet, target, nil))
	if retry.Code != http.StatusOK || retry.Header().Get("Content-Type") != "application/zip" || !bytes.Equal(download.Body.Bytes(), retry.Body.Bytes()) {
		t.Fatalf("available download did not recover via the production writer: %d %+v", retry.Code, retry.Header())
	}
}

func TestUnitP8BackupCancelUsesInjectedTimeAndLeavesRecoveryArtifactsAlone(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{Home: home}
	dir, err := ensureBackupDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "recovery.json"), []byte("journal"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeLocalJSON(filepath.Join(dir, "pending.json"), pendingBackup{ID: "manual-aaaaaaaaaaaaaaaaaaaaaaaa", Kind: "restore"}); err != nil {
		t.Fatal(err)
	}
	fixed := time.UnixMilli(123456789)
	recorded := 0
	s := &Service{cfg: cfg, now: func() time.Time { return fixed }, appendEvent: func(_ context.Context, kind string, _ any) (eventlog.Event, error) {
		recorded++
		return eventlog.Event{Type: kind}, nil
	}}
	response := httptest.NewRecorder()
	s.cancelBackup(response, httptest.NewRequest("DELETE", "http://127.0.0.1/api/system/backups/pending", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("cancel status=%d body=%s", response.Code, response.Body.String())
	}
	var body struct {
		At        int64 `json:"at"`
		Cancelled bool  `json:"cancelled"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.At != fixed.UnixMilli() || !body.Cancelled || recorded != 1 {
		t.Fatalf("cancel response=%+v err=%v records=%d", body, err, recorded)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending journal remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "recovery.json")); err != nil {
		t.Fatalf("cancel removed recovery journal: %v", err)
	}
}

func TestUnitP8ModelHandlerStoresRestartPendingValuesAndRejectsLockedOrUncredentialedMode(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{Home: home, ModelMode: config.ModelMock, LLM: config.LLMConfig{Model: "active-model", MaxOutputTokens: 512}}
	events := 0
	s := &Service{cfg: cfg, appendEvent: func(_ context.Context, kind string, payload any) (eventlog.Event, error) {
		if kind == eventlog.TypeModelSelectionChanged {
			events++
		}
		return eventlog.Event{}, nil
	}}
	request := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("PUT", "http://127.0.0.1/api/settings/model", strings.NewReader(body))
		response := httptest.NewRecorder()
		s.putModel(response, req)
		return response
	}
	locked := request(`{"mode":"real","name":"provider-model"}`)
	if locked.Code != http.StatusBadRequest || !strings.Contains(locked.Body.String(), "凭据") {
		t.Fatalf("uncredentialed real mode status=%d body=%s", locked.Code, locked.Body.String())
	}
	invalid := request(`{"mode":"mock","name":"unsafe name"}`)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("unsafe model accepted: %d %s", invalid.Code, invalid.Body.String())
	}
	if _, err := os.Stat(filepath.Join(home, config.ModelSelectionFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected settings were persisted: %v", err)
	}
	response := request(`{"mode":"mock","name":"next-model"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("model save status=%d body=%s", response.Code, response.Body.String())
	}
	var body struct {
		Model modelState `json:"model"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Model.Name != "mock-provider" || body.Model.Pending == nil || body.Model.Pending.Name != "next-model" || !body.Model.RestartRequired || events != 1 {
		t.Fatalf("model response=%+v event count=%d", body.Model, events)
	}
	stored, err := config.ReadModelSelection(home)
	if err != nil || stored != (config.ModelSelection{Mode: config.ModelMock, Name: "next-model"}) {
		t.Fatalf("stored selection=%+v err=%v", stored, err)
	}
	lockedService := &Service{cfg: config.Config{Home: home, ModelMode: config.ModelMock, ModelModeLocked: true, ModelNameLocked: true, LLM: cfg.LLM}}
	conflict := httptest.NewRecorder()
	lockedService.putModel(conflict, httptest.NewRequest("PUT", "http://127.0.0.1/api/settings/model", strings.NewReader(`{"mode":"real","name":"provider-model"}`)))
	if conflict.Code != http.StatusConflict || !strings.Contains(conflict.Body.String(), "model_locked") {
		t.Fatalf("locked startup settings status=%d body=%s", conflict.Code, conflict.Body.String())
	}
	get := httptest.NewRecorder()
	s.getModel(get, httptest.NewRequest("GET", "http://127.0.0.1/api/settings/model", nil))
	if get.Code != http.StatusOK || !strings.Contains(get.Body.String(), `"restartRequired":true`) {
		t.Fatalf("model projection status=%d body=%s", get.Code, get.Body.String())
	}
}

func TestUnitP8AuditHandlerUsesInjectedStoreProjectionAndValidatesCursor(t *testing.T) {
	calls := 0
	s := &Service{auditRead: func(_ context.Context, limit int, before int64) ([]auditEvent, int64, error) {
		calls++
		if limit != 1 || before != 7 {
			t.Fatalf("audit query limit=%d before=%d", limit, before)
		}
		return []auditEvent{{ID: 6, Type: eventlog.TypeToolCall, At: 123, Tool: "web_search", Result: "allow"}}, 0, nil
	}}
	response := httptest.NewRecorder()
	s.audit(response, httptest.NewRequest("GET", "http://127.0.0.1/api/system/audit?limit=1&before=7", nil))
	if response.Code != http.StatusOK || calls != 1 || !strings.Contains(response.Body.String(), "web_search") {
		t.Fatalf("audit projection status=%d calls=%d body=%s", response.Code, calls, response.Body.String())
	}
	for _, query := range []string{"?limit=0", "?limit=101", "?limit=not-a-number", "?before=0", "?before=bad"} {
		bad := httptest.NewRecorder()
		s.audit(bad, httptest.NewRequest("GET", "http://127.0.0.1/api/system/audit"+query, nil))
		if bad.Code != http.StatusBadRequest {
			t.Fatalf("invalid audit query %s status=%d", query, bad.Code)
		}
	}
	if calls != 1 {
		t.Fatalf("invalid cursors touched audit store %d times", calls)
	}
	s.auditRead = func(context.Context, int, int64) ([]auditEvent, int64, error) {
		return nil, 0, errors.New("storage unavailable")
	}
	failed := httptest.NewRecorder()
	s.audit(failed, httptest.NewRequest("GET", "http://127.0.0.1/api/system/audit", nil))
	if failed.Code != http.StatusInternalServerError {
		t.Fatalf("audit storage failure status=%d", failed.Code)
	}
}
