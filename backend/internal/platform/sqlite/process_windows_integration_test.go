//go:build windows

package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestIntegrationWindowsSQLiteReclaimsTerminatedOwnerWithAnOpenProcessHandle(t *testing.T) {
	const fixture = "SIMO_TEST_WINDOWS_SQLITE_LEASE_OWNER"
	if os.Getenv(fixture) == "1" {
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestIntegrationWindowsSQLiteReclaimsTerminatedOwnerWithAnOpenProcessHandle$")
	cmd.Env = append(os.Environ(), fixture+"=1")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)

	path := filepath.Join(t.TempDir(), "native-lease.db")
	baseline, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := baseline.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `CREATE TABLE receipts(value TEXT); INSERT INTO receipts VALUES ('before native restart')`)
		return err
	}); err != nil {
		_ = baseline.Close()
		t.Fatal(err)
	}
	if err := baseline.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".lock", []byte(fmt.Sprintf("pid=%d started=1\n", cmd.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	if db, err := Open(path); db != nil || !errors.Is(err, ErrLocked) {
		if db != nil {
			_ = db.Close()
		}
		t.Fatalf("live owner did not protect the archive: %v", err)
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if wait, err := windows.WaitForSingleObject(handle, 0); err != nil || wait != windows.WAIT_OBJECT_0 {
		t.Fatalf("fixture process object was not retained and signaled: %v %v", wait, err)
	}
	retained, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatalf("fixture no longer reproduces the original OpenProcess success: %v", err)
	}
	defer windows.CloseHandle(retained)
	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("terminated owner blocked normal SQLite restart while another process held its handle: %v", err)
	}
	defer reopened.Close()
	var receipt string
	if err := reopened.QueryRow(t.Context(), `SELECT value FROM receipts`).Scan(&receipt); err != nil || receipt != "before native restart" {
		t.Fatalf("lock recovery changed durable history: %q (%v)", receipt, err)
	}
}
