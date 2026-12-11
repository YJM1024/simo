package sqlite

import (
	"database/sql"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitDatabaseSnapshotHoldsWriteLeaseThroughConsumptionAndReportsEachFailure(t *testing.T) {
	raw, mock := sol95SQLMock(t)
	db := &DB{db: raw}
	target := filepath.Join(t.TempDir(), "snapshot.db")
	copyFault := errors.New("copy interrupted")
	mock.ExpectExec(`VACUUM INTO \?`).WithArgs(target).WillReturnResult(sqlmock.NewResult(0, 0))
	if err := db.Snapshot(t.Context(), target, func() error {
		if db.writeMu.TryLock() {
			db.writeMu.Unlock()
			t.Error("associated files could race with a SQLite write")
		}
		return copyFault
	}); !errors.Is(err, copyFault) {
		t.Fatalf("snapshot lost the consumer failure: %v", err)
	}
	vacuumFault := errors.New("database image not produced")
	mock.ExpectExec(`VACUUM INTO \?`).WithArgs(target).WillReturnError(vacuumFault)
	if err := db.Snapshot(t.Context(), target, func() error {
		t.Error("a failed SQLite image reached the consumer")
		return nil
	}); !errors.Is(err, vacuumFault) {
		t.Fatalf("snapshot lost its database failure: %v", err)
	}
	if !db.writeMu.TryLock() {
		t.Fatal("snapshot failure kept the database write lease")
	}
	db.writeMu.Unlock()
}

func TestUnitDatabaseLockedSnapshotOpensTheExistingDatabaseReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source # %.db")
	target := filepath.Join(t.TempDir(), "snapshot.db")
	failure := errors.New("source cannot be read")
	for _, unavailable := range []bool{true, false} {
		raw, mock := sol95SQLMock(t)
		if !unavailable {
			mock.ExpectExec(`VACUUM INTO \?`).WithArgs(target).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectClose()
		}
		err := snapshotLockedWithConnector(t.Context(), path, target, func(driver, dsn string) (*sql.DB, error) {
			if driver != "sqlite" || dsn != databaseURI(path)+"?mode=ro&_pragma=busy_timeout(5000)" ||
				!strings.Contains(dsn, "%23") || !strings.Contains(dsn, "%25") {
				t.Fatalf("offline SQLite backup did not open the exact source read-only: %s %s", driver, dsn)
			}
			if unavailable {
				return nil, failure
			}
			return raw, nil
		})
		if unavailable && !errors.Is(err, failure) || !unavailable && err != nil {
			t.Fatalf("offline backup unavailable=%v error=%v", unavailable, err)
		}
	}
}

func TestUnitDatabaseSnapshotVerificationRejectsDamagedOrUnrecognizedImages(t *testing.T) {
	const platformQuery = "SELECT COALESCE(MAX(version),0) FROM schema_migrations WHERE module='__platform__'"
	fault := errors.New("image unavailable")
	for _, row := range []struct {
		label, integrity, reason string
		platform                 int
	}{
		{"open failed", "", "image unavailable", 0},
		{"check failed", "", "image unavailable", 0},
		{"corrupt", "bad page", "完整性检查失败", 0},
		{"missing schema", "ok", "image unavailable", 0},
		{"unsupported", "ok", "版本不兼容", 2},
		{"valid", "ok", "", 1},
	} {
		t.Run(row.label, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "import.db")
			raw, mock := sol95SQLMock(t)
			if row.label != "open failed" {
				check := mock.ExpectQuery("PRAGMA integrity_check").WithoutArgs()
				if row.label == "check failed" {
					check.WillReturnError(fault)
				} else {
					check.WillReturnRows(sqlmock.NewRows([]string{"integrity_check"}).AddRow(row.integrity))
					if row.integrity == "ok" {
						query := mock.ExpectQuery(regexp.QuoteMeta(platformQuery)).WithoutArgs()
						if row.label == "missing schema" {
							query.WillReturnError(fault)
						} else {
							query.WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(row.platform))
						}
					}
				}
				mock.ExpectClose()
			}
			err := verifySnapshotWithConnector(t.Context(), path, func(driver, dsn string) (*sql.DB, error) {
				if driver != "sqlite" || dsn != databaseURI(path)+"?mode=ro&immutable=1" {
					t.Fatalf("image opened with unexpected privileges: %s %s", driver, dsn)
				}
				if row.label == "open failed" {
					return nil, fault
				}
				return raw, nil
			})
			if row.reason == "" && err != nil || row.reason != "" && (err == nil || !strings.Contains(err.Error(), row.reason)) {
				t.Fatalf("verification reason %q, got %v", row.reason, err)
			}
		})
	}
}

func TestUnitDatabaseSnapshotCompatibilityUsesTheInstalledSchemaAndFailsClosed(t *testing.T) {
	const installedQuery = "SELECT COALESCE(MAX(version),0) FROM schema_migrations WHERE module=?"
	const imageQuery = "SELECT module, MAX(version) FROM schema_migrations GROUP BY module"
	fault := errors.New("driver read interrupted")
	for _, tc := range []struct{ stage, message string }{
		{"same path", "必须独立"}, {"reference open", fault.Error()}, {"image open", fault.Error()},
		{"image query", fault.Error()}, {"invalid row", "converting"}, {"reference query", fault.Error()},
		{"newer schema", "比当前程序更新"}, {"cursor interrupted", fault.Error()}, {"compatible", ""},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			root := t.TempDir()
			current, snapshot := filepath.Join(root, "current.db"), filepath.Join(root, "import.db")
			if tc.stage == "same path" {
				snapshot = current
			}
			reference, expectedReference := sol95SQLMock(t)
			image, expectedImage := sol95SQLMock(t)
			if tc.stage != "same path" && tc.stage != "reference open" {
				if tc.stage != "image open" {
					query := expectedImage.ExpectQuery(regexp.QuoteMeta(imageQuery)).WithoutArgs()
					rows := sqlmock.NewRows([]string{"module", "version"})
					switch tc.stage {
					case "image query":
						query.WillReturnError(fault)
					case "invalid row":
						query.WillReturnRows(rows.AddRow("chat", "not a schema number")).RowsWillBeClosed()
					case "cursor interrupted":
						query.WillReturnRows(rows.AddRow("chat", 1).RowError(0, fault)).RowsWillBeClosed()
					default:
						query.WillReturnRows(rows.AddRow("chat", 2)).RowsWillBeClosed()
						installed := expectedReference.ExpectQuery(regexp.QuoteMeta(installedQuery)).WithArgs("chat")
						if tc.stage == "reference query" {
							installed.WillReturnError(fault)
						} else {
							version := 1
							if tc.stage == "compatible" {
								version = 2
							}
							installed.WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(version))
						}
					}
					expectedImage.ExpectClose()
				}
				expectedReference.ExpectClose()
			}
			err := verifyCompatibleSnapshotWithConnector(t.Context(), snapshot, current, func(driver, dsn string) (*sql.DB, error) {
				if driver != "sqlite" || tc.stage == "same path" {
					t.Fatal("compatibility probe opened an unexpected database")
				}
				switch dsn {
				case databaseURI(current) + "?mode=ro":
					if tc.stage == "reference open" {
						return nil, fault
					}
					return reference, nil
				case databaseURI(snapshot) + "?mode=ro&immutable=1":
					if tc.stage == "image open" {
						return nil, fault
					}
					return image, nil
				}
				t.Fatalf("compatibility checker opened an unrecognized or writable path: %s", dsn)
				return nil, fault
			})
			if tc.message == "" && err != nil || tc.message != "" && (err == nil || !strings.Contains(err.Error(), tc.message)) {
				t.Fatalf("compatibility reason %q, got %v", tc.message, err)
			}
		})
	}
}
