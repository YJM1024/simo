package chat

import (
	"bufio"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"simo/internal/platform/workspace"
)

type unitP9PendingMCPProbe struct {
	unitP9FakeToolProcess
	cancel   context.CancelFunc
	request  chan string
	stopping chan struct{}
	exited   chan struct{}
	stop     sync.Once
}

func (p *unitP9PendingMCPProbe) Start() error {
	go func() {
		defer close(p.exited)
		scanner := bufio.NewScanner(p.command.stdin)
		if scanner.Scan() {
			p.request <- scanner.Text()
			p.cancel()
		}
		<-p.stopping
	}()
	return nil
}

func (p *unitP9PendingMCPProbe) Wait() error {
	<-p.exited
	return nil
}

func (p *unitP9PendingMCPProbe) StopTree() { p.stop.Do(func() { close(p.stopping) }) }

func TestUnitP9MCPProbeClosesActivePipesAndReapsTheProcessOnCancellation(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	const ref = "MCP_FIXTURE_PROBE_TOKEN"
	t.Setenv(ref, "operator-configured-fixture-value")
	t.Setenv("P9_UNREFERENCED_FIXTURE_VALUE", "must-not-be-forwarded")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	child := &unitP9PendingMCPProbe{cancel: cancel, request: make(chan string, 1), stopping: make(chan struct{}), exited: make(chan struct{})}
	m := &Module{capabilities: newCapabilityStore(home, root), sandbox: &workspace.Policy{Home: home, Workspace: root}}
	m.launchTool = func(_ context.Context, cmd toolCommand) toolProcess {
		child.command = cmd
		return child
	}
	server := mcpServer{Transport: "stdio", command: unitP9Executable(t), envRefs: map[string]string{"FIXTURE_TOKEN": ref}}
	called := false
	if err := m.connectMCP(ctx, server, func(mcpClient, string) error { called = true; return nil }); err == nil || called || ctx.Err() != context.Canceled {
		t.Fatalf("cancelled handshake used a running client: used=%t error=%v context=%v", called, err, ctx.Err())
	}
	select {
	case raw := <-child.request:
		var call struct{ Method string }
		if err := json.Unmarshal([]byte(raw), &call); err != nil || call.Method != "initialize" {
			t.Fatalf("cancellation did not happen during an actual handshake: %q (%v)", raw, err)
		}
	default:
		t.Fatal("probe did not send a handshake before cancellation")
	}
	select {
	case <-child.exited:
	default:
		t.Fatal("probe returned before its child was reaped")
	}
	if !slices.Contains(child.command.env, "FIXTURE_TOKEN=operator-configured-fixture-value") ||
		slices.ContainsFunc(child.command.env, func(value string) bool { return strings.HasPrefix(value, "P9_UNREFERENCED_FIXTURE_VALUE=") }) {
		t.Fatalf("child authentication was not limited to the selected reference")
	}
}

func TestUnitP9MCPRegistryRetainsTheAllowlistBoundaryAfterConfigRepair(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	catalog := newCapabilityStore(home, root)
	manifest := filepath.Join(home, "mcp.local.json")
	settings := filepath.Join(home, "capabilities.local.json")
	entry := mcpServerConfig{ID: "fixture", Transport: "stdio", Command: unitP9Executable(t), AllowTools: []string{"unsupported name"}}
	unitP9Write(t, manifest, map[string][]mcpServerConfig{"servers": {entry}})
	if servers, err := catalog.readMCPConfig(); err == nil || len(servers) != 0 || !strings.Contains(err.Error(), "白名单的名称无效") {
		t.Fatalf("invalid entry reached the registry: %+v (%v)", servers, err)
	}
	entry.AllowTools = []string{"echo"}
	unitP9Write(t, manifest, map[string][]mcpServerConfig{"servers": {entry}})
	unitP9Write(t, settings, []bool{true})
	catalog.readSettingsLocked()
	servers, err := catalog.readMCPConfig()
	if err != nil || servers[entry.ID].Enabled || servers[entry.ID].Reason != "本地能力设置损坏" {
		t.Fatalf("registry exposed stale enablement after unreadable settings: %+v (%v)", servers, err)
	}
	unitP9Write(t, settings, map[string]bool{"mcp-server.fixture": true})
	catalog.readSettingsLocked()
	servers, err = catalog.readMCPConfig()
	if err != nil || !servers[entry.ID].Enabled || !slices.Equal(servers[entry.ID].allowed, []string{"echo"}) {
		t.Fatalf("repaired settings did not reapply the original whitelist: %+v (%v)", servers, err)
	}
}
