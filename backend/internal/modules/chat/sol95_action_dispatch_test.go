package chat

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreAction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	coreSession "simo/internal/core/session"
	"simo/internal/platform/llm"
	"simo/internal/platform/tokenmeter"
)

func TestUnitSol95ActionAgentDiscoveryAgreesWithAgentDetails(t *testing.T) {
	f := unitLoop(t)
	response := sol30Request(t, f.m, "POST", "/api/actions/agent.list", "{}", "", 200)
	var reviewer map[string]any
	for _, row := range response["data"].([]any) {
		agent := sol30Object(t, row)
		if agent["id"] == "reviewer" {
			reviewer = agent
			break
		}
	}
	if reviewer == nil || reviewer["name"] != "审校" {
		t.Fatalf("reviewer did not appear in agent catalog: %v", response)
	}
	details := sol30Request(t, f.m, "POST", "/api/actions/agent.get", `{"id":"reviewer"}`, "", 200)
	if !reflect.DeepEqual(details["data"], reviewer) {
		t.Fatalf("agent details differ from catalog: %v", details)
	}
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/agent.get", `{"id":"retired-agent"}`, "", 404), "UNKNOWN_AGENT")
	if !reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeActionExecuted, eventlog.TypeActionExecuted}) {
		t.Fatalf("failed discovery received a success audit: %v", f.events.kinds())
	}
}

func TestUnitSol95ActionScheduleListProjectsAppointmentAndReportsStoreFailure(t *testing.T) {
	f := unitLoop(t)
	const query = "FROM schedules ORDER BY created_at DESC"
	s := Schedule{
		ID: "morning", SessionID: "owner", Title: "Budget review", Prompt: "Check open invoices",
		Trigger: ScheduleTrigger{Type: "daily", Expr: "09:00", Timezone: "Asia/Tokyo"},
		Enabled: true, NextRunAt: 18000, LastRunAt: 12000, LastStatus: "done", RunCount: 3,
		CreatedAt: 5000, UpdatedAt: 15000,
	}
	f.sql.ExpectQuery(query).WillReturnRows(scheduleTestRow(s)).RowsWillBeClosed()
	out := sol30Request(t, f.m, "POST", "/api/actions/schedule.list", "{}", "127.0.0.1:9104", 200)
	rows := out["data"].([]any)
	want := map[string]any{
		"id": s.ID, "sessionId": s.SessionID, "title": s.Title, "prompt": s.Prompt,
		"triggerType": s.Trigger.Type, "triggerExpr": s.Trigger.Expr, "timezone": s.Trigger.Timezone,
		"enabled": true, "nextRunAt": float64(s.NextRunAt), "lastRunAt": float64(s.LastRunAt),
		"lastStatus": s.LastStatus, "runCount": float64(s.RunCount),
		"createdAt": float64(s.CreatedAt), "updatedAt": float64(s.UpdatedAt),
	}
	if !reflect.DeepEqual(rows, []any{want}) {
		t.Fatalf("appointment projection = %v", rows)
	}
	f.sql.ExpectQuery(query).WillReturnError(errors.New("schedules unavailable"))
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/schedule.list", "{}", "127.0.0.1:9104", 500), "ACTION_INTERNAL")
	if !reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeActionExecuted}) {
		t.Fatalf("failed schedule list reported success: %v", f.events.kinds())
	}
}

func TestUnitSol95ActionTeamReadsPreserveMembershipContentAndTemplateRevision(t *testing.T) {
	f := unitLoop(t)
	const prefix = "/api/actions/team."
	const teamID = "team-approval"
	const idArg = `{"id":"team-approval"}`
	const teamQuery = "SELECT id,name,lead_session_id,status,created_at,updated_at FROM teams"
	f.sql.ExpectQuery(teamQuery).WithArgs("child", "child").
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "lead_session_id", "status", "created_at", "updated_at"}).
			AddRow(teamID, "Procurement", "lead", "active", 6, 10))
	teamListMembers(f, teamID, teamFixtureRows())
	team := sol30Object(t, sol30Request(t, f.m, "POST", prefix+"get", `{"sessionId":"child"}`, "", 200)["data"])
	if got := sol30Object(t, team["team"]); got["id"] != teamID || got["leadSessionId"] != "lead" || len(team["members"].([]any)) != 2 {
		t.Fatalf("team lookup = %v", team)
	}

	const messageQuery = "FROM team_messages WHERE team_id="
	readerQuery := "SELECT EXISTS"
	f.sql.ExpectQuery(readerQuery).WithArgs("main", teamID).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
	f.sql.ExpectQuery(messageQuery).WithArgs(teamID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "from_session_id", "to_session_id", "kind", "payload_json", "status", "created_at"}).
			AddRow("msg-1", "lead", "child", "direct", `{"content":"approval ready"}`, "delivered", 9)).
		RowsWillBeClosed()
	msgs := sol30Request(t, f.m, "POST", prefix+"messages", idArg, "", 200)["data"].([]any)
	msg := sol30Object(t, msgs[0])
	if len(msgs) != 1 || msg["fromSessionId"] != "lead" || msg["toSessionId"] != "child" ||
		msg["status"] != "delivered" || msg["createdAt"] != float64(9) ||
		sol30Object(t, msg["payload"])["content"] != "approval ready" {
		t.Fatalf("internal message lookup = %v", msgs)
	}

	teamExpectDeliverables(f, teamID)
	deliverable := sol30Object(t, sol30Request(t, f.m, "POST", prefix+"deliverables", idArg, "", 200)["data"].([]any)[0])
	if deliverable["artifactId"] != "artifact-1" || deliverable["toMemberId"] != "member-2" {
		t.Fatalf("deliverable lookup = %v", deliverable)
	}
	teamExpectTriggers(f, teamID)
	trigger := sol30Object(t, sol30Request(t, f.m, "POST", prefix+"triggers", idArg, "", 200)["data"].([]any)[0])
	if trigger["maxRetries"] != float64(2) || trigger["onEvent"] != "deliverable_ready" || trigger["idempotencyKey"] != "once" {
		t.Fatalf("trigger lookup = %v", trigger)
	}
	teamTemplateQuery(f, "review", "Review group", "", 4, teamRoleRows([][4]string{{"reviewer", "Review", "generic", "reviewer"}}))
	template := sol30Object(t, sol30Request(t, f.m, "POST", prefix+"template.get", `{"id":"review"}`, "", 200)["data"])
	if template["version"] != float64(4) || sol30Object(t, template["roles"].([]any)[0])["roleKey"] != "reviewer" {
		t.Fatalf("template lookup = %v", template)
	}

	f.sql.ExpectQuery(teamQuery).WithArgs("child", "child").WillReturnError(errors.New("teams offline"))
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", prefix+"get", `{"sessionId":"child"}`, "", 500), "ACTION_INTERNAL")
	f.sql.ExpectQuery(readerQuery).WithArgs("main", teamID).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
	f.sql.ExpectQuery(messageQuery).WithArgs(teamID).WillReturnError(errors.New("internal messages offline"))
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", prefix+"messages", idArg, "", 500), "ACTION_INTERNAL")
	if len(f.events.entries) != 5 {
		t.Fatalf("team reads audited failures as successes: %v", f.events.kinds())
	}
}

func TestUnitSol95ActionTeamCreateFailuresNeverProvisionMembers(t *testing.T) {
	f := unitLoop(t)
	port := &teamSessionPort{children: map[string]string{"Read quotes": "read-child"}}
	atomicPort := &atomicTeamSessionPort{teamSessionPort: port, db: f.db}
	f.m.sessions = atomicPort
	const path = "/api/actions/team.create"
	f.sql.ExpectQuery("FROM team_templates WHERE id").WithArgs("missing").WillReturnError(sql.ErrNoRows)
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, `{"sessionId":"lead","templateId":"missing"}`, "", 500), "ACTION_INTERNAL")
	f.sql.ExpectBegin()
	f.record("INSERT INTO sessions", "read-child", "lead", "Read quotes", sqlmock.AnyArg(), "simo")
	f.record("INSERT OR IGNORE INTO specs", "spec-read-child", "read-child", "draft", 1, "[]", "[]", sqlmock.AnyArg(), sqlmock.AnyArg())
	f.sql.ExpectExec("INSERT INTO teams").WithArgs(sqlmock.AnyArg(), "Prep", "lead", sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnError(errors.New("team storage unavailable"))
	f.sql.ExpectRollback()
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, `{"sessionId":"lead","name":"Prep","members":[{"title":"Read quotes"}]}`, "", 500), "ACTION_INTERNAL")
	if len(port.createCalls) != 1 || len(atomicPort.requestedOwners) != 1 || len(f.events.entries) != 0 {
		t.Fatalf("failed registration provisioned members or published success: %v, %v, %v", port.createCalls, port.owners, f.events.kinds())
	}
}

func TestUnitSol95ActionTeamMessageAcknowledgesDurableDeliveryOnly(t *testing.T) {
	f := unitLoop(t)
	const path = "/api/actions/team.message.send"
	body := `{"teamId":"team-1","fromSessionId":"lead","toSessionId":"child","content":"  please review  ","idempotencyKey":"request-8"}`
	countRows := func(n int) *sqlmock.Rows { return sqlmock.NewRows([]string{"count"}).AddRow(n) }
	f.sql.ExpectQuery("SELECT COUNT").WithArgs("team-1", "lead", "child").WillReturnRows(countRows(2))
	id := &sol30GeneratedID{prefix: "tmsg-"}
	f.write("INSERT INTO team_messages", id, "team-1", "lead", "child", `{"content":"please review"}`, id, "request-8",
		sqlmock.AnyArg(), sqlmock.AnyArg())
	// This endpoint is an operator UI action: the loopback request is the
	// authenticated single operator, who may orchestrate a member-to-member send.
	out := sol30Object(t, sol30Request(t, f.m, "POST", path, body, "127.0.0.1:50000", 200)["data"])
	if out["id"] != id.id || out["status"] != "delivered" || out["content"] != "please review" ||
		!reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeTeamMessageDelivered, eventlog.TypeActionExecuted}) {
		t.Fatalf("delivery receipt or audit = %v, %v", out, f.events.kinds())
	}
}

func TestUnitSol95ActionUsageReportsSameProviderAccountingAsUsageRoute(t *testing.T) {
	f := unitLoop(t)
	const path = "/api/actions/system.usage"
	f.m.meter = nil
	out := sol30Request(t, f.m, "POST", path, "{}", "", 200)
	if total := sol30Object(t, sol30Object(t, out["data"])["total"]); total["totalTokens"] != float64(0) {
		t.Fatalf("disabled meter reported usage: %v", out)
	}
	route := sol30Request(t, f.m, "GET", "/api/usage", "", "", 200)
	if sol30Object(t, route["total"])["totalTokens"] != float64(0) || route["calls"] != float64(0) {
		t.Fatalf("disabled meter route payload = %v", route)
	}
	meter := tokenmeter.New()
	meter.RecordProvider("chat", tokenmeter.Usage{
		PromptTokens: 31, CompletionTokens: 7, ReasoningTokens: 2, TotalTokens: 38, Model: "provider-review",
	})
	meter.RecordProvider("task", tokenmeter.Usage{
		PromptTokens: 12, CompletionTokens: 4, TotalTokens: 16, Model: "provider-task",
	})
	f.m.meter = meter
	action := sol30Object(t, sol30Request(t, f.m, "POST", path, "{}", "", 200)["data"])
	route = sol30Request(t, f.m, "GET", "/api/usage", "", "", 200)
	total := sol30Object(t, action["total"])
	roles := sol30Object(t, action["byRole"])
	if !reflect.DeepEqual(action, route) || total["estimated"] != false ||
		total["totalTokens"] != float64(54) || total["reasoningTokens"] != float64(2) ||
		sol30Object(t, roles["chat"])["model"] != "provider-review" ||
		sol30Object(t, roles["task"])["totalTokens"] != float64(16) || action["calls"] != float64(2) {
		t.Fatalf("usage accounting = %v (route %v)", action, route)
	}
}

func TestUnitSol95ActionReplyPersistsQuotedMessageAndReturnsItsUserReceipt(t *testing.T) {
	f := unitLoop(t)
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "owner", Title: "Vendor quotes"}}}
	const path = "/api/actions/chat.reply"
	const body = `{"sessionId":"owner","text":"  请再比较两份报价  ","replyToMessageId":"quote"}`
	const quoteQuery = "SELECT role, text, session_id FROM messages WHERE id"
	f.sql.ExpectQuery(quoteQuery).WithArgs("quote").WillReturnError(errors.New("quotes unavailable"))
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, body, "", 500), "ACTION_INTERNAL")
	if len(f.events.entries) != 0 {
		t.Fatalf("failed quote lookup admitted a message: %v", f.events.kinds())
	}

	f.sql.ExpectQuery(quoteQuery).WithArgs("quote").
		WillReturnRows(sqlmock.NewRows([]string{"role", "text", "session_id"}).AddRow(RoleAgent, "上周记录的两份报价", "owner"))
	releaseChannel := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseChannel) })
	defer func() {
		release()
		f.m.wg.Wait()
	}()
	f.m.store = sol30CardTurnGate{chatStore: f.m.store, ready: releaseChannel}
	userID, replyID := &sol30GeneratedID{prefix: "msg-"}, &sol30GeneratedID{prefix: "msg-"}
	turnID := &sol30GeneratedID{prefix: "turn-"}
	f.sql.ExpectBegin()
	f.record("INSERT INTO turns", turnID, "owner", "running", sqlmock.AnyArg(), 0)
	f.record("INSERT INTO messages", userID, "owner", RoleUser, "请再比较两份报价", sqlmock.AnyArg(), StatusDone, "", "", "", "", "", "quote")
	f.record("INSERT INTO messages", replyID, "owner", RoleAgent, "", sqlmock.AnyArg(), StatusStreaming, "", "", "", "", "", "")
	f.sql.ExpectCommit()
	f.write("INSERT INTO decisions")
	const answer = "已列出两份报价。"
	f.m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
		prompt := req.Messages[len(req.Messages)-1]
		if prompt.Role != "user" || !strings.Contains(prompt.Content, "上周记录的两份报价") ||
			!strings.Contains(prompt.Content, "请再比较两份报价") {
			t.Errorf("model did not receive the quoted reply context: %v", prompt)
		}
		return loopStream(loopDelta(answer)), nil
	}}

	out := sol30Object(t, sol30Request(t, f.m, "POST", path, body, "", 200)["data"])
	if out["messageId"] != userID.id || userID.id == replyID.id {
		t.Fatalf("reply receipt = %v, user=%s assistant=%s", out, userID.id, replyID.id)
	}
	f.sql.ExpectQuery("SELECT id, session_id, role, text").WithArgs("owner").
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "role", "text", "at", "status", "task_id", "workflow_id",
			"tool", "approval_id", "category", "reply_to_id", "batch_id", "reasoning_content", "sequence"}).
			AddRow(userID.id, "owner", RoleUser, "请再比较两份报价", 120, StatusDone, "", "", "", "", "", "quote", "", "", 17)).
		RowsWillBeClosed()
	f.sql.ExpectQuery("FROM message_attachments").WithArgs(userID.id).
		WillReturnRows(sqlmock.NewRows([]string{"message_id"})).RowsWillBeClosed()
	f.write("UPDATE messages SET category", CategoryConsultation, replyID)
	f.write("UPDATE messages SET text = text", answer, replyID)
	f.write("UPDATE messages SET reasoning_content", "", replyID)
	f.terminalWrites(replyID, turnID, StatusDone, "ended", true)
	release()
	f.m.wg.Wait()
	var user Message
	for _, ev := range f.events.entries {
		if msg, ok := ev.data.(Message); ev.typ == eventlog.TypeMessageCreated && ok && msg.Role == RoleUser {
			user = msg
		}
	}
	if user.ID != userID.id || user.ReplyToID != "quote" || user.ReplyTo == nil ||
		user.ReplyTo.Text != "上周记录的两份报价" || user.ReplyTo.SessionTitle != "Vendor quotes" {
		t.Fatalf("user-side quote event lost original message identity: %+v", user)
	}
}

func TestUnitSol95ActionWithGrantStillNeedsWorkflowService(t *testing.T) {
	f := unitLoop(t)
	const raw = `{"sessionId":"owner","title":"Review supplier quote"}`
	tool := coreAction.ToolName("workflow.start")
	f.sql.ExpectQuery("FROM action_approval_receipts").WithArgs("owner", sqlmock.AnyArg()).WillReturnError(sql.ErrNoRows)
	f.sql.ExpectQuery("SELECT 1 FROM approval_grants").WithArgs("owner", tool, "args:"+raw, "args:"+raw, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"ok"}).AddRow(1))
	f.write("INSERT INTO action_approval_receipts", sqlmock.AnyArg(), sqlmock.AnyArg(), nil, false, false, "Error: "+workflowUnavailableMessage)
	f.write("UPDATE action_approval_receipts SET response_status", http.StatusNotImplemented, sqlmock.AnyArg(), sqlmock.AnyArg())
	out := sol30Request(t, f.m, "POST", "/api/actions/workflow.start", raw, sol30Loopback, 501)
	diagnostic := sol30ErrorCode(t, out, "ACTION_UNSUPPORTED")
	if diagnostic["message"] != "工作流不可用" || len(f.events.entries) != 0 || out["data"] != nil {
		t.Fatalf("missing workflow service emitted accepted work: %v, events=%v", out, f.events.kinds())
	}
}

func TestUnitSol95ReadOnlyToolInvocationsPropagateMissingAgentWithoutSuccessPayload(t *testing.T) {
	const owner = "owner"
	for _, call := range []struct {
		tool, args string
	}{
		{"actions_invoke", `{"name":"agent.get","args":{"id":"retired-agent"}}`},
		{coreAction.ToolName("agent.get"), `{"id":"retired-agent"}`},
	} {
		t.Run(call.tool, func(t *testing.T) {
			f := unitLoop(t)
			result := sol30CallTool(t, f.m, owner, call.tool, call.args)
			audit := sol30ToolAudit(t, f, call.tool, owner, "allow", "R0", sandboxWorkspaceWrite)
			if result != "Error: 未知智能体" || audit["result"] != result {
				t.Fatalf("read-only action failure returned misleading data: %q, audit=%v", result, audit)
			}
		})
	}
}
