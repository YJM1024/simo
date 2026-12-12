// Package action 是 M20 动作目录的只读元数据；执行器在 chat 模块。
package action

import (
	"encoding/json"
	"strings"
)

type Definition struct {
	Name         string          `json:"name"`
	Namespace    string          `json:"namespace"`
	Description  string          `json:"description"`
	Params       json.RawMessage `json:"params"`
	Risk         string          `json:"risk"`
	Confirmation string          `json:"confirmation"`
	ReadOnly     bool            `json:"readOnly"`
	Idempotent   bool            `json:"idempotent"`
	HTTPRoute    string          `json:"httpRoute"`
	Disabled     bool            `json:"disabled,omitempty"`
}

// Plan proposals and approved task creation both accept core/task.BatchTaskInput.
const batchTasksSchema = `{"type":"array","items":{
	"type":"object","required":["title"],"properties":{
		"title":{"type":"string"},"key":{"type":"string"},"mode":{"type":"string","enum":["plan","react","explore"]},
		"goal":{"type":"string"},"payload":{"type":"string"},"deadlineAt":{"type":"integer","minimum":0},
		"inputs":{"type":"array","items":{"type":"string"}},"constraints":{"type":"array","items":{"type":"string"}},
		"steps":{"type":"array","items":{"type":"string"}},"dependsOn":{"type":"array","items":{"type":"string"}},
		"joinMode":{"type":"string"}
	}
}}`

var definitions = build()

func build() []Definition {
	obj := func(required string) json.RawMessage {
		if required == "" {
			return json.RawMessage(`{"type":"object","properties":{}}`)
		}
		return json.RawMessage(`{"type":"object","properties":{"` + required + `":{"type":"string"}},"required":["` + required + `"]}`)
	}
	def := func(name, route, risk, desc string, readOnly bool, required string) Definition {
		namespace := strings.SplitN(name, ".", 2)[0]
		confirm := "none"
		switch risk {
		case "R3":
			confirm = "approval"
		case "R4", "R5":
			confirm = "destructive"
		}
		return Definition{
			Name: name, Namespace: namespace, Description: desc, Params: obj(required),
			Risk: risk, Confirmation: confirm, ReadOnly: readOnly,
			Idempotent: readOnly || (!strings.Contains(name, "send") && !strings.Contains(name, "create") && !strings.Contains(name, "delete")),
			HTTPRoute:  route,
		}
	}
	out := []Definition{
		def("ui.card.get", "GET /api/cards/{id}", "R0", "读取当前会话中的卡片", true, "id"),
		def("ui.card.versions", "GET /api/cards/{id}/versions", "R0", "读取当前会话中的卡片历史版本", true, "id"),
		def("session.children", "GET /api/sessions/{id}/children", "R0", "读取直接子会话及各自任务数", true, "id"),
		def("chat.history", "GET /api/sessions/{id}/messages", "R0", "读取当前会话的完整历史", true, "id"),
		def("session.followups", "GET /api/sessions/{id}/followups", "R0", "读取当前会话参与的跟进", true, "id"),
		def("memory.agent-memory", "GET /api/memory/agents/{id}/memory", "R0", "读取当前可见的智能体记忆", true, "id"),
		def("memory.entity.get", "GET /api/memory/entities/{id}", "R0", "读取当前可见的记忆实体详情", true, "id"),
		def("memory.list", "GET /api/memory/items", "R0", "列出当前可见的记忆条目", true, ""),
		def("file.deliverables", "GET /api/deliverables", "R0", "操作员分页查看所有已交付文件", true, ""),
		def("session.deliverables", "GET /api/sessions/{id}/deliverables", "R0", "读取当前会话中任务的交付物", true, "sessionId"),
		def("session.tasks", "GET /api/sessions/{id}/tasks", "R0", "分页列出当前会话的任务与统计", true, "sessionId"),
		def("session.task.get", "GET /api/sessions/{id}/tasks/{taskId}", "R0", "读取当前会话的任务步骤、轨迹和预算", true, "sessionId"),
		def("session.task.cancel", "POST /api/sessions/{id}/tasks/{taskId}/cancel", "R2", "按范围取消当前会话的任务", false, "sessionId"),
		def("session.task.retry", "POST /api/sessions/{id}/tasks/{taskId}/retry", "R2", "重试当前会话的失败任务并返回重置步骤数", false, "sessionId"),
		def("task.graph", "GET /api/sessions/{id}/tasks/graph", "R0", "读取当前会话的任务依赖图", true, "sessionId"),
		def("task.plan.list", "GET /api/sessions/{id}/task-plans", "R0", "读取当前会话的任务方案", true, "sessionId"),
		def("task.plan.get", "GET /api/sessions/{id}/task-plans/{planId}", "R0", "读取当前会话中的任务方案", true, "sessionId"),
		def("task.plan.propose", "POST /api/sessions/{id}/task-plans", "R2", "按原请求判断任务复杂度，提出待确认方案", false, "sessionId"),
		def("task.create", "POST /api/sessions/{id}/tasks", "R3", "经审批在当前会话中创建任务", false, "sessionId"),
		def("task.resume", "POST /api/sessions/{id}/tasks/{taskId}/resume", "R3", "经审批继续当前会话中等待资源的任务", false, "sessionId"),
		def("workflow.members", "GET /api/workflows/{id}/members", "R0", "读取当前会话的工作流成员", true, "id"),
		def("session.list", "GET /api/sessions", "R0", "列出会话（支持 q/pinned 搜索）", true, ""),
		def("session.get", "GET /api/sessions/{id}/owner", "R0", "读取会话基本信息与负责人", true, "id"),
		def("session.tree", "GET /api/sessions/tree", "R0", "读取会话树", true, ""),
		def("session.create", "POST /api/sessions", "R2", "创建子会话", false, "title"),
		def("session.rename", "PATCH /api/sessions/{id}", "R2", "重命名会话", false, "id"),
		def("session.archive", "POST /api/sessions/{id}/archive", "R2", "归档会话", false, "id"),
		def("session.unarchive", "POST /api/sessions/{id}/unarchive", "R2", "恢复归档会话", false, "id"),
		def("session.move", "PATCH /api/sessions/{id}", "R2", "移动会话到新父会话", false, "id"),
		def("session.pin", "POST /api/sessions/{id}/pin", "R2", "置顶会话", false, "id"),
		def("session.unpin", "POST /api/sessions/{id}/unpin", "R2", "取消置顶会话", false, "id"),
		def("session.owner.get", "GET /api/sessions/{id}/owner", "R0", "读取会话负责人", true, "id"),
		def("session.owner.set", "PUT /api/sessions/{id}/owner", "R2", "设置会话负责人", false, "agentId"),
		def("session.delete", "DELETE /api/sessions/{id}", "R4", "删除会话及子会话（破坏性）", false, "id"),
		def("session.overview.get", "GET /api/sessions/{id}/overview", "R0", "读取会话概览", true, "id"),
		def("session.overview.refresh", "POST /api/sessions/{id}/overview/refresh", "R2", "刷新会话概览", false, "id"),
		def("agent.list", "GET /api/agents", "R0", "列出内置智能体", true, ""),
		def("agent.get", "GET /api/agents", "R0", "读取智能体详情", true, "id"),
		def("agent.set-owner", "PUT /api/sessions/{id}/owner", "R2", "设置会话负责人", false, "agentId"),
		def("agent.persona", "PUT /api/sessions/{id}/owner", "R2", "从已有智能体中选择当前会话的负责人", false, "agentId"),
		def("chat.send", "POST /api/chat", "R2", "发送消息并启动一轮回复", false, "text"),
		def("chat.send_card", "POST /api/actions/{name}", "R2", "发送交互卡片消息；用户选择/确认/填表时优先使用，必须带 fallbackText", false, "sessionId"),
		def("chat.list", "GET /api/messages", "R0", "读取会话消息", true, ""),
		def("chat.search", "GET /api/messages/search", "R0", "搜索会话消息", true, "q"),
		def("chat.reply", "POST /api/chat", "R2", "引用回复一条消息", false, "text"),
		def("chat.correct", "POST /api/chat", "R2", "纠正上一条消息", false, "text"),
		def("chat.retract", "POST /api/chat", "R2", "撤回消息", false, "id"),
		def("task.list", "GET /api/tasks", "R0", "列出任务", true, ""),
		def("task.get", "GET /api/tasks/{id}", "R0", "读取任务", true, "id"),
		def("task.cancel", "POST /api/tasks/{id}/cancel", "R2", "取消任务", false, "id"),
		def("task.retry", "POST /api/tasks/{id}/retry", "R2", "重试任务", false, "id"),
		def("task.runtime", "GET /api/tasks/{id}/runtime", "R0", "读取任务运行时状态", true, "id"),
		def("workflow.list", "GET /api/workflows", "R0", "列出工作流", true, ""),
		def("workflow.get", "GET /api/workflows/{id}", "R0", "读取工作流", true, "id"),
		def("workflow.pause", "POST /api/workflows/{id}/pause", "R2", "暂停工作流", false, "id"),
		def("workflow.resume", "POST /api/workflows/{id}/resume", "R2", "恢复工作流", false, "id"),
		def("workflow.cancel", "POST /api/workflows/{id}/cancel", "R2", "取消工作流", false, "id"),
		def("workflow.start", "POST /api/actions/{name}", "R3", "启动一个新工作流，plan 使用包含 title 和 tasks 的 JSON 格式", false, "plan"),
		def("workflow.runtime", "GET /api/workflows/{id}/runtime", "R0", "读取工作流运行时状态", true, "id"),
		def("schedule.list", "GET /api/schedules", "R0", "列出定时任务", true, ""),
		def("schedule.get", "GET /api/schedules/{id}", "R0", "读取定时任务", true, "id"),
		def("schedule.create", "POST /api/schedules", "R2", "创建定时任务", false, "prompt"),
		def("schedule.update", "PATCH /api/schedules/{id}", "R2", "更新定时任务", false, "id"),
		def("schedule.delete", "DELETE /api/schedules/{id}", "R2", "删除定时任务", false, "id"),
		def("schedule.run-now", "POST /api/schedules/{id}/run-now", "R2", "立即运行定时任务", false, "id"),
		def("memory.search", "GET /api/memory", "R0", "搜索会话记忆", true, "q"),
		def("memory.get", "GET /api/memory/items/{id}", "R0", "读取记忆条目与溯源", true, "id"),
		def("memory.entities", "GET /api/memory/entities", "R0", "列出记忆实体", true, ""),
		def("memory.graph", "GET /api/memory/graph", "R0", "读取实体邻域图", true, "entityId"),
		def("memory.pyramid", "GET /api/memory/pyramid", "R0", "读取记忆金字塔", true, "entityId"),
		def("memory.agents", "GET /api/memory/agents", "R0", "列出智能体记忆", true, ""),
		def("memory.timeline", "GET /api/memory/entities/{id}/timeline", "R0", "读取实体事实时间线", true, "id"),
		def("memory.canonical", "GET /api/memory/canonical/{id}", "R0", "读取 canonical 溯源", true, "id"),
		def("memory.traverse", "GET /api/memory/scopes", "R0", "遍历记忆作用域", true, ""),
		def("memory.conflicts", "GET /api/memory/conflicts", "R0", "列出记忆冲突", true, ""),
		def("file.list", "GET /api/artifacts", "R0", "列出产物/文件", true, ""),
		def("file.get", "GET /api/artifacts/{id}", "R0", "读取产物元数据", true, "id"),
		def("file.session-list", "GET /api/sessions/{id}/artifacts", "R0", "列出会话产物", true, "id"),
		def("session.files", "GET /api/sessions/{id}/files", "R0", "列出会话文件", true, "sessionId"),
		def("file.upload-get", "GET /api/uploads/{id}", "R0", "读取上传文件", true, "id"),
		def("file.upload-meta", "GET /api/uploads/{id}/meta", "R0", "读取上传文件元数据", true, "id"),
		def("file.preview", "GET /api/artifacts/{id}/content", "R0", "预览文件内容", true, "id"),
		def("file.download", "GET /api/artifacts/{id}/content", "R0", "下载文件", true, "id"),
		def("file.upload", "POST /api/uploads", "R2", "CLI 上传指定本地文件，服务端通过 multipart 接收文件内容", false, "path"),
		def("file.delete", "DELETE /api/uploads/{id}", "R4", "删除文件（破坏性）", false, "id"),
		def("permission.get", "GET /api/permissions", "R0", "读取会话权限", true, ""),
		def("permission.approvals", "GET /api/approvals", "R0", "列出审批", true, ""),
		def("permission.approval.get", "GET /api/approvals/{id}", "R0", "读取审批", true, "id"),
		def("permission.set", "POST /api/permissions", "R2", "设置会话权限", false, ""),
		def("permission.approve", "POST /api/approvals/{id}", "R2", "批准待审批动作", false, "id"),
		def("permission.deny", "POST /api/approvals/{id}", "R2", "拒绝待审批动作", false, "id"),
		def("ui.theme.set", "POST /api/actions/{name}", "R2", "设置界面主题", false, "theme"),
		def("ui.layout.set", "POST /api/actions/{name}", "R2", "设置界面布局", false, "layout"),
		def("ui.panel.toggle", "POST /api/actions/{name}", "R2", "显示/隐藏面板", false, "panel"),
		def("ui.open", "POST /api/actions/{name}", "R2", "打开界面页面", false, "page"),
		def("ui.set_view", "POST /api/actions/{name}", "R2", "创建/修改声明式视图", false, "sessionId"),
		def("ui.view.rollback", "POST /api/actions/{name}", "R2", "回滚声明式视图到指定版本", false, "sessionId"),
		def("ui.get_view", "GET /api/views/{id}", "R0", "读取当前会话的声明式视图", true, "pageId"),
		def("ui.list_views", "GET /api/views", "R0", "列出当前会话可用的声明式视图", true, ""),
		def("ui.view.versions", "GET /api/views/{id}/versions", "R0", "列出当前会话视图的历史版本", true, "pageId"),
		def("ui.view.version", "GET /api/views/{id}/versions/{v}", "R0", "读取当前会话视图的指定版本", true, "pageId"),
		def("ui.delete_view", "POST /api/actions/{name}", "R2", "软删除声明式视图", false, "sessionId"),
		def("ui.update_card", "PATCH /api/cards/{id}", "R2", "更新交互卡片（版本+1）", false, "cardId"),
		def("config.get", "GET /api/actions/{name}", "R0", "读取非敏感配置", true, ""),
		def("config.set", "POST /api/actions/{name}", "R2", "设置运行时配置", false, "key"),
		def("system.health", "GET /api/health", "R0", "健康检查", true, ""),
		def("system.version", "GET /api/actions/{name}", "R0", "读取服务版本", true, ""),
		def("system.metrics", "GET /api/metrics", "R0", "读取工作台指标、用量和任务质量，智能体只读当前会话", true, ""),
		def("system.stats", "GET /api/stats", "R0", "读取用量统计", true, ""),
		def("system.usage", "GET /api/usage", "R0", "读取 token 用量", true, ""),
		def("system.runtime", "GET /api/runtime/status", "R0", "读取运行时总览", true, ""),
		def("team.board", "GET /api/team", "R0", "读取当前会话任务、子会话与并发上限", true, ""),
		def("team.get", "GET /api/sessions/{id}/team", "R0", "读取当前会话的团队与成员", true, "id"),
		def("team.create", "POST /api/actions/{name}", "R2", "创建团队与成员子会话", false, "name"),
		def("team.tasks.dispatch", "POST /api/actions/{name}", "R2", "为不同团队成员并行派发任务", false, "teamId"),
		def("team.message.send", "POST /api/actions/{name}", "R2", "发送团队内部消息（不进用户主窗口）", false, "toSessionId"),
		def("team.messages", "GET /api/teams/{id}/messages", "R0", "读取团队内部消息（只读）", true, "id"),
		def("team.template.upsert", "POST /api/actions/{name}", "R2", "创建/覆盖团队模板（支持继承）", false, "name"),
		def("team.template.get", "GET /api/actions/{name}", "R0", "读取团队模板", true, "id"),
		def("team.owner.set", "POST /api/actions/{name}", "R2", "切换成员负责人并审计", false, "sessionId"),
		def("team.trigger.create", "POST /api/actions/{name}", "R2", "创建跨会话触发", false, "toSessionId"),
		def("team.trigger.fire", "POST /api/actions/{name}", "R2", "触发下游成员会话动作（幂等/重试）", false, "id"),
		def("team.deliverables", "GET /api/teams/{id}/deliverables", "R0", "读取团队交付物", true, "id"),
		def("team.triggers", "GET /api/teams/{id}/triggers", "R0", "读取团队触发器", true, "id"),
		def("session.decisions", "GET /api/decisions", "R0", "读取决策记录", true, ""),
	}
	for i := range out {
		switch out[i].Name {
		case "agent.persona":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"agentId":{"type":"string"},"id":{"type":"string"},"sessionId":{"type":"string"}},"required":["agentId"]}`)
		case "memory.search":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"},"scope":{"type":"string"},"limit":{"type":"integer","minimum":1},"maxChars":{"type":"integer","minimum":1}},"required":["q"]}`)
		case "team.get":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"teamId":{"type":"string"},"sessionId":{"type":"string"}},"required":["id"]}`)
		case "team.create":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"members":{"type":"array","items":{"type":"object"}},"templateId":{"type":"string"},"sessionId":{"type":"string"}},"anyOf":[{"required":["name"]},{"required":["templateId"]}]}`)
		case "team.template.upsert":
			out[i].Idempotent = false
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"templateId":{"type":"string"},"inheritsFrom":{"type":"string"},"roles":{"type":"array","items":{"type":"object"}}},"required":["name"]}`)
		case "team.owner.set":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"},"agentId":{"type":"string"},"teamId":{"type":"string"}},"required":["sessionId","agentId","teamId"]}`)
		case "team.tasks.dispatch":
			out[i].Idempotent = false
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"},"teamId":{"type":"string"},"clientMutationId":{"type":"string"},"goal":{"type":"string"},"assignments":{"type":"array","items":{"type":"object"}}},"required":["teamId"]}`)
		case "team.message.send":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"},"teamId":{"type":"string"},"fromSessionId":{"type":"string"},"toSessionId":{"type":"string"},"content":{"type":"string"},"idempotencyKey":{"type":"string"}},"required":["teamId","fromSessionId","toSessionId","content"]}`)
		case "team.trigger.create":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"},"teamId":{"type":"string"},"fromMemberId":{"type":"string"},"toSessionId":{"type":"string"},"content":{"type":"string"},"idempotencyKey":{"type":"string"}},"required":["teamId","toSessionId","content"]}`)
		case "team.trigger.fire":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"},"id":{"type":"string"},"artifactId":{"type":"string"},"summary":{"type":"string"}},"required":["id"]}`)
		case "ui.view.rollback":
			out[i].Idempotent = false
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"},"pageId":{"type":"string"},"baseVersion":{"type":"integer","minimum":0},"targetVersion":{"type":"integer","minimum":1},"reason":{"type":"string"}},"required":["sessionId","pageId","targetVersion"]}`)
		case "ui.delete_view":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"},"pageId":{"type":"string"},"baseVersion":{"type":"integer","minimum":0}},"required":["sessionId","pageId"]}`)
		case "config.set":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"key":{"type":"string","enum":["workflowTokenBudget","approvalTtlMs"]},"value":{"type":"integer","minimum":1},"workflowTokenBudget":{"type":"integer","minimum":1},"approvalTtlMs":{"type":"integer","minimum":1}},"anyOf":[{"required":["key","value"]},{"required":["workflowTokenBudget"]},{"required":["approvalTtlMs"]}]}`)
		case "ui.view.version":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"},"pageId":{"type":"string"},"version":{"type":"integer","minimum":1}},"required":["pageId","version"]}`)
		case "system.metrics":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"range":{"type":"string","enum":["7d","30d"]},"window":{"type":"string","enum":["7d","30d"]},"tz":{"type":"string"},"timezone":{"type":"string"}}}`)
		case "ui.panel.toggle", "ui.open", "chat.reply", "chat.retract", "schedule.run-now", "task.retry",
			"session.overview.refresh", "ui.update_card",
			"permission.approve", "permission.deny", "file.upload":
			out[i].Idempotent = false
		case "chat.history":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"scope":{"type":"string","enum":["all"]},"sessionId":{"type":"string"},"id":{"type":"string"}},"required":["id"]}`)
		case "memory.agent-memory":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer","minimum":1},"sessionId":{"type":"string"},"id":{"type":"string"}},"required":["id"]}`)
		case "memory.list":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"},"scope":{"type":"string"},"status":{"type":"string"},"limit":{"type":"integer","minimum":1},"sessionId":{"type":"string"}}}`)
		case "session.files":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"},"kind":{"type":"string","enum":["artifact","upload","workspace"]}},"required":["sessionId"]}`)
		case "file.deliverables":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer","minimum":1,"maximum":100},"offset":{"type":"integer","minimum":0}}}`)
		case "session.deliverables":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"taskId":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":100},"sessionId":{"type":"string"}},"required":["sessionId"]}`)
		case "session.tasks":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"mode":{"type":"string"},"batchId":{"type":"string"},"before":{"type":"string"},"status":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":100},"sessionId":{"type":"string"}},"required":["sessionId"]}`)
		case "session.task.get":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"traceLimit":{"type":"integer","minimum":1,"maximum":500},"traceBefore":{"type":"integer","minimum":0},"sessionId":{"type":"string"},"taskId":{"type":"string"}},"required":["sessionId","taskId"]}`)
		case "session.task.cancel":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"scope":{"type":"string","enum":["self","chain"]},"sessionId":{"type":"string"},"taskId":{"type":"string"}},"required":["sessionId","taskId"]}`)
		case "session.task.retry":
			out[i].Idempotent = false
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"},"taskId":{"type":"string"}},"required":["sessionId","taskId"]}`)
		case "task.graph":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"batchId":{"type":"string"},"sessionId":{"type":"string"}},"required":["sessionId"]}`)
		case "task.plan.list":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"}},"required":["sessionId"]}`)
		case "task.plan.get":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"},"planId":{"type":"string"}},"required":["sessionId","planId"]}`)
		case "task.plan.propose":
			out[i].Idempotent = false
			out[i].Params = json.RawMessage(`{
			"type":"object","properties":{
				"title":{"type":"string"},
				"goal":{"type":"string"},
				"steps":{"type":"array","items":{"type":"string"}},
				"stepReason":{"type":"object","properties":{"source":{"type":"string"},"count":{"type":"integer","minimum":0},"markers":{"type":"array","items":{"type":"string"}}}},
				"tasks":` + batchTasksSchema + `,
				"multiRound":{"type":"boolean"},
				"crossDomain":{"type":"boolean"},
				"sessionId":{"type":"string"},
				"requestText":{"type":"string"}
			},"required":["sessionId","requestText"]
		}`)
		case "task.create":
			out[i].Params = json.RawMessage(`{
			"type":"object","properties":{
				"mode":{"type":"string","enum":["plan","react","explore"]},
				"goal":{"type":"string"},
				"inputs":{"type":"array","items":{"type":"string"}},
				"constraints":{"type":"array","items":{"type":"string"}},
				"kind":{"type":"string"},
				"clientMutationId":{"type":"string"},
				"tasks":` + batchTasksSchema + `,
				"title":{"type":"string"},
				"payload":{"type":"string"},
				"complexity":{"type":"string"},
				"sessionId":{"type":"string"}
			},"required":["sessionId","mode"],"anyOf":[{"required":["tasks"]},{"required":["title"]}]
		}`)
		case "task.resume":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"reason":{"type":"string"},"sessionId":{"type":"string"},"taskId":{"type":"string"}},"required":["sessionId","taskId"]}`)
		case "workflow.members":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"sessionId":{"type":"string"}},"required":["id"]}`)
		case "schedule.list", "session.decisions":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"}}}`)
		case "task.list":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"},"status":{"type":"string","enum":["pending","blocked","queued","running","done","failed","cancelled","interrupted"]}}}`)
		case "schedule.update":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"sessionId":{"type":"string"},"title":{"type":"string"},"prompt":{"type":"string"},"trigger":{"oneOf":[{"type":"string"},{"type":"object"}]},"triggerType":{"type":"string"},"triggerExpr":{"type":"string"},"timezone":{"type":"string"},"enabled":{"type":"boolean"}},"required":["id"]}`)
		case "schedule.create":
			out[i].Params = json.RawMessage(`{
				"type":"object",
				"properties":{
					"sessionId":{"type":"string"},"title":{"type":"string"},"prompt":{"type":"string"},
					"trigger":{"oneOf":[{"type":"string","description":"例如 every 1h"},{"type":"object"}]},
					"triggerType":{"type":"string","enum":["once","interval","daily","weekly","cron"]},
					"triggerExpr":{"type":"string"},"timezone":{"type":"string"},"enabled":{"type":"boolean"}
				},"required":["prompt"]}`)
		case "chat.correct":
			out[i].Disabled = true
			out[i].Description = "已禁用：消息编辑/修改不再提供"
		case "chat.send_card":
			out[i].Params = json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string","description":"目标会话 id"},"fallbackText":{"type":"string","description":"卡片不可渲染时展示给用户的纯文本，必须非空"},"schema":{"type":"object","description":"视图 schema。最小合法示例：{\"title\":\"标题\",\"meta\":{\"createdBy\":\"agent\"},\"layout\":{\"kind\":\"rows\"},\"blocks\":[{\"id\":\"b1\",\"type\":\"text\",\"props\":{\"text\":\"正文\"}},{\"id\":\"b2\",\"type\":\"form\",\"props\":{\"fields\":[{\"name\":\"choice\",\"label\":\"选择\",\"kind\":\"select\",\"options\":[\"A\",\"B\"]}],\"submitLabel\":\"提交\"},\"actions\":[{\"id\":\"submit\",\"action\":\"chat.send\",\"label\":\"提交\"}]}],\"equivalence\":{\"chatPrompt\":\"用一句话描述这张卡片\"}}；块字段只允许 id/type/props/data/actions，且必须有 meta.createdBy 与 layout.kind"}},"required":["sessionId","schema","fallbackText"]}`)
		case "ui.set_view":
			out[i].Idempotent = false
			out[i].Params = json.RawMessage(`{
				"type":"object",
				"properties":{
					"sessionId":{"type":"string"},
					"pageId":{"type":"string"},
					"mode":{"type":"string","enum":["create","replace","patch","rollback"]},
					"schema":{"type":"object"},
					"patch":{"type":"object"},
					"baseVersion":{"type":"integer","minimum":0},
					"targetVersion":{"type":"integer","minimum":1},
					"reason":{"type":"string"},
					"dryRun":{"type":"boolean"}
				},
				"required":["sessionId","reason"]
			}`)
		}
	}
	return out
}

// DirectRestriction describes actions intentionally retained for compatibility,
// dry runs or operator-only workflows. It never authorizes an operation.
func (d Definition) DirectRestriction() string {
	switch d.Name {
	case "session.move":
		return "当前版本不支持更改会话的父级"
	case "chat.search":
		return "全文搜索暂未开放为动作"
	}
	if d.Risk == "R4" || d.Risk == "R5" {
		return "破坏性动作禁止直接执行"
	}
	if d.Disabled {
		return d.Description
	}
	return ""
}

func List() []Definition {
	out := make([]Definition, 0, len(definitions))
	for _, definition := range definitions {
		if definition.Disabled {
			continue
		}
		out = append(out, definition)
	}
	return out
}

func Find(name string) (Definition, bool) {
	for _, item := range definitions {
		if item.Name == name {
			return item, true
		}
	}
	return Definition{}, false
}

func ToolName(name string) string {
	normalized := strings.ReplaceAll(name, ".", "_")
	normalized = strings.ReplaceAll(normalized, "-", "_")
	return "simo_" + normalized
}

func FindByTool(tool string) (Definition, bool) {
	for _, item := range definitions {
		if ToolName(item.Name) == tool {
			return item, true
		}
	}
	return Definition{}, false
}

func ResolveName(name string) (Definition, bool) {
	if definition, ok := Find(name); ok {
		return definition, true
	}
	return FindByTool(name)
}

// EquivalentRoutes lists alternate HTTP paths backed by the same operation.
func (d Definition) EquivalentRoutes() []string {
	switch d.Name {
	case "system.metrics":
		return []string{"GET /api/metrics/dashboard"}
	case "team.get":
		return []string{"GET /api/teams/{id}", "GET /api/teams/{id}/members"}
	case "chat.history":
		return []string{"GET /api/sessions/{id}/messages/all"}
	default:
		return nil
	}
}
