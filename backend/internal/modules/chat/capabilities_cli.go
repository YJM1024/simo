package chat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type cliParameter struct {
	Type string   `json:"type"`
	Enum []string `json:"enum,omitempty"`
}

type localCLI struct {
	ID          string                  `json:"id"`
	Name        string                  `json:"name"`
	Description string                  `json:"description"`
	Command     string                  `json:"command"`
	Args        []string                `json:"args"`
	Parameters  map[string]cliParameter `json:"parameters"`
	Scope       string                  `json:"scope"`
	ScopeID     string                  `json:"scopeId"`
}

var cliValue = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._ -]{0,127}$`)

func (c *capabilityStore) discoverLocalCLI() string {
	path := filepath.Join(c.home, "cli.local.json")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return "CLI 白名单应为不超过 64 KiB 的本地文件"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "无法读取 CLI 白名单"
	}
	var input struct {
		Tools []localCLI `json:"tools"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || !json.Valid(raw) || len(input.Tools) > 24 {
		return "CLI 白名单格式无效"
	}
	seen := map[string]bool{}
	for _, entry := range input.Tools {
		if !capabilitySlug.MatchString(entry.ID) || seen[entry.ID] {
			return "CLI 白名单需要不重复的工具标识"
		}
		seen[entry.ID] = true
	}
	for _, entry := range input.Tools {
		c.addNode(c.localCLINode(entry))
	}
	return ""
}

func (c *capabilityStore) localCLINode(entry localCLI) capability {
	node := capability{ID: "cli_local_" + entry.ID, Name: entry.Name, Description: entry.Description, Kind: "cli",
		Source: "local", ParentID: "external.cli", Risk: "R3", Scope: entry.Scope, scopeID: entry.ScopeID,
		Permissions: []string{"sandbox:full-access", "approval:once"}, cli: &entry}
	if node.Name == "" {
		node.Name = entry.ID
	}
	path, trusted := c.trustedExecutable(entry.Command)
	if !trusted || !directCLIExecutable(path) {
		node.Reason = "CLI 必须是受信路径下的非解释器可执行程序"
		return node
	}
	if !validCapabilityScope(entry.Scope, entry.ScopeID) || len(entry.Name) > 100 || len(entry.Description) > 600 {
		node.Reason = "CLI 元数据或作用域无效"
		return node
	}
	schema, err := cliArgumentSchema(entry)
	if err != nil {
		node.Reason = err.Error()
		return node
	}
	raw, _ := json.Marshal(entry)
	version := sha256.Sum256(raw)
	node.Schema, node.Version, node.executable, node.Available = schema, "local-"+hex.EncodeToString(version[:6]), path, true
	node.fingerprint = hex.EncodeToString(version[:])
	return node
}

func directCLIExecutable(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".bat", ".cmd", ".ps1", ".vbs", ".js", ".py", ".sh":
		return false
	}
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(path)), ".exe")
	for _, interpreter := range []string{"sh", "bash", "zsh", "fish", "dash", "ksh", "cmd", "pwsh", "powershell", "env", "python", "py", "node", "ruby", "perl", "php", "deno", "bun", "osascript", "cscript", "wscript"} {
		if name == interpreter || interpreter == "python" && strings.HasPrefix(name, interpreter) {
			return false
		}
	}
	return true
}

func cliArgumentSchema(entry localCLI) (json.RawMessage, error) {
	properties := map[string]any{}
	required := make([]string, 0)
	if len(entry.Args) > 32 || len(entry.Parameters) > 12 {
		return nil, errors.New("CLI 参数过多")
	}
	for key, parameter := range entry.Parameters {
		if !capabilitySlug.MatchString(key) || !slices.Contains([]string{"text", "workspacePath", "integer"}, parameter.Type) || len(parameter.Enum) > 30 {
			return nil, errors.New("CLI 参数定义无效")
		}
		if parameter.Type != "text" && len(parameter.Enum) != 0 {
			return nil, errors.New("CLI 枚举只支持文本参数")
		}
		for _, value := range parameter.Enum {
			if !cliValue.MatchString(value) {
				return nil, errors.New("CLI 参数枚举包含非法值")
			}
		}
		form := map[string]any{"type": "string"}
		if parameter.Type == "integer" {
			form["type"] = "integer"
		}
		if parameter.Type == "workspacePath" {
			form["description"] = "工作区内已存在的相对路径"
		}
		if len(parameter.Enum) != 0 {
			form["enum"] = parameter.Enum
		}
		properties[key] = form
		required = append(required, key)
	}
	slices.Sort(required)
	used := map[string]bool{}
	for _, arg := range entry.Args {
		key, isParameter := cliPlaceholder(arg)
		if isParameter {
			if entry.Parameters[key].Type == "" {
				return nil, errors.New("CLI 参数模板引用了未知参数")
			}
			used[key] = true
		} else if len(arg) > 200 || strings.ContainsAny(arg, "\x00\r\n{}") {
			return nil, errors.New("CLI 参数模板必须逐个指定完整参数")
		}
	}
	if len(used) != len(entry.Parameters) {
		return nil, errors.New("CLI 参数模板未使用全部声明参数")
	}
	return json.Marshal(map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false})
}

func cliPlaceholder(argument string) (string, bool) {
	if strings.HasPrefix(argument, "{") && strings.HasSuffix(argument, "}") {
		key := argument[1 : len(argument)-1]
		return key, capabilitySlug.MatchString(key)
	}
	return "", false
}

func (m *Module) localCLIArguments(node capability, args map[string]any) ([]string, error) {
	resolved := make([]string, 0, len(node.cli.Args))
	for _, argument := range node.cli.Args {
		key, isParameter := cliPlaceholder(argument)
		if !isParameter {
			resolved = append(resolved, argument)
			continue
		}
		param := node.cli.Parameters[key]
		value := args[key]
		var translated string
		switch param.Type {
		case "text":
			text, ok := value.(string)
			if !ok || !cliValue.MatchString(text) || len(param.Enum) > 0 && !slices.Contains(param.Enum, text) {
				return nil, fmt.Errorf("CLI 参数 %s 不在允许范围", key)
			}
			translated = text
		case "integer":
			number, ok := value.(float64)
			if !ok || number < 0 || number > 1e9 || number != float64(int64(number)) {
				return nil, fmt.Errorf("CLI 参数 %s 必须为非负整数", key)
			}
			translated = strconv.FormatInt(int64(number), 10)
		case "workspacePath":
			text, ok := value.(string)
			text = filepath.FromSlash(text)
			if !ok || !filepath.IsLocal(text) || filepath.Clean(text) != text || strings.ContainsAny(text, "\x00\r\n") {
				return nil, fmt.Errorf("CLI 参数 %s 必须是工作区内的相对路径", key)
			}
			candidate, err := m.sandbox.ResolveWorkspace(text)
			if err != nil {
				return nil, err
			}
			root, err := os.OpenRoot(m.sandbox.Workspace)
			if err != nil {
				return nil, err
			}
			_, err = root.Stat(text)
			_ = root.Close()
			if err != nil {
				return nil, fmt.Errorf("CLI 参数 %s 的工作区路径不可访问", key)
			}
			canonical, err := filepath.EvalSymlinks(candidate)
			if err != nil {
				return nil, fmt.Errorf("CLI 参数 %s 的工作区路径不可访问", key)
			}
			workspace, err := filepath.EvalSymlinks(m.sandbox.Workspace)
			if err != nil {
				return nil, err
			}
			relative, err := filepath.Rel(workspace, canonical)
			if err != nil || !filepath.IsLocal(relative) {
				return nil, fmt.Errorf("CLI 参数 %s 越出工作区", key)
			}
			translated = canonical
		}
		resolved = append(resolved, translated)
	}
	return resolved, nil
}

func isLocalCLI(tool string) bool { return strings.HasPrefix(tool, "cli_local_") }

func (m *Module) verifyLocalCLIApproval(ctx context.Context, node capability) bool {
	return ctx.Value(capabilityApprovalKey{}) == node.fingerprint
}
