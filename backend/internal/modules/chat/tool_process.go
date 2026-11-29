package chat

import (
	"context"
	"io"
	"os/exec"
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

type execToolProcess struct{ *exec.Cmd }

func (p execToolProcess) ExitCode() int {
	if p.ProcessState == nil {
		return 0
	}
	return p.ProcessState.ExitCode()
}

func (p execToolProcess) StopTree() { killProcessTree(p.Process.Pid) }

func (m *Module) toolProcess(ctx context.Context, options toolCommand) toolProcess {
	if m.launchTool != nil {
		return m.launchTool(ctx, options)
	}
	cmd := exec.CommandContext(ctx, options.executable, options.args...)
	hideWindow(cmd)
	cmd.Dir, cmd.Env = options.dir, options.env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = options.stdin, options.stdout, options.stderr
	return execToolProcess{cmd}
}
