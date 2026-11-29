package config

import (
	"database/sql"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/platform/sqlite"
)

func TestIntegrationI95ProjectionLegacyProfileMigrationRestoresARealDatabaseAfterPathRepair(t *testing.T) {
	location := sol30ConfigEnv(t)
	source := filepath.Join(location, legacyDBName)
	old, err := sqlite.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := old.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := old.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TABLE imported_receipts(id TEXT PRIMARY KEY, total INT); INSERT INTO imported_receipts VALUES('AR-141',812)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(location, "active-profile")
	const userPath = "retained user-owned file"
	if err := os.WriteFile(profile, []byte(userPath), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-addr", "127.0.0.1:0", "-model", "mock", "-db", "active-profile/simo.db"}
	if _, err := Parse(args); err == nil || !strings.Contains(err.Error(), "迁移旧数据库失败") || !strings.Contains(err.Error(), profile) {
		t.Fatalf("legacy import did not report the blocked destination: %v", err)
	}
	if data, err := os.ReadFile(profile); err != nil || string(data) != userPath {
		t.Fatalf("failed profile activation touched existing data: %q (%v)", data, err)
	}
	if err := os.Rename(profile, profile+".txt"); err != nil {
		t.Fatal(err)
	}
	loaded, err := Parse(args)
	if err != nil || loaded.DBPath != filepath.Join(profile, "simo.db") {
		t.Fatalf("same configuration did not recover after path repair: %q (%v)", loaded.DBPath, err)
	}
	active, err := sqlite.Open(loaded.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := active.Close(); err != nil {
			t.Error(err)
		}
	})
	var total int
	if err := active.QueryRow(t.Context(), "SELECT total FROM imported_receipts WHERE id='AR-141'").Scan(&total); err != nil || total != 812 {
		t.Fatalf("activated database lost committed receipt: %d (%v)", total, err)
	}
	if err := active.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE imported_receipts SET total=900 WHERE id='AR-141'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := old.QueryRow(t.Context(), "SELECT total FROM imported_receipts WHERE id='AR-141'").Scan(&total); err != nil || total != 812 {
		t.Fatalf("legacy source was changed by activation: %d (%v)", total, err)
	}
	if entries, err := filepath.Glob(filepath.Join(profile, ".simo-db-*")); err != nil || len(entries) != 0 {
		t.Fatalf("activation left provisional database snapshots: %v (%v)", entries, err)
	}
}

func TestIntegrationI95ProjectionInvalidSavedConfigurationCanBeRepairedWithoutOpeningItsStore(t *testing.T) {
	location := sol30ConfigEnv(t)
	configFile := filepath.Join(location, "config.local.json")
	database := filepath.Join(location, "records.sqlite")
	db, err := sqlite.Open(database)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("CREATE TABLE saved_profile(value TEXT); INSERT INTO saved_profile VALUES ('保留预算设置')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	args := []string{"-db", "records.sqlite"}
	for _, input := range []struct{ json, errorText string }{
		{`{"modelMode":`, "解析"},
		{`{"addr":"localhost","modelMode":"mock"}`, "addr 格式非法"},
		{`{"addr":"127.0.0.1:65536","modelMode":"mock"}`, "addr 端口非法"},
		{`{"addr":"127.0.0.1:0","modelMode":"unsupported"}`, "model 只支持"},
		{`{"addr":"127.0.0.1:0","modelMode":"real"}`, "real 模式需要 API key"},
	} {
		sol30WriteConfig(t, configFile, input.json)
		if _, err := Parse(args); err == nil || !strings.Contains(err.Error(), input.errorText) {
			t.Fatalf("configuration failure was not actionable: %v", err)
		}
		for _, generated := range []string{"workspace", "logs", "tmp", "records.sqlite.lock"} {
			if _, err := os.Stat(filepath.Join(location, generated)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("invalid configuration touched %s: %v", generated, err)
			}
		}
	}
	sol30WriteConfig(t, configFile, `{"addr":"127.0.0.1:0","modelMode":"mock","tools":{"scripts":"local-tools"}}`)
	selectedConfig := filepath.Join(location, "selected-settings.json")
	if err := os.Mkdir(selectedConfig, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SIMO_CONFIG", selectedConfig)
	if _, err := Parse(args); err == nil || !strings.Contains(err.Error(), selectedConfig) || !strings.Contains(err.Error(), "读取") {
		t.Fatalf("explicit unreadable settings were silently replaced by defaults: %v", err)
	}
	if err := os.Remove(selectedConfig); err != nil {
		t.Fatal(err)
	}
	sol30WriteConfig(t, selectedConfig, `{"tools":{"scripts":"selected-tools"}}`)
	blocking := filepath.Join(location, "artifacts")
	if err := os.WriteFile(blocking, []byte("preserved original deliverable"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(args); err == nil || !strings.Contains(err.Error(), blocking) || !strings.Contains(err.Error(), "创建目录") {
		t.Fatalf("occupied artifact root was ignored: %v", err)
	}
	if err := os.Rename(blocking, blocking+".txt"); err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse(args)
	if err != nil || cfg.DBPath != database || cfg.Tools.Scripts != "selected-tools" {
		t.Fatalf("fixed profile not activated: DBPath=%q Tools=%v err=%v", cfg.DBPath, cfg.Tools, err)
	}
	if content, err := os.ReadFile(blocking + ".txt"); err != nil || string(content) != "preserved original deliverable" {
		t.Fatalf("repair rewrote preserved document: %q (%v)", content, err)
	}
	db, err = sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var value string
	if err := db.QueryRow(t.Context(), "SELECT value FROM saved_profile").Scan(&value); err != nil || value != "保留预算设置" {
		t.Fatalf("repair did not preserve settings and prior DB: %q (%v)", value, err)
	}
}

func TestIntegrationI95ProjectionLegacyHomePublishesOnlyAfterTransientSocketIsGone(t *testing.T) {
	sol30ConfigEnv(t)
	t.Setenv("SIMO_HOME", "")
	userRoot, err := os.MkdirTemp("", "i95-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(userRoot); err != nil {
			t.Error(err)
		}
	})
	legacy := filepath.Join(userRoot, legacyHomeDirName)
	if err := os.MkdirAll(filepath.Join(legacy, "workspace", "history"), 0700); err != nil {
		t.Fatal(err)
	}
	const document = "settlement SC-56"
	evidence := filepath.Join(legacy, "workspace", "history", "memo.txt")
	if err := os.WriteFile(evidence, []byte(document), 0600); err != nil {
		t.Fatal(err)
	}
	source, err := sqlite.Open(filepath.Join(legacy, legacyDBName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := source.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := source.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("CREATE TABLE old_receipt(value TEXT); INSERT INTO old_receipt VALUES('SC-56')")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	blocked := filepath.Join(legacy, "zz.sock")
	listener, err := net.Listen("unix", blocked)
	if err != nil {
		t.Skipf("local filesystem does not support UNIX sockets: %v", err)
	}
	defer listener.Close()
	locate := func() (string, error) { return userRoot, nil }
	if found, err := homeDir(locate); err == nil || found != "" || !strings.Contains(err.Error(), "无法迁移特殊文件") {
		t.Fatalf("partial default home was selected: %q (%v)", found, err)
	}
	if _, err := os.Stat(filepath.Join(userRoot, ".simo")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("incomplete compatibility migration published its staging dir: %v", err)
	}
	if provisional, err := filepath.Glob(filepath.Join(userRoot, ".simo-home-*")); err != nil || len(provisional) != 0 {
		t.Fatalf("aborted migration leaked temporary directories: %v (%v)", provisional, err)
	}
	if bytes, err := os.ReadFile(evidence); err != nil || string(bytes) != document {
		t.Fatalf("attempted import damaged source workspace: %q (%v)", bytes, err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	found, err := homeDir(locate)
	if err != nil || found != filepath.Join(userRoot, ".simo") {
		t.Fatalf("default home did not recover: %q (%v)", found, err)
	}
	t.Setenv("SIMO_HOME", found)
	cfg, err := Parse([]string{"-model", "mock", "-addr", "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	if bytes, err := os.ReadFile(filepath.Join(cfg.WorkspaceDir, "history", "memo.txt")); err != nil || string(bytes) != document {
		t.Fatalf("recovered home did not preserve workspace: %q (%v)", bytes, err)
	}
	db, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var stored string
	if err := db.QueryRow(t.Context(), "SELECT value FROM old_receipt").Scan(&stored); err != nil || stored != "SC-56" {
		t.Fatalf("recovered profile lost durable receipt: %q (%v)", stored, err)
	}
}
