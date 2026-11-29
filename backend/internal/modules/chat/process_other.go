//go:build !windows && !unix

package chat

import (
	"os"
	"os/exec"
)

func prepareToolCommand(_ *exec.Cmd) {}

func stopToolProcess(process *os.Process) error { return process.Kill() }
