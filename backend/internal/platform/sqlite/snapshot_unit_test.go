package sqlite

import (
	"errors"
	"path/filepath"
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
