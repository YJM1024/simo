//go:build windows

package sqlite

import (
	"errors"

	"golang.org/x/sys/windows"
)

// Windows can still open a terminated process while another handle keeps its
// process object alive. Only reclaim the lock after observing termination or
// proving that no process exists for the recorded PID.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return !errors.Is(err, windows.ERROR_INVALID_PARAMETER)
	}
	defer windows.CloseHandle(handle)
	state, err := windows.WaitForSingleObject(handle, 0)
	return err != nil || state != windows.WAIT_OBJECT_0
}
