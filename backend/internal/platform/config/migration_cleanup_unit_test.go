package config

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestUnitMigrationCleanupPreservesPrimaryAndNamesOnlyOwnedStage(t *testing.T) {
	primary := errors.New("publication failed")
	staged := filepath.Join(t.TempDir(), ".simo-db-123")
	for _, previous := range []error{primary, nil} {
		for _, cleanup := range []error{os.ErrPermission, os.ErrNotExist, nil} {
			calls := 0
			got := finishMigration(staged, func(path string) error {
				calls++
				if path != staged {
					t.Fatalf("unowned stage %s", path)
				}
				return cleanup
			}, previous)
			if calls != 1 || (previous != nil && !errors.Is(got, previous)) {
				t.Fatalf("cleanup calls=%d, lost cause %v: %v", calls, previous, got)
			}
			if cleanup == os.ErrPermission {
				if !errors.Is(got, cleanup) || !strings.Contains(got.Error(), strconv.Quote(staged)) ||
					!strings.Contains(got.Error(), "按原配置重试") {
					t.Fatalf("unreported leftover: %v", got)
				}
			} else if got != previous {
				t.Fatalf("clean or moved snapshot reported an error: %v", got)
			}
		}
	}
}
