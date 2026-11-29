package memory

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	corememory "simo/internal/core/memory"
	coresession "simo/internal/core/session"
)

func TestUnitSol30ConsolidationKeepsSessionProvenanceAndClassifiesWriteback(t *testing.T) {
	const session = "migration"
	const agent = "agent:keeper"
	sources := []consolidationSourceMessage{
		{id: "opinion", role: "user", text: "我觉得项目代号是墨池"},
		{id: "fact", role: "user", text: "请记住项目代号为蓝鹭？"},
		{id: "rule-as-progress", role: "user", text: "项目交付前必须检查签名"},
		{id: "progress", role: "user", text: "项目已经完成了第一轮交付"},
		{id: "routine", role: "agent", text: "此前共享目录中的原始材料均在旧版本发布清单中"},
		{id: "routine-as-user", role: "user", text: "此前同步文件夹中的原始材料均在旧版本发布清单中"},
		{id: "embedded-eval", role: "agent", text: "项目代号是 evals-skylark"},
		{id: "embedded-mock", role: "agent", text: "这次项目代号是 Mock: sky"},
		{id: "question", role: "user", text: "公司是不是要发货了?"},
		{id: "trimmed-duplicate", role: "agent", text: "  项目已经完成了第一轮交付　 "},
	}
	type decision struct {
		typ, subType, assertion, attributedTo, factKey string
		confidence                                     float64
		agentLink                                      bool
	}
	want := map[string]decision{
		"raw:opinion":          {"semantic", "fact", "opinion", "user", "", .62, true},
		"raw:fact":             {"semantic", "fact", "fact", "", "project|code|{}", .62, true},
		"raw:rule-as-progress": {"norm", "rule", "fact", "", "", .62, true},
		"raw:progress":         {"working", "progress", "fact", "", "", .62, false},
		"raw:routine":          {"semantic", "fact", "fact", "", "", .5, true},
	}
	got := buildConsolidationCandidates(session, agent, sources)
	if len(got) != len(want) {
		t.Fatalf("candidates %#v", got)
	}
	lastKey := ""
	for _, c := range got {
		if len(c.Refs) != 2 || c.Refs[1] != "session:"+session || c.Scope != "domain:session-"+session ||
			c.OwnerAgent != agent || c.Source != "conversation" || c.Authority != "inferred" || c.Mode != "assert" || c.Key < lastKey {
			t.Fatalf("provenance or ordering changed in %#v", c)
		}
		actual := decision{c.Type, c.SubType, c.Assertion, c.AttributedTo, c.FactKey, c.Confidence, isAgentGenericCandidate(c)}
		expected, exists := want[c.Refs[0]]
		if !exists || actual != expected || (c.FactKey != "" && c.Key != c.FactKey) {
			t.Fatalf("decision for %q got %#v want %#v", c.Refs[0], actual, expected)
		}
		delete(want, c.Refs[0])
		lastKey = c.Key
	}
	if len(want) > 0 {
		t.Fatalf("missing candidates %#v", want)
	}

	ordered := consolidationIdempotency(session, []string{"raw-a", "raw-b"})
	if retry := consolidationIdempotency(session, []string{"raw-a", "raw-b"}); retry != ordered {
		t.Fatalf("retry key changed to %q", retry)
	}
	if consolidationIdempotency("other", []string{"raw-a", "raw-b"}) == ordered ||
		consolidationIdempotency(session, []string{"raw-b", "raw-a"}) == ordered {
		t.Fatal("session and ordered source set must contribute to job identity")
	}
}

func TestUnitSol30ConsolidationAuditIsIdempotentAndReportsFailures(t *testing.T) {
	const job, session, agent, target = "job-1", "project", "agent:keeper", "session"
	candidate := corememory.Candidate{Mode: "retract", TargetID: "missing", Scope: "domain:session-project", Refs: []string{"raw:r1", "session:project"}}
	const hash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	for _, tc := range []struct {
		name         string
		existing     bool
		lookupError  bool
		receiptError bool
	}{
		{name: "writes receipt for new attempt"},
		{name: "previously committed outcome", existing: true},
		{name: "failed audit lookup", lookupError: true},
		{name: "failed audit write", receiptError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, mock := sol30MockTx(t)
			failed := errors.New("audit unavailable")
			lookup := sol30Query(mock, "FROM memory_writeback_audit WHERE job_id=? AND target=? AND content_hash=? LIMIT 1", job, target, hash)
			rows := sol30Rows("memory_id outcome")
			switch {
			case tc.existing:
				lookup.WillReturnRows(rows.AddRow("mem-old", "merged"))
			case tc.lookupError:
				lookup.WillReturnError(failed)
			default:
				lookup.WillReturnRows(rows)
				sol30Query(mock, "AND i.id=?", candidate.Scope, "agent:simo", "simo", "normal", "missing").WillReturnRows(sol30Rows(sol30ItemCols))
				sol30Exec(mock, "INSERT INTO memory_candidates", &sol30ID{prefix: "cand"}, "retract", "fact", "domain:session-project", "", "conversation", "inferred", .8, `["raw:r1","session:project"]`, 0, "ignored", "", "", sqlmock.AnyArg())
				write := mock.ExpectExec("INSERT INTO memory_writeback_audit").
					WithArgs(&sol30ID{prefix: "waudit"}, job, session, agent, target, "", hash, "ignored", `["raw:r1","session:project"]`, 902)
				if tc.receiptError {
					write.WillReturnError(failed)
				} else {
					write.WillReturnResult(sqlmock.NewResult(0, 1))
				}
			}
			got, err := (&Module{}).submitConsolidationTx(t.Context(), tx, job, target, session, agent, candidate, 902)
			switch {
			case tc.lookupError || tc.receiptError:
				if !errors.Is(err, failed) {
					t.Fatalf("failed audit returned %#v, %v", got, err)
				}
			case tc.existing:
				if err != nil || got.Item.ID != "mem-old" || got.Outcome != "merged" {
					t.Fatalf("retry returned %#v, %v", got, err)
				}
			default:
				if err != nil || got.Item.ID != "" || got.Outcome != "ignored" {
					t.Fatalf("new audit returned %#v, %v", got, err)
				}
			}
		})
	}
}

func TestUnitSol30ConsolidationJobReconstructsOrderedSourcesAndCounters(t *testing.T) {
	tx, mock := sol30MockTx(t)
	sol30Query(mock, "FROM memory_consolidation_jobs WHERE id=?", "batch").
		WillReturnRows(sol30Rows("id session_id agent_id trigger status source_json candidate_count created_count merged_count conflict_count skipped_count reason idempotency_key created_at updated_at").
			AddRow("batch", "project", "agent:keeper", "schedule", "partial", `["r1","r2","r3"]`, 6, 1, 2, 1, 2, "retry pending", "consolidate:project:abc", 42, 101))
	got, err := loadConsolidationJobTx(t.Context(), tx, "batch")
	want := consolidationJob{ID: "batch", SessionID: "project", AgentID: "agent:keeper", Trigger: "schedule", Status: "partial",
		SourceIDs: []string{"r1", "r2", "r3"}, CandidateCount: 6, CreatedCount: 1, MergedCount: 2, ConflictCount: 1, SkippedCount: 2,
		Reason: "retry pending", IdempotencyKey: "consolidate:project:abc", CreatedAt: 42, UpdatedAt: 101}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("job %#v, %v", got, err)
	}
}

func TestUnitSol30ConsolidationSessionFailureStopsBeforeOpeningStorage(t *testing.T) {
	failed := errors.New("session directory unavailable")
	m := &Module{}
	var lookedUp string
	m.SetSessionLookup(func(_ context.Context, id string) (coresession.Session, error) {
		lookedUp = id
		return coresession.Session{}, failed
	})
	result, job, err := m.consolidate(t.Context(), "  ", "", "schedule", 200, false)
	if !errors.Is(err, failed) || lookedUp != "main" || result.OK || job.ID != "" {
		t.Fatalf("session lookup %q, result %#v, job %#v, err %v", lookedUp, result, job, err)
	}
}
