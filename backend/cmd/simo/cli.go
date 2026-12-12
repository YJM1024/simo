package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	coreaction "simo/internal/core/action"
)

var cliNamespaces = func() map[string]bool {
	names := map[string]bool{"actions": true}
	for _, d := range coreaction.List() {
		names[d.Namespace] = true
	}
	return names
}()

func runCLI(args []string) int {
	baseURL := os.Getenv("SIMO_BASE_URL")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8787"
	}
	jsonOut, pretty, yes, dryRun := false, false, false, false
	bodyFile, explicitFile, uploadPath := "", "", ""
	var positional []string
	var argsMap = map[string]any{}
	for i := 0; i < len(args); i++ {
		token := args[i]
		switch {
		case token == "--json":
			jsonOut = true
		case token == "--pretty":
			pretty = true
		case token == "--yes" || token == "-y":
			yes = true
		case token == "--dry-run":
			dryRun = true
		case token == "--help" || token == "-h":
			printCLIUsage()
			return 0
		case token == "--":
			positional = append(positional, args[i+1:]...)
			i = len(args)
		case token == "--base-url":
			if i+1 >= len(args) {
				return cliUsageError("--base-url 缺少值")
			}
			i++
			baseURL = args[i]
		case token == "--body":
			if i+1 >= len(args) {
				return cliUsageError("--body 缺少值")
			}
			i++
			bodyFile = args[i]
		case strings.HasPrefix(token, "--"):
			key := strings.TrimPrefix(token, "--")
			value := ""
			if idx := strings.Index(key, "="); idx >= 0 {
				value = key[idx+1:]
				key = key[:idx]
			}
			key = strings.ReplaceAll(key, "-", "_")
			if value == "" {
				if i+1 >= len(args) || args[i+1] == "--" {
					return cliUsageError("--" + strings.ReplaceAll(key, "_", "-") + " 缺少值")
				}
				i++
				value = args[i]
			}
			if key == "file" {
				explicitFile = value
			}
			if key == "path" || key == "file" {
				uploadPath = value
			}
			argsMap[flagArgKey(key)] = value
		default:
			positional = append(positional, token)
		}
	}
	if jsonOut && pretty {
		return cliUsageError("--json 与 --pretty 互斥")
	}
	if len(positional) == 0 {
		printCLIUsage()
		return 2
	}
	namespace := positional[0]
	if namespace == "actions" {
		return cliActions(baseURL, positional[1:], jsonOut)
	}
	if !cliNamespaces[namespace] {
		return cliUsageError("未知命名空间: " + namespace)
	}
	actionName := ""
	positionalStart := 0
	if namespace == "ui" && len(positional) >= 2 {
		switch positional[1] {
		case "theme", "layout", "panel":
			if len(positional) < 3 {
				return cliUsageError("ui " + positional[1] + " 缺少动作")
			}
			actionName = positional[1] + "." + positional[2]
			positionalStart = 3
		default:
			actionName = positional[1]
			positionalStart = 2
		}
	} else if len(positional) >= 2 {
		actionName = positional[1]
		positionalStart = 2
	}
	if _, ok := argsMap["sessionId"]; ok {
		if _, hasID := argsMap["id"]; !hasID {
			argsMap["id"] = argsMap["sessionId"]
		}
	}
	if positionalStart > 0 && positionalStart < len(positional) {
		remaining := positional[positionalStart:]
		argsMap["_positional"] = remaining
		if len(remaining) == 1 {
			switch {
			case namespace == "ui" && actionName == "theme.set":
				argsMap["theme"] = remaining[0]
			case namespace == "ui" && actionName == "layout.set":
				argsMap["layout"] = remaining[0]
			case namespace == "ui" && actionName == "panel.toggle":
				argsMap["panel"] = remaining[0]
			case namespace == "ui" && actionName == "open":
				argsMap["page"] = remaining[0]
			default:
				argsMap["id"] = remaining[0]
			}
		}
	}
	fileFlag := "--body"
	viewSchemaFile := explicitFile != "" && namespace == "ui" && legacyCLIActionName(actionName) == "set_view"
	if viewSchemaFile {
		if bodyFile != "" {
			return cliUsageError("--file 与 --body 不能同时提供视图参数")
		}
		bodyFile, fileFlag = explicitFile, "--file"
		delete(argsMap, "path")
	}
	if bodyFile != "" {
		raw, err := os.ReadFile(bodyFile)
		if err != nil {
			return cliError(1, "ACTION_TRANSPORT", "读取 "+fileFlag+" 失败: "+err.Error())
		}
		var bodyMap map[string]any
		if err := json.Unmarshal(raw, &bodyMap); err != nil || viewSchemaFile && bodyMap == nil {
			return cliError(2, "ACTION_INVALID_ARGS", "body 不是合法 JSON")
		}
		if viewSchemaFile {
			argsMap["schema"] = bodyMap
			if _, provided := argsMap["reason"]; !provided {
				argsMap["reason"] = "从 CLI 导入视图文件"
			}
		} else {
			for key, value := range bodyMap {
				argsMap[key] = value
			}
		}
	}
	requestedName := namespace + "." + actionName
	fullName := requestedName
	def, missing, err := cliDescribe(baseURL, fullName)
	if missing {
		legacyName := namespace + "." + legacyCLIActionName(actionName)
		if legacyName != fullName {
			fullName = legacyName
			def, _, err = cliDescribe(baseURL, fullName)
		}
	}
	if err != nil {
		return cliError(1, "ACTION_TRANSPORT", err.Error())
	}
	if def == nil {
		return cliError(2, "UNKNOWN_ACTION", "未知动作: "+requestedName)
	}
	if code := cliValidateArgs(def, argsMap); code != 0 {
		return code
	}
	if fullName == "file.upload" {
		if _, hasKey := argsMap["idempotencyKey"]; hasKey {
			return cliUsageError("文件上传不支持 --idempotency-key，重复提交会创建新的附件")
		}
		path, _ := argsMap["path"].(string)
		if uploadPath == "" || path != uploadPath {
			return cliUsageError("文件上传需要使用 --path 或 --file 明确指定本地文件")
		}
	}
	risk, _ := def["risk"].(string)
	if risk == "" {
		risk = "R0"
	}
	if risk == "R4" || risk == "R5" {
		if yes && !dryRun && def["refusalReceipt"] == true && cliCanRecordRefusalReceipt(baseURL) {
			return cliRecordRefusalReceipt(baseURL, fullName, jsonOut)
		}
		return cliError(4, "DENIED_R4", "破坏性动作不能由 --yes 跳过")
	}
	if dryRun {
		if jsonOut {
			payload := map[string]any{"ok": true, "data": map[string]any{
				"dryRun": true, "action": fullName, "risk": risk, "args": argsMap,
				"wouldDo": "将执行 " + fullName,
			}}
			raw, _ := json.Marshal(payload)
			_, _ = os.Stdout.Write(raw)
			_, _ = os.Stdout.Write([]byte("\n"))
		} else {
			fmt.Printf("dry-run: %s (risk=%s, args=%v)\n", fullName, risk, argsMap)
		}
		if risk >= "R3" {
			return 3
		}
		return 0
	}
	if risk == "R3" {
		sessionID, _ := argsMap["sessionId"].(string)
		if sessionID == "" {
			sessionID = "main"
		}
		if cliApprovalNever(baseURL, sessionID) {
			if def["policyRefusalReceipt"] == true && cliCanRecordRefusalReceipt(baseURL) {
				return cliRecordPolicyRefusal(baseURL, fullName, sessionID)
			}
			return cliError(4, "DENIED_NEVER", "never 策略拒绝该动作，未确认审计记录")
		}
	}
	if fullName == "file.upload" {
		sessionID, _ := argsMap["sessionId"].(string)
		return cliUploadFile(baseURL, uploadPath, sessionID, jsonOut)
	}
	_ = yes
	payload, _ := json.Marshal(argsMap)
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(baseURL, "/")+"/api/actions/"+fullName, bytes.NewReader(payload))
	if err != nil {
		return cliError(1, "ACTION_TRANSPORT", err.Error())
	}
	req.Header.Set("Content-Type", "application/json")
	addCLIOperatorAuthorization(req)
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return cliError(1, "ACTION_TRANSPORT", "服务不可达: "+err.Error())
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return cliWriteResponse(raw, resp.StatusCode, jsonOut)
}

func cliWriteResponse(raw []byte, status int, jsonOut bool) int {
	var envelope map[string]any
	_ = json.Unmarshal(raw, &envelope)
	if jsonOut {
		_, _ = os.Stdout.Write(raw)
		_, _ = os.Stdout.Write([]byte("\n"))
	} else {
		if data, ok := envelope["data"]; ok {
			prettyJSON(data)
		} else {
			prettyJSON(envelope)
		}
	}
	return cliHTTPExit(status, envelope)
}

func cliActions(baseURL string, args []string, jsonOut bool) int {
	if len(args) == 0 {
		printCLIUsage()
		return 2
	}
	switch args[0] {
	case "list":
		raw, status, err := cliGet(baseURL, "/api/actions")
		if err != nil {
			return cliError(1, "ACTION_TRANSPORT", err.Error())
		}
		if status != 200 {
			return cliError(1, "ACTION_INTERNAL", string(raw))
		}
		_, _ = os.Stdout.Write(raw)
		_, _ = os.Stdout.Write([]byte("\n"))
		return 0
	case "describe":
		if len(args) < 2 {
			return cliUsageError("actions describe 缺少动作名")
		}
		raw, status, err := cliGet(baseURL, "/api/actions/"+args[1])
		if err != nil {
			return cliError(1, "ACTION_TRANSPORT", err.Error())
		}
		if status == 404 {
			return cliError(2, "UNKNOWN_ACTION", "未知动作")
		}
		_, _ = os.Stdout.Write(raw)
		_, _ = os.Stdout.Write([]byte("\n"))
		var envelope map[string]any
		_ = json.Unmarshal(raw, &envelope)
		return cliHTTPExit(status, envelope)
	default:
		return cliUsageError("actions 只支持 list/describe")
	}
}

func legacyCLIActionName(name string) string {
	switch normalized := strings.ReplaceAll(name, "-", "_"); normalized {
	case "set_owner":
		return "set-owner"
	case "run_now":
		return "run-now"
	default:
		return normalized
	}
}

func cliDescribe(baseURL, name string) (map[string]any, bool, error) {
	raw, status, err := cliGetNoRedirect(baseURL, "/api/actions/"+name)
	if err != nil {
		return nil, false, err
	}
	if status == http.StatusNotFound {
		return nil, true, nil
	}
	if status != http.StatusOK {
		return nil, false, fmt.Errorf("动作描述返回 HTTP %d", status)
	}
	var payload struct {
		Action map[string]any `json:"action"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, false, err
	}
	return payload.Action, false, nil
}

func cliCanRecordRefusalReceipt(baseURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	address := net.ParseIP(host)
	return address != nil && address.IsLoopback()
}

func cliRecordRefusalReceipt(baseURL, actionName string, jsonOut bool) int {
	endpoint := strings.TrimRight(baseURL, "/") + "/api/actions/" + actionName
	request, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader([]byte("{}")))
	if err != nil {
		return cliError(4, "DENIED_R4_AUDIT_UNAVAILABLE", "动作仍已拒绝；无法构造拒绝审计回执")
	}
	request.Header.Set("Content-Type", "application/json")
	addCLIOperatorAuthorization(request)
	client := &http.Client{
		Timeout: 60 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		return cliError(4, "DENIED_R4_AUDIT_UNAVAILABLE", "动作仍已拒绝；拒绝审计未确认: "+err.Error())
	}
	defer response.Body.Close()
	raw, readErr := io.ReadAll(response.Body)
	if readErr != nil {
		return cliError(4, "DENIED_R4_AUDIT_UNAVAILABLE", "动作仍已拒绝；拒绝审计回执读取失败")
	}
	var envelope map[string]any
	_ = json.Unmarshal(raw, &envelope)
	errorObject, _ := envelope["error"].(map[string]any)
	errorCode, _ := errorObject["code"].(string)
	if response.StatusCode != http.StatusForbidden || errorCode != "DENIED_R4" {
		return cliError(4, "DENIED_R4_AUDIT_UNCONFIRMED", "动作仍已拒绝；服务未确认拒绝审计回执")
	}
	return cliWriteResponse(raw, response.StatusCode, jsonOut)
}

func cliGetNoRedirect(baseURL, path string) ([]byte, int, error) {
	request, err := http.NewRequest(http.MethodGet, strings.TrimRight(baseURL, "/")+path, nil)
	if err != nil {
		return nil, 0, err
	}
	addCLIOperatorAuthorization(request)
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, 0, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	return raw, response.StatusCode, err
}

func cliGet(baseURL, path string) ([]byte, int, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	request, err := http.NewRequest(http.MethodGet, strings.TrimRight(baseURL, "/")+path, nil)
	if err != nil {
		return nil, 0, err
	}
	addCLIOperatorAuthorization(request)
	resp, err := client.Do(request)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return raw, resp.StatusCode, nil
}

func addCLIOperatorAuthorization(request *http.Request) {
	value := strings.TrimSpace(os.Getenv("SIMO_ACCESS_TOKEN"))
	host := request.URL.Hostname()
	address := net.ParseIP(host)
	if value != "" && request.URL.User == nil && (strings.EqualFold(host, "localhost") || address != nil && address.IsLoopback()) {
		request.Header.Set("Authorization", "Bearer "+value)
	}
}

func flagArgKey(key string) string {
	switch key {
	case "session":
		return "sessionId"
	case "idempotency_key":
		return "idempotencyKey"
	case "agent":
		return "agentId"
	case "text":
		return "text"
	case "title":
		return "title"
	case "id":
		return "id"
	case "q":
		return "q"
	case "status":
		return "status"
	case "path":
		return "path"
	case "file":
		return "path"
	case "prompt":
		return "prompt"
	case "trigger_type":
		return "triggerType"
	case "trigger_expr":
		return "triggerExpr"
	case "name":
		return "name"
	case "theme":
		return "theme"
	}
	return key
}

// Flags arrive as text. Convert only fields whose types are specified by
// the action schema. Keep identifiers (including numeric strings) verbatim.
func cliTypedArg(key string, value any, schema map[string]any) (any, error) {
	switch schema["type"] {
	case "boolean":
		if b, ok := value.(bool); ok {
			return b, nil
		}
		if raw, ok := value.(string); ok {
			if b, err := strconv.ParseBool(raw); err == nil {
				return b, nil
			}
		}
		return nil, fmt.Errorf("--%s 必须为布尔值", key)
	case "integer":
		var n float64
		switch raw := value.(type) {
		case string:
			v, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("--%s 必须为整数", key)
			}
			n = float64(v)
		case float64:
			n = raw
		default:
			return nil, fmt.Errorf("--%s 必须为整数", key)
		}
		if math.Trunc(n) != n || math.Abs(n) > 1<<53-1 {
			return nil, fmt.Errorf("--%s 必须为可精确表示的整数", key)
		}
		if min, ok := schema["minimum"].(float64); ok && n < min {
			return nil, fmt.Errorf("--%s 不得小于 %v", key, min)
		}
		if max, ok := schema["maximum"].(float64); ok && n > max {
			return nil, fmt.Errorf("--%s 不得超过 %v", key, max)
		}
		return int64(n), nil
	}
	return value, nil
}

func cliValidateArgs(def map[string]any, args map[string]any) int {
	params, _ := def["params"].(map[string]any)
	properties := map[string]bool{"sessionId": true, "idempotencyKey": true, "dryRun": true,
		"sandbox_permissions": true, "justification": true, "_positional": true, "id": true,
		"agentId": true, "title": true, "text": true, "q": true, "status": true, "path": true,
		"prompt": true, "name": true, "plan": true, "approval": true, "sandbox": true,
		"mode": true, "policy": true, "theme": true, "layout": true, "panel": true, "page": true,
		"key": true, "value": true, "workflowTokenBudget": true, "approvalTtlMs": true}
	if rawProps, ok := params["properties"].(map[string]any); ok {
		for key, property := range rawProps {
			properties[key] = true
			for arg, value := range args {
				if !strings.Contains(arg, "_") || arg == key || !strings.EqualFold(strings.ReplaceAll(arg, "_", ""), key) {
					continue
				}
				if _, exists := args[key]; exists {
					return cliUsageError("重复参数: --" + key)
				}
				args[key] = value
				delete(args, arg)
			}
			if value, ok := args[key]; ok {
				schema, _ := property.(map[string]any)
				converted, err := cliTypedArg(key, value, schema)
				if err != nil {
					return cliUsageError(err.Error())
				}
				args[key] = converted
			}
		}
	}
	for key := range args {
		if key == "_positional" {
			continue
		}
		if !properties[key] {
			return cliError(2, "ACTION_INVALID_ARGS", "未知参数: --"+key)
		}
	}
	if required, ok := params["required"].([]any); ok {
		for _, item := range required {
			key, _ := item.(string)
			if key == "" {
				continue
			}
			value, exists := args[key]
			if !exists || strings.TrimSpace(fmt.Sprint(value)) == "" {
				return cliError(2, "ACTION_INVALID_ARGS", "缺少必填参数: --"+key)
			}
		}
	}
	return 0
}

func cliApprovalNever(baseURL, sessionID string) bool {
	raw, status, err := cliGetNoRedirect(baseURL, "/api/permissions?sessionId="+url.QueryEscape(sessionID))
	if err != nil || status != 200 {
		return false
	}
	var payload struct {
		Permissions struct {
			Approval string `json:"approval"`
		} `json:"permissions"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return false
	}
	return payload.Permissions.Approval == "never"
}

func cliHTTPExit(status int, envelope map[string]any) int {
	if status >= 200 && status < 300 {
		return 0
	}
	code := ""
	if errObj, ok := envelope["error"].(map[string]any); ok {
		code, _ = errObj["code"].(string)
	}
	switch status {
	case 400, 422:
		return 2
	case 401, 403:
		if code == "PERMISSION_DENIED" {
			return 5
		}
		return 4
	case 404:
		return 2
	case 409:
		if strings.Contains(code, "APPROVAL") {
			return 3
		}
		return 1
	default:
		return 1
	}
}

func cliHasJSON(args []string) bool {
	for _, arg := range args {
		if arg == "--json" {
			return true
		}
	}
	return false
}

func cliUsageError(message string) int {
	return cliError(2, "ACTION_INVALID_ARGS", message)
}

func cliError(exit int, code, message string) int {
	payload := map[string]any{"ok": false, "error": map[string]any{"code": code, "message": message}}
	raw, _ := json.Marshal(payload)
	_, _ = os.Stdout.Write(raw)
	_, _ = os.Stdout.Write([]byte("\n"))
	return exit
}

func prettyJSON(value any) {
	raw, _ := json.MarshalIndent(value, "", "  ")
	_, _ = os.Stdout.Write(raw)
	_, _ = os.Stdout.Write([]byte("\n"))
}

func printCLIUsage() {
	names := make([]string, 0, len(cliNamespaces))
	for key := range cliNamespaces {
		if key != "actions" {
			names = append(names, key)
		}
	}
	sort.Strings(names)
	_, _ = os.Stderr.WriteString(`simo CLI（动作层）
  simo <namespace> <action> [--json|--pretty] [--yes] [--dry-run] [flags]
  simo actions list|describe <name>
  simo system health|version|stats|usage
  simo session list|create|rename|pin|owner.set ...
  全局参数: --base-url <url>（默认 http://127.0.0.1:8787；env SIMO_BASE_URL）
            --json/--pretty 互斥；--yes 仅 R0-R2；--dry-run 零副作用
命名空间: ` + strings.Join(names, " ") + `
`)
}
