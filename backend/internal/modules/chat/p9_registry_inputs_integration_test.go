package chat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationP9ExternalCatalogFailsClosedAndRecoversFromLocalConfiguration(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const base = "/api/capabilities"
	const server = base + "/mcp/fixture"
	t.Setenv("MCP_P9_CATALOG_MODE", "echo")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := site.chat.sandbox.Home
	mcpPath := filepath.Join(home, "mcp.local.json")
	settingsPath := filepath.Join(home, "capabilities.local.json")
	configuration := mcpServerConfig{ID: "fixture", Transport: "stdio", Command: executable,
		Args: []string{"-test.run=^TestIntegrationP9MCPWireFixture$"}, AllowTools: []string{"echo"}}
	publishMCP := func(config mcpServerConfig) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"servers": []mcpServerConfig{config}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mcpPath, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	refresh := func() { p9Request(t, mux, "POST", base+"/refresh", nil, 200) }
	if err := os.Mkdir(mcpPath, 0700); err != nil {
		t.Fatal(err)
	}
	refresh()
	if rejected := p9Request(t, mux, "GET", base+"/mcp", nil, 409); !strings.Contains(fmt.Sprint(rejected["error"]), "64 KiB") {
		t.Fatalf("a directory was treated as live MCP configuration: %v", rejected)
	}
	if err := os.Remove(mcpPath); err != nil {
		t.Fatal(err)
	}
	configuration.EnvRefs = map[string]string{"MCP_FIXTURE_MODE": "UNSCOPED_SECRET"}
	for _, invalid := range []mcpServerConfig{
		configuration,
		{ID: "fixture", Transport: "http", URL: "https://mcp.fixture.test", AllowTools: []string{"echo"}, HeaderRefs: map[string]string{
			"Authorization": "MCP_AUTH", "X-Api-Key": "MCP_KEY", "authorization": "MCP_AUTH", "x-api-key": "MCP_KEY", "x-Api-Key": "MCP_KEY",
		}},
	} {
		publishMCP(invalid)
		refresh()
		servers := p9Request(t, mux, "GET", base+"/mcp", nil, 200)["servers"].([]any)
		if len(servers) != 1 || !strings.Contains(fmt.Sprint(servers[0]), "凭据引用无效") || strings.Contains(fmt.Sprint(servers), "UNSCOPED_SECRET") {
			t.Fatalf("invalid credential references were accepted or disclosed: %v", servers)
		}
		p9Request(t, mux, "PUT", server, map[string]bool{"enabled": true}, 409)
	}
	configuration.EnvRefs = map[string]string{"MCP_FIXTURE_MODE": "MCP_P9_CATALOG_MODE"}
	publishMCP(configuration)
	if err := os.WriteFile(settingsPath, []byte("unreadable local selections"), 0600); err != nil {
		t.Fatal(err)
	}
	refresh()
	if rejected := p9Request(t, mux, "GET", base+"/mcp", nil, 200)["servers"].([]any); len(rejected) != 1 ||
		!strings.Contains(fmt.Sprint(rejected[0]), "本地能力设置损坏") || !strings.Contains(fmt.Sprint(rejected[0]), "enabled:false") {
		t.Fatalf("the MCP registry started while operator selections were unreadable: %v", rejected)
	}
	if err := os.WriteFile(settingsPath, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	refresh()
	p9Request(t, mux, "PUT", server, map[string]bool{"enabled": true}, 200)
	echo := p9Request(t, mux, "GET", base+"/mcp.fixture.echo", nil, 200)["capability"].(map[string]any)
	if echo["available"] != true || echo["enabled"] != true {
		t.Fatalf("the trusted local MCP server did not return its real catalog after repair: %v", echo)
	}

	workspaceBin := filepath.Join(site.chat.sandbox.Workspace, "tools")
	if err := os.Mkdir(workspaceBin, 0700); err != nil {
		t.Fatal(err)
	}
	name := "go"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(workspaceBin, name), []byte("workspace document, never a registered executable"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", workspaceBin)
	refresh()
	const goTool = base + "/cli_go_version"
	node := p9Request(t, mux, "GET", goTool, nil, 200)["capability"].(map[string]any)
	if node["available"] != false || !strings.Contains(fmt.Sprint(node["reason"]), "受信可执行路径") {
		t.Fatalf("a workspace file was presented as a trusted runtime: %v", node)
	}
	p9Request(t, mux, "PUT", goTool, map[string]bool{"enabled": true}, 409)
	t.Setenv("PATH", filepath.Join(runtime.GOROOT(), "bin"))
	refresh()
	p9Request(t, mux, "PUT", goTool, map[string]bool{"enabled": true}, 200)
	pending := p9Request(t, mux, "POST", goTool+"/run", map[string]string{"sessionId": site.work}, 202)
	out := p9Request(t, mux, "POST", "/api/approvals/"+pending["approvalId"].(string), map[string]string{"decision": "allow_once"}, 200)
	if !strings.HasPrefix(fmt.Sprint(out["result"]), "go version ") {
		t.Fatalf("the repaired trusted runtime did not execute the approved fixed command: %v", out)
	}
}

func TestIntegrationP9RegistrySurfacesMalformedLocalDocumentsAndUsesOnlyRepairedConfiguration(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const base = "/api/capabilities"
	const good = "skill.review-playbook"
	const contents = "以交接账册中的实际签收记录为准。"
	const header = "\ufeff---\r\nname: Review playbook\r\ndescription: Validate ledger\r\nversion: 2.1.0\r\n---\r\n"
	home := site.chat.sandbox.Home
	p9InstallSkill(t, home, "review-playbook", header+contents)
	p9InstallSkill(t, home, "unstructured", "a standalone note without metadata")
	p9InstallSkill(t, home, "large", header+strings.Repeat("x", maxSkillBytes))
	if err := os.Mkdir(filepath.Join(home, "skills", "missing"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(file, raw string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, file), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("cli.local.json", `{"tools":[{"id":"duplicate"},{"id":"duplicate"}]}`)
	write("mcp.local.json", `{"servers":[{"id":"test","transport":"sse","url":"https://mcp.fixture.test","allowTools":["tool with spaces"]}]}`)
	refresh := func() map[string]any {
		t.Helper()
		return p9Request(t, mux, "POST", base+"/refresh", nil, 200)
	}
	detail := func(id string) map[string]any {
		t.Helper()
		return p9Request(t, mux, "GET", base+"/"+id, nil, 200)["capability"].(map[string]any)
	}
	set := func(id string, enabled bool, status int) {
		t.Helper()
		p9Request(t, mux, "PUT", base+"/"+id, map[string]bool{"enabled": enabled}, status)
	}
	if status := refresh(); !strings.Contains(fmt.Sprint(status["problem"]), "不重复的工具标识") {
		t.Fatalf("CLI configuration diagnostics were hidden: %v", status)
	}
	mcpError := p9Request(t, mux, "GET", base+"/mcp", nil, 409)
	if !strings.Contains(fmt.Sprint(mcpError["error"]), "白名单的名称无效") {
		t.Fatalf("invalid MCP tool name was registered silently: %v", mcpError)
	}
	write("cli.local.json", strings.Repeat(" ", 64<<10+1))
	if status := refresh(); !strings.Contains(fmt.Sprint(status["problem"]), "64 KiB") {
		t.Fatalf("oversized CLI settings were accepted: %v", status)
	}
	write("cli.local.json", `{"tools":[],"unrecognized":true}`)
	if status := refresh(); !strings.Contains(fmt.Sprint(status["problem"]), "CLI 白名单格式无效") {
		t.Fatalf("invalid CLI settings structure was accepted: %v", status)
	}
	write("mcp.local.json", `{"servers":[{"id":"nonexistent","transport":"unsupported","allowTools":["echo"]}]}`)
	refresh()
	if rejected := p9Request(t, mux, "GET", base+"/mcp", nil, 409); !strings.Contains(fmt.Sprint(rejected["error"]), "受支持的传输") {
		t.Fatalf("unknown MCP transport was not surfaced: %v", rejected)
	}
	for _, row := range []struct{ id, reason string }{
		{"skill.unstructured", "缺少 YAML"},
		{"skill.large", "超过 96 KiB"},
		{"skill.missing", "找不到普通的 SKILL.md"},
	} {
		node := detail(row.id)
		if node["available"] != false || node["enabled"] != false || !strings.Contains(fmt.Sprint(node["reason"]), row.reason) {
			t.Fatalf("malformed input was presented as an executable skill: %v", node)
		}
		set(row.id, true, 409)
	}
	set(good, true, 200)
	if node := detail(good); node["content"] != contents || node["version"] != "2.1.0" {
		t.Fatalf("valid portable skill did not preserve its document: %v", node)
	}
	goodFile := filepath.Join(home, "skills", "review-playbook", "SKILL.md")
	if err := os.Rename(goodFile, goodFile+".bak"); err != nil {
		t.Fatal(err)
	}
	if stale := p9Request(t, mux, "GET", base+"/"+good, nil, 409); !strings.Contains(fmt.Sprint(stale["error"]), "SKILL.md") {
		t.Fatalf("removing a loaded skill returned an old body or a misleading error: %v", stale)
	}
	if err := os.Rename(goodFile+".bak", goodFile); err != nil {
		t.Fatal(err)
	}
	write("capabilities.local.json", strings.Repeat(" ", 256<<10+1))
	if status := refresh(); !strings.Contains(fmt.Sprint(status["problem"]), "256 KiB") {
		t.Fatalf("oversized local selection file was silently accepted: %v", status)
	}
	if hidden := detail(good); hidden["content"] != nil || hidden["enabled"] != false {
		t.Fatalf("damaged local settings exposed enabled skill content: %v", hidden)
	}
	set(good, true, 500)
	write("capabilities.local.json", `{}`)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	operatorTools := t.TempDir()
	script, interpreter := filepath.Join(operatorTools, "hook.cmd"), filepath.Join(operatorTools, "cmd.exe")
	for _, fixture := range []string{script, interpreter} {
		if err := os.WriteFile(fixture, []byte("local registration fixture only"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	local := []localCLI{
		{ID: "review", Command: executable, Args: []string{"{label}"}, Parameters: map[string]cliParameter{"label": {Type: "integer", Enum: []string{"3"}}}},
		{ID: "list", Name: "List saved review metadata", Command: executable},
		{ID: "not_installed", Command: filepath.Join(home, "missing-executable")},
		{ID: "new_scope", Command: executable, Scope: "unsupported"},
		{ID: "many_parameters", Command: executable, Args: make([]string, 33)},
		{ID: "unsupported_type", Command: executable, Args: []string{"{label}"}, Parameters: map[string]cliParameter{"label": {Type: "array"}}},
		{ID: "invalid_enum", Command: executable, Args: []string{"{label}"}, Parameters: map[string]cliParameter{"label": {Type: "text", Enum: []string{"-invalid"}}}},
		{ID: "unknown_placeholder", Command: executable, Args: []string{"{label}"}},
		{ID: "partial_placeholder", Command: executable, Args: []string{"--label={label}"}, Parameters: map[string]cliParameter{"label": {Type: "text"}}},
		{ID: "unused_parameter", Command: executable, Parameters: map[string]cliParameter{"label": {Type: "text"}}},
		{ID: "script", Command: script},
		{ID: "interpreter", Command: interpreter},
	}
	manifest, err := json.Marshal(map[string]any{"tools": local})
	if err != nil {
		t.Fatal(err)
	}
	write("cli.local.json", string(manifest))
	write("mcp.local.json", `{"servers":[
		{"id":"plain","transport":"http","url":"http://mcp.fixture.test","allowTools":["echo"]},
		{"id":"secret","transport":"http","url":"https://mcp.fixture.test","allowTools":["echo"],"headerRefs":{"Authorization":"PRIVATE_FIXTURE_ENV"}}
	]}`)
	if status := refresh(); status["problem"] != "" {
		t.Fatalf("repaired local registry did not reload: %v", status)
	}
	servers := p9Request(t, mux, "GET", base+"/mcp", nil, 200)["servers"].([]any)
	if len(servers) != 2 || !strings.Contains(fmt.Sprint(servers[0]), "公开 HTTPS") ||
		!strings.Contains(fmt.Sprint(servers[1]), "凭据引用无效") || strings.Contains(fmt.Sprint(servers), "PRIVATE_FIXTURE_ENV") {
		t.Fatalf("MCP registry failed to diagnose the rejected configuration safely: %v", servers)
	}
	set("mcp/plain", true, 409)
	set("mcp/secret", true, 409)
	mcpOperators, err := json.Marshal(map[string]any{"servers": []map[string]any{
		{"id": "interpreter", "transport": "stdio", "command": interpreter, "allowTools": []string{"echo"}},
		{"id": "confused", "transport": "stdio", "url": "https://public.fixture.test/mcp", "command": executable, "allowTools": []string{"echo"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	write("mcp.local.json", string(mcpOperators))
	refresh()
	for _, id := range []string{"interpreter", "confused"} {
		set("mcp/"+id, true, 409)
	}
	for _, invalid := range []struct{ id, reason string }{
		{"review", "枚举只支持文本"}, {"not_installed", "受信路径"}, {"new_scope", "作用域无效"},
		{"many_parameters", "参数过多"}, {"unsupported_type", "参数定义无效"}, {"invalid_enum", "参数枚举包含非法值"},
		{"unknown_placeholder", "引用了未知参数"}, {"partial_placeholder", "逐个指定完整参数"}, {"unused_parameter", "未使用全部声明参数"},
		{"script", "非解释器可执行程序"}, {"interpreter", "非解释器可执行程序"},
	} {
		id := "cli_local_" + invalid.id
		node := detail(id)
		if node["available"] != false || node["enabled"] != false || !strings.Contains(fmt.Sprint(node["reason"]), invalid.reason) {
			t.Fatalf("invalid CLI definition could be used: %v", node)
		}
		set(id, true, 409)
	}
	if node := detail("cli_local_list"); node["available"] != true {
		t.Fatalf("valid CLI record disappeared with an unrelated error: %v", node)
	}
	set(good, true, 200)
	cfg := filepath.Join(home, "capabilities.local.json")
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	set(good, false, 500)
	if intact := detail(good); intact["enabled"] != true || intact["content"] != contents {
		t.Fatalf("an unsuccessful settings write changed the published capability: %v", intact)
	}
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	set(good, false, 200)
	if disabled := detail(good); disabled["enabled"] != false || disabled["content"] != nil {
		t.Fatalf("repair did not allow disabling the capability: %v", disabled)
	}
}

func TestIntegrationP9SkillReloadNeverServesMissingOrChangedAuthorizedInstructions(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const base = "/api/capabilities"
	const checklist = "skill.checklist"
	const dependent = "skill.follow-through"
	const original = "使用已批准的核查表。"
	const revised = "使用重新验证后的核查表。"
	const header = "---\nname: Review checklist\ndescription: Approved local checklist\nversion: 1.0.0\n---\n"
	home := site.chat.sandbox.Home
	p9InstallSkill(t, home, "checklist", header+original)
	p9InstallSkill(t, home, "follow-through", "---\nname: Follow-through\ndescription: Depends on the checklist\ndependencies: [skill.checklist@1.0.0]\n---\n最后检查回执。")
	req := func(method, id string, status int) map[string]any {
		t.Helper()
		var body any
		if method == "PUT" {
			body = map[string]bool{"enabled": true}
		}
		return p9Request(t, mux, method, base+"/"+id, body, status)
	}
	req("PUT", checklist, 200)
	req("PUT", dependent, 200)
	root := filepath.Join(home, "skills")
	parked := filepath.Join(home, "parked-skills")
	if err := os.Rename(root, parked); err != nil {
		t.Fatal(err)
	}
	stale := req("GET", checklist, 409)
	if !strings.Contains(fmt.Sprint(stale["error"]), "技能目录已变化") || strings.Contains(fmt.Sprint(stale), original) {
		t.Fatalf("removed skill directory returned its previous authorized body: %v", stale)
	}
	if err := os.Rename(parked, root); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(root, "checklist")
	parked = filepath.Join(root, ".checklist-parked")
	if err := os.Rename(directory, parked); err != nil {
		t.Fatal(err)
	}
	req("GET", checklist, 409)
	req("POST", "refresh", 200)
	node := req("GET", dependent, 200)["capability"].(map[string]any)
	if node["available"] != false || node["content"] != nil || node["reason"] == "" {
		t.Fatalf("dependency removal revealed stale executable instructions: %v", node)
	}
	if err := os.Rename(parked, directory); err != nil {
		t.Fatal(err)
	}
	req("POST", "refresh", 200)
	content := req("GET", checklist, 200)["capability"].(map[string]any)
	if content["content"] != original {
		t.Fatalf("restored version did not recover its known body: %v", content)
	}
	p9InstallSkill(t, home, "checklist", header+revised)
	rejected := req("GET", checklist, 409)
	if !strings.Contains(fmt.Sprint(rejected["error"]), "技能版本已变化") {
		t.Fatalf("changed body bypassed the catalog fingerprint: %v", rejected)
	}
	req("POST", "refresh", 200)
	content = req("GET", checklist, 200)["capability"].(map[string]any)
	if content["content"] != revised || content["version"] != "1.0.0" {
		t.Fatalf("explicit refresh did not load the current fingerprint: %v", content)
	}
	node = req("GET", dependent, 200)["capability"].(map[string]any)
	if node["available"] != true || node["enabled"] != true || node["content"] != "最后检查回执。" {
		t.Fatalf("dependency repair lost the prior local selection: %v", node)
	}
	scopedHeader := strings.Replace(header, "\nversion: 1.0.0\n",
		"\nversion: 1.0.0\nscope: session\nscopeId: "+site.work+"\n", 1)
	p9InstallSkill(t, home, "checklist", scopedHeader+revised)
	req("GET", checklist, 409)
	if exposed := site.chat.modelCatalog(t.Context(), "main", "catalog_load", map[string]any{"id": checklist}); strings.Contains(exposed, revised) {
		t.Fatalf("unchanged skill body was served with the stale wider scope: %s", exposed)
	}
	req("POST", "refresh", 200)
	if result := site.chat.modelCatalog(t.Context(), "main", "catalog_load", map[string]any{"id": checklist}); !strings.Contains(result, "catalog_not_found") {
		t.Fatalf("a foreign session retained the former global authorization: %s", result)
	}
	if result := site.chat.modelCatalog(t.Context(), site.work, "catalog_load", map[string]any{"id": checklist}); !strings.Contains(result, revised) {
		t.Fatalf("owner could not load the explicitly refreshed scope: %s", result)
	}
}
