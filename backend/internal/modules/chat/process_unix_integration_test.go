//go:build unix

package chat

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestIntegrationToolProcessCancellationStopsParentAndChild(t *testing.T) {
	const (
		roleEnv = "SIMO_TOOL_PROCESS_TEST_ROLE"
		filter  = "-test.run=^TestIntegrationToolProcessCancellationStopsParentAndChild$"
	)
	switch os.Getenv(roleEnv) {
	case "parent":
		cmd := exec.Command(os.Args[0], filter)
		cmd.Env = append(os.Environ(), roleEnv+"=child")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(96)
		}
		fmt.Println("parent ready")
		_ = cmd.Wait()
		os.Exit(0)
	case "child":
		fmt.Printf("child ready %d\n", os.Getpid())
		time.Sleep(15 * time.Second)
		os.Exit(0)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer readEnd.Close()
	defer writeEnd.Close()
	process := (&Module{}).toolProcess(ctx, toolCommand{
		executable: exe, args: []string{filter}, dir: t.TempDir(), stdout: writeEnd, stderr: writeEnd,
		env: append(os.Environ(), roleEnv+"=parent"),
	})
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	_ = writeEnd.Close()
	wait := make(chan error, 1)
	go func() { wait <- process.Wait() }()
	lines := make(chan string, 4)
	eof := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(readEnd)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		eof <- scanner.Err()
	}()
	parentReady, childPID := false, 0
	pipeClosed := false
	t.Cleanup(func() {
		if !pipeClosed && childPID > 0 {
			child, err := os.FindProcess(childPID)
			if err == nil {
				_ = child.Kill()
			}
		}
	})
	for !parentReady || childPID == 0 {
		select {
		case line := <-lines:
			if line == "parent ready" {
				parentReady = true
			} else if value, ok := strings.CutPrefix(line, "child ready "); ok {
				childPID, _ = strconv.Atoi(value)
			} else {
				t.Fatalf("unexpected fixture output: %q", line)
			}
		case <-ctx.Done():
			t.Fatal("parent and child did not signal readiness")
		}
	}
	cancel()
	select {
	case err := <-wait:
		if err == nil || process.ExitCode() != -1 {
			t.Fatalf("canceled parent returned code %d / %v", process.ExitCode(), err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not reap the parent")
	}
	select {
	case err := <-eof:
		if err != nil {
			t.Fatal(err)
		}
		// The child shares the pipe and never closes it while running.
		pipeClosed = true
	case <-time.After(3 * time.Second):
		t.Fatal("the child still holds the output pipe after cancellation")
	}
}
