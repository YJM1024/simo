package chat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"simo/internal/platform/config"

	"gopkg.in/yaml.v3"
)

const maxSkillBytes = 96 << 10

var capabilitySlug = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

type capability struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	Kind         string          `json:"kind"`
	Level        string          `json:"level"`
	ParentID     string          `json:"parentId,omitempty"`
	Version      string          `json:"version,omitempty"`
	Source       string          `json:"source,omitempty"`
	Status       string          `json:"status"`
	Scope        string          `json:"scope,omitempty"`
	Enabled      bool            `json:"enabled"`
	Available    bool            `json:"available"`
	Reason       string          `json:"reason,omitempty"`
	Risk         string          `json:"risk,omitempty"`
	Schema       json.RawMessage `json:"schema,omitempty"`
	Content      string          `json:"content,omitempty"`
	Dependencies []string        `json:"dependencies,omitempty"`
	Permissions  []string        `json:"permissions,omitempty"`
	scopeID      string
	toolName     string
	serverID     string
	fingerprint  string
	executable   string
	cli          *localCLI
}

type capabilityStore struct {
	home, workspace string
	once            sync.Once
	mu              sync.RWMutex
	runMu           sync.Mutex
	probes          sync.Map
	settings        map[string]bool
	nodes           map[string]capability
	servers         map[string]mcpServer
	revision        uint64
	problem         string
	mcpProblem      string
	cliProblem      string
}

var catalogCategories = []capability{
	{ID: "core", Name: "对话与会话", Level: "L0", Kind: "category"},
	{ID: "knowledge", Name: "记忆与检索", Level: "L0", Kind: "category"},
	{ID: "workspace", Name: "文件与工作区", Level: "L0", Kind: "category"},
	{ID: "automation", Name: "任务与自动化", Level: "L0", Kind: "category"},
	{ID: "external", Name: "外部能力", Level: "L0", Kind: "category"},
	{ID: "agent", Name: "智能体与团队", Level: "L0", Kind: "category"},
	{ID: "system", Name: "系统与诊断", Level: "L0", Kind: "category"},
	{ID: "core.interaction", Name: "会话动作", Level: "L1", Kind: "category", ParentID: "core"},
	{ID: "knowledge.memory", Name: "记忆动作", Level: "L1", Kind: "category", ParentID: "knowledge"},
	{ID: "workspace.native", Name: "原生工具", Level: "L1", Kind: "category", ParentID: "workspace"},
	{ID: "workspace.skills", Name: "Skills", Level: "L1", Kind: "category", ParentID: "workspace"},
	{ID: "automation.actions", Name: "自动化动作", Level: "L1", Kind: "category", ParentID: "automation"},
	{ID: "external.web", Name: "联网搜索与抓取", Level: "L1", Kind: "category", ParentID: "external"},
	{ID: "external.cli", Name: "CLI 白名单", Level: "L1", Kind: "category", ParentID: "external"},
	{ID: "external.mcp", Name: "MCP", Level: "L1", Kind: "category", ParentID: "external"},
	{ID: "agent.team", Name: "团队动作", Level: "L1", Kind: "category", ParentID: "agent"},
	{ID: "system.actions", Name: "系统动作", Level: "L1", Kind: "category", ParentID: "system"},
}

type cliRegistration struct{ id, executable, description string }

var registeredCLI = []cliRegistration{
	{"cli_go_version", "go", "查看本机 Go 工具链版本"},
	{"cli_git_version", "git", "查看本机 Git 工具版本"},
	{"cli_node_version", "node", "查看本机 Node.js 版本"},
}

func newCapabilityStore(home, workspace string) *capabilityStore {
	return &capabilityStore{home: home, workspace: workspace, settings: map[string]bool{},
		nodes: map[string]capability{}, servers: map[string]mcpServer{}}
}

func (c *capabilityStore) initialize() {
	c.once.Do(func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.readSettingsLocked()
		c.reloadLocalLocked()
	})
}

func (c *capabilityStore) readSettingsLocked() {
	c.settings, c.problem = map[string]bool{}, ""
	filename := filepath.Join(c.home, "capabilities.local.json")
	info, err := os.Lstat(filename)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256<<10 {
		c.problem = "本地能力设置必须为不超过 256 KiB 的普通文件"
		return
	}
	raw, err := os.ReadFile(filename)
	if err != nil {
		c.problem = "无法读取本地能力设置"
		return
	}
	var settings map[string]bool
	if json.Unmarshal(raw, &settings) != nil || settings == nil {
		c.problem = "本地能力设置损坏，已拒绝启动外部能力"
		return
	}
	c.settings = settings
}

func (c *capabilityStore) reloadLocalLocked() {
	previous := c.nodes
	c.nodes = map[string]capability{}
	for _, tool := range toolDefinitions() {
		name := tool.Function.Name
		parent, kind, risk := "workspace.native", "ncp", "R0"
		if strings.HasPrefix(name, "web_") {
			parent, kind, risk = "external.web", "web", "R2"
		} else if name == "write" || name == "edit" || isFileGenerator(name) {
			risk = "R1"
		} else if name == "pwsh" || name == "run_python" {
			risk = "R2"
		}
		c.addNode(capability{ID: name, Name: name, Description: tool.Function.Description, Kind: kind, ParentID: parent,
			Version: "1.0.0", Source: "builtin", Available: true, Enabled: true, Risk: risk, Schema: tool.Function.Parameters, toolName: name})
	}
	for _, item := range registeredCLI {
		path, err := exec.LookPath(item.executable)
		path, secure := c.trustedExecutable(path)
		node := capability{ID: item.id, Name: item.executable, Description: item.description, Kind: "cli", ParentID: "external.cli",
			Version: "1.0.0", Source: "builtin", Available: err == nil && secure, Risk: "R2", toolName: item.id,
			Schema: json.RawMessage(`{"type":"object","additionalProperties":false}`), executable: path}
		if !node.Available {
			node.Reason = "在受信可执行路径中未找到此工具"
		}
		c.addNode(node)
	}
	c.addActionNodes()
	c.discoverSkills()
	c.cliProblem = c.discoverLocalCLI()
	servers, err := c.readMCPConfig()
	if err != nil {
		c.servers = map[string]mcpServer{}
		c.mcpProblem = err.Error()
	} else {
		c.servers = servers
		c.mcpProblem = ""
		for _, node := range previous {
			if server, exists := servers[node.serverID]; node.Kind == "mcp" && exists && server.Enabled && servers[node.serverID].Available {
				c.addNode(node)
			}
		}
	}
	c.applyDependencies()
	c.bumpRevisionLocked()
}

func (c *capabilityStore) bumpRevisionLocked() {
	c.revision = max(c.revision+1, uint64(time.Now().UnixMilli()))
}

func (c *capabilityStore) addNode(node capability) {
	node.Level = "L2"
	if node.Scope == "" {
		node.Scope = "global"
	}
	if enabled, exists := c.settings[node.ID]; exists {
		node.Enabled = enabled
	}
	if node.Kind == "mcp" && !c.servers[node.serverID].Enabled {
		node.Enabled = false
	}
	if c.problem != "" && (node.Kind == "mcp" || node.Kind == "cli" || node.Kind == "skill") {
		node.Enabled = false
	}
	node.Status = "enabled"
	if !node.Available {
		node.Status = "unavailable"
	} else if !node.Enabled {
		node.Status = "disabled"
	}
	c.nodes[node.ID] = node
}

func (c *capabilityStore) trustedExecutable(name string) (string, bool) {
	if !filepath.IsAbs(name) {
		return "", false
	}
	name, err := filepath.EvalSymlinks(name)
	if err != nil {
		return "", false
	}
	for _, root := range []string{c.home, c.workspace} {
		resolved, err := filepath.EvalSymlinks(root)
		if err == nil {
			if rel, err := filepath.Rel(resolved, name); err == nil && filepath.IsLocal(rel) {
				return "", false
			}
		}
	}
	info, err := os.Stat(name)
	return name, err == nil && info.Mode().IsRegular()
}

type skillMetadata struct {
	Name         string   `yaml:"name"`
	Description  string   `yaml:"description"`
	Version      string   `yaml:"version"`
	Dependencies []string `yaml:"dependencies"`
	Permissions  []string `yaml:"permissions"`
	Scope        string   `yaml:"scope"`
	ScopeID      string   `yaml:"scopeId"`
}

func (c *capabilityStore) discoverSkills() {
	dir := filepath.Join(c.home, "skills")
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	folders, err := fsEntries(root)
	if err != nil {
		return
	}
	for i, entry := range folders {
		if i >= 300 {
			break
		}
		if !entry.IsDir() || !capabilitySlug.MatchString(entry.Name()) {
			continue
		}
		node := capability{ID: "skill." + entry.Name(), Name: entry.Name(), Description: "本地技能", Kind: "skill",
			ParentID: "workspace.skills", Source: "local", Risk: "R0"}
		meta, body, err := readSkill(root, entry.Name())
		if err != nil {
			node.Reason = err.Error()
		} else {
			node.Name, node.Description, node.Available = meta.Name, meta.Description, true
			node.Version, node.Dependencies, node.Permissions = meta.Version, meta.Dependencies, meta.Permissions
			node.Scope, node.scopeID = meta.Scope, meta.ScopeID
			hash := sha256.Sum256([]byte(body))
			node.fingerprint = hex.EncodeToString(hash[:])
			if node.Version == "" {
				node.Version = "local-" + hex.EncodeToString(hash[:6])
			}
		}
		c.addNode(node)
	}
}

func fsEntries(root *os.Root) ([]os.DirEntry, error) {
	folder, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer folder.Close()
	items, err := folder.ReadDir(301)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name() < items[j].Name() })
	return items, err
}

func readSkill(root *os.Root, name string) (skillMetadata, string, error) {
	var meta skillMetadata
	filename := filepath.Join(name, "SKILL.md")
	info, err := root.Lstat(filename)
	if errors.Is(err, os.ErrPermission) {
		return meta, "", errors.New("无法打开 SKILL.md")
	}
	if err != nil || !info.Mode().IsRegular() {
		return meta, "", errors.New("找不到普通的 SKILL.md")
	}
	file, err := root.Open(filename)
	if err != nil {
		return meta, "", errors.New("无法打开 SKILL.md")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxSkillBytes+1))
	if err != nil || len(raw) > maxSkillBytes {
		return meta, "", errors.New("SKILL.md 无法读取或超过 96 KiB")
	}
	doc := strings.ReplaceAll(strings.TrimPrefix(string(raw), "\uFEFF"), "\r\n", "\n")
	if !strings.HasPrefix(doc, "---\n") {
		return meta, "", errors.New("SKILL.md 缺少 YAML 元数据")
	}
	header, body, found := strings.Cut(strings.TrimPrefix(doc, "---\n"), "\n---\n")
	if !found || yaml.Unmarshal([]byte(header), &meta) != nil || meta.Name == "" || meta.Description == "" ||
		len(meta.Name) > 160 || len(meta.Description) > 1000 || len(meta.Version) > 128 ||
		!validCapabilityScope(meta.Scope, meta.ScopeID) {
		return meta, "", errors.New("SKILL.md 元数据无效")
	}
	return meta, strings.TrimSpace(body), nil
}

func validCapabilityScope(scope, id string) bool {
	switch scope {
	case "", "global":
		return id == ""
	case "agent", "session":
		return id != "" && len(id) <= 128
	}
	return false
}

func (c *capabilityStore) applyDependencies() {
	for pass := 0; pass < len(c.nodes); pass++ {
		changed := false
		for id, node := range c.nodes {
			if !node.Available {
				continue
			}
			for _, dependency := range node.Dependencies {
				key, version, _ := strings.Cut(dependency, "@")
				required, found := c.nodes[key]
				if key == id || !found || !required.Available || !required.Enabled || version != "" && required.Version != version {
					node.Available, node.Status, node.Reason = false, "unavailable", "依赖缺失、禁用或版本不匹配"
					c.nodes[id], changed = node, true
					break
				}
			}
		}
		if !changed {
			return
		}
	}
}

func (c *capabilityStore) saveEnabledLocked(id string, enabled bool) error {
	if c.problem != "" {
		return errors.New(c.problem)
	}
	updated := make(map[string]bool, len(c.settings)+1)
	for key, value := range c.settings {
		updated[key] = value
	}
	updated[id] = enabled
	raw, err := json.Marshal(updated)
	if err != nil {
		return err
	}
	if err := config.WritePrivateFile(filepath.Join(c.home, "capabilities.local.json"), raw); err != nil {
		return err
	}
	c.settings = updated
	return nil
}

func (c *capabilityStore) list() ([]capability, uint64, string) {
	c.initialize()
	c.mu.RLock()
	defer c.mu.RUnlock()
	list := make([]capability, 0, len(c.nodes))
	for _, node := range c.nodes {
		node.Schema = nil
		list = append(list, node)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	problem := c.problem
	if problem == "" {
		problem = c.cliProblem
	}
	return list, c.revision, problem
}

func (c *capabilityStore) find(id string) (capability, bool) {
	c.initialize()
	c.mu.RLock()
	defer c.mu.RUnlock()
	node, found := c.nodes[id]
	return node, found
}

func (c *capabilityStore) skillContent(node capability) (string, error) {
	dir := filepath.Join(c.home, "skills")
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return "", errors.New("技能目录已变化，请刷新能力目录")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	name := strings.TrimPrefix(node.ID, "skill.")
	info, err = root.Lstat(name)
	if err != nil || !info.IsDir() {
		return "", errors.New("技能目录已变化，请刷新能力目录")
	}
	meta, body, err := readSkill(root, name)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256([]byte(body))
	if meta.Version == "" {
		meta.Version = "local-" + hex.EncodeToString(hash[:6])
	}
	if meta.Scope == "" {
		meta.Scope = "global"
	}
	if meta.Version != node.Version || node.fingerprint != hex.EncodeToString(hash[:]) ||
		meta.Scope != node.Scope || meta.ScopeID != node.scopeID ||
		!slices.Equal(meta.Dependencies, node.Dependencies) || !slices.Equal(meta.Permissions, node.Permissions) {
		return "", errors.New("技能版本已变化，请刷新能力目录")
	}
	return body, nil
}

func (m *Module) runRegisteredCLI(ctx context.Context, node capability, args map[string]any) string {
	path, allowed := m.capabilities.trustedExecutable(node.executable)
	if !allowed || path != node.executable {
		return "Error: CLI 路径不可用 (code=cli_unavailable)"
	}
	processArgs := []string{"--version"}
	if node.ID == "cli_go_version" {
		processArgs[0] = "version"
	}
	if node.cli != nil {
		if !m.verifyLocalCLIApproval(ctx, node) {
			return "Error: CLI 配置变化或未获得本次批准 (code=denied)"
		}
		verified, err := m.localCLIArguments(node, args)
		if err != nil {
			return "Error: " + err.Error() + " (code=bad_arguments)"
		}
		processArgs = verified
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	output := &boundedToolBuffer{limit: maxToolOutputBytes - 128}
	process := m.toolProcess(ctx, toolCommand{executable: path, args: processArgs,
		dir: m.sandbox.Workspace, env: sandboxEnvironment(m.sandbox.Home), stdout: output, stderr: output})
	if err := process.Run(); err != nil {
		return fmt.Sprintf("Error: CLI 运行失败 (code=cli_failed) [exit code: %d]\n%s", process.ExitCode(), output.String())
	}
	return strings.TrimSpace(output.String())
}

type boundedToolBuffer struct {
	mu        sync.Mutex
	data      strings.Builder
	limit     int
	truncated bool
}

func (b *boundedToolBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := min(len(p), b.limit-b.data.Len())
	if n < len(p) {
		b.truncated = true
	}
	_, _ = b.data.Write(p[:n])
	return len(p), nil
}

func (b *boundedToolBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.truncated {
		return b.data.String() + "\n[CLI 输出达到大小上限，后续内容已截断]"
	}
	return b.data.String()
}
