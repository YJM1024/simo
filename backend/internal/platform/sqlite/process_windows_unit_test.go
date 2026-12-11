//go:build windows

package sqlite

import (
	"os"
	"testing"
)

func TestUnitWindowsProcessAliveDistinguishesRunningAndMissingOwners(t *testing.T) {
	if !processAlive(os.Getpid()) {
		t.Fatal("current process was reported as terminated")
	}
	if processAlive(0) || processAlive(-1) {
		t.Fatal("non-positive process IDs were reported alive")
	}
	if processAlive(int(^uint32(0))) {
		t.Fatal("an invalid Windows process ID was reported alive")
	}
}
