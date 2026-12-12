package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
	"simo/internal/platform/neutralize"
	"simo/internal/platform/workspace"
)

const (
	maxToolOutputBytes  = 64 * 1024
	maxGlobResults      = 100
	maxGrepMatches      = 250
	maxGrepFileBytes    = 2 << 20
	defaultShellTimeout = 120 * time.Second
)

type readStamp struct {
	Size    int64
	ModTime int64
}

type readGuard struct {
	mu   sync.Mutex
	seen map[string]readStamp
}

func newReadGuard() *readGuard { return &readGuard{seen: make(map[string]readStamp)} }

func (g *readGuard) key(sessionID, absPath string) string {
	return sessionID + "|" + filepath.Clean(absPath)
}

func (g *readGuard) record(sessionID, absPath string) {
	if g == nil {
		return
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return
	}
	g.mu.Lock()
	g.seen[g.key(sessionID, absPath)] = readStamp{Size: info.Size(), ModTime: info.ModTime().UnixNano()}
	g.mu.Unlock()
}

func (g *readGuard) check(sessionID, absPath string) (stale bool, observed bool) {
	if g == nil {
		return false, false
	}
	g.mu.Lock()
	stamp, ok := g.seen[g.key(sessionID, absPath)]
	g.mu.Unlock()
	if !ok {
		return false, false
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return true, true
	}
	return stamp.Size != info.Size() || stamp.ModTime != info.ModTime().UnixNano(), true
}

// toolDefinitions 是 M9 工具面；旧名由执行器内部映射，不再暴露两套 schema。
func toolDefinitions() []llm.Tool {
	escalation := `"sandbox_permissions":{"type":"string","description":"单次提权：read-only|workspace-write|danger-full-access（仅宽一档）"},"justification":{"type":"string","description":"提权理由（必填）"}`
	tools := []llm.Tool{
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        "read",
				Description: "读取文件（只读）。file_path 相对 workspace 或允许根；返回内容/分页。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"},"offset":{"type":"integer","description":"起始行，1-based"},"limit":{"type":"integer","description":"最多行数"}},"required":["file_path"]}`),
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        "glob",
				Description: "按 glob 模式找文件（只读）；pattern 如 **/*.go；默认 workspace。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string","description":"相对 workspace 的目录，默认 ."}},"required":["pattern"]}`),
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        "grep",
				Description: "在 workspace 内按正则搜索文本（只读）；返回文件:行:内容。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string"},"include":{"type":"string","description":"文件名 glob，如 *.go"}},"required":["pattern"]}`),
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        "write",
				Description: "写文件（默认进入审批；workspace 外需单次提权）。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"},"content":{"type":"string"},` + escalation + `},"required":["file_path","content"]}`),
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        "edit",
				Description: "对文件做字面替换（默认唯一匹配；需先 read）。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"},"old_string":{"type":"string"},"new_string":{"type":"string"},"replace_all":{"type":"boolean"},` + escalation + `},"required":["file_path","old_string","new_string"]}`),
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        "pwsh",
				Description: "执行一次性 PowerShell 命令（cwd=workspace；非零退出是正常结果，返回 [exit code: N]）。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"},"timeout_ms":{"type":"integer","description":"1-120000ms，默认 120000"},` + escalation + `},"required":["command"]}`),
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        "run_python",
				Description: "执行 Python 代码或 workspace 内脚本（cwd=workspace；返回 [exit code: N]）。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"code":{"type":"string"},"path":{"type":"string"},"args":{"type":"array","items":{"type":"string"}},"timeout_ms":{"type":"integer","description":"1-120000ms，默认 120000"},` + escalation + `}}`),
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        "make_pdf",
				Description: "把 Markdown/HTML 导出为 PDF（Chrome headless），写入 artifacts；需要审批。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"markdown":{"type":"string"},"html":{"type":"string"},"title":{"type":"string"},"filename":{"type":"string"}}}`),
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        "make_docx",
				Description: "把 Markdown 或段落块生成 DOCX（python-docx），写入 artifacts；需要审批。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"markdown":{"type":"string"},"blocks":{"type":"array","items":{"type":"object","properties":{"type":{"enum":["paragraph","heading","bullet"]},"text":{"type":"string"},"level":{"type":"integer","minimum":1,"maximum":9}},"required":["type","text"]}},"filename":{"type":"string"}},"anyOf":[{"required":["markdown"]},{"required":["blocks"]}]}`),
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        "make_xlsx",
				Description: "生成 XLSX（openpyxl），sheets:[{name,rows:[[...]]}]；需要审批。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"sheets":{"type":"array"},"filename":{"type":"string"}},"required":["sheets"]}`),
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        "make_pptx",
				Description: "生成 PPTX（python-pptx），slides:[{title,bullets:[]}]；需要审批。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"slides":{"type":"array"},"filename":{"type":"string"}},"required":["slides"]}`),
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        "make_image",
				Description: "生成图片（支持文字、SVG、PNG 或 png_base64），写入 artifacts；需要审批。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string"},"filename":{"type":"string"},"png_base64":{"type":"string"},"png":{"type":"string","description":"PNG 的 base64 或 data URI"},"svg":{"type":"string","description":"完整的 SVG XML"}}}`),
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        "web_search",
				Description: "网页搜索（DuckDuckGo HTML，失败回退 Bing），返回标题/URL/摘要；需要审批。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"count":{"type":"integer","description":"1-10，默认 5"}},"required":["query"]}`),
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        "web_fetch",
				Description: "抓取公开网页正文（http/https，SSRF 防护，≤2MB/15s）；需要审批。",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"},"max_bytes":{"type":"integer"},"format":{"type":"string"}},"required":["url"]}`),
			},
		},
	}
	for _, definition := range []struct {
		name, description string
		params            string
	}{
		{"actions_describe", "按需查看动作目录/完整 JSON Schema；传 name 看单个，传 namespace 看一组。", `{"type":"object","properties":{"name":{"type":"string"},"namespace":{"type":"string"}}}`},
		{"actions_invoke", "执行动作目录中的动作；name 为动作名，args 为参数对象。", `{"type":"object","properties":{"name":{"type":"string"},"args":{"type":"object"}},"required":["name"]}`},
	} {
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.FunctionDef{
				Name: definition.name, Description: definition.description,
				Parameters: json.RawMessage(definition.params),
			},
		})
	}
	return tools
}

func canonicalToolName(name string) string {
	switch strings.TrimSpace(name) {
	case "read_file":
		return "read"
	case "list_dir":
		return "glob"
	case "search_text":
		return "grep"
	case "write_file":
		return "write"
	case "delete_file", "delete":
		return "delete"
	default:
		return strings.TrimSpace(name)
	}
}

func normalizeToolArgs(tool string, args map[string]any) {
	_, hasFile := args["file_path"]
	if !hasFile {
		if value, ok := args["path"]; ok {
			args["file_path"] = value
		}
	}
	if tool == "glob" {
		if _, ok := args["pattern"]; !ok {
			if value, ok := args["path"]; ok {
				args["pattern"] = value
				// Older calls put a workspace-relative wildcard in path. Keep
				// the literal directory before it as the root for the usual checks.
				if raw, ok := value.(string); ok && filepath.IsLocal(raw) {
					if i := strings.IndexAny(raw, "*?"); i >= 0 {
						args["path"] = filepath.Dir(raw[:i] + "_")
					}
				}
			}
		}
	}
	if tool == "grep" {
		if _, ok := args["pattern"]; !ok {
			if value, ok := args["query"]; ok {
				args["pattern"] = value
			}
		}
	}
}

type toolAuthorization struct {
	allowed       bool
	needsApproval bool
	sandbox       string
	risk          string
	reason        string
	code          string
	escalated     bool
}

func (m *Module) authorizeTool(sessionID, tool string, args map[string]any) toolAuthorization {
	settings := m.currentPermissions(sessionID)
	auth := toolAuthorization{allowed: true, sandbox: settings.Sandbox, risk: "R0"}
	if resolved, handled := m.authorizeRegisteredCapability(sessionID, tool, args, auth); handled {
		return resolved
	}
	if tool == "catalog_list" || tool == "catalog_search" || tool == "catalog_load" {
		return auth
	}

	if tool == "actions_describe" {
		return toolAuthorization{allowed: true, sandbox: settings.Sandbox, risk: "R0"}
	}
	if tool == "actions_invoke" {
		actionName := stringArg(args, "name")
		definition, ok := coreaction.ResolveName(actionName)
		if !ok {
			return toolAuthorization{allowed: false, sandbox: settings.Sandbox, risk: "R0",
				reason: "未知动作: " + actionName, code: "unknown_action"}
		}
		if definition.Disabled {
			return toolAuthorization{allowed: false, sandbox: settings.Sandbox, risk: "R0",
				reason: "消息编辑/修改已禁用", code: "edit_disabled"}
		}
		if definition.Risk == "R4" || definition.Risk == "R5" {
			return toolAuthorization{allowed: false, sandbox: settings.Sandbox, risk: definition.Risk,
				reason: "破坏性动作必须人工确认", code: "denied_r4"}
		}
		if !m.capabilityActionEnabled(definition.Name) {
			return toolAuthorization{sandbox: settings.Sandbox, risk: definition.Risk, reason: "动作能力已禁用", code: "capability_disabled"}
		}
		if isPermissionMutation(definition.Name) {
			return toolAuthorization{sandbox: settings.Sandbox, risk: definition.Risk, reason: "权限变更需要用户操作", code: "human_decision_required"}
		}
		switch definition.Risk {
		case "R3":
			if settings.Approval == approvalNever {
				return toolAuthorization{sandbox: settings.Sandbox, risk: "R3", reason: "never 策略拒绝动作", code: "denied"}
			}
			return toolAuthorization{allowed: true, sandbox: settings.Sandbox, risk: "R3", needsApproval: true}
		}
		return toolAuthorization{allowed: true, sandbox: settings.Sandbox, risk: definition.Risk}
	}
	if definition, ok := coreaction.FindByTool(tool); ok {
		auth.risk = definition.Risk
		if definition.Risk == "R4" || definition.Risk == "R5" {
			return toolAuthorization{allowed: false, sandbox: auth.sandbox, risk: auth.risk,
				reason: "破坏性动作必须人工确认", code: "denied_r4"}
		}
		if !m.capabilityActionEnabled(definition.Name) {
			return toolAuthorization{sandbox: settings.Sandbox, risk: definition.Risk, reason: "动作能力已禁用", code: "capability_disabled"}
		}
		if isPermissionMutation(definition.Name) {
			return toolAuthorization{sandbox: settings.Sandbox, risk: definition.Risk, reason: "权限变更需要用户操作", code: "human_decision_required"}
		}
		switch definition.Risk {
		case "R3":
			auth.needsApproval = true
			if settings.Approval == approvalNever {
				return toolAuthorization{allowed: false, sandbox: auth.sandbox, risk: auth.risk,
					reason: "never 策略拒绝动作", code: "denied"}
			}
		}
		return auth
	}
	requested := strings.TrimSpace(stringArg(args, "sandbox_permissions"))
	justification := strings.TrimSpace(stringArg(args, "justification"))
	if requested != "" {
		if !validSandboxMode(requested) {
			return toolAuthorization{allowed: false, sandbox: settings.Sandbox, risk: "R4",
				reason: "sandbox_permissions 非法", code: "invalid_escalation"}
		}
		if !isOneStepWider(settings.Sandbox, requested) {
			return toolAuthorization{allowed: false, sandbox: settings.Sandbox, risk: "R4",
				reason: "提权只允许严格更宽一档", code: "invalid_escalation"}
		}
		if justification == "" {
			return toolAuthorization{allowed: false, sandbox: settings.Sandbox, risk: "R4",
				reason: "提权必须提供 justification", code: "justification_required"}
		}
		auth.sandbox = requested
		auth.escalated = true
		auth.needsApproval = true
		auth.risk = "R4"
	}

	switch tool {
	case "read", "glob", "grep":
		return auth
	case "write", "edit":
		if auth.sandbox == sandboxReadOnly {
			return m.sandboxDenied(auth, tool, "read-only 模式禁止写")
		}
		raw := stringArg(args, "file_path")
		if _, err := m.resolveToolWritePath(raw, auth.sandbox); err != nil {
			return m.sandboxDenied(auth, tool, err.Error())
		}
		auth.needsApproval = true
		if auth.risk == "R0" {
			auth.risk = "R1"
		}
	case "pwsh":
		if auth.sandbox == sandboxReadOnly {
			return m.sandboxDenied(auth, tool, "read-only 模式禁止执行")
		}
		auth.needsApproval = true
		auth.risk = "R2"
		if dangerousCommand(stringArg(args, "command")) {
			auth.risk = "R4"
		}
	case "run_python":
		if auth.sandbox == sandboxReadOnly {
			return m.sandboxDenied(auth, tool, "read-only 模式禁止执行 Python")
		}
		auth.needsApproval = true
		auth.risk = "R2"
	case "delete":
		return toolAuthorization{allowed: false, sandbox: auth.sandbox, risk: "R2",
			reason: "delete 工具被 deny（删除请经 pwsh 审批）", code: "denied_tool"}
	case "make_pdf", "make_docx", "make_xlsx", "make_pptx", "make_image":
		if auth.sandbox == sandboxReadOnly {
			return m.sandboxDenied(auth, tool, "read-only 模式禁止生成文件")
		}
		auth.needsApproval = true
		if auth.risk == "R0" {
			auth.risk = "R1"
		}
	case "web_search", "web_fetch":
		auth.needsApproval = true
		auth.risk = "R2"
	default:
		return toolAuthorization{allowed: false, sandbox: auth.sandbox, risk: "R0",
			reason: "未知工具", code: "unknown_tool"}
	}

	if auth.needsApproval {
		switch settings.Approval {
		case approvalNever:
			return toolAuthorization{allowed: false, sandbox: auth.sandbox, risk: auth.risk,
				reason: "never 模式下需审批动作直接拒绝（fail-closed）", code: "approval_required"}
		}
	}
	return auth
}

func (m *Module) sandboxDenied(auth toolAuthorization, tool, reason string) toolAuthorization {
	hint := "；如需越界，可用 sandbox_permissions=danger-full-access + justification 申请单次提权"
	return toolAuthorization{allowed: false, sandbox: auth.sandbox, risk: auth.risk,
		reason: "[sandbox: file access denied under " + auth.sandbox + " mode] " + reason + hint,
		code:   "sandbox_denied"}
}

func isOneStepWider(current, requested string) bool {
	order := map[string]int{sandboxReadOnly: 0, sandboxWorkspaceWrite: 1, sandboxFullAccess: 2}
	cur, okCur := order[current]
	req, okReq := order[requested]
	return okCur && okReq && req == cur+1
}

func isPermissionMutation(action string) bool {
	return action == "permission.set" || action == "permission.approve" || action == "permission.deny"
}

func dangerousCommand(command string) bool {
	lower := strings.ToLower(command)
	patterns := []string{
		"rm -rf", "rm -r", "del /", "rd /s", "rmdir /s", "format ", "format-volume", "clear-disk",
		"shutdown", "stop-computer", "restart-computer", "reg add", "reg delete", "set-itemproperty",
		"mkfs", "diskpart", "remove-item -recurse", "remove-item -force", "drop database",
	}
	for _, pattern := range patterns {
		if strings.Contains(lower, pattern) {
			return true
		}
	}
	return false
}

// executeTool 执行一个模型工具调用；任何失败都变成工具结果文本，不结束 turn。
func (m *Module) executeTool(ctx context.Context, sessionID string, call llm.ToolCall) string {
	started := time.Now()
	name := canonicalToolName(call.Function.Name)
	args := map[string]any{}
	if strings.TrimSpace(call.Function.Arguments) != "" {
		if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
			return "Error: 参数不是合法 JSON (code=bad_arguments)：请检查 JSON 后重试"
		}
	}
	if name == "capability_invoke" {
		id := stringArg(args, "id")
		parameters, ok := args["arguments"].(map[string]any)
		if !ok || !isExternalMCP(id) && !strings.HasPrefix(id, "cli_") {
			return "Error: 只能调用目录内的 CLI 或 MCP 能力 (code=bad_arguments)"
		}
		name, args = id, parameters
		call.Function.Name = id
	}
	// list_dir accepted a directory alone before glob added name filters.
	if strings.TrimSpace(call.Function.Name) == "list_dir" && strings.TrimSpace(stringArg(args, "path")) != "" {
		if _, provided := args["pattern"]; !provided {
			args["pattern"] = "*"
		}
	}
	normalizeToolArgs(name, args)
	auth := m.authorizeTool(sessionID, name, args)
	if !auth.allowed {
		result := fmt.Sprintf("Error: %s (code=%s)", auth.reason, auth.code)
		m.auditToolCall(ctx, sessionID, name, args, auth, result, started)
		return neutralize.Text(result)
	}
	if auth.needsApproval && !auth.escalated && !requiresCapabilityApprovalBinding(name) && m.currentPermissions(sessionID).Approval != approvalNever &&
		m.hasSessionGrant(ctx, sessionID, name, args) {
		auth.needsApproval = false
		ctx = withUserDelivery(ctx)
	}
	if auth.needsApproval {
		// 审批记录保留模型请求的原始工具名（M5 write_file 兼容）；执行时再 canonicalize。
		approval, err := m.createApproval(ctx, sessionID, strings.TrimSpace(call.Function.Name), args, auth.risk, auth.sandbox)
		if err != nil {
			result := fmt.Sprintf("Error: 创建审批失败: %v (code=approval_failed)", err)
			m.auditToolCall(ctx, sessionID, name, args, auth, result, started)
			return neutralize.Text(result)
		}
		m.auditEvent(ctx, eventlog.TypeToolCall, map[string]any{
			"tool": name, "sessionId": sessionID, "risk": auth.risk, "sandbox": auth.sandbox,
			"decision": "ask", "escalated": auth.escalated, "args": summarizeArgs(args),
		})
		return neutralize.Text(fmt.Sprintf("PENDING_APPROVAL approvalId=%s tool=%s；等待用户审批，尚未执行。",
			approval.ID, strings.TrimSpace(call.Function.Name)))
	}
	result := m.runTool(ctx, sessionID, name, args, auth.sandbox)
	result = m.limitToolOutput(result)
	m.auditToolCall(ctx, sessionID, name, args, auth, result, started)
	return neutralize.Text(result)
}

func (m *Module) auditToolCall(ctx context.Context, sessionID, tool string, args map[string]any, auth toolAuthorization, result string, started time.Time) {
	payload := map[string]any{
		"tool": tool, "sessionId": sessionID, "risk": auth.risk, "sandbox": auth.sandbox,
		"escalated": auth.escalated, "decision": toolDecision(auth), "durationMs": time.Since(started).Milliseconds(),
		"args": summarizeArgs(args), "result": auditToolResult(result),
	}
	switch tool {
	case "web_fetch":
		payload["url"] = auditWebURL(stringArg(args, "url"))
		payload["domain"] = urlHostKey(stringArg(args, "url"))
	case "web_search":
		payload["query"] = truncateRunes(redactAuditText(stringArg(args, "query")), 120)
	}
	if isFileGenerator(tool) {
		payload["filename"] = truncateRunes(redactAuditText(stringArg(args, "filename")), 100)
	}
	m.auditEvent(ctx, eventlog.TypeToolCall, payload)
}

func toolDecision(auth toolAuthorization) string {
	if !auth.allowed {
		return "deny"
	}
	if auth.needsApproval {
		return "ask"
	}
	return "allow"
}

func summarizeArgs(args map[string]any) string {
	redacted := make(map[string]any, len(args))
	for key, value := range args {
		switch key {
		case "content", "new_string", "old_string":
			redacted[key] = truncateRunes(redactAuditText(fmt.Sprint(value)), 200)
		case "command":
			redacted[key] = truncateRunes(redactAuditText(fmt.Sprint(value)), 500)
		case "code":
			redacted[key] = truncateRunes(redactAuditText(fmt.Sprint(value)), 500)
		default:
			redacted[key] = redactAuditValue(key, value)
		}
	}
	raw, _ := json.Marshal(redacted)
	return string(raw)
}

func auditWebURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	parsed.User, parsed.RawQuery, parsed.Fragment, parsed.ForceQuery = nil, "", "", false
	lowerPath := strings.ToLower(parsed.Path)
	if len(parsed.Path) > 100 || strings.Contains(lowerPath, "token") || strings.Contains(lowerPath, "secret") ||
		strings.Contains(lowerPath, "api_key") || strings.Contains(lowerPath, "apikey") {
		parsed.Path, parsed.RawPath = "", ""
	}
	return parsed.String()
}

var auditSecrets = regexp.MustCompile(`(?i)((?:api[-_ ]?key|access[-_ ]?token|token|secret|password|authorization)["']?\s*[=:]\s*)(?:bearer\s+)?[^&\s,;"']+|\bsk-(?:proj-)?[a-z0-9_-]{12,}`)

func redactAuditText(text string) string {
	return auditSecrets.ReplaceAllString(text, "${1}[redacted]")
}

func redactAuditValue(key string, value any) any {
	lower := strings.ToLower(key)
	for _, sensitive := range []string{"secret", "password", "token", "apikey", "api_key", "authorization", "credential"} {
		if strings.Contains(lower, sensitive) {
			return "[redacted]"
		}
	}
	switch value := value.(type) {
	case string:
		if lower == "url" {
			return auditWebURL(value)
		}
		return redactAuditText(value)
	case map[string]any:
		out := make(map[string]any, len(value))
		for name, field := range value {
			out[name] = redactAuditValue(name, field)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, field := range value {
			out[i] = redactAuditValue("", field)
		}
		return out
	default:
		return value
	}
}

func auditToolResult(result string) string {
	var structured map[string]any
	if json.Unmarshal([]byte(result), &structured) == nil && structured != nil {
		redacted := redactAuditValue("", structured)
		if !reflect.DeepEqual(structured, redacted) {
			if raw, err := json.Marshal(redacted); err == nil {
				result = string(raw)
			}
		}
	}
	return truncateRunes(redactAuditText(result), 500)
}

// runTool 是已授权/已审批后的实际执行入口。
func (m *Module) runTool(ctx context.Context, sessionID, tool string, args map[string]any, sandbox string) string {
	if result, handled := m.runRegisteredCapability(ctx, tool, args); handled {
		return result
	}
	if tool == "catalog_list" || tool == "catalog_search" || tool == "catalog_load" {
		return m.modelCatalog(ctx, sessionID, tool, args)
	}
	if tool == "actions_describe" {
		name := stringArg(args, "name")
		if name != "" {
			if definition, ok := coreaction.Find(name); ok && m.capabilityActionEnabled(definition.Name) {
				raw, _ := json.Marshal(m.publicActionPayload(definition))
				return string(raw)
			}
			return "Error: 未知动作 (code=unknown_action)"
		}
		namespace := stringArg(args, "namespace")
		list := make([]map[string]any, 0, 16)
		for _, definition := range coreaction.List() {
			if !m.capabilityActionEnabled(definition.Name) || namespace != "" && definition.Namespace != namespace {
				continue
			}
			status := m.publicActionPayload(definition)
			list = append(list, map[string]any{"name": definition.Name, "description": definition.Description,
				"available": status["available"], "reason": status["reason"],
				"risk": definition.Risk, "params": json.RawMessage(definition.Params)})
		}
		raw, _ := json.Marshal(map[string]any{"actions": list, "count": len(list)})
		return string(raw)
	}
	if tool == "actions_invoke" {
		name := stringArg(args, "name")
		definition, ok := coreaction.ResolveName(name)
		if !ok {
			return "Error: 未知动作 (code=unknown_action)"
		}
		if definition.Disabled {
			return "Error: 消息编辑/修改已禁用 (code=edit_disabled)"
		}
		name = definition.Name
		invokeArgs := map[string]any{}
		if rawArgs, ok := args["args"].(map[string]any); ok {
			invokeArgs = rawArgs
		} else {
			for key, value := range args {
				if key != "name" {
					invokeArgs[key] = value
				}
			}
		}
		data, err := m.executeAction(ctx, sessionID, name, invokeArgs)
		if err != nil {
			return fmt.Sprintf("Error: %v", err)
		}
		raw, _ := json.Marshal(data)
		return string(raw)
	}
	if definition, ok := coreaction.FindByTool(tool); ok {
		data, err := m.executeAction(ctx, sessionID, definition.Name, args)
		if err != nil {
			return fmt.Sprintf("Error: %v", err)
		}
		raw, _ := json.Marshal(data)
		return string(raw)
	}
	switch tool {
	case "read":
		return m.toolRead(ctx, sessionID, args, sandbox)
	case "glob":
		return m.toolGlob(args, sandbox)
	case "grep":
		return m.toolGrep(args, sandbox)
	case "write":
		return m.toolWrite(ctx, sessionID, args, sandbox)
	case "edit":
		return m.toolEdit(ctx, sessionID, args, sandbox)
	case "pwsh":
		return m.toolPwsh(ctx, args)
	case "run_python":
		return m.toolRunPython(ctx, sessionID, args, sandbox)
	case "make_pdf":
		return m.toolMakePDF(ctx, sessionID, args)
	case "make_docx", "make_xlsx", "make_pptx", "make_image":
		return m.toolMakeOffice(ctx, sessionID, tool, args)
	case "web_search", "web_fetch":
		return m.runPublicWebTool(ctx, sessionID, tool, args)
	default:
		return fmt.Sprintf("Error: 未知工具 %s (code=unknown_tool)", tool)
	}
}

func (m *Module) checkApprovalPolicy(sessionID, tool string, args map[string]any, sandbox string) error {
	name := canonicalToolName(tool)
	_, clean, err := m.approvedCapabilityArguments(context.Background(), name, args)
	if err != nil {
		return err
	}
	normalizeToolArgs(name, clean)
	auth := m.authorizeTool(sessionID, name, clean)
	if !auth.allowed || m.currentPermissions(sessionID).Approval == approvalNever || (sandbox != "" && auth.sandbox != sandbox) {
		return errors.New("当前权限已变更，请重新申请")
	}
	return nil
}

func (m *Module) executeApprovedTool(tool string, args map[string]any, sandbox, sessionID, taskID string) string {
	return m.runApprovedTool(withUserDelivery(context.WithValue(context.Background(), deliveryTaskKey{}, taskID)), tool, args, sandbox, sessionID)
}

func (m *Module) runApprovedTool(ctx context.Context, tool string, args map[string]any, sandbox, sessionID string) string {
	if err := m.checkApprovalPolicy(sessionID, tool, args, sandbox); err != nil {
		return "Error: " + err.Error() + " (code=denied)"
	}
	name := canonicalToolName(tool)
	ctx, args, err := m.approvedCapabilityArguments(ctx, name, args)
	if err != nil {
		return "Error: " + err.Error() + " (code=denied)"
	}
	normalizeToolArgs(name, args)
	if sandbox == "" {
		sandbox = m.currentPermissions(sessionID).Sandbox
	}
	if err := m.revalidateApproved(name, args, sandbox); err != nil {
		return neutralize.Text(err.Error())
	}
	result := m.runTool(ctx, sessionID, name, args, sandbox)
	result = m.limitToolOutput(result)
	return neutralize.Text(result)
}

func (m *Module) revalidateApproved(tool string, args map[string]any, sandbox string) error {
	if tool == "write" || tool == "edit" {
		if sandbox == sandboxReadOnly {
			return errors.New("Error: approved write denied under read-only (code=sandbox_denied)")
		}
		if _, err := m.resolveToolWritePath(stringArg(args, "file_path"), sandbox); err != nil {
			return fmt.Errorf("Error: %v (code=sandbox_denied)", err)
		}
	}
	if tool == "pwsh" && sandbox == sandboxReadOnly {
		return errors.New("Error: approved pwsh denied under read-only (code=sandbox_denied)")
	}
	if tool == "run_python" && sandbox == sandboxReadOnly {
		return errors.New("Error: approved run_python denied under read-only (code=sandbox_denied)")
	}
	if isFileGenerator(tool) &&
		sandbox == sandboxReadOnly {
		return errors.New("Error: approved file generation denied under read-only (code=sandbox_denied)")
	}
	return nil
}

func (m *Module) toolRead(ctx context.Context, sessionID string, args map[string]any, sandbox string) string {
	abs, err := m.resolveToolPath(stringArg(args, "file_path"), sandbox)
	if err != nil {
		return fmt.Sprintf("Error: %v (code=path_denied)", err)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return fmt.Sprintf("Error: 读取失败: %v (code=read_failed)", err)
	}
	m.reads.record(sessionID, abs)
	text := string(data)
	offset := intArg(args, "offset", 0)
	limit := intArg(args, "limit", 0)
	if offset > 0 || limit > 0 {
		lines := strings.Split(text, "\n")
		start := offset - 1
		if start < 0 {
			start = 0
		}
		if start > len(lines) {
			start = len(lines)
		}
		end := len(lines)
		if limit > 0 && start+limit < end {
			end = start + limit
		}
		text = strings.Join(lines[start:end], "\n")
	}
	return text
}

func (m *Module) toolGlob(args map[string]any, sandbox string) string {
	pattern := strings.TrimSpace(stringArg(args, "pattern"))
	if pattern == "" {
		return "Error: glob 需要 pattern (code=bad_arguments)"
	}
	base := stringArg(args, "path")
	if strings.TrimSpace(base) == "" {
		base = "."
	}
	root, err := m.resolveToolPath(base, sandbox)
	if err != nil {
		return fmt.Sprintf("Error: %v (code=path_denied)", err)
	}
	workspaceRoot, err := m.resolveToolPath(".", sandbox)
	if err != nil {
		return fmt.Sprintf("Error: %v (code=path_denied)", err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return fmt.Sprintf("Error: 目录不存在: %s (code=not_found)", base)
	}
	matches := make([]string, 0, 16)
	_ = filepath.WalkDir(root, func(filename string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(workspaceRoot, filename)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		matchedName, _ := path.Match(pattern, path.Base(rel))
		if matchedName || globMatch(pattern, rel) {
			matches = append(matches, rel)
		}
		if len(matches) >= maxGlobResults {
			return filepath.SkipAll
		}
		return nil
	})
	if len(matches) == 0 {
		return "（无匹配）"
	}
	sort.Strings(matches)
	return strings.Join(matches, "\n")
}

func (m *Module) toolGrep(args map[string]any, sandbox string) string {
	pattern := stringArg(args, "pattern")
	if strings.TrimSpace(pattern) == "" {
		return "Error: grep 需要 pattern (code=bad_arguments)"
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return fmt.Sprintf("Error: 正则非法: %v (code=bad_pattern)", err)
	}
	base := stringArg(args, "path")
	if strings.TrimSpace(base) == "" {
		base = "."
	}
	basePath, err := m.resolveToolPath(base, sandbox)
	if err != nil {
		return fmt.Sprintf("Error: %v (code=path_denied)", err)
	}
	workspaceRoot, err := m.resolveToolPath(".", sandbox)
	if err != nil {
		return fmt.Sprintf("Error: %v (code=path_denied)", err)
	}
	rootPath, configuredRoot, err := m.grepRoot(basePath, workspaceRoot, sandbox)
	if err != nil {
		return fmt.Sprintf("Error: %v (code=path_denied)", err)
	}
	start, err := filepath.Rel(rootPath, basePath)
	if err != nil || !filepath.IsLocal(start) {
		return fmt.Sprintf("Error: %v (code=path_denied)", workspace.ErrEscape)
	}
	root, err := openGrepStorage(rootPath)
	if err != nil {
		return "（无匹配）"
	}
	defer root.Close()
	prefix, err := filepath.Rel(workspaceRoot, rootPath)
	if err != nil {
		// An explicitly allowed path on a different volume has no workspace-relative name.
		prefix = "."
	}
	include := strings.TrimSpace(stringArg(args, "include"))
	return searchGrepFiles(root.FS(), func(name string) (io.ReadCloser, error) {
		file, err := workspace.OpenRegularFile(root, filepath.FromSlash(name), configuredRoot)
		if err != nil {
			return nil, err
		}
		return file, nil
	}, filepath.ToSlash(start), filepath.ToSlash(prefix), include, re)
}

func (m *Module) grepRoot(base, workspaceRoot, sandbox string) (string, string, error) {
	if isInsideAny(base, []string{workspaceRoot}) {
		return workspaceRoot, m.sandbox.Workspace, nil
	}
	if m.sandbox.Artifacts != "" {
		artifactRoot, err := canonicalizePath(m.sandbox.Artifacts)
		if err != nil && sandbox != sandboxFullAccess {
			return "", "", err
		}
		if err == nil && isInsideAny(base, []string{artifactRoot}) {
			return artifactRoot, m.sandbox.Artifacts, nil
		}
	}
	if sandbox == sandboxFullAccess {
		return filepath.Dir(base), "", nil
	}
	return "", "", workspace.ErrEscape
}

func openGrepStorage(rootPath string) (*os.Root, error) {
	absolute, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, err
	}
	volumeRoot := filepath.VolumeName(absolute) + string(filepath.Separator)
	relative, err := filepath.Rel(volumeRoot, absolute)
	if err != nil {
		return nil, err
	}
	return workspace.OpenStorageDir(volumeRoot, relative, false)
}

func searchGrepFiles(tree fs.FS, openFile func(string) (io.ReadCloser, error), start, prefix, include string, re *regexp.Regexp) string {
	var out strings.Builder
	matches := 0
	_ = fs.WalkDir(tree, start, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() && entry.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		if include != "" {
			if ok, _ := filepath.Match(include, entry.Name()); !ok {
				return nil
			}
		}
		file, err := openFile(name)
		if err != nil {
			return nil
		}
		data, err := io.ReadAll(io.LimitReader(file, maxGrepFileBytes+1))
		file.Close()
		if err != nil || len(data) > maxGrepFileBytes {
			return nil
		}
		rel := path.Join(prefix, name)
		for i, line := range strings.Split(string(data), "\n") {
			if !re.MatchString(line) {
				continue
			}
			out.WriteString(fmt.Sprintf("%s:%d: %s\n", rel, i+1, truncateRunes(line, 2000)))
			matches++
			if matches >= maxGrepMatches {
				return fs.SkipAll
			}
		}
		return nil
	})
	if matches == 0 {
		return "（无匹配）"
	}
	return out.String()
}

func (m *Module) toolWrite(ctx context.Context, sessionID string, args map[string]any, sandbox string) string {
	abs, err := m.resolveToolWritePath(stringArg(args, "file_path"), sandbox)
	if err != nil {
		return fmt.Sprintf("Error: %v (code=path_denied)", err)
	}
	if info, statErr := os.Stat(abs); statErr == nil && !info.IsDir() {
		if stale, observed := m.reads.check(sessionID, abs); !observed {
			return "Error: 写前未 read 该文件，请先 read (code=FS_NOT_OBSERVED)"
		} else if stale {
			return "Error: 文件在 read 后已变化，请重新 read (code=FS_STALE_VERSION)"
		}
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return fmt.Sprintf("Error: 创建目录失败: %v (code=write_failed)", err)
	}
	content := stringArg(args, "content")
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		return fmt.Sprintf("Error: 写入失败: %v (code=write_failed)", err)
	}
	m.reads.record(sessionID, abs)
	if isUserDeliveryContext(ctx) {
		if err := m.registerUserDeliveryFile(ctx, sessionID, abs); err != nil {
			return fmt.Sprintf("Error: 文件已写入，但登记交付物失败: %v (code=artifact_failed)", err)
		}
	}
	return fmt.Sprintf("OK: 已写入 %s（%d 字节）", stringArg(args, "file_path"), len(content))
}

func (m *Module) toolEdit(ctx context.Context, sessionID string, args map[string]any, sandbox string) string {
	abs, err := m.resolveToolWritePath(stringArg(args, "file_path"), sandbox)
	if err != nil {
		return fmt.Sprintf("Error: %v (code=path_denied)", err)
	}
	stale, observed := m.reads.check(sessionID, abs)
	if !observed {
		return "Error: edit 前未 read 该文件，请先 read (code=FS_NOT_OBSERVED)"
	}
	if stale {
		return "Error: 文件在 read 后已变化，请重新 read (code=FS_STALE_VERSION)"
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return fmt.Sprintf("Error: 读取失败: %v (code=read_failed)", err)
	}
	oldText := stringArg(args, "old_string")
	newText := stringArg(args, "new_string")
	if oldText == "" {
		return "Error: old_string 不能为空 (code=bad_arguments)"
	}
	count := strings.Count(string(data), oldText)
	if count == 0 {
		return "Error: old_string 未找到 (code=edit_no_match)"
	}
	replaceAll := boolArg(args, "replace_all")
	if count > 1 && !replaceAll {
		return "Error: old_string 匹配多处，请提供更多上下文或 replace_all=true (code=edit_ambiguous)"
	}
	updated := strings.ReplaceAll(string(data), oldText, newText)
	if !replaceAll {
		updated = strings.Replace(string(data), oldText, newText, 1)
	}
	if err := os.WriteFile(abs, []byte(updated), 0o644); err != nil {
		return fmt.Sprintf("Error: 写入失败: %v (code=write_failed)", err)
	}
	m.reads.record(sessionID, abs)
	if isUserDeliveryContext(ctx) {
		if err := m.registerUserDeliveryFile(ctx, sessionID, abs); err != nil {
			return fmt.Sprintf("Error: 文件已写入，但登记交付物失败: %v (code=artifact_failed)", err)
		}
	}
	return fmt.Sprintf("OK: 已编辑 %s（%d 处替换）", stringArg(args, "file_path"), count)
}

func (m *Module) limitToolOutput(text string) string {
	if len([]byte(text)) <= maxToolOutputBytes {
		return text
	}
	full := []byte(text)
	cut := maxToolOutputBytes
	for cut > 0 && !utf8.RuneStart(full[cut]) {
		cut--
	}
	inline := full[:cut]
	tail := string(full)
	if len(tail) > 512 {
		tail = tail[len(tail)-512:]
	}
	exitMarker := ""
	if idx := strings.LastIndex(tail, "[exit code:"); idx >= 0 {
		exitMarker = strings.TrimSpace(tail[idx:])
	}
	spillID := newID("spill")
	rel := filepath.ToSlash(filepath.Join("spill", spillID+".txt"))
	if m.sandbox != nil {
		if abs, err := m.sandbox.ResolveArtifact(rel); err == nil {
			_ = os.MkdirAll(filepath.Dir(abs), 0o755)
			if err := os.WriteFile(abs, full, 0o600); err == nil {
				result := string(inline) + fmt.Sprintf("\nOmitted %d bytes; full result at %s", len(full)-len(inline), abs)
				if exitMarker != "" {
					result += "\n" + exitMarker
				}
				return result
			}
		}
	}
	result := string(inline) + fmt.Sprintf("\nOmitted %d bytes (code=output_truncated)", len(full)-len(inline))
	if exitMarker != "" {
		result += "\n" + exitMarker
	}
	return result
}

func (m *Module) resolveToolWritePath(raw, sandbox string) (string, error) {
	path, err := m.resolveToolPath(raw, sandbox)
	if err != nil || m.sandbox == nil || m.sandbox.Artifacts == "" {
		return path, err
	}
	root, err := canonicalizePath(m.sandbox.Artifacts)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(root, path)
	if err == nil {
		area, taskScoped, err := workspace.ArtifactArea(filepath.ToSlash(relative), "", "")
		if err == nil && taskScoped && (area == "output" || area == "_internal") {
			return "", errors.New("已发布的任务产物只读，请修改工作区源文件")
		}
	}
	return path, nil
}

func (m *Module) resolveToolPath(raw, sandbox string) (string, error) {
	raw = normalizeWorkspaceToolPath(raw)
	if raw == "" {
		return "", errors.New("路径不能为空")
	}
	var abs string
	if filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" {
		abs = raw
	} else {
		if m.sandbox == nil || m.sandbox.Workspace == "" {
			return "", errors.New("workspace 未配置")
		}
		abs = filepath.Join(m.sandbox.Workspace, raw)
	}
	canonical, err := canonicalizePath(abs)
	if err != nil {
		return "", err
	}
	if sandbox == sandboxFullAccess {
		return canonical, nil
	}
	if m.sandbox == nil {
		return "", errors.New("workspace 未配置")
	}
	// Windows 的 t.TempDir() 可能返回 8.3 短路径；candidate 已被 EvalSymlinks 解析为长路径，
	// 若 roots 仍保留短路径，会误判为“不在允许根内”。统一按同一 canonical 规则比较。
	roots := []string{m.sandbox.Workspace, m.sandbox.Artifacts}
	for i, root := range roots {
		if root == "" {
			continue
		}
		canonicalRoot, err := canonicalizePath(root)
		if err != nil {
			return "", fmt.Errorf("规范化 workspace 失败: %w", err)
		}
		roots[i] = canonicalRoot
	}
	if !isInsideAny(canonical, roots) {
		return "", fmt.Errorf("[sandbox: file access denied under %s mode] %s 不在允许根内", sandbox, raw)
	}
	return canonical, nil
}

func canonicalizePath(abs string) (string, error) {
	abs = filepath.Clean(abs)
	existing := abs
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		existing = parent
	}
	realExisting, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", fmt.Errorf("规范化路径失败: %w", err)
	}
	rel, err := filepath.Rel(existing, abs)
	if err != nil {
		return "", err
	}
	return filepath.Clean(filepath.Join(realExisting, rel)), nil
}

func isInsideAny(candidate string, roots []string) bool {
	for _, root := range roots {
		if root == "" {
			continue
		}
		rel, err := filepath.Rel(filepath.Clean(root), candidate)
		if err != nil {
			continue
		}
		if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)) {
			return true
		}
	}
	return false
}

func globMatch(pattern, rel string) bool {
	pattern = filepath.ToSlash(pattern)
	rel = filepath.ToSlash(rel)
	if idx := strings.Index(pattern, "**/"); idx >= 0 {
		prefix := pattern[:idx]
		suffix := pattern[idx+3:]
		if prefix != "" && !strings.HasPrefix(rel, prefix) {
			return false
		}
		trimmed := strings.TrimPrefix(rel, prefix)
		if ok, _ := path.Match(suffix, trimmed); ok {
			return true
		}
		if ok, _ := path.Match(suffix, path.Base(trimmed)); ok {
			return true
		}
		return false
	}
	// Tool paths use slashes after normalization, including on Windows.
	matched, _ := path.Match(pattern, rel)
	return matched
}

func (m *Module) toolPwsh(ctx context.Context, args map[string]any) string {
	command := stringArg(args, "command")
	if strings.TrimSpace(command) == "" {
		return "Error: pwsh 需要 command (code=bad_arguments)"
	}
	timeout := defaultShellTimeout
	if ms := intArg(args, "timeout_ms", 0); ms > 0 {
		if ms < 1000 {
			ms = 1000
		}
		if ms > 120000 {
			ms = 120000
		}
		timeout = time.Duration(ms) * time.Millisecond
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var stdout, stderr strings.Builder
	options := toolCommand{
		executable: powerShellExecutable(), args: []string{"-NoProfile", "-NonInteractive", "-Command", command},
		env: sandboxEnvironment(m.sandboxHome()), stdout: &stdout, stderr: &stderr,
	}
	if m.sandbox != nil {
		options.dir = m.sandbox.Workspace
	}
	cmd := m.toolProcess(runCtx, options)
	if err := cmd.Start(); err != nil {
		return fmt.Sprintf("Error: 启动 pwsh 失败: %v (code=spawn_failed)", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	timedOut := false
	select {
	case <-waitCh:
		timedOut = runCtx.Err() != nil
	case <-runCtx.Done():
		timedOut = true
		cmd.StopTree()
		<-waitCh
	}
	exitCode := cmd.ExitCode()
	if timedOut {
		exitCode = -1
	}
	var combined strings.Builder
	combined.WriteString(stdout.String())
	if stderr.Len() > 0 {
		if combined.Len() > 0 && !strings.HasSuffix(combined.String(), "\n") {
			combined.WriteString("\n")
		}
		combined.WriteString("[stderr]\n")
		combined.WriteString(stderr.String())
	}
	if combined.Len() > 0 && !strings.HasSuffix(combined.String(), "\n") {
		combined.WriteString("\n")
	}
	if timedOut {
		combined.WriteString(fmt.Sprintf("Error: command timed out after %s (code=TIMEOUT)\n", timeout))
	}
	combined.WriteString(fmt.Sprintf("[exit code: %d]", exitCode))
	return combined.String()
}

func (m *Module) toolRunPython(ctx context.Context, sessionID string, args map[string]any, sandbox string) string {
	_ = sessionID
	python := m.pythonExecutable()
	if strings.TrimSpace(python) == "" {
		return "Error: 未找到 Python；请配置 SIMO_PYTHON 或 tools.python (code=python_missing)"
	}
	code := stringArg(args, "code")
	scriptPath := ""
	cleanup := func() {}
	if strings.TrimSpace(code) != "" {
		root, err := m.generatedTempRoot()
		if err != nil {
			return fmt.Sprintf("Error: 创建临时目录失败: %v (code=io_error)", err)
		}
		file, err := os.CreateTemp(root, "run-python-*.py")
		if err != nil {
			return fmt.Sprintf("Error: 创建临时脚本失败: %v (code=io_error)", err)
		}
		path := file.Name()
		if _, err := file.WriteString(code); err != nil {
			_ = file.Close()
			_ = os.Remove(path)
			return fmt.Sprintf("Error: 写入临时脚本失败: %v (code=io_error)", err)
		}
		if err := file.Close(); err != nil {
			_ = os.Remove(path)
			return fmt.Sprintf("Error: 写入临时脚本失败: %v (code=io_error)", err)
		}
		scriptPath = path
		cleanup = func() { _ = os.Remove(path) }
	} else {
		rawPath := stringArg(args, "path")
		if strings.TrimSpace(rawPath) == "" {
			return "Error: run_python 需要 code 或 path (code=bad_arguments)"
		}
		resolved, err := m.resolveToolPath(rawPath, sandbox)
		if err != nil {
			return fmt.Sprintf("Error: %v (code=path_denied)", err)
		}
		info, err := os.Stat(resolved)
		if err != nil || info.IsDir() {
			return "Error: Python 脚本不存在 (code=path_not_found)"
		}
		scriptPath = resolved
	}
	defer cleanup()

	timeout := defaultShellTimeout
	if ms := intArg(args, "timeout_ms", 0); ms > 0 {
		if ms < 1000 {
			ms = 1000
		}
		if ms > 120000 {
			ms = 120000
		}
		timeout = time.Duration(ms) * time.Millisecond
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	argv := []string{scriptPath}
	for _, arg := range stringArgs(args["args"]) {
		argv = append(argv, arg)
	}
	var stdout, stderr strings.Builder
	options := toolCommand{
		executable: python, args: argv, stdout: &stdout, stderr: &stderr,
		env: append(sandboxEnvironment(m.sandboxHome()), "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8"),
	}
	if m.sandbox != nil {
		options.dir = m.sandbox.Workspace
	}
	cmd := m.toolProcess(runCtx, options)
	if err := cmd.Start(); err != nil {
		return fmt.Sprintf("Error: 启动 Python 失败: %v (code=spawn_failed)", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	timedOut := false
	select {
	case <-waitCh:
		timedOut = runCtx.Err() != nil
	case <-runCtx.Done():
		timedOut = true
		cmd.StopTree()
		<-waitCh
	}
	exitCode := cmd.ExitCode()
	if timedOut {
		exitCode = -1
	}
	var combined strings.Builder
	combined.WriteString(stdout.String())
	if stderr.Len() > 0 {
		if combined.Len() > 0 && !strings.HasSuffix(combined.String(), "\n") {
			combined.WriteString("\n")
		}
		combined.WriteString("[stderr]\n")
		combined.WriteString(stderr.String())
	}
	if combined.Len() > 0 && !strings.HasSuffix(combined.String(), "\n") {
		combined.WriteString("\n")
	}
	if timedOut {
		combined.WriteString(fmt.Sprintf("Error: python timed out after %s (code=TIMEOUT)\n", timeout))
	}
	combined.WriteString(fmt.Sprintf("[exit code: %d]", exitCode))
	return combined.String()
}

func stringArgs(value any) []string {
	switch list := value.(type) {
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			out = append(out, fmt.Sprint(item))
		}
		return out
	case []string:
		return list
	case string:
		if strings.TrimSpace(list) != "" {
			return strings.Fields(list)
		}
	}
	return nil
}

func (m *Module) sandboxHome() string {
	if m.sandbox == nil {
		return ""
	}
	return m.sandbox.Home
}

func sandboxEnvironment(home string) []string {
	keys := []string{
		"PATH", "PATHEXT", "SystemRoot", "SystemDrive", "WINDIR", "COMSPEC",
		"TEMP", "TMP", "HOME", "USERPROFILE", "USERNAME", "APPDATA", "LOCALAPPDATA",
		"ProgramFiles", "ProgramFiles(x86)", "ProgramData", "PSModulePath",
		"PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS",
	}
	env := make([]string, 0, len(keys)+2)
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok && value != "" {
			env = append(env, key+"="+value)
		}
	}
	if home != "" {
		env = append(env, "SIMO_HOME="+home)
	}
	env = append(env, "SIMO_SHELL=1")
	return env
}

func normalizeWorkspaceToolPath(rel string) string {
	rel = strings.TrimSpace(rel)
	if strings.HasPrefix(rel, "workspace/") || strings.HasPrefix(rel, `workspace\`) {
		rel = rel[len("workspace/"):]
	}
	return rel
}

func stringArg(args map[string]any, key string) string {
	if value, ok := args[key].(string); ok {
		return value
	}
	return ""
}

func mapSliceArg(args map[string]any, key string) []map[string]any {
	items, ok := args[key].([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if object, ok := item.(map[string]any); ok {
			out = append(out, object)
		}
	}
	return out
}

func intArg(args map[string]any, key string, fallback int) int {
	switch value := args[key].(type) {
	case float64:
		return int(value)
	case int:
		return value
	case int64:
		return int(value)
	}
	return fallback
}

func boolArg(args map[string]any, key string) bool {
	if value, ok := args[key].(bool); ok {
		return value
	}
	return false
}

func truncateRunes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "..."
}
