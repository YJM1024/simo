package chat

import (
	"context"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

type toolCommand struct {
	executable string
	args       []string
	dir        string
	env        []string
	stdin      io.Reader
	stdout     io.Writer
	stderr     io.Writer
}

type toolProcess interface {
	Start() error
	Wait() error
	Run() error
	ExitCode() int
	StopTree()
}

type execToolProcess struct {
	*exec.Cmd
	stopOnce sync.Once
	stopErr  error
}

func powerShellExecutable() string {
	if executable, err := exec.LookPath("pwsh"); err == nil {
		return executable
	}
	return "powershell.exe"
}

func (p *execToolProcess) ExitCode() int {
	if p.ProcessState == nil {
		return 0
	}
	return p.ProcessState.ExitCode()
}

func (p *execToolProcess) StopTree() { _ = p.cancelTree() }

func (p *execToolProcess) cancelTree() error {
	if p.Process == nil {
		return os.ErrProcessDone
	}
	p.stopOnce.Do(func() { p.stopErr = stopToolProcess(p.Process) })
	return p.stopErr
}

func (m *Module) toolProcess(ctx context.Context, options toolCommand) toolProcess {
	if m.launchTool != nil {
		return m.launchTool(ctx, options)
	}
	cmd := exec.CommandContext(ctx, options.executable, options.args...)
	prepareToolCommand(cmd)
	process := &execToolProcess{Cmd: cmd}
	cmd.Cancel = process.cancelTree
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir, cmd.Env = options.dir, options.env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = options.stdin, options.stdout, options.stderr
	return process
}
