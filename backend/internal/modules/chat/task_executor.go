package chat

import (
	"context"
	"fmt"
	"strings"

	coreagent "simo/internal/core/agent"
	corememory "simo/internal/core/memory"
	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
	"simo/internal/platform/tokenmeter"
)

var _ coretask.Executor = (*Module)(nil)

// ExecuteTask 是 M10.1 真实任务执行：LLM + M9 工具 + 预算。
func (m *Module) ExecuteTask(ctx context.Context, request coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
	return m.executeTask(ctx, request, nil)
}

// ExecuteTaskWithTrace 与 ExecuteTask 相同，额外把成功的工具调用回传给调用方。
// tasks 模块用它把工具调用写成任务 action 轨迹；不改变 coretask.Executor 契约。
func (m *Module) ExecuteTaskWithTrace(ctx context.Context, request coretask.ExecutionRequest, onAction func(tool, text string)) (coretask.ExecutionResult, error) {
	return m.executeTask(ctx, request, onAction)
}

func (m *Module) executeTask(ctx context.Context, request coretask.ExecutionRequest, onAction func(tool, text string)) (coretask.ExecutionResult, error) {
	if m.provider == nil {
		return coretask.ExecutionResult{}, fmt.Errorf("LLM provider 未配置")
	}
	ctx = context.WithValue(ctx, deliveryTaskKey{}, request.Task.ID)
	ctx = context.WithValue(ctx, taskApprovalKey{}, taskApprovalOwner{ID: request.Task.ID, Attempt: request.Task.Attempt})
	maxSteps := request.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 8
	}
	maxTokens := request.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 12000
	}
	system := `你是 simo 的任务执行器。执行用户会话中的一个具体任务，完成后给用户一段自然语言汇报。
要求：
1) 汇报包含结论、产物/文件、下一任务/后续建议；不要用关键词电报体。
2) 需要读资料时用 read/glob/grep；需要写文件用 write/edit；只有确实需要系统命令时才用 pwsh。
3) 工具调用受 M9 权限沙盒约束；需要审批时会返回 PENDING_APPROVAL，此时不要编造成功。
4) 简单分析/整理任务优先直接完成，不要为了探索而启动 pwsh；不要过度使用工具；失败如实说明。
5) 任务产物由系统自动保存；除非任务明确要求修改/写出文件或执行系统命令，否则不要调用 write/edit/pwsh；只读资料整理直接用 read/glob/grep。`
	owner := strings.TrimPrefix(request.Task.ExecutorAgentID, "agent:")
	if owner == "" {
		owner = m.sessionOwnerAgentID(ctx, request.Task.SessionID)
	}
	if role, ok := coreagent.Find(owner); ok {
		system += "\n本任务负责人：" + role.Name + "（" + role.ID + "）。" + role.Persona
	}
	if !taskNeedsTools(request) {
		system += "\n6) 本任务无需文件、命令或网络工具，请直接给出自然语言汇报。"
	}
	messages := []llm.Message{{Role: "system", Content: system}}
	messages = append(messages, llm.Message{Role: "system", Content: m.taskExecutionContext(ctx, request)})
	messages = append(messages, llm.Message{Role: "user", Content: taskExecutionPrompt(request)})

	tools := m.toolsForSession(ctx, request.Task.SessionID)
	if !taskNeedsTools(request) {
		tools = nil
	}

	if request.Task.Kind == "followup" {
		tools = followupWorkTools(tools)
		systemScope := "本次授权的输入为当前跟进任务的目标和线索。额外的数据与操作需单独获得授权。"
		messages[0].Content += "\n" + systemScope
	}
	followups, canFollow := m.taskSvc.(coretask.FollowupService)
	var authority string
	var children []followupChild
	if canFollow {
		var err error
		authority, children, err = m.prepareTaskFollowup(ctx, request.Task)
		if err != nil {
			m.log.Warn("读取任务跟进范围失败", "taskId", request.Task.ID, "err", err)
		}
		canFollow = err == nil && coretask.FollowupPolicy(authority) != "local"
		if canFollow {
			tools = append(append([]llm.Tool(nil), tools...), followupTool)
			messages[0].Content += "\n若在执行中实际发现了需要独立核查或交付的具体事项，可以调用 follow_up 交给子负责人，然后继续原工作。不为普通步骤、建议或尚未发生的假设分支。该工具不扩大本次工作的权限。"
			messages = append(messages, llm.Message{Role: "user", Content: ownerContext(owner, children) + "\n本任务经确认的原申请（仅作同一事项的来源材料）：" + authority})
		}
	}
	state, err := m.loadExecutionCheckpoint(ctx, request.Task)
	if err != nil {
		return coretask.ExecutionResult{}, fmt.Errorf("读取任务续跑记录: %w", err)
	}
	historyStart := len(messages)
	messages = append(messages, state.Messages...)
	if request.Task.ID != "" {
		approvals, err := m.resumeTaskTools(ctx, request.Task, onAction)
		if err != nil {
			return coretask.ExecutionResult{}, err
		}
		messages = appendApprovalHistory(messages, approvals)
	}
	lastSource := state.LastSource
	result := coretask.ExecutionResult{}
	savePause := func(nextStep int) (coretask.ExecutionResult, error) {
		checkpoint := taskExecutionCheckpoint{Messages: completedTaskMessages(messages[historyStart:]), NextStep: nextStep, LastSource: lastSource}
		return result, m.saveExecutionCheckpoint(ctx, request.Task, checkpoint)
	}
	finalText := ""
	for step := 0; step < maxSteps; step++ {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if followups != nil && request.Task.Kind == "followup" {
			updates, cursor, err := m.taskFollowupInputs(ctx, request.Task, lastSource)
			if err != nil {
				return result, fmt.Errorf("读取本任务的最新线索: %w", err)
			}
			messages = append(messages, updates...)
			lastSource = cursor
		}
		var text, reasoning strings.Builder
		var calls []llm.ToolCall
		var usage llm.Usage
		outputTokens := maxTokens - result.Tokens
		if m.maxOutputTokens > 0 && m.maxOutputTokens < outputTokens {
			outputTokens = m.maxOutputTokens
		}
		stream, err := m.provider.Stream(ctx, llm.ChatRequest{
			Model:           m.provider.ModelName(),
			Messages:        messages,
			Tools:           tools,
			ReasoningEffort: m.reasoningDefault,
			MaxTokens:       outputTokens,
		})
		if err != nil {
			return result, fmt.Errorf("模型请求失败: %w", err)
		}
		for {
			var event llm.Event
			var open bool
			select {
			case <-ctx.Done():
				return result, ctx.Err()
			case event, open = <-stream:
			}
			if !open {
				break
			}
			if err := ctx.Err(); err != nil {
				return result, err
			}

			switch event.Kind {
			case llm.KindDelta:
				text.WriteString(event.Delta)
			case llm.KindReasoning:
				reasoning.WriteString(event.ReasoningDelta)
			case llm.KindToolCall:
				if event.ToolCall != nil {
					calls = append(calls, *event.ToolCall)
				}
			case llm.KindUsage:
				if event.Usage != nil {
					usage = *event.Usage
				}
				m.recordTaskUsage(ctx, request, usage)
			case llm.KindError:
				if event.Err != nil {
					return result, event.Err
				}
			}
		}
		result.Steps++
		result.Tokens += int(usage.TotalTokens)
		if strings.TrimSpace(text.String()) != "" {
			finalText = strings.TrimSpace(text.String())
		}
		if result.Tokens > maxTokens || (result.Tokens == maxTokens && len(calls) > 0) {
			result.Budget = true
			result.Summary = fmt.Sprintf("任务达到 token 预算（已用 %d，上限 %d）", result.Tokens, maxTokens)
			result.Report = result.Summary
			return savePause(state.NextStep + step + 1)
		}
		if len(calls) == 0 {
			if followups != nil && request.Task.Kind == "followup" {
				closed, err := m.closeFollowupInput(ctx, request.Task, lastSource)
				if err != nil {
					return result, err
				}
				if !closed {
					if step+1 == maxSteps {
						result.Budget = true
						result.Summary = "任务达到步数预算，仍有新线索待处理。"
						result.Report = result.Summary
						return savePause(state.NextStep + step + 1)
					}
					messages = append(messages, llm.Message{Role: "assistant", Content: finalText})
					continue
				}
			}
			break
		}
		messages = append(messages, llm.Message{
			Role: "assistant", Content: text.String(), ReasoningContent: reasoning.String(), ToolCalls: calls,
		})
		for _, call := range calls {
			if err := ctx.Err(); err != nil {
				return result, err
			}

			if call.Function.Name == followupTool.Function.Name {
				outcome := "Error: 当前任务没有跟进权限"
				if canFollow {
					outcome = m.reportTaskFollowup(ctx, followups, request.Task, state.NextStep+step, call, authority, children)
				}
				messages = append(messages, llm.Message{Role: "tool", Content: outcome, ToolCallID: call.ID})
				continue
			}
			var toolResult string
			if request.Task.Kind == "followup" && !followupToolAllowed(tools, call.Function.Name) {
				toolResult = "Error: 操作超出本次跟进授权 (code=denied_tool)"
			} else {
				toolResult = m.executeTool(ctx, request.Task.SessionID, call)
			}
			if denied, ok := permissionDeniedFromToolResult(call, toolResult); ok {
				result.Permissions = append(result.Permissions, denied)
			} else if onAction != nil && !strings.Contains(toolResult, "PENDING_APPROVAL") &&
				!strings.HasPrefix(strings.TrimSpace(toolResult), "Error:") {
				name := canonicalToolName(call.Function.Name)
				onAction(name, "工具 "+name+" 调用成功")
			}
			if strings.Contains(toolResult, "PENDING_APPROVAL") {
				result.Paused = true
				result.Summary = "任务需要审批：" + firstLine(toolResult)
				result.Report = "任务执行到需要审批的工具调用，已暂停等待用户确认：" + firstLine(toolResult)
				return savePause(state.NextStep + step + 1)
			}
			if isFileGenerator(canonicalToolName(call.Function.Name)) && strings.HasPrefix(toolResult, "Error:") {
				return result, fmt.Errorf("文件生成失败: %s", toolResult)
			}
			messages = append(messages, llm.Message{
				Role: "tool", Content: toolResult, ToolCallID: call.ID,
			})
		}
		if step == maxSteps-1 {
			result.Budget = true
			result.Summary = fmt.Sprintf("任务超出步数预算（%d 步）", maxSteps)
			result.Report = result.Summary
			return savePause(state.NextStep + step + 1)
		}
	}
	if finalText == "" {
		finalText = "任务执行完成，但没有生成文字汇报。"
	}
	result.Report = finalText
	result.Summary = firstLine(finalText)
	return result, nil
}

func (m *Module) recordTaskUsage(ctx context.Context, request coretask.ExecutionRequest, usage llm.Usage) {
	if m.meter == nil || usage.TotalTokens == 0 {
		return
	}
	m.meter.RecordProvider("task", tokenmeter.Usage{
		PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens,
		ReasoningTokens: usage.ReasoningTokens, TotalTokens: usage.TotalTokens, Model: usage.Model,
	})
	m.emitInternal(ctx, "usage.recorded", map[string]any{
		"taskId": request.Task.ID, "sessionId": request.Task.SessionID,
		"usage": tokenmeter.Usage{
			PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens,
			ReasoningTokens: usage.ReasoningTokens, TotalTokens: usage.TotalTokens, Model: usage.Model,
		},
	})
}

func taskNeedsTools(request coretask.ExecutionRequest) bool {
	text := request.Task.Title + " " + request.Description
	for _, marker := range []string{"不要执行系统命令", "不要写文件", "不要写文件"} {
		if idx := strings.Index(text, marker); idx >= 0 {
			text = text[:idx]
		}
	}
	lower := strings.ToLower(text)
	for _, keyword := range []string{
		"文件", "目录", "代码", "命令", "运行", "执行", "读取", "搜索", "查找", "修改", "写入",
		"pdf", "docx", "xlsx", "pptx", "png", "导出", "生成图片",
		"file", "dir", "code", "command", "run", "read", "grep", "glob", "write", "edit", "shell", "pwsh",
	} {
		if strings.Contains(lower, keyword) {
			return true
		}
	}
	return false
}

func taskExecutionPrompt(request coretask.ExecutionRequest) string {
	var b strings.Builder
	b.WriteString("当前任务：")
	b.WriteString(request.Task.Title)
	b.WriteString("\n")
	if strings.TrimSpace(request.Description) != "" {
		b.WriteString("任务描述：")
		b.WriteString(request.Description)
		b.WriteString("\n")
	}
	if len(request.Dependencies) > 0 {
		b.WriteString("前置任务结果：\n")
		for _, dep := range request.Dependencies {
			b.WriteString("- ")
			b.WriteString(dep.Title)
			b.WriteString("：")
			b.WriteString(truncateRunes(dep.Summary, 300))
			b.WriteString("\n")
		}
	}
	if len(request.Artifacts) > 0 {
		b.WriteString("已有产物：\n")
		for _, artifact := range request.Artifacts {
			b.WriteString("- ")
			b.WriteString(artifact.Name)
			b.WriteString("\n")
		}
	}
	b.WriteString("请执行并输出面向用户的自然语言汇报（结论/产物/下一任务）。")
	return b.String()
}

func (m *Module) taskExecutionContext(ctx context.Context, request coretask.ExecutionRequest) string {
	if request.Task.Kind == "followup" {
		// The originating session grants only references and inputs for this task.
		// Keep unrelated local history and global memories out of that handoff.
		return "本任务引用的来源与输入：\n" + strings.Join(request.Task.Inputs, "\n")
	}
	var b strings.Builder
	b.WriteString("会话上下文：\n")
	if messages, err := m.listMessages(ctx, request.Task.SessionID); err == nil {
		start := len(messages) - 6
		if start < 0 {
			start = 0
		}
		for _, msg := range messages[start:] {
			if strings.TrimSpace(msg.Text) == "" {
				continue
			}
			b.WriteString(msg.Role)
			b.WriteString("：")
			b.WriteString(truncateRunes(msg.Text, 300))
			b.WriteString("\n")
		}
	}
	if m.memory != nil {
		owner := strings.TrimPrefix(request.Task.ExecutorAgentID, "agent:")
		if owner == "" {
			owner = m.sessionOwnerAgentID(ctx, request.Task.SessionID)
		}
		if found, err := m.memory.Search(ctx, corememory.SearchRequest{
			Query: request.Task.Title, Scopes: []string{"global"}, Limit: 4, MaxChars: 800,
			SessionID: request.Task.SessionID, AgentID: owner, TaskID: request.Task.ID,
		}); err == nil && len(found.Items) > 0 {
			b.WriteString("相关记忆：\n")
			for _, item := range found.Items {
				b.WriteString("- ")
				b.WriteString(item.Content)
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

func firstLine(text string) string {
	text = strings.TrimSpace(text)
	if idx := strings.IndexByte(text, '\n'); idx >= 0 {
		text = text[:idx]
	}
	return truncateRunes(text, 500)
}
