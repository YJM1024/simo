package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func sol95SQLMock(t *testing.T) (*sql.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.Close()
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return db, mock
}

func TestUnitDatabaseOpenAcquiresLockAndWaitsForMetadataBeforePublishingHandle(t *testing.T) {
	for _, stage := range []string{"ready", "driver open", "driver ping", "metadata table", "platform version", "metadata commit"} {
		t.Run(stage, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "工作区 100% #资料", "data.db")
			fault := errors.New("storage fault")
			contextError := errors.New("test called driver after failed bootstrap")
			var raw *sql.DB
			var mock sqlmock.Sqlmock
			if stage != "driver open" {
				raw, mock = sol95SQLMock(t)
				ping := mock.ExpectPing()
				if stage == "driver ping" {
					ping.WillReturnError(fault)
				} else {
					mock.ExpectBegin()
					create := mock.ExpectExec("CREATE TABLE IF NOT EXISTS schema_migrations").WithoutArgs()
					if stage == "metadata table" {
						create.WillReturnError(fault)
						mock.ExpectRollback()
					} else {
						create.WillReturnResult(sqlmock.NewResult(0, 0))
						version := mock.ExpectExec("INSERT OR IGNORE INTO schema_migrations.*'__platform__', 1").WithoutArgs()
						if stage == "platform version" {
							version.WillReturnError(fault)
							mock.ExpectRollback()
						} else {
							version.WillReturnResult(sqlmock.NewResult(1, 1))
							commit := mock.ExpectCommit()
							if stage == "metadata commit" {
								commit.WillReturnError(fault)
							}
						}
					}
				}
				mock.ExpectClose()
			}
			openCalls := 0
			db, err := OpenWithConnector(path, func(driver, dsn string) (*sql.DB, error) {
				openCalls++
				if openCalls != 1 {
					return nil, contextError
				}
				uri, parseErr := url.Parse(dsn)
				var decoded string
				if parseErr == nil {
					decoded = uri.Path
					if uri.Opaque != "" {
						decoded, parseErr = url.PathUnescape(uri.Opaque)
					}
				}
				if driver != "sqlite" || parseErr != nil || !strings.HasSuffix(dsn, "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)") ||
					decoded != filepath.ToSlash(path) || !strings.Contains(dsn, "%25") || !strings.Contains(dsn, "%23") {
					t.Errorf("driver = %q, DSN = %q, parse error %v", driver, dsn, parseErr)
				}
				lock, readErr := os.ReadFile(path + ".lock")
				if readErr != nil || parseLockPID(lock) != os.Getpid() {
					t.Errorf("connector ran without exclusive lock: %q, %v", lock, readErr)
				}
				if stage == "driver open" {
					return nil, fault
				}
				return raw, nil
			})
			if openCalls != 1 {
				t.Errorf("connector called %d times", openCalls)
			}
			if stage == "ready" {
				if err != nil || db == nil {
					t.Fatalf("open = %v, %v", db, err)
				}
				if db.Path() != path || raw.Stats().MaxOpenConnections != 1 {
					t.Errorf("database path %q, max connections %d", db.Path(), raw.Stats().MaxOpenConnections)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			} else if db != nil || !errors.Is(err, fault) {
				t.Fatalf("failed open = %v, %v", db, err)
			}
			if _, err := os.Stat(path + ".lock"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("database lock survived exit: %v", err)
			}
		})
	}
}

func TestUnitDatabaseOpenPreservesLiveLocksAndReclaimsOnlyStaleOwners(t *testing.T) {
	for _, tc := range []struct {
		name, owner    string
		checkedPID     int
		alive, reclaim bool
	}{
		{"live owner", "pid=17 started=123", 17, true, false},
		{"stale owner", "started=123 pid=23", 23, false, true},
		{"unrecognized owner", "pid=unknown started=123", 0, false, false},
		{"missing owner", "", 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "agent.db")
			lock := path + ".lock"
			if err := os.WriteFile(lock, []byte(tc.owner), 0o600); err != nil {
				t.Fatal(err)
			}
			checked, connected := 0, 0
			fault := errors.New("driver permits no file reads")
			db, err := openWithConnector(path, func(string, string) (*sql.DB, error) {
				connected++
				owner, readErr := os.ReadFile(lock)
				if readErr != nil || parseLockPID(owner) != os.Getpid() {
					t.Errorf("reclaimed lock owner = %q, %v", owner, readErr)
				}
				return nil, fault
			}, func(pid int) bool { checked = pid; return tc.alive })
			if db != nil || checked != tc.checkedPID {
				t.Fatalf("database = %v, liveness check = %d", db, checked)
			}
			if tc.reclaim {
				if connected != 1 || !errors.Is(err, fault) {
					t.Fatalf("reclaim result = %v, connector calls = %d", err, connected)
				}
				if _, err := os.Stat(lock); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("failed reclaim left a lock: %v", err)
				}
			} else {
				if connected != 0 || !errors.Is(err, ErrLocked) || !strings.Contains(err.Error(), lock) {
					t.Fatalf("lock result = %v, connector calls = %d", err, connected)
				}
				if owner, err := os.ReadFile(lock); err != nil || string(owner) != tc.owner {
					t.Fatalf("lock holder = %q, %v", owner, err)
				}
			}
		})
	}
}

func TestUnitDatabaseOpenDoesNotCallDriverWhenPathOrDirectoryIsInvalid(t *testing.T) {
	root := t.TempDir()
	blockingFile := filepath.Join(root, "blocking")
	if err := os.WriteFile(blockingFile, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := OpenWithConnector(filepath.Join(blockingFile, "agent.db"), func(string, string) (*sql.DB, error) {
		t.Fatal("connector reached before path was prepared")
		return nil, nil
	})
	if got != nil || err == nil || !strings.Contains(err.Error(), "创建数据目录失败") {
		t.Fatalf("open blocked directory = %v, %v", got, err)
	}
	got, err = OpenWithConnector(filepath.Join(root, "agent.db"), nil)
	if got != nil || err == nil || !strings.Contains(err.Error(), "连接器为空") {
		t.Fatalf("open without connector = %v, %v", got, err)
	}
}

func TestUnitDatabaseLegacyLocationOnlyBlocksConfirmedPriorWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version int
		fault   bool
	}{
		{"earlier simo workspace", 3, false},
		{"unrelated database", 0, false},
		{"cannot open old location", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			wanted := filepath.Join(root, "workspace%20May.db")
			history := filepath.Join(root, "workspace May.db")
			if err := os.WriteFile(history, []byte("historical fixture"), 0o600); err != nil {
				t.Fatal(err)
			}
			readFault := errors.New("prior location unavailable")
			var raw *sql.DB
			if !tc.fault {
				var mock sqlmock.Sqlmock
				raw, mock = sol95SQLMock(t)
				mock.ExpectQuery("SELECT version FROM schema_migrations WHERE module='__platform__'").
					WithoutArgs().WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(tc.version))
				mock.ExpectClose()
			}
			probes := 0
			err := checkLegacyLocation(wanted, func(driver, dsn string) (*sql.DB, error) {
				probes++
				if driver != "sqlite" || dsn != databaseURI(history)+"?mode=ro" {
					t.Errorf("legacy probe %s %s", driver, dsn)
				}
				if tc.fault {
					return nil, readFault
				}
				return raw, nil
			})
			if probes != 1 {
				t.Errorf("legacy location probed %d times", probes)
			}
			switch {
			case tc.fault && !errors.Is(err, readFault):
				t.Errorf("legacy probe failure = %v", err)
			case tc.version > 0 && (err == nil || !strings.Contains(err.Error(), strconv.Quote(history)) || !strings.Contains(err.Error(), strconv.Quote(wanted))):
				t.Errorf("legacy workspace warning = %v", err)
			case tc.version == 0 && !tc.fault && err != nil:
				t.Errorf("unrelated database prevented open: %v", err)
			}
			if data, err := os.ReadFile(history); err != nil || string(data) != "historical fixture" {
				t.Fatalf("history was modified: %q, %v", data, err)
			}
		})
	}
}

func TestUnitDatabaseCloseAlwaysReleasesLockAndReturnsFirstCloseError(t *testing.T) {
	sqlDB, mock := sol95SQLMock(t)
	lockPath := filepath.Join(t.TempDir(), "db.lock")
	lock, err := acquireLockFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	db := &DB{db: sqlDB, lockFile: lock, lockPath: lockPath}
	fault := errors.New("driver close failed")
	mock.ExpectClose().WillReturnError(fault)
	first := db.Close()
	second := db.Close()
	if !errors.Is(first, fault) || !errors.Is(first, fs.ErrClosed) || second != first {
		t.Fatalf("close errors: first %v, second %v", first, second)
	}
	if _, err := os.Stat(lockPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lock not released: %v", err)
	}
	if err := (*DB)(nil).Close(); err != nil {
		t.Fatalf("nil close = %v", err)
	}
}

func TestUnitDatabaseWriterHoldsExclusiveGateAndFlushesOnlyAtExplicitBarrier(t *testing.T) {
	raw, mock := sol95SQLMock(t)
	db := &DB{db: raw}
	for _, value := range []string{"first", "second"} {
		mock.ExpectBegin()
		mock.ExpectExec("UPDATE note SET value").WithArgs(value).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			if db.writeMu.TryLock() {
				db.writeMu.Unlock()
				t.Error("transaction callback ran outside the writer gate")
			}
			_, err := tx.Exec("UPDATE note SET value = ?", value)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	mock.ExpectExec("PRAGMA wal_checkpoint\\(PASSIVE\\)").WithoutArgs().WillReturnResult(sqlmock.NewResult(0, 0))
	if err := db.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestUnitDatabaseSynchronousWriterPreservesConnectionSettings(t *testing.T) {
	fault := errors.New("cannot update connection")
	for _, test := range []struct {
		name  string
		mode  int
		fault string
	}{
		{name: "normal mode is restored", mode: 1},
		{name: "stronger mode is preserved", mode: 3},
		{name: "mode read failure", fault: "read"},
		{name: "mode change failure", mode: 1, fault: "set"},
		{name: "failed reset cannot invalidate a committed transaction", mode: 1, fault: "restore"},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw, mock := sol95SQLMock(t)
			db := &DB{db: raw}
			read := mock.ExpectQuery("PRAGMA synchronous")
			if test.fault == "read" {
				read.WillReturnError(fault)
			} else {
				read.WillReturnRows(sqlmock.NewRows([]string{"synchronous"}).AddRow(test.mode))
				if test.mode < 2 {
					set := mock.ExpectExec("PRAGMA synchronous=FULL")
					if test.fault == "set" {
						set.WillReturnError(fault)
					} else {
						set.WillReturnResult(sqlmock.NewResult(0, 0))
					}
				}
			}
			written := test.fault == "" || test.fault == "restore"
			if written {
				mock.ExpectBegin()
				mock.ExpectExec("UPDATE receipt SET status").WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
				if test.mode < 2 {
					restore := mock.ExpectExec("PRAGMA synchronous=1")
					if test.fault == "restore" {
						restore.WillReturnError(fault)
						mock.ExpectClose()
					} else {
						restore.WillReturnResult(sqlmock.NewResult(0, 0))
					}
				}
			}
			called := false
			err := db.WriteSynchronous(t.Context(), func(tx *sql.Tx) error {
				called = true
				if db.writeMu.TryLock() {
					db.writeMu.Unlock()
					t.Error("synchronous transaction bypassed the existing write lock")
				}
				_, err := tx.Exec("UPDATE receipt SET status='done'")
				return err
			})
			if called != written || written && err != nil || !written && !errors.Is(err, fault) {
				t.Fatalf("callback called=%v, err=%v", called, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	raw, _ := sol95SQLMock(t)
	if err := (&DB{db: raw}).WriteSynchronous(ctx, func(*sql.Tx) error {
		t.Fatal("canceled connection acquisition ran a transaction")
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled connection acquisition returned %v", err)
	}
}

func TestUnitDatabaseTransactionAndReadFaultsReachCaller(t *testing.T) {
	for _, stage := range []string{"begin", "callback", "commit", "flush", "ping", "version"} {
		t.Run(stage, func(t *testing.T) {
			raw, mock := sol95SQLMock(t)
			db := &DB{db: raw}
			fault := errors.New("storage interrupted")
			ctx := t.Context()
			var err error
			switch stage {
			case "flush":
				mock.ExpectExec("PRAGMA wal_checkpoint").WillReturnError(fault)
				err = db.Flush(ctx)
			case "ping":
				mock.ExpectQuery("SELECT 1").WillReturnError(fault)
				err = db.Ping(ctx)
			case "version":
				mock.ExpectQuery("SELECT COALESCE.*FROM schema_migrations").WithArgs("tasks").WillReturnError(fault)
				version, versionErr := db.CurrentVersion(ctx, " tasks ")
				if version != 0 {
					t.Errorf("failed version read = %d", version)
				}
				err = versionErr
			default:
				begin := mock.ExpectBegin()
				switch stage {
				case "begin":
					begin.WillReturnError(fault)
				case "callback":
					mock.ExpectRollback()
				case "commit":
					mock.ExpectCommit().WillReturnError(fault)
				}
				err = db.Write(ctx, func(*sql.Tx) error {
					if stage == "begin" {
						t.Fatal("callback ran after failed begin")
					}
					if stage == "callback" {
						return fault
					}
					return nil
				})
			}
			if !errors.Is(err, fault) {
				t.Fatalf("%s error = %v", stage, err)
			}
		})
	}
	var unopened *DB
	never := func(*sql.Tx) error { t.Fatal("nil database invoked callback"); return nil }
	if unopened.Write(t.Context(), never) == nil || unopened.Flush(t.Context()) == nil || unopened.Ping(t.Context()) == nil {
		t.Fatal("unopened database accepted an operation")
	}
	if _, err := unopened.CurrentVersion(t.Context(), "tasks"); err == nil {
		t.Fatal("unopened database returned a current schema version")
	}
	raw, _ := sol95SQLMock(t)
	if err := (&DB{db: raw}).Write(t.Context(), nil); err == nil {
		t.Fatal("transaction accepted without callback")
	}
}

func TestUnitDatabaseMigrationOrdersUnappliedStepsAndKeepsCommittedVersionWhenLaterWriteFails(t *testing.T) {
	for _, tc := range []string{"success", "step failure", "version insert", "ahead"} {
		t.Run(tc, func(t *testing.T) {
			raw, mock := sol95SQLMock(t)
			db := &DB{db: raw}
			fault := errors.New("broken migration")
			var ran []int
			step := func(version int) Migration {
				return Migration{Version: version, Name: "step", Up: func(ctx context.Context, tx *sql.Tx) error {
					ran = append(ran, version)
					_, err := tx.ExecContext(ctx, "INSERT INTO notes VALUES (?)", version)
					return err
				}}
			}
			input := []Migration{step(4), step(1), step(2)}
			current := 1
			if tc == "ahead" {
				current = 5
			}
			mock.ExpectQuery("SELECT COALESCE.*FROM schema_migrations").WithArgs("tasks").
				WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(current))
			if tc != "ahead" {
				mock.ExpectBegin()
				mock.ExpectExec("INSERT INTO notes").WithArgs(2).WillReturnResult(sqlmock.NewResult(2, 1))
				mock.ExpectExec("INSERT INTO schema_migrations").WithArgs("tasks", 2).WillReturnResult(sqlmock.NewResult(2, 1))
				mock.ExpectCommit()
				mock.ExpectBegin()
				update := mock.ExpectExec("INSERT INTO notes").WithArgs(4)
				if tc == "step failure" {
					update.WillReturnError(fault)
					mock.ExpectRollback()
				} else {
					update.WillReturnResult(sqlmock.NewResult(4, 1))
					version := mock.ExpectExec("INSERT INTO schema_migrations").WithArgs("tasks", 4)
					if tc == "version insert" {
						version.WillReturnError(fault)
						mock.ExpectRollback()
					} else {
						version.WillReturnResult(sqlmock.NewResult(4, 1))
						mock.ExpectCommit()
					}
				}
			}
			err := db.Migrate(t.Context(), " tasks ", input)
			if !slices.Equal([]int{input[0].Version, input[1].Version, input[2].Version}, []int{4, 1, 2}) {
				t.Fatalf("caller migration slice was reordered: %v", input)
			}
			if tc == "ahead" {
				if err == nil || !strings.Contains(err.Error(), "v5") || !strings.Contains(err.Error(), "v4") || len(ran) != 0 {
					t.Fatalf("downgrade = %v, ran = %v", err, ran)
				}
				return
			}
			if !slices.Equal(ran, []int{2, 4}) || (tc == "success" && err != nil) ||
				(tc != "success" && (!errors.Is(err, fault) || !strings.Contains(err.Error(), "v4"))) {
				t.Fatalf("migrate = %v, ran = %v", err, ran)
			}
		})
	}
	if err := (*DB)(nil).Migrate(t.Context(), "tasks", nil); err != nil {
		t.Fatalf("empty migration batch = %v", err)
	}
}

func TestUnitDatabasePublicOpenDoesNotTouchAnActiveOwnersLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "held.db")
	owner := fmt.Sprintf("pid=%d started=123", os.Getpid())
	if err := os.WriteFile(path+".lock", []byte(owner), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Open(path); got != nil || !errors.Is(err, ErrLocked) {
		if got != nil {
			_ = got.Close()
		}
		t.Fatalf("open live lock = %v, %v", got, err)
	}
	if got, err := os.ReadFile(path + ".lock"); err != nil || string(got) != owner {
		t.Fatalf("owner = %q, %v", got, err)
	}
	if processAlive(0) || processAlive(-1) {
		t.Fatal("invalid owner PID reported as active")
	}
}

func TestUnitDatabaseOpenStopsBeforeMkdirWhenLegacyWorkspaceIsConfirmed(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "workspace one.db")
	literal := filepath.Join(root, "workspace%20one.db")
	if err := os.WriteFile(legacy, []byte("old workspace"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, mock := sol95SQLMock(t)
	mock.ExpectQuery("SELECT version FROM schema_migrations WHERE module='__platform__'").WithoutArgs().
		WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(1))
	mock.ExpectClose()
	connect := func(driver, dsn string) (*sql.DB, error) {
		if driver != "sqlite" || dsn != databaseURI(legacy)+"?mode=ro" {
			t.Fatalf("unexpected open: %q %q", driver, dsn)
		}
		return raw, nil
	}
	db, err := OpenWithConnector(literal, connect)
	if db != nil || err == nil || !strings.Contains(err.Error(), "检测到旧版") ||
		!strings.Contains(err.Error(), strconv.Quote(legacy)) || !strings.Contains(err.Error(), strconv.Quote(literal)) {
		t.Fatalf("legacy protection = %v, %v", db, err)
	}
	for _, path := range []string{literal, literal + ".lock"} {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("blocked open created %s: %v", path, err)
		}
	}
	// An existing literal workspace always owns its name and needs no history probe.
	if err := os.WriteFile(literal, []byte("literal workspace"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{literal, filepath.Join(root, "missing%20legacy.db"), filepath.Join(root, "not-an-escape%.db")} {
		err := checkLegacyLocation(path, func(string, string) (*sql.DB, error) {
			t.Fatal("unnecessary legacy probe")
			return nil, nil
		})
		if err != nil {
			t.Fatalf("safe literal path %s: %v", path, err)
		}
	}
}

func TestUnitDatabaseRejectsConnectorsThatReturnNoHandle(t *testing.T) {
	root := t.TempDir()
	connect := func(string, string) (*sql.DB, error) { return nil, nil }
	path := filepath.Join(root, "fresh.db")
	db, err := OpenWithConnector(path, connect)
	if db != nil || err == nil || !strings.Contains(err.Error(), "连接器未返回数据库") {
		t.Fatalf("missing database handle = %v, %v", db, err)
	}
	if _, err := os.Stat(path + ".lock"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("invalid connection kept lock: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "old workspace.db"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkLegacyLocation(filepath.Join(root, "old%20workspace.db"), connect); err == nil ||
		!strings.Contains(err.Error(), "连接器未返回旧数据库") {
		t.Fatalf("missing legacy handle = %v", err)
	}
}

func TestUnitDatabaseCloseReturnsUnremovableLockCauseAndKeepsOtherFiles(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "database.lock")
	handle, err := acquireLockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Model a replacement at the recorded lock path. Its unrelated contents
	// must survive failed lock removal.
	replacement := filepath.Join(root, "obstacle")
	if err := os.Mkdir(replacement, 0o700); err != nil {
		t.Fatal(err)
	}
	ownedFile := filepath.Join(replacement, "keep.txt")
	if err := os.WriteFile(ownedFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	db := &DB{lockFile: handle, lockPath: replacement}
	err = db.Close()
	var pathErr *fs.PathError
	if !errors.As(err, &pathErr) || pathErr.Path != replacement {
		t.Fatalf("unremovable lock error = %v", err)
	}
	if data, err := os.ReadFile(ownedFile); err != nil || string(data) != "keep" {
		t.Fatalf("replacement contents changed: %q, %v", data, err)
	}
}

func TestUnitDatabaseQueriesForwardArgumentsAndFailedMigrationReadNeverRunsChanges(t *testing.T) {
	raw, mock := sol95SQLMock(t)
	d := &DB{db: raw}
	mock.ExpectQuery("SELECT id FROM notes WHERE session_id").WithArgs("owner").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(17))
	rows, err := d.Query(t.Context(), "SELECT id FROM notes WHERE session_id=?", "owner")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var id int
	if !rows.Next() || rows.Scan(&id) != nil || id != 17 || rows.Next() {
		t.Fatalf("query result ID = %d", id)
	}
	fault := errors.New("version unreadable")
	mock.ExpectQuery("SELECT COALESCE.*FROM schema_migrations").WithArgs("notes").WillReturnError(fault)
	err = d.Migrate(t.Context(), "notes", []Migration{{Version: 1, Up: func(context.Context, *sql.Tx) error {
		t.Fatal("migration ran without knowing the installed version")
		return nil
	}}})
	if !errors.Is(err, fault) {
		t.Fatalf("migration version error = %v", err)
	}
}

func TestUnitDatabaseLockOpenErrorsDoNotReachConnector(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("filename-length failure requires Unix filesystem constraints")
	}
	base := t.TempDir()
	connect := func(string, string) (*sql.DB, error) {
		t.Fatal("opener reached SQL after failed file setup")
		return nil, nil
	}
	path := filepath.Join(base, strings.Repeat("x", 255))
	db, err := OpenWithConnector(path, connect)
	if db != nil || err == nil || errors.Is(err, ErrLocked) || !strings.Contains(err.Error(), "获取数据库锁失败") {
		t.Fatalf("invalid lock name = %v, %v", db, err)
	}
}
