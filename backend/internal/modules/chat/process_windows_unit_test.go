//go:build windows

package chat

import (
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestUnitWindowsToolCommandKeepsNoWindowFlagsAndStopsProcessTree(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/c", "ping", "-n", "60", "127.0.0.1")
	prepareToolCommand(cmd)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.HideWindow || cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("tool command is missing no-window process attributes: %#v", cmd.SysProcAttr)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- cmd.Wait() }()
	if err := stopToolProcess(cmd.Process); err != nil {
		t.Fatalf("stop Windows tool process tree: %v", err)
	}
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("terminated tool process unexpectedly exited successfully")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("taskkill returned before the tool process exited")
	}
}

func TestUnitWindowsToolStopReturnsErrorForAlreadyExitedProcess(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/c", "exit", "0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := stopToolProcess(cmd.Process); err == nil {
		t.Fatal("stopping an exited process unexpectedly succeeded")
	}
}
