package chat

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	mcpTimeout     = 12 * time.Second
	mcpMaxMessage  = 256 << 10
	mcpMaxSchema   = 16 << 10
	mcpMaxPages    = 10
	mcpMaxServers  = 16
	mcpMaxToolSize = 80
)

var mcpToolName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,79}$`)

type mcpServer struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Transport   string `json:"transport"`
	Enabled     bool   `json:"enabled"`
	Available   bool   `json:"available"`
	Reason      string `json:"reason,omitempty"`
	ToolCount   int    `json:"toolCount"`
	Scope       string `json:"scope"`
	ScopeID     string `json:"-"`
	LastChecked int64  `json:"lastCheckedAt,omitempty"`
	command     string
	url         string
	headerRefs  map[string]string
	envRefs     map[string]string
	args        []string
	allowed     []string
	version     string
}

type mcpServerConfig struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Transport  string            `json:"transport"`
	URL        string            `json:"url"`
	HeaderRefs map[string]string `json:"headerRefs"`
	EnvRefs    map[string]string `json:"envRefs"`
	Command    string            `json:"command"`
	Args       []string          `json:"args"`
	AllowTools []string          `json:"allowTools"`
	Scope      string            `json:"scope"`
	ScopeID    string            `json:"scopeId"`
}

func (c *capabilityStore) readMCPConfig() (map[string]mcpServer, error) {
	servers := map[string]mcpServer{}
	filename := filepath.Join(c.home, "mcp.local.json")
	info, err := os.Lstat(filename)
	if errors.Is(err, os.ErrNotExist) {
		return servers, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return nil, errors.New("MCP 配置必须为不超过 64 KiB 的本地普通文件")
	}
	raw, err := os.ReadFile(filename)
	if err != nil {
		return nil, errors.New("无法读取 MCP 配置")
	}
	var input struct {
		Servers []mcpServerConfig `json:"servers"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || !json.Valid(raw) || len(input.Servers) > mcpMaxServers {
		return nil, errors.New("MCP 配置格式无效")
	}
	for _, entry := range input.Servers {
		if !capabilitySlug.MatchString(entry.ID) || servers[entry.ID].ID != "" ||
			len(entry.Name) > 200 || !slices.Contains([]string{"stdio", "http", "sse"}, entry.Transport) || len(entry.Args) > 32 ||
			len(entry.AllowTools) == 0 || len(entry.AllowTools) > mcpMaxToolSize || !validCapabilityScope(entry.Scope, entry.ScopeID) {
			return nil, errors.New("MCP 服务需要唯一名称、受支持的传输和显式工具白名单")
		}
		for _, tool := range entry.AllowTools {
			if !mcpToolName.MatchString(tool) {
				return nil, errors.New("MCP 工具白名单的名称无效")
			}
		}
		command, allowed := c.trustedExecutable(entry.Command)
		// System shells and command interpreters can't be registered as MCP
		// servers. A local operator installs and selects an actual server.
		basename := strings.TrimSuffix(strings.ToLower(filepath.Base(command)), ".exe")
		if slices.Contains([]string{"sh", "bash", "zsh", "fish", "dash", "ksh", "cmd", "pwsh", "powershell", "env"}, basename) {
			allowed = false
		}
		reason := "MCP 可执行文件不可用或不在受信路径中"
		if entry.Transport != "stdio" {
			target, parseErr := url.Parse(entry.URL)
			allowed = parseErr == nil && target != nil && target.Scheme == "https" && target.User == nil &&
				target.RawQuery == "" && target.Fragment == "" && !isForbiddenWebHost(target.Hostname()) &&
				(target.Port() == "" || target.Port() == "443") && entry.Command == "" && len(entry.Args) == 0 && len(entry.EnvRefs) == 0
			reason = "MCP 网络端点必须使用公开 HTTPS"
		} else if entry.URL != "" || len(entry.HeaderRefs) != 0 {
			allowed = false
		}
		if !validMCPReferences(entry.HeaderRefs, entry.EnvRefs) {
			allowed, reason = false, "MCP 凭据引用无效"
		}
		server := mcpServer{ID: entry.ID, Name: entry.Name, Transport: entry.Transport, Scope: entry.Scope,
			ScopeID: entry.ScopeID, command: command, args: entry.Args, allowed: entry.AllowTools,
			url: entry.URL, headerRefs: entry.HeaderRefs, envRefs: entry.EnvRefs}
		if server.Name == "" {
			server.Name = server.ID
		}
		if server.Scope == "" {
			server.Scope = "global"
		}
		hashInput, _ := json.Marshal(entry)
		hash := sha256.Sum256(hashInput)
		server.version = hex.EncodeToString(hash[:8])
		if !allowed {
			server.command, server.url = "", ""
			server.Reason = reason
		} else if c.problem != "" {
			server.Reason = "本地能力设置损坏"
		} else if old, ok := c.servers[server.ID]; ok && old.version == server.version {
			server.Available, server.Reason, server.ToolCount, server.LastChecked = old.Available, old.Reason, old.ToolCount, old.LastChecked
		}
		server.Enabled = c.settings["mcp-server."+server.ID] && allowed && c.problem == ""
		servers[server.ID] = server
	}
	return servers, nil
}

var mcpEnvReference = regexp.MustCompile(`^MCP_[A-Z0-9_]{1,100}$`)

func validMCPReferences(headers, environment map[string]string) bool {
	if len(headers) > 4 || len(environment) > 12 {
		return false
	}
	for header, ref := range headers {
		if !slices.Contains([]string{"authorization", "x-api-key"}, strings.ToLower(header)) || !mcpEnvReference.MatchString(ref) {
			return false
		}
	}
	for key, ref := range environment {
		if !mcpEnvReference.MatchString(key) || !mcpEnvReference.MatchString(ref) {
			return false
		}
	}
	return true
}

type mcpClient interface {
	call(string, any, any) error
	notify(string) error
}

type mcpRPC struct {
	encoder *json.Encoder
	scanner *bufio.Scanner
	nextID  int64
}

type mcpMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

func (p *mcpRPC) call(method string, input, output any) error {
	p.nextID++
	id := p.nextID
	if err := p.encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": input}); err != nil {
		return errors.New("写入 MCP 请求失败")
	}
	// Bound notifications as well as size. Unexpected server-initiated work is
	// rejected so external services cannot prompt users or operate the model.
	for i := 0; i < 64 && p.scanner.Scan(); i++ {
		var reply mcpMessage
		if json.Unmarshal(p.scanner.Bytes(), &reply) != nil || reply.JSONRPC != "2.0" {
			return errors.New("MCP 返回了无效的 JSON-RPC 消息")
		}
		if reply.Method != "" {
			if len(reply.ID) == 0 {
				continue
			}
			response := map[string]any{"jsonrpc": "2.0", "id": reply.ID}
			if reply.Method == "ping" {
				response["result"] = map[string]any{}
			} else {
				response["error"] = map[string]any{"code": -32601, "message": "Unsupported method"}
			}
			if err := p.encoder.Encode(response); err != nil {
				return errors.New("写入 MCP 响应失败")
			}
			continue
		}
		var actual int64
		if json.Unmarshal(reply.ID, &actual) != nil || actual != id {
			return errors.New("MCP 响应 ID 不匹配")
		}
		if len(reply.Error) != 0 {
			return fmt.Errorf("MCP 拒绝 %s 请求", method)
		}
		if json.Unmarshal(reply.Result, output) != nil {
			return fmt.Errorf("MCP %s 返回的数据格式无效", method)
		}
		return nil
	}
	return errors.New("MCP 响应中断、超时或超过大小限制")
}

func (p *mcpRPC) notify(method string) error {
	return p.encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": method})
}

func (m *Module) connectMCP(ctx context.Context, server mcpServer, use func(mcpClient, string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if server.Transport != "stdio" {
		return m.connectMCPRemote(ctx, server, use)
	}
	executable, allowed := m.capabilities.trustedExecutable(server.command)
	if !allowed || executable != server.command {
		return errors.New("MCP 可执行文件已变化，请刷新配置")
	}
	ctx, cancel := context.WithTimeout(ctx, mcpTimeout)
	defer cancel()
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	defer inReader.Close()
	defer inWriter.Close()
	defer outReader.Close()
	defer outWriter.Close()
	environment := sandboxEnvironment(m.sandbox.Home)
	for key, ref := range server.envRefs {
		if value, ok := os.LookupEnv(ref); ok {
			environment = append(environment, key+"="+value)
		} else {
			return errors.New("MCP 引用的凭据不可用")
		}
	}
	process := m.toolProcess(ctx, toolCommand{executable: executable, args: server.args,
		dir: filepath.Dir(executable), env: environment, stdin: inReader, stdout: outWriter, stderr: io.Discard})
	if err := process.Start(); err != nil {
		return errors.New("MCP 本地进程无法启动")
	}
	stopWait := context.AfterFunc(ctx, func() {
		_ = inWriter.CloseWithError(ctx.Err())
		_ = inReader.CloseWithError(ctx.Err())
		_ = outReader.CloseWithError(ctx.Err())
		process.StopTree()
	})
	defer stopWait()
	done := make(chan struct{})
	go func() {
		_ = process.Wait()
		_ = outWriter.Close()
		_ = inReader.Close()
		close(done)
	}()
	defer func() {
		_ = inReader.Close()
		_ = inWriter.Close()
		_ = outReader.Close()
		process.StopTree()
		<-done
	}()
	rpc := &mcpRPC{encoder: json.NewEncoder(inWriter), scanner: bufio.NewScanner(outReader)}
	rpc.scanner.Buffer(make([]byte, 4096), mcpMaxMessage)
	return initializeMCPClient(rpc, func(client mcpClient, version string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return use(client, version)
	})
}

func initializeMCPClient(rpc mcpClient, use func(mcpClient, string) error) error {
	var hello struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
		ServerInfo      struct {
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := rpc.call("initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{},
		"clientInfo": map[string]string{"name": "simo", "version": "1.0.0"}}, &hello); err != nil {
		return err
	}
	if !slices.Contains([]string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}, hello.ProtocolVersion) ||
		hello.Capabilities["tools"] == nil {
		return errors.New("MCP 协议版本不兼容或缺少工具能力")
	}
	if httpRPC, ok := rpc.(*mcpHTTPClient); ok {
		httpRPC.version = hello.ProtocolVersion
	}
	if err := rpc.notify("notifications/initialized"); err != nil {
		return err
	}
	return use(rpc, hello.ServerInfo.Version)
}

var errMCPProbeBusy = errors.New("MCP 服务正在检查，请稍后重试")

func (m *Module) probeMCP(ctx context.Context, server mcpServer) ([]capability, error) {
	_, busy := m.capabilities.probes.LoadOrStore(server.ID, true)
	if busy {
		return nil, errMCPProbeBusy
	}
	defer m.capabilities.probes.Delete(server.ID)
	nodes := make([]capability, 0)
	err := m.connectMCP(ctx, server, func(rpc mcpClient, version string) error {
		cursor := ""
		seen := map[string]bool{}
		for page := 0; page < mcpMaxPages; page++ {
			var list struct {
				Tools []struct {
					Name        string          `json:"name"`
					Description string          `json:"description"`
					Schema      json.RawMessage `json:"inputSchema"`
				} `json:"tools"`
				NextCursor string `json:"nextCursor"`
			}
			parameters := map[string]string{}
			if cursor != "" {
				parameters["cursor"] = cursor
			}
			if err := rpc.call("tools/list", parameters, &list); err != nil {
				return err
			}
			for _, tool := range list.Tools {
				if !slices.Contains(server.allowed, tool.Name) || seen[tool.Name] {
					continue
				}
				if !validObjectSchema(tool.Schema) {
					return errors.New("MCP 工具的参数定义无效或超过上限")
				}
				seen[tool.Name] = true
				nodes = append(nodes, capability{ID: "mcp." + server.ID + "." + tool.Name, Name: tool.Name,
					Description: truncateRunes(tool.Description, 280), Source: "local", Kind: "mcp", ParentID: "external.mcp",
					Scope: server.Scope, scopeID: server.ScopeID, Risk: "R3", Version: truncateRunes(version, 48), Available: true, Enabled: server.Enabled,
					Permissions: []string{"mcp:invoke"}, Schema: tool.Schema, serverID: server.ID, toolName: tool.Name})
			}
			if list.NextCursor == "" {
				if len(nodes) == 0 {
					return errors.New("MCP 服务未导出白名单中的工具")
				}
				return nil
			}
			if list.NextCursor == cursor || len(list.NextCursor) > 512 {
				return errors.New("MCP 工具分页游标无效")
			}
			cursor = list.NextCursor
		}
		return errors.New("MCP 工具清单超过页数上限")
	})
	return nodes, err
}

func validObjectSchema(raw json.RawMessage) bool {
	var shape struct {
		Type string `json:"type"`
	}
	return len(raw) > 0 && len(raw) <= mcpMaxSchema && json.Unmarshal(raw, &shape) == nil && shape.Type == "object"
}

func (m *Module) runMCP(ctx context.Context, node capability, args map[string]any) string {
	m.capabilities.mu.RLock()
	server, found := m.capabilities.servers[node.serverID]
	m.capabilities.mu.RUnlock()
	if !found || !server.Enabled || !slices.Contains(server.allowed, node.toolName) ||
		ctx.Value(capabilityApprovalKey{}) != mcpBinding(node, server) {
		return "Error: MCP 已禁用或不可用 (code=capability_disabled)"
	}
	var result json.RawMessage
	err := m.connectMCP(ctx, server, func(rpc mcpClient, version string) error {
		if truncateRunes(version, 48) != node.Version {
			return errors.New("MCP 服务版本已变化，请刷新并重新申请")
		}
		return rpc.call("tools/call", map[string]any{"name": node.toolName, "arguments": args}, &result)
	})
	if err != nil {
		return "Error: " + err.Error() + " (code=mcp_failed)"
	}
	var outcome *struct {
		IsError bool `json:"isError"`
	}
	if json.Unmarshal(result, &outcome) != nil || outcome == nil {
		return "Error: MCP 返回无效结果 (code=mcp_failed)"
	}
	if outcome.IsError {
		return "Error: MCP 工具返回执行错误 (code=mcp_tool_failed)"
	}
	return string(result)
}

func (c *capabilityStore) updateMCPLocked(server mcpServer, nodes []capability, err error) mcpServer {
	for id, node := range c.nodes {
		if node.serverID == server.ID {
			delete(c.nodes, id)
		}
	}
	server.LastChecked, server.Available, server.ToolCount = time.Now().UnixMilli(), err == nil, 0
	server.Reason = ""
	c.servers[server.ID] = server
	if err != nil {
		server.Reason = err.Error()
	} else {
		server.ToolCount = len(nodes)
		for _, node := range nodes {
			node.Enabled = server.Enabled
			c.addNode(node)
		}
	}
	c.servers[server.ID] = server
	c.bumpRevisionLocked()
	return server
}

func isExternalMCP(name string) bool { return strings.HasPrefix(name, "mcp.") }

const capabilityApprovalField = "_simoCapabilityBinding"

type capabilityApprovalKey struct{}

func mcpBinding(node capability, server mcpServer) string {
	hash := sha256.Sum256([]byte(server.version + ":" + node.Version + ":" + string(node.Schema)))
	return hex.EncodeToString(hash[:])
}

func (c *capabilityStore) currentApprovalBinding(tool string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	node, found := c.nodes[tool]
	if isLocalCLI(tool) && found && node.Available && node.Enabled {
		return node.fingerprint
	}
	server, exists := c.servers[node.serverID]
	if !found || !exists || !node.Enabled || !server.Enabled {
		return ""
	}
	return mcpBinding(node, server)
}

func requiresCapabilityApprovalBinding(tool string) bool {
	return isExternalMCP(tool) || isLocalCLI(tool)
}

func (m *Module) encodeApprovalArguments(tool string, args map[string]any) ([]byte, error) {
	if requiresCapabilityApprovalBinding(tool) {
		if m.capabilities == nil {
			return nil, errors.New("能力不可用")
		}
		binding := m.capabilities.currentApprovalBinding(tool)
		if binding == "" {
			return nil, errors.New("能力配置已变化")
		}
		args = maps.Clone(args)
		args[capabilityApprovalField] = binding
	}
	return json.Marshal(args)
}

func (m *Module) approvedCapabilityArguments(ctx context.Context, tool string, args map[string]any) (context.Context, map[string]any, error) {
	if !requiresCapabilityApprovalBinding(tool) {
		return ctx, args, nil
	}
	binding, _ := args[capabilityApprovalField].(string)
	if binding == "" || m.capabilities == nil || binding != m.capabilities.currentApprovalBinding(tool) {
		return ctx, nil, errors.New("能力配置或工具版本已变化，请重新申请")
	}
	clean := maps.Clone(args)
	delete(clean, capabilityApprovalField)
	return context.WithValue(ctx, capabilityApprovalKey{}, binding), clean, nil
}
