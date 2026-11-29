package sessions

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	corememory "simo/internal/core/memory"
	corespec "simo/internal/core/spec"
	coretask "simo/internal/core/task"
)

type sessionUnitMemory struct {
	corememory.Service
	search func(context.Context, corememory.SearchRequest) (corememory.SearchResult, error)
}

func (m sessionUnitMemory) Search(ctx context.Context, input corememory.SearchRequest) (corememory.SearchResult, error) {
	return m.search(ctx, input)
}

const overviewLookup = "FROM session_overviews WHERE session_id = ?"
const workflowLookup = "FROM workflow_events we JOIN workflows w ON w.id = we.workflow_id"
const overviewRoute = "/api/sessions/child/overview"

func (f sessionUnit) readOverview(id string, overview Overview) {
	f.query(overviewLookup, id).WillReturnRows(overviewRows(overview, encodeList(overview.Constraints), encodeList(overview.Completed), encodeList(overview.Pending), encodeTimeline(overview.Timeline)))
}

func overviewRows(overview Overview, constraints, completed, pending, timeline string) *sqlmock.Rows {
	return sol30SingleRow("goal constraints current completed pending notes timeline version updated_at", overview.Goal, constraints, overview.Current,
		completed, pending, overview.Notes, timeline, overview.Version, overview.UpdatedAt)
}

type overviewWire struct {
	OK       bool     `json:"ok"`
	Overview Overview `json:"overview"`
}

type sessionValueMatch func(driver.Value) bool

func (m sessionValueMatch) Match(v driver.Value) bool { return m(v) }

func expectOverviewArgs(f sessionUnit, id string, secured Overview) *sqlmock.ExpectedExec {
	return f.exec("INSERT INTO session_overviews(", id, secured.Goal, encodeList(secured.Constraints), secured.Current,
		encodeList(secured.Completed), encodeList(secured.Pending), secured.Notes, encodeTimeline(secured.Timeline), sqlmock.AnyArg())
}

func TestUnitRefreshOverviewCombinesOwnedWorkWorkflowAndBudgetedGlobalMemory(t *testing.T) {
	_, child := rootAndChild()
	var taskRead, memoryRead int
	f := newSessionUnit(t, Options{
		Tasks: sessionUnitTasks{list: func(_ context.Context, id string) ([]coretask.Task, error) {
			taskRead++
			if id != child.ID {
				t.Fatalf("looked up unrelated tasks: %q", id)
			}
			return []coretask.Task{{ID: "done", Title: "请帮我复核：核验付款", Status: coretask.StatusDone, CreatedAt: 100, UpdatedAt: 300},
				{ID: "next", Title: "归档凭证", Status: coretask.StatusPending, CreatedAt: 200}}, nil
		}},
		Memory: sessionUnitMemory{search: func(_ context.Context, req corememory.SearchRequest) (corememory.SearchResult, error) {
			memoryRead++
			if req.Query != child.Title || !slices.Equal(req.Scopes, []string{"global"}) || req.Limit != 3 || req.MaxChars != 600 {
				t.Fatalf("overview widened memory recall: %+v", req)
			}
			return corememory.SearchResult{Items: []corememory.Item{{Content: " "}, {Content: "留存电子银行回执"}, {Content: "再下一项提示"}}}, nil
		}},
	})
	f.find(child.ID, child)
	f.find(child.ID, child)
	f.spec(corespec.Spec{ID: "spec-child", SessionID: child.ID, Status: corespec.StatusExecuting}, `[]`, `[]`, `[]`)
	f.query(workflowLookup, child.ID).WillReturnRows(sol30EmptyRow("title type created_at").
		AddRow("整理账本", "workflow.created", 150).AddRow("整理账本", "workflow.done", 350)).RowsWillBeClosed()
	event := func(at int64, description string) TimelineItem {
		return TimelineItem{At: at, Text: time.UnixMilli(at).Format("15:04") + " " + description}
	}
	stored := Overview{
		Goal:        "这个会话围绕「发票复核」展开，目标是把当前这件事推进到可以交付的状态。",
		Constraints: []string{"当前工作已经进入验收阶段，需要以任务结果和实际产物为准，完成一项再确认下一项。"},
		Current:     "目前会话里共有 2 个任务，其中 1 个已经完成，0 个正在进行，1 个还在等待。",
		Completed:   []string{"完成：核验付款。"}, Pending: []string{"待办：归档凭证。"},
		Notes: "有几条之前的经验仍然适用：留存电子银行回执。",
		Timeline: []TimelineItem{event(100, "推进：核验付款。"), event(150, "工作流推进：整理账本。"),
			event(200, "推进：归档凭证。"), event(300, "完成：核验付款。"), event(350, "工作流结束：整理账本。")},
		Version: 5, UpdatedAt: 700,
	}
	f.mock.ExpectBegin()
	expectOverviewArgs(f, child.ID, stored).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	f.readOverview(child.ID, stored)
	got := sol30Decode[overviewWire](t, f.request(t, http.MethodPost, overviewRoute+"/refresh", "", ""), 200)
	if !got.OK || got.Overview.Version != 5 || got.Overview.UpdatedAt != 700 || got.Overview.Goal != stored.Goal || !slices.Equal(got.Overview.Completed, stored.Completed) || !slices.Equal(got.Overview.Pending, stored.Pending) || !slices.Equal(got.Overview.Timeline, stored.Timeline) || got.Overview.Notes != stored.Notes || taskRead != 1 || memoryRead != 1 {
		t.Fatalf("refresh lost commit version, notes, work flow, or ownership: %+v", got)
	}
}

func TestUnitOverviewRebuildsUnreadableLegacyCacheAndReturnsGeneratedResultWhenRereadFails(t *testing.T) {
	cause := errors.New("legacy cache briefly locked")
	f := newSessionUnit(t, Options{
		Tasks: sessionUnitTasks{list: func(context.Context, string) ([]coretask.Task, error) { return nil, cause }},
		Memory: sessionUnitMemory{search: func(context.Context, corememory.SearchRequest) (corememory.SearchResult, error) {
			return corememory.SearchResult{}, cause
		}},
	})
	_, child := rootAndChild()
	f.find(child.ID, child)
	f.query(overviewLookup, child.ID).WillReturnRows(overviewRows(Overview{Goal: "账�", Version: 4, UpdatedAt: 60}, "保存凭证", "旧待办", "", "无日期旧文本"))
	f.find(child.ID, child)
	f.missingSpec(child.ID)
	f.query(workflowLookup, child.ID).WillReturnRows(sol30SingleRow("title type created_at", "坏行", "workflow.created", "bad timestamp"))
	f.mock.ExpectBegin()
	f.exec("INSERT INTO session_overviews(", child.ID,
		"这个会话围绕「发票复核」展开，目标是把当前这件事推进到可以交付的状态。",
		`["目前没有额外的硬性限制，工作按会话里确认的任务顺序推进。"]`,
		"目前还没有拆出明确的任务，工作主要在对话里逐步推进。", `[]`, `[]`, "目前没有特别需要提醒的风险。",
		sessionValueMatch(func(v driver.Value) bool {
			data, ok := v.(string)
			var timeline []TimelineItem
			return ok && json.Unmarshal([]byte(data), &timeline) == nil && len(timeline) == 1 && timeline[0].At == child.CreatedAt
		}), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	f.query(overviewLookup, child.ID).WillReturnError(cause)
	got := sol30Decode[overviewWire](t, f.request(t, http.MethodGet, overviewRoute, "", ""), 200)
	if !got.OK || got.Overview.Version != 1 || strings.Contains(got.Overview.Goal, "�") || len(got.Overview.Timeline) != 1 || got.Overview.Timeline[0].At != child.CreatedAt || got.Overview.Pending == nil || len(got.Overview.Pending) != 0 {
		t.Fatalf("successful rebuild sent corrupt or partial cache: %+v", got)
	}
}

func TestUnitOverviewReadAndRefreshDistinguishMissingSessionEmptyCacheAndWriteFailure(t *testing.T) {
	cause := errors.New("private SQL failure")
	for _, tc := range []struct {
		name, method, path, message string
		status                      int
	}{
		{"no read session", "GET", overviewRoute, "会话不存在", 404},
		{"no refresh session", "POST", overviewRoute + "/refresh", "会话不存在", 404},
		{"cache absent", "GET", overviewRoute, "", 200},
		{"read cache failure", "GET", overviewRoute, "读取概览失败", 500},
		{"refresh write failure", "POST", overviewRoute + "/refresh", "刷新概览失败", 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSessionUnit(t, Options{})
			_, child := rootAndChild()
			if tc.status == 404 {
				f.find(child.ID)
			} else {
				f.find(child.ID, child)
			}
			switch tc.name {
			case "cache absent":
				f.query(overviewLookup, child.ID).WillReturnError(sql.ErrNoRows)
			case "read cache failure":
				f.query(overviewLookup, child.ID).WillReturnError(cause)
			case "refresh write failure":
				f.find(child.ID, child)
				f.missingSpec(child.ID)
				f.query(workflowLookup, child.ID).WillReturnError(errors.New("workflow extension missing"))
				f.mock.ExpectBegin().WillReturnError(cause)
			}
			res := f.request(t, tc.method, tc.path, "", "")
			if tc.status == 200 {
				got := sol30Decode[overviewWire](t, res, 200)
				if !got.OK || got.Overview.Version != 0 || got.Overview.Completed == nil || got.Overview.Pending == nil || got.Overview.Constraints == nil || got.Overview.Timeline == nil || len(got.Overview.Timeline) != 0 {
					t.Fatalf("a session with no overview changed empty contract: %+v", got)
				}
				return
			}
			got := sol30Decode[sol30SessionError](t, res, tc.status)
			if got.OK || got.Error != tc.message || strings.Contains(res.Body.String(), cause.Error()) {
				t.Fatalf("overview exposed private storage error: %+v", got)
			}
		})
	}
}
