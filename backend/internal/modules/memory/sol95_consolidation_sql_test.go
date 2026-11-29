package memory

import (
	"context"
	"database/sql/driver"
	"errors"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
)

const (
	sol95PendingRead  = "WHERE r.session_id=? AND NOT EXISTS (SELECT 1 FROM memory_consolidated_messages done WHERE done.message_id=r.id) ORDER BY r.created_at,r.rowid LIMIT ?"
	sol95PriorJobRead = "WHERE session_id=? AND status IN ('done','partial') ORDER BY created_at DESC,rowid DESC LIMIT 1"
	sol95AuditRead    = "FROM memory_writeback_audit WHERE job_id=? AND target=? AND content_hash=? LIMIT 1"
	sol95JobCols      = "id session_id agent_id trigger status source_json candidate_count created_count merged_count conflict_count skipped_count reason idempotency_key created_at updated_at"
)

type sol95Key struct {
	prefix, value string
}

func (k *sol95Key) Match(v driver.Value) bool {
	key, ok := v.(string)
	if !ok || !strings.HasPrefix(key, k.prefix) {
		return false
	}
	if k.value == "" {
		k.value = key
	}
	return key == k.value
}

func TestUnitSol95ConsolidationResumesAuditAndPublishesAfterCommit(t *testing.T) {
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "on")
	m, mock, events := sol95Module(t)
	m.SetSessionLookup(func(_ context.Context, session string) (coresession.Session, error) {
		if session != "project" {
			t.Fatalf("session lookup for %q", session)
		}
		return coresession.Session{OwnerAgentID: "keeper"}, nil
	})
	events.onAppend = func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("published consolidation before all writes committed: %v", err)
		}
	}

	mock.ExpectBegin()
	const sourceJSON = `["r-code","r-birthday","r-company","r-progress"]`
	const jobID, agent, session = "job-existing", "agent:keeper", "project"
	const key = "consolidate:project:52ad30660b314338"
	a := sqlmock.AnyArg()
	sources := sol30Rows("id role text at").
		AddRow("r-code", "user", "请记住项目代号为青鹤", 10).
		AddRow("r-birthday", "user", "请记住我的生日是八月一日", 11).
		AddRow("r-company", "user", "请记住公司是蓝鹭工作室", 12).
		AddRow("r-progress", "agent", "我们已经完成了展稿交付", 13)
	sol30Query(mock, sol95PendingRead, session, 50).WillReturnRows(sources).RowsWillBeClosed()
	sol30Exec(mock, "INSERT INTO memory_consolidation_jobs", &sol30ID{prefix: "mjob"}, session, agent, "manual", sourceJSON, 4, key, a, a)
	sol30Query(mock, "SELECT id FROM memory_consolidation_jobs WHERE idempotency_key=?", key).
		WillReturnRows(sol30Rows("id").AddRow(jobID))

	for _, candidate := range []struct {
		msg, content, outcome, memID string
		link                         bool
	}{
		{"r-progress", "我们已经完成了展稿交付", "merged", "m-progress", false},
		{"r-birthday", "请记住我的生日是八月一日", "ignored", "", false},
		{"r-company", "请记住公司是蓝鹭工作室", "disputed", "m-disputed", true},
		{"r-code", "请记住项目代号为青鹤", "accepted", "m-new", true},
	} {
		hash := hashMemoryText(candidate.content)
		sol30Query(mock, sol95AuditRead, jobID, "session", hash).
			WillReturnRows(sol30Rows("memory_id outcome").AddRow(candidate.memID, candidate.outcome))
		if candidate.link {
			sol30Exec(mock, "INSERT INTO agent_memory", &sol30ID{prefix: "amem"}, agent, candidate.memID, `["project"]`,
				key, a, candidate.memID, agent, candidate.memID, key)
			sol30Exec(mock, "VALUES(?,?,'about','canonical')", candidate.memID, "ent-agent-keeper")
			sol30Exec(mock, "INSERT INTO memory_writeback_audit", &sol30ID{prefix: "waudit"}, jobID, session, agent,
				candidate.memID, hash, `["raw:`+candidate.msg+`","session:project"]`, a, jobID, candidate.memID)
		}
	}

	sol30Exec(mock, "UPDATE memory_consolidation_jobs SET status=?", "done", 1, 1, 1, 1, a, jobID)
	for _, id := range []string{"r-code", "r-birthday", "r-company", "r-progress"} {
		sol30Exec(mock, "INSERT INTO memory_consolidated_messages(message_id,job_id)", id, jobID)
	}
	sol30Exec(mock, "INSERT INTO memory_consolidation_state", session, agent, "r-progress", a, 4)
	sol30Query(mock, "FROM memory_consolidation_jobs WHERE id=?", jobID).
		WillReturnRows(sol30Rows(sol95JobCols).AddRow(jobID, session, agent, "manual", "done", sourceJSON, 4, 1, 1, 1, 1, "", key, 100, 110))
	mock.ExpectCommit()

	w, result := memoryRequest(t, m, http.MethodPost, "/api/maintenance/memory/consolidate",
		`{"sessionId":"project","trigger":"override","agentId":"agent:spoof","force":true}`)
	if w.Code != 200 || result["ok"] != true || len(events.log) != 1 || events.log[0].typ != eventlog.TypeMemoryConsolidated {
		t.Fatalf("consolidation %d %s, events %#v", w.Code, w.Body.String(), events.log)
	}
	job := result["job"].(map[string]any)
	for _, field := range []string{"createdCount", "mergedCount", "conflictCount", "skippedCount"} {
		if job[field] != float64(1) {
			t.Fatalf("consolidation counters %#v", job)
		}
	}
	report := events.log[0].payload.(map[string]any)
	if job["agentId"] != agent || job["trigger"] != "manual" || job["status"] != "done" ||
		report["jobId"] != jobID ||
		report["idempotencyKey"] != key || report["agentId"] != agent || report["candidates"] != 4 ||
		!reflect.DeepEqual(report["sourceMessageIds"], []string{"r-code", "r-birthday", "r-company", "r-progress"}) {
		t.Fatalf("consolidation job %#v, event %#v", job, report)
	}
}

func TestUnitSol95ConsolidationNoPendingReusesCompleteJobWithoutPublishing(t *testing.T) {
	for _, retries := range []bool{false, true} {
		m, mock, events := sol95Module(t)
		m.SetSessionLookup(func(context.Context, string) (coresession.Session, error) {
			return coresession.Session{}, coresession.ErrNotFound
		})
		mock.ExpectBegin()
		sol30Query(mock, sol95PendingRead, "project", 50).WillReturnRows(sol30Rows("id role text at")).RowsWillBeClosed()
		prior := sol30Rows("id")
		if retries {
			prior.AddRow("previous")
		}
		sol30Query(mock, sol95PriorJobRead, "project").WillReturnRows(prior)
		if retries {
			sol30Query(mock, "FROM memory_consolidation_jobs WHERE id=?", "previous").
				WillReturnRows(sol30Rows(sol95JobCols).AddRow("previous", "project", "agent:keeper", "schedule", "partial",
					`["processed"]`, 2, 1, 0, 0, 1, "", "prior-key", 10, 20))
		}
		mock.ExpectCommit()

		got, job, err := m.consolidate(t.Context(), "project", "", "schedule", 300, false)
		if err != nil || !got.OK || got.Idempotent != retries || len(events.log) != 0 {
			t.Fatalf("idempotent retry %#v job %#v err %v events %#v", got, job, err, events.log)
		}
		if retries {
			if job.ID != "previous" || job.AgentID != "agent:keeper" || len(got.Warnings) != 0 ||
				!reflect.DeepEqual(job.SourceIDs, []string{"processed"}) || job.SkippedCount != 1 {
				t.Fatalf("prior job %#v, result %#v", job, got)
			}
		} else if job.ID != "" || !reflect.DeepEqual(got.Warnings, []string{"no_new_messages"}) {
			t.Fatalf("empty batch %#v, job %#v", got, job)
		}
	}
}

func TestUnitSol95ForcedConsolidationTracksSourceEvenWhenNoCandidates(t *testing.T) {
	m, mock, events := sol95Module(t)
	m.SetSessionLookup(func(context.Context, string) (coresession.Session, error) {
		return coresession.Session{}, coresession.ErrNotFound
	})
	mock.ExpectBegin()
	sol30Query(mock, sol95PendingRead, "project", 2).
		WillReturnRows(sol30Rows("id role text at").AddRow("question", "user", "这批图稿还要返工吗？", 10)).
		RowsWillBeClosed()
	a := sqlmock.AnyArg()
	generatedKey := &sol95Key{prefix: "consolidate:project:"}
	id := &sol30ID{prefix: "mjob"}
	sol30Exec(mock, "INSERT INTO memory_consolidation_jobs", id, "project", "agent:simo", "manual", `["question"]`, 0, generatedKey, a, a)
	sol30Query(mock, "WHERE idempotency_key=?", generatedKey).WillReturnRows(sol30Rows("id").AddRow("job-new"))
	sol30Exec(mock, "UPDATE memory_consolidation_jobs SET status=?", "done", 0, 0, 0, 0, a, "job-new")
	sol30Exec(mock, "INSERT INTO memory_consolidated_messages", "question", "job-new")
	sol30Exec(mock, "INSERT INTO memory_consolidation_state", "project", "agent:simo", "question", a, 1)
	sol30Query(mock, "FROM memory_consolidation_jobs WHERE id=?", "job-new").WillReturnRows(sol30Rows(sol95JobCols).
		AddRow("job-new", "project", "agent:simo", "manual", "done", `["question"]`, 0, 0, 0, 0, 0, "", "forced-key", 100, 110))
	mock.ExpectCommit()
	got, job, err := m.consolidate(t.Context(), "project", "", "manual", 2, true)
	if err != nil || !got.OK || got.Idempotent || !strings.Contains(generatedKey.value, ":force:") ||
		!reflect.DeepEqual(got.Warnings, []string{"no_candidates"}) || job.SkippedCount != 0 ||
		!reflect.DeepEqual(job.SourceIDs, []string{"question"}) || len(events.log) != 1 {
		t.Fatalf("forced job %#v, %#v, %v, key %q, events %#v", got, job, err, generatedKey.value, events.log)
	}
}

func TestUnitSol95ConsolidationOnlySkippedIsPartial(t *testing.T) {
	m, mock, events := sol95Module(t)
	a := sqlmock.AnyArg()
	mock.ExpectBegin()
	sol30Query(mock, sol95PendingRead, "project", 5).WillReturnRows(sol30Rows("id role text at").
		AddRow("obsolete", "user", "请记住项目代号是旧值", 11)).RowsWillBeClosed()
	generatedKey := &sol95Key{prefix: "consolidate:project:"}
	sol30Exec(mock, "INSERT INTO memory_consolidation_jobs", &sol30ID{prefix: "mjob"}, "project", "agent:keeper",
		"threshold", `["obsolete"]`, 1, generatedKey, a, a)
	sol30Query(mock, "WHERE idempotency_key=?", generatedKey).WillReturnRows(sol30Rows("id").AddRow("job-partial"))
	sol30Query(mock, sol95AuditRead, "job-partial", "session", hashMemoryText("请记住项目代号是旧值")).
		WillReturnRows(sol30Rows("memory_id outcome").AddRow("", "ignored"))
	sol30Exec(mock, "UPDATE memory_consolidation_jobs SET status=?", "partial", 0, 0, 0, 1, a, "job-partial")
	sol30Exec(mock, "INSERT INTO memory_consolidated_messages", "obsolete", "job-partial")
	sol30Exec(mock, "INSERT INTO memory_consolidation_state", "project", "agent:keeper", "obsolete", a, 1)
	sol30Query(mock, "FROM memory_consolidation_jobs WHERE id=?", "job-partial").WillReturnRows(sol30Rows(sol95JobCols).
		AddRow("job-partial", "project", "agent:keeper", "threshold", "partial", `["obsolete"]`, 1, 0, 0, 0, 1, "", "partial-key", 100, 110))
	mock.ExpectCommit()
	m.maybeConsolidateTrigger("") // An unidentified source never schedules work.
	got, job, err := m.consolidate(t.Context(), "project", "keeper", "threshold", 5, false)
	if err != nil || !got.OK || job.Status != "partial" || job.CandidateCount != 1 || job.SkippedCount != 1 || len(events.log) != 1 {
		t.Fatalf("partial consolidation %#v, %#v, %v, events %#v", got, job, err, events.log)
	}
}

func TestUnitSol95ConsolidationStatusProjectsJobHistoryAndErrors(t *testing.T) {
	const query = "WHERE (?='' OR session_id=?) ORDER BY created_at DESC LIMIT 50"
	const path = "/api/memory/consolidation?sessionId=project"
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "on")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE_THRESHOLD", "6")
	m, mock, _ := sol95Module(t)
	row := []driver.Value{"job", "project", "agent:keeper", "manual", "done", `["a","b"]`, 3, 2, 0, 1, 0, "", "key", 10, 20}
	sol30Query(mock, query, "project", "project").WillReturnRows(sol30Rows(sol95JobCols).AddRow(row...)).RowsWillBeClosed()
	out := sol95Projection(t, m, path)
	jobs := sol95Objects(t, out, "jobs")
	if out["enabled"] != true || out["threshold"] != float64(6) || out["total"] != float64(1) || len(jobs) != 1 ||
		jobs[0]["conflictCount"] != float64(1) || !reflect.DeepEqual(jobs[0]["sourceMessageIds"], []any{"a", "b"}) {
		t.Fatalf("consolidation history %#v", out)
	}
	for _, stage := range []string{"query", "scan", "cursor"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			down := errors.New("status unavailable")
			e := sol30Query(mock, query, "project", "project")
			message := "读取巩固记录失败"
			switch stage {
			case "query":
				e.WillReturnError(down)
				message = "读取巩固状态失败"
			case "scan":
				invalid := append([]driver.Value{}, row...)
				invalid[3] = nil
				e.WillReturnRows(sol30Rows(sol95JobCols).AddRow(invalid...)).RowsWillBeClosed()
			case "cursor":
				e.WillReturnRows(sol30Rows(sol95JobCols).AddRow(row...).RowError(0, down)).RowsWillBeClosed()
			}
			sol95ProjectionError(t, m, path, 500, message)
		})
	}
}

func TestUnitSol95ScheduledConsolidationContinuesAfterSessionFailure(t *testing.T) {
	m, mock, events := sol95Module(t)
	down := errors.New("pending entries unavailable")
	sol30Query(mock, "SELECT DISTINCT r.session_id FROM raw_messages r").
		WillReturnRows(sol30Rows("session_id").AddRow("a").AddRow("b").AddRow("c")).RowsWillBeClosed()
	mock.ExpectBegin()
	sol30Query(mock, sol95PendingRead, "a", 30).WillReturnError(down)
	mock.ExpectRollback()
	mock.ExpectBegin()
	sol30Query(mock, sol95PendingRead, "b", 30).WillReturnRows(sol30Rows("id role text at"))
	sol30Query(mock, sol95PriorJobRead, "b").WillReturnRows(sol30Rows("id"))
	mock.ExpectCommit()
	mock.ExpectBegin()
	last := errors.New("later session unavailable")
	sol30Query(mock, sol95PendingRead, "c", 30).WillReturnError(last)
	mock.ExpectRollback()
	err := m.consolidatePendingSessions(t.Context())
	if !errors.Is(err, down) || !errors.Is(err, last) || !strings.Contains(err.Error(), "a: ") || !strings.Contains(err.Error(), "c: ") ||
		len(events.log) > 0 {
		t.Fatalf("scheduled batch error %v, events %#v", err, events.log)
	}
}

func TestUnitSol95ConsolidationThresholdOpensTransactionOnlyAtThreshold(t *testing.T) {
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "on")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE_THRESHOLD", "3")
	m, mock, events := sol95Module(t)
	m.ctx = t.Context()
	lookup := "SELECT COUNT(*) FROM raw_messages r WHERE r.session_id=?"
	sol30Query(mock, lookup, "a").WillReturnError(errors.New("unavailable count"))
	sol30Query(mock, lookup, "b").WillReturnRows(sol30Rows("count").AddRow(2))
	sol30Query(mock, lookup, "c").WillReturnRows(sol30Rows("count").AddRow(3))
	mock.ExpectBegin()
	sol30Query(mock, sol95PendingRead, "c", 50).WillReturnRows(sol30Rows("id role text at")).RowsWillBeClosed()
	sol30Query(mock, sol95PriorJobRead, "c").WillReturnRows(sol30Rows("id"))
	mock.ExpectCommit()
	for _, session := range []string{"a", "b", "c"} {
		m.maybeConsolidateTrigger(session)
		m.wg.Wait()
	}
	if len(events.log) != 0 {
		t.Fatalf("an empty consolidation published an event %#v", events.log)
	}
}

func sol95FailExec(mock sqlmock.Sqlmock, query string, err error, args ...driver.Value) {
	mock.ExpectExec(regexp.QuoteMeta(query)).WithArgs(args...).WillReturnError(err)
}

func TestUnitSol95ConsolidationFailureKeepsMessagesRetryableAndSuppressesEvents(t *testing.T) {
	for _, stage := range []string{
		"source scan", "source cursor", "last job", "allocate job", "retrieve job", "candidate",
		"agent projection", "agent entity", "agent audit", "job counts", "processed marker", "session state", "result read", "commit",
	} {
		t.Run(stage, func(t *testing.T) {
			m, mock, events := sol95Module(t)
			down := errors.New("consolidation failure at " + stage)
			mock.ExpectBegin()
			sol95ExpectConsolidationFailure(mock, stage, down)
			if stage == "commit" {
				mock.ExpectCommit().WillReturnError(down)
			} else {
				mock.ExpectRollback()
			}

			got, job, err := m.consolidate(t.Context(), "p", "keeper", "manual", 50, false)
			if err == nil || (stage != "source scan" && !errors.Is(err, down)) ||
				got.OK || got.Job.ID != "" || job.ID != "" || len(events.log) != 0 {
				t.Fatalf("failed run returned %#v, %#v, %v, events %#v", got, job, err, events.log)
			}
		})
	}
}

func sol95ExpectConsolidationFailure(mock sqlmock.Sqlmock, stage string, down error) {
	const pendingText = "请记住项目代号是青鹭"
	a := sqlmock.AnyArg()
	sources := sol30Rows("id role text at")
	read := sol30Query(mock, sol95PendingRead, "p", 50)
	switch stage {
	case "source scan":
		read.WillReturnRows(sources.AddRow("src", "user", nil, 100)).RowsWillBeClosed()
		return
	case "source cursor":
		read.WillReturnRows(sources.AddRow("src", "user", pendingText, 100).RowError(0, down)).RowsWillBeClosed()
		return
	case "last job":
		read.WillReturnRows(sources).RowsWillBeClosed()
		sol30Query(mock, sol95PriorJobRead, "p").WillReturnError(down)
		return
	}
	read.WillReturnRows(sources.AddRow("src", "user", pendingText, 100)).RowsWillBeClosed()

	const session, agent, job, item = "p", "agent:keeper", "job", "mem"
	key := &sol95Key{prefix: "consolidate:p:"}
	id := &sol30ID{prefix: "mjob"}
	const src = `["src"]`
	allocate := []driver.Value{id, session, agent, "manual", src, 1, key, a, a}
	if stage == "allocate job" {
		sol95FailExec(mock, "INSERT INTO memory_consolidation_jobs", down, allocate...)
		return
	}
	sol30Exec(mock, "INSERT INTO memory_consolidation_jobs", allocate...)
	jobRead := sol30Query(mock, "SELECT id FROM memory_consolidation_jobs WHERE idempotency_key=?", key)
	if stage == "retrieve job" {
		jobRead.WillReturnError(down)
		return
	}
	jobRead.WillReturnRows(sol30Rows("id").AddRow(job))
	hash := hashMemoryText(pendingText)
	audit := sol30Query(mock, sol95AuditRead, job, "session", hash)
	if stage == "candidate" {
		audit.WillReturnRows(sol30Rows("memory_id outcome"))
		sol30Query(mock, "WHERE status = 'active' AND scope = ? AND kind = ? AND key = ?", "domain:session-p", "fact", "project|code|{}").
			WillReturnError(down)
		return
	}
	audit.WillReturnRows(sol30Rows("memory_id outcome").AddRow(item, "accepted"))
	for _, transaction := range []struct {
		name, sql string
		params    []driver.Value
	}{
		{"agent projection", "INSERT INTO agent_memory", []driver.Value{&sol30ID{prefix: "amem"}, agent, item, `["p"]`, key, a, item, agent, item, key}},
		{"agent entity", "VALUES(?,?,'about','canonical')", []driver.Value{item, "ent-agent-keeper"}},
		{"agent audit", "INSERT INTO memory_writeback_audit", []driver.Value{&sol30ID{prefix: "waudit"}, job, session, agent, item, hash, `["raw:src","session:p"]`, a, job, item}},
		{"job counts", "UPDATE memory_consolidation_jobs SET status=?", []driver.Value{"done", 1, 0, 0, 0, a, job}},
		{"processed marker", "INSERT INTO memory_consolidated_messages", []driver.Value{"src", job}},
		{"session state", "INSERT INTO memory_consolidation_state", []driver.Value{session, agent, "src", a, 1}},
	} {
		if transaction.name == stage {
			sol95FailExec(mock, transaction.sql, down, transaction.params...)
			return
		}
		sol30Exec(mock, transaction.sql, transaction.params...)
	}
	load := sol30Query(mock, "FROM memory_consolidation_jobs WHERE id=?", job)
	if stage == "result read" {
		load.WillReturnError(down)
	} else {
		load.WillReturnRows(sol30Rows(sol95JobCols).AddRow(job, session, agent, "manual", "done", src, 1, 1, 0, 0, 0, "", "key", 1, 2))
	}
}

func TestUnitSol95ScheduledConsolidationRejectsUnreadableSessionIndex(t *testing.T) {
	for _, stage := range []string{"query", "scan", "cursor"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, events := sol95Module(t)
			down := errors.New("session index unavailable")
			read := sol30Query(mock, "SELECT DISTINCT r.session_id FROM raw_messages r")
			switch stage {
			case "query":
				read.WillReturnError(down)
			case "scan":
				read.WillReturnRows(sol30Rows("session_id").AddRow("readable").AddRow(nil)).RowsWillBeClosed()
			case "cursor":
				read.WillReturnRows(sol30Rows("session_id").AddRow("readable").AddRow("unavailable").RowError(1, down)).RowsWillBeClosed()
			}
			if err := m.consolidatePendingSessions(t.Context()); err == nil ||
				(stage != "scan" && !errors.Is(err, down)) || len(events.log) > 0 {
				t.Fatalf("unreadable pending index was processed: error %v, events %#v", err, events.log)
			}
		})
	}
}
