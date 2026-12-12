package tasks

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
	"simo/internal/platform/workspace"
)

type sol30MemberProjection struct {
	AgentID      string
	OwnerAgentID string
	Name         string
	Role         string
	Status       string
	StateReason  string
	TaskID       string
	WorkflowID   string
	SessionID    string
	Progress     int
	Attempt      int
	CreatedAt    int64
}

type sol30TeamResponse struct {
	OK                  bool
	Code                string
	Error               string
	Partial             bool
	Warnings            []map[string]string
	WorkflowID          string
	StateReason         string
	Total               int
	Members             []sol30MemberProjection
	GlobalConcurrency   int
	WorkflowConcurrency int
}

func TestUnitLegacyTeamProjectsTaskOwnersAndDirectChildSessions(t *testing.T) {
	t.Setenv("SIMO_TASK_EXECUTOR", "  task-worker  ")
	t.Setenv("SIMO_MAX_CONCURRENCY", "48")
	t.Setenv("SIMO_WORKFLOW_CONCURRENCY", "invalid")
	u := taskUnitFixture(t)
	task := unitTaskRow("task-a", coretask.StatusQueued)
	task.WorkflowID, task.Attempt = "flow-a", 2
	u.mock.ExpectQuery("FROM tasks WHERE session_id = . ORDER BY").WithArgs("owner").WillReturnRows(taskRows(task))
	u.mock.ExpectQuery("SELECT id,title,owner_agent_id,created_at FROM sessions WHERE parent_id=").
		WithArgs("owner").WillReturnRows(unitRows("id title owner created",
		[]driver.Value{"child-a", "默认代理", "", 15},
		[]driver.Value{"child-b", "复核会话", "agent:reviewer", 20}))

	got := sol30HTTP[sol30TeamResponse](t, u.Module, "GET", "/api/team?sessionId=%20owner%20", "", 200)
	if !got.OK || got.Partial || len(got.Warnings) != 0 || got.Total != 3 || len(got.Members) != got.Total ||
		got.GlobalConcurrency != 32 || got.WorkflowConcurrency != 3 {
		t.Fatalf("team = %+v", got)
	}
	member := got.Members[0]
	if member.AgentID != "agent:task-worker" || member.OwnerAgentID != member.AgentID ||
		member.Role != "task" || member.Status != coretask.StatusQueued || member.StateReason == "" ||
		member.TaskID != task.ID || member.WorkflowID != task.WorkflowID || member.SessionID != task.SessionID ||
		member.Attempt != task.Attempt || member.Name != task.Title {
		t.Errorf("task member = %+v", member)
	}
	for i, want := range []sol30MemberProjection{
		{AgentID: "simo", OwnerAgentID: "simo", Name: "默认代理", Role: "session", Status: "active", SessionID: "child-a", CreatedAt: 15},
		{AgentID: "agent:reviewer", OwnerAgentID: "agent:reviewer", Name: "复核会话", Role: "session", Status: "active", SessionID: "child-b", CreatedAt: 20},
	} {
		if got.Members[i+1] != want {
			t.Errorf("session member = %+v, want %+v", got.Members[i+1], want)
		}
	}
	u.quiet(t)
}

func TestUnitLegacyTeamWarnsWhenChildProjectionQueryFailsButKeepsTasks(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("work", coretask.StatusRunning)
	task.ExecutorAgentID, task.Progress = "agent:assigned", 35
	u.mock.ExpectQuery("FROM tasks WHERE session_id = . ORDER BY").WithArgs("owner").WillReturnRows(taskRows(task))
	u.mock.ExpectQuery("FROM sessions WHERE parent_id").WithArgs("owner").WillReturnError(errors.New("children unavailable"))

	got := sol30HTTP[sol30TeamResponse](t, u.Module, "GET", "/api/team?sessionId=owner", "", 200)
	if !got.OK || !got.Partial || len(got.Warnings) != 1 || got.Warnings[0]["code"] != "child_projection_unavailable" ||
		got.Warnings[0]["message"] != "部分子会话成员暂不可读取，请刷新重试" || got.Total != 1 || len(got.Members) != 1 || got.Members[0].TaskID != task.ID ||
		got.Members[0].Progress != 35 || got.Members[0].OwnerAgentID != task.ExecutorAgentID {
		t.Fatalf("team = %+v", got)
	}
	u.quiet(t)
}

func TestUnitLegacyTeamWarnsAndKeepsReadableChildrenWhenARowCannotBeDecoded(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("work", coretask.StatusRunning)
	u.mock.ExpectQuery("FROM tasks WHERE session_id = . ORDER BY").WithArgs("owner").WillReturnRows(taskRows(task))
	u.mock.ExpectQuery("FROM sessions WHERE parent_id").WithArgs("owner").WillReturnRows(
		unitRows("id title owner created", []driver.Value{"valid-child", "可读成员", "reviewer", int64(10)},
			[]driver.Value{"broken-child", "不可读成员", "reviewer", nil},
			[]driver.Value{"later-child", "后续可读成员", "builder", int64(30)}),
	)
	got := sol30HTTP[sol30TeamResponse](t, u.Module, "GET", "/api/team?sessionId=owner", "", 200)
	if !got.OK || !got.Partial || len(got.Warnings) != 1 || got.Warnings[0]["code"] != "child_projection_incomplete" ||
		got.Total != 3 || len(got.Members) != got.Total || got.Members[0].TaskID != task.ID ||
		got.Members[1].SessionID != "valid-child" || got.Members[2].SessionID != "later-child" {
		t.Fatalf("team projection did not preserve known rows with a partial warning: %+v", got)
	}
	u.quiet(t)
}

func TestUnitLegacyTeamDoesNotReturnAnEmptyTeamWhenTaskStorageFails(t *testing.T) {
	u := taskUnitFixture(t)
	u.mock.ExpectQuery("FROM tasks ORDER BY").WithoutArgs().WillReturnError(errors.New("tasks unavailable"))
	got := sol30HTTP[sol30TeamResponse](t, u.Module, "GET", "/api/team", "", 500)
	if got.OK || got.Code != "internal" || got.Error != "读取团队失败" || got.Members != nil {
		t.Fatalf("team error = %+v", got)
	}
	u.quiet(t)
}

type sol30WorkflowResponse struct {
	OK        bool
	Code      string
	Error     string
	Workflow  *coretask.Workflow
	Workflows []coretask.Workflow
}

func TestUnitLegacyWorkflowReadsExposePendingMemberAndProgress(t *testing.T) {
	for _, path := range []string{"/api/workflows?sessionId=%20owner", "/api/workflows/flow", "/api/workflows/flow/members"} {
		t.Run(path, func(t *testing.T) {
			u := taskUnitFixture(t)
			ready := unitTaskRow("ready", coretask.StatusDone)
			pending := unitTaskRow("wait", coretask.StatusPending)
			for _, item := range []*coretask.Task{&ready, &pending} {
				item.WorkflowID = "flow"
				item.ExecutorAgentID = "agent:workflow-worker"
			}
			if strings.Contains(path, "?") {
				u.mock.ExpectQuery("FROM workflows WHERE session_id = . ORDER BY").WithArgs("owner").WillReturnRows(wfRow("flow", "running"))
				u.mock.ExpectQuery("FROM tasks WHERE workflow_id").WithArgs("flow").WillReturnRows(taskRows(ready, pending))
				for _, item := range []coretask.Task{ready, pending} {
					u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(item.ID).
						WillReturnRows(unitRows("id task name mime size created kind scope path"))
				}
			} else {
				u.workflowRead("flow", "running", ready, pending)
			}
			if strings.HasSuffix(path, "/members") {
				got := sol30HTTP[sol30TeamResponse](t, u.Module, "GET", path, "", 200)
				if !got.OK || got.WorkflowID != "flow" || got.StateReason == "" || got.Total != 2 || len(got.Members) != 2 {
					t.Fatalf("workflow team = %+v", got)
				}
				member := got.Members[1]
				if member.TaskID != pending.ID || member.AgentID != pending.ExecutorAgentID || member.StateReason == "" ||
					member.Role != "task" || member.WorkflowID != pending.WorkflowID || member.SessionID != pending.SessionID ||
					got.Members[0].Status != coretask.StatusDone {
					t.Fatalf("workflow members = %+v", got.Members)
				}
			} else {
				got := sol30HTTP[sol30WorkflowResponse](t, u.Module, "GET", path, "", 200)
				wf := got.Workflow
				if strings.Contains(path, "?") {
					if len(got.Workflows) != 1 {
						t.Fatalf("workflows = %+v", got.Workflows)
					}
					wf = &got.Workflows[0]
				}
				if !got.OK || wf == nil || wf.ID != "flow" || wf.Status != "running" ||
					wf.StateReason == "" || wf.Progress != 50 || len(wf.Tasks) != 2 ||
					wf.Tasks[1].ID != pending.ID || wf.Tasks[1].DisplayStatus != "pending" || wf.Tasks[1].StateReason == "" {
					t.Fatalf("workflow = %+v", wf)
				}
			}
			u.quiet(t)
		})
	}
}

func TestUnitLegacyWorkflowControlsPreserveAnAlreadyCompletedWorkflow(t *testing.T) {
	for _, action := range []string{"pause", "resume", "cancel"} {
		t.Run(action, func(t *testing.T) {
			u := taskUnitFixture(t)
			done := unitTaskRow("finished", coretask.StatusDone)
			u.workflowRead("flow", "done", done)
			got := sol30HTTP[sol30WorkflowResponse](t, u.Module, "POST", "/api/workflows/flow/"+action, "", 200)
			if !got.OK || got.Workflow == nil || got.Workflow.ID != "flow" || got.Workflow.Status != "done" ||
				got.Workflow.Progress != 100 || len(got.Workflow.Tasks) != 1 || got.Workflow.Tasks[0].ID != done.ID {
				t.Fatalf("workflow = %+v", got.Workflow)
			}
			u.quiet(t)
		})
	}
}

func TestUnitLegacyWorkflowRoutesTranslateReadErrors(t *testing.T) {
	for _, tc := range []struct {
		method, path, wantCode string
		err                    error
		wantStatus             int
	}{
		{"GET", "/api/workflows", "internal", errors.New("unavailable"), 500},
		{"GET", "/api/workflows/flow", "not_found", sql.ErrNoRows, 404},
		{"GET", "/api/workflows/flow/members", "not_found", sql.ErrNoRows, 404},
		{"POST", "/api/workflows/flow/pause", "not_found", sql.ErrNoRows, 404},
		{"POST", "/api/workflows/flow/resume", "internal", errors.New("unavailable"), 500},
		{"POST", "/api/workflows/flow/cancel", "bad_request", ErrInvalid, 400},
	} {
		t.Run(tc.path, func(t *testing.T) {
			u := taskUnitFixture(t)
			if tc.path == "/api/workflows" {
				u.mock.ExpectQuery("FROM workflows ORDER BY").WithoutArgs().WillReturnError(tc.err)
			} else {
				u.mock.ExpectQuery("FROM workflows WHERE id").WithArgs("flow").WillReturnError(tc.err)
			}
			got := sol30HTTP[sol30WorkflowResponse](t, u.Module, tc.method, tc.path, "", tc.wantStatus)
			if got.OK || got.Code != tc.wantCode || got.Error == "" || got.Workflow != nil || got.Workflows != nil {
				t.Fatalf("workflow error = %+v", got)
			}
			u.quiet(t)
		})
	}
}

type sol30ArtifactProjection struct {
	coretask.Artifact
	WorkspacePath    json.RawMessage
	WorkspaceRelPath json.RawMessage
	RelPath          json.RawMessage
}

type sol30ArtifactResponse struct {
	OK        bool
	Code      string
	Error     json.RawMessage
	Message   string
	Artifact  *sol30ArtifactProjection
	Artifacts []sol30ArtifactProjection
}

type sol30ArtifactSessions struct {
	artifactScope
	lookups []string
}

func (s *sol30ArtifactSessions) Get(_ context.Context, id string) (coresession.Session, error) {
	s.lookups = append(s.lookups, id)
	if id == "owner" {
		return coresession.Session{ID: id}, nil
	}
	return coresession.Session{}, coresession.ErrNotFound
}

func sol30ArtifactRow() []driver.Value {
	return []driver.Value{
		"file-a", "task-a", "月结.pdf", "application/pdf", 42, 17,
		coretask.ArtifactDeliveryKindUser, coretask.ArtifactStorageWorkspace, "main/owner/output/月结.pdf",
	}
}

func sol30CheckArtifact(t *testing.T, artifact *sol30ArtifactProjection) {
	t.Helper()
	if artifact == nil || !artifact.UserDelivery || artifact.ID != "file-a" || artifact.TaskID != "task-a" ||
		artifact.Name != "月结.pdf" || artifact.Mime != "application/pdf" || artifact.Size != 42 ||
		artifact.DeliveryKind != coretask.ArtifactDeliveryKindUser || artifact.StorageScope != coretask.ArtifactStorageWorkspace ||
		artifact.PreviewURL != "/api/artifacts/file-a/content" || artifact.DownloadURL != "/api/artifacts/file-a/content?download=1" ||
		artifact.WorkspacePath != nil || artifact.WorkspaceRelPath != nil || artifact.RelPath != nil {
		t.Fatalf("artifact = %+v", artifact)
	}
}

func TestUnitLegacyArtifactListsRespectTaskSessionAndChildScope(t *testing.T) {
	for _, tc := range []struct {
		name, path, query string
		args              []driver.Value
		wantsSession      bool
		wantsChildren     bool
	}{
		{"task filter wins", "/api/artifacts?taskId=%20task-a&sessionId=owner&includeChildren=1",
			"FROM task_artifacts WHERE task_id", []driver.Value{"task-a"}, true, false},
		{"all artifacts", "/api/artifacts", "FROM task_artifacts ORDER BY", nil, false, false},
		{"session only", "/api/artifacts?sessionId=%20owner%20",
			"WHERE .*t.session_id IN .*OR a.task_id IN", []driver.Value{"owner", "session:owner", coretask.ArtifactDeliveryKindUser}, true, false},
		{"include child sessions", "/api/artifacts?sessionId=owner&includeChildren=TRUE",
			"WHERE .*t.session_id IN .*OR a.task_id IN", []driver.Value{"owner", "child", "session:owner", "session:child", coretask.ArtifactDeliveryKindUser}, true, true},
		{"include child sessions numeric", "/api/artifacts?sessionId=owner&includeChildren=1",
			"WHERE .*t.session_id IN .*OR a.task_id IN", []driver.Value{"owner", "child", "session:owner", "session:child", coretask.ArtifactDeliveryKindUser}, true, true},
		{"session route", "/api/sessions/owner/artifacts",
			"WHERE .*t.session_id = . OR a.task_id = ", []driver.Value{"owner", "session:owner", coretask.ArtifactDeliveryKindUser}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := taskUnitFixture(t)
			sessions := &sol30ArtifactSessions{artifactScope: artifactScope{owners: []string{"owner", "child"}}}
			u.SetSessions(sessions)
			u.mock.ExpectQuery(tc.query).WithArgs(tc.args...).
				WillReturnRows(unitRows("id task name mime size created kind scope path", sol30ArtifactRow()))

			got := sol30HTTP[sol30ArtifactResponse](t, u.Module, "GET", tc.path, "", 200)
			if !got.OK || len(got.Artifacts) != 1 {
				t.Fatalf("artifacts = %+v", got)
			}
			sol30CheckArtifact(t, &got.Artifacts[0])
			wantLookups := []string(nil)
			if tc.wantsSession {
				wantLookups = []string{"owner"}
			}
			if !reflect.DeepEqual(sessions.lookups, wantLookups) {
				t.Errorf("session lookups = %v, want %v", sessions.lookups, wantLookups)
			}
			if tc.wantsChildren {
				if sessions.requested != "owner" || sessions.depth != 16 {
					t.Errorf("descendant scope = %q, depth %d", sessions.requested, sessions.depth)
				}
			} else if sessions.requested != "" {
				t.Errorf("unexpected descendant scope = %q", sessions.requested)
			}
			u.quiet(t)
		})
	}
}

func TestUnitLegacyArtifactListsDistinguishUnknownSessionAndUnavailableStorage(t *testing.T) {
	for _, path := range []string{"/api/artifacts?sessionId=%s", "/api/sessions/%s/artifacts"} {
		for _, owner := range []string{"missing", "owner"} {
			target := strings.Replace(path, "%s", owner, 1)
			t.Run(target, func(t *testing.T) {
				u := taskUnitFixture(t)
				u.SetSessions(&sol30ArtifactSessions{})
				status, code, message := 404, "not_found", "会话不存在"
				if owner == "owner" {
					u.mock.ExpectQuery("FROM task_artifacts").WithArgs("owner", "session:owner", coretask.ArtifactDeliveryKindUser).
						WillReturnError(errors.New("storage unavailable"))
					status, code, message = 500, "internal", "读取产物失败"
				}
				got := sol30HTTP[sol30ArtifactResponse](t, u.Module, "GET", target, "", status)
				if got.OK || got.Code != code || string(got.Error) != `"`+message+`"` || got.Artifacts != nil {
					t.Fatalf("artifact error = %+v", got)
				}
				u.quiet(t)
			})
		}
	}
	u := taskUnitFixture(t)
	request := httptest.NewRequest("GET", "/api/sessions/blank/artifacts", nil)
	request.SetPathValue("id", " ")
	got := sol30Response[sol30ArtifactResponse](t, http.HandlerFunc(u.handleSessionArtifacts), request, 400)
	if got.OK || got.Code != "bad_request" || string(got.Error) != `"sessionId 不能为空"` {
		t.Fatalf("blank session = %+v", got)
	}
	u.quiet(t)
}

func TestUnitLegacyArtifactMetadataKeepsTheWorkspacePathPrivate(t *testing.T) {
	u := taskUnitFixture(t)
	u.mock.ExpectQuery("FROM task_artifacts WHERE id").WithArgs("file-a").
		WillReturnRows(unitRows("id task name mime size created kind scope path legacy", append(sol30ArtifactRow(), "old/artifact.pdf")))
	got := sol30HTTP[sol30ArtifactResponse](t, u.Module, "GET", "/api/artifacts/file-a", "", 200)
	if !got.OK {
		t.Fatalf("artifact response = %+v", got)
	}
	sol30CheckArtifact(t, got.Artifact)
	u.quiet(t)
}

func TestUnitLegacyArtifactContentRejectsUnavailableAndPrivateRecords(t *testing.T) {
	for _, tc := range []struct {
		name, suffix, message, code string
		status                      int
		err                         error
		kind, path                  string
	}{
		{"missing metadata", "/content", "产物不存在", "not_found", 404, sql.ErrNoRows, "", ""},
		{"metadata unavailable", "/content", "读取产物失败", "internal", 500, errors.New("storage unavailable"), "", ""},
		{"private record", "/content", "产物路径非法或不可作为用户交付物", "not_found", 404, nil,
			coretask.ArtifactDeliveryKindInternal, "main/tasks/task-a/_internal/report.txt"},
		{"files view keeps delivery scope", "/content?source=files", "产物路径非法", "not_found", 404, nil,
			coretask.ArtifactDeliveryKindUser, "main/tasks/task-a/_internal/report.txt"},
		{"missing metadata detail", "", "产物不存在", "not_found", 404, sql.ErrNoRows, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.sandbox = &workspace.Policy{}
			query := u.mock.ExpectQuery("FROM task_artifacts WHERE id").WithArgs("file-a")
			if tc.err != nil {
				query.WillReturnError(tc.err)
			} else {
				row := append(sol30ArtifactRow(), "")
				row[6], row[8] = tc.kind, tc.path
				query.WillReturnRows(unitRows("id task name mime size created kind scope path legacy", row))
			}
			got := sol30HTTP[sol30ArtifactResponse](t, u.Module, "GET", "/api/artifacts/file-a"+tc.suffix, "", tc.status)
			if got.OK || got.Code != tc.code || got.Artifact != nil {
				t.Fatalf("artifact error = %+v", got)
			}
			if tc.suffix == "" {
				if string(got.Error) != `"`+tc.message+`"` {
					t.Fatalf("metadata error = %s", got.Error)
				}
			} else {
				var structured struct{ Code, Message string }
				if err := json.Unmarshal(got.Error, &structured); err != nil || structured.Code != tc.code ||
					structured.Message != tc.message || got.Message != tc.message {
					t.Fatalf("content error = %s, message %q", got.Error, got.Message)
				}
			}
			u.quiet(t)
		})
	}
}

func TestUnitArtifactContentTypePreservesExtensionsAndRecognizesUnlabeledPDF(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"REPORT.JSON", []byte("{}"), "application/json; charset=utf-8"},
		{"chart.SVG", []byte("<svg/>"), "image/svg+xml"},
		{"photo.JPEG", nil, "image/jpeg"},
		{"animation.GIF", nil, "image/gif"},
		{"photo.WEBP", nil, "image/webp"},
		{"deck.PPTX", nil, "application/vnd.openxmlformats-officedocument.presentationml.presentation"},
		{"report.doc", nil, "application/msword"},
		{"book.xls", nil, "application/vnd.ms-excel"},
		{"deck.ppt", nil, "application/vnd.ms-powerpoint"},
		{"download", []byte("%PDF-1.7\n"), "application/pdf"},
		{"page", []byte("<html>"), "application/octet-stream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := contentTypeFor(tc.name, tc.data); got != tc.want {
				t.Errorf("content type = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestUnitLegacyWorkflowPauseParksOnlyQueuedMemberBeforeReturningNewState(t *testing.T) {
	u := taskUnitFixture(t)
	queued := unitTaskRow("queued", coretask.StatusQueued)
	running := unitTaskRow("active", coretask.StatusRunning)
	queued.WorkflowID, running.WorkflowID = "flow", "flow"
	queued.Attempt, running.Attempt = 3, 5
	queuedWorker := sol30FinishedWorker(u, queued)
	runningWorker := sol30FinishedWorker(u, running)
	u.workflowRead("flow", "running", running, queued)
	parked := queued
	parked.Status = coretask.StatusPending
	a := sqlmock.AnyArg()
	u.mock.ExpectBegin()
	u.mock.ExpectExec("UPDATE workflows SET status").WithArgs("paused", "", a, "flow").
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectQuery("UPDATE tasks SET status='pending'.*RETURNING id,attempt").WithArgs(a, "flow").
		WillReturnRows(unitRows("id attempt", []driver.Value{queued.ID, queued.Attempt}))
	u.mock.ExpectCommit()
	u.workflowRead("flow", "paused", running, parked)
	u.expectWorkflowEvent("flow", eventlog.TypeWorkflowUpdated)
	u.workflowRead("flow", "paused", running, parked)
	u.mock.ExpectQuery("SELECT id FROM workflows w WHERE status='running' AND id<>").WithArgs("flow").
		WillReturnRows(unitRows("id"))
	u.workflowRead("flow", "paused", running, parked)

	got := sol30HTTP[sol30WorkflowResponse](t, u.Module, "POST", "/api/workflows/flow/pause", "", 200)
	if !got.OK || got.Workflow == nil || got.Workflow.ID != "flow" || got.Workflow.Status != "paused" ||
		len(got.Workflow.Tasks) != 2 || got.Workflow.Tasks[0].Status != coretask.StatusRunning ||
		got.Workflow.Tasks[1].Status != coretask.StatusPending || got.Workflow.Tasks[1].Attempt != queued.Attempt {
		t.Fatalf("paused workflow = %+v", got.Workflow)
	}
	if queuedWorker.Err() != context.Canceled || runningWorker.Err() != nil {
		t.Fatalf("executor contexts queued = %v, running = %v", queuedWorker.Err(), runningWorker.Err())
	}
	events := u.recorded.items
	if len(events) != 2 || events[0].kind != eventlog.TypeWorkflowUpdated ||
		events[0].payload["status"] != "paused" || events[1].kind != eventlog.TypeTaskReport ||
		events[1].payload["text"] != "工作流已暂停：运行中的任务会跑完，不再启动新任务。" {
		t.Fatalf("workflow updates = %+v", events)
	}
}
