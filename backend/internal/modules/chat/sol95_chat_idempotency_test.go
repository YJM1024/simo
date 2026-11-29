package chat

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coreMemory "simo/internal/core/memory"
	coreSession "simo/internal/core/session"
)

const mutationID = "tab-5-turn-8"
const mutationBody = `{"sessionId":"owner","text":"核对清单","clientMutationId":"tab-5-turn-8"}`

func expectMutationClaim(f loopFixture, id, owner string, err error) {
	f.sql.ExpectBegin()
	f.record("DELETE FROM client_mutations WHERE created_at", sqlmock.AnyArg())
	query := f.sql.ExpectExec("INSERT INTO client_mutations").
		WithArgs(id, owner, sqlmock.AnyArg(), sqlmock.AnyArg())
	if err == nil {
		query.WillReturnResult(sqlmock.NewResult(1, 1))
		f.sql.ExpectCommit()
		return
	}
	query.WillReturnError(err)
	f.sql.ExpectRollback()
}

func mutationLookup(f loopFixture, id string) *sqlmock.ExpectedQuery {
	return f.sql.ExpectQuery("SELECT message_id FROM client_mutations WHERE id").WithArgs(id)
}

func mutationMessageRow(id string) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"message_id"}).AddRow(id)
}

type pendingMutationStore struct {
	chatStore
	fixture loopFixture
}

func (s pendingMutationStore) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "SELECT message_id FROM client_mutations") {
		mutationLookup(s.fixture, mutationID).WillReturnRows(mutationMessageRow(""))
	}
	return s.chatStore.QueryRow(ctx, query, args...)
}

func TestUnitSol95PendingMutationReplaysFirstReceiptAndPreservesNoEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := unitLoop(t)
		expectMutationClaim(f, mutationID, "owner", errors.New("unique mutation ID"))
		mutationLookup(f, mutationID).WillReturnRows(mutationMessageRow(""))
		mutationLookup(f, mutationID).WillReturnRows(mutationMessageRow(""))
		mutationLookup(f, mutationID).WillReturnRows(mutationMessageRow("msg-accepted"))
		payload := sol30Request(t, f.m, "POST", "/api/chat", mutationBody, "", 202)
		if payload["ok"] != true || payload["messageId"] != "msg-accepted" ||
			payload["id"] != payload["messageId"] || payload["idempotent"] != true || len(f.events.entries) != 0 {
			t.Fatalf("waiting retry did not return original accepted message: %v, events=%v", payload, f.events.kinds())
		}
	})
}

func TestUnitSol95PendingMutationReportsDeadlineAndAllowsCancellation(t *testing.T) {
	t.Run("in-flight timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := unitLoop(t)
			expectMutationClaim(f, mutationID, "owner", errors.New("unique mutation ID"))
			f.m.store = pendingMutationStore{chatStore: f.m.store, fixture: f}
			started := time.Now()
			out := sol30Request(t, f.m, "POST", "/api/chat", mutationBody, "", 409)
			if out["code"] != codeMutationInProgress || out["messageId"] != nil || len(f.events.entries) != 0 ||
				time.Since(started) != 5*time.Second {
				t.Fatalf("in-flight request timeout = %v, elapsed=%v events=%v", out, time.Since(started), f.events.kinds())
			}
		})
	})
	t.Run("caller canceled while waiting", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := unitLoop(t)
			expectMutationClaim(f, mutationID, "owner", errors.New("unique mutation ID"))
			mutationLookup(f, mutationID).WillReturnRows(mutationMessageRow(""))
			ctx, cancel := context.WithTimeout(t.Context(), clientMutationPoll/2)
			defer cancel()
			id, repeated, err := f.m.startTurnIdempotent(ctx, mutationID, "owner", "核对清单", ClassRefine, nil, "", true)
			if !errors.Is(err, context.DeadlineExceeded) || id != "" || repeated || len(f.events.entries) != 0 {
				t.Fatalf("canceled wait admitted another turn: id=%q repeated=%v err=%v events=%v", id, repeated, err, f.events.kinds())
			}
		})
	})
}

func TestUnitSol95ReleasedMutationCanBeClaimedAgainWithoutOldReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := unitLoop(t)
		f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "owner", Archived: 1}}}
		expectMutationClaim(f, mutationID, "owner", errors.New("unique mutation ID"))
		mutationLookup(f, mutationID).WillReturnRows(mutationMessageRow(""))
		mutationLookup(f, mutationID).WillReturnError(sql.ErrNoRows)
		expectMutationClaim(f, mutationID, "owner", nil)
		f.write("DELETE FROM client_mutations WHERE id", mutationID)
		out := sol30Request(t, f.m, "POST", "/api/chat", mutationBody, "", 409)
		if out["code"] != codeSessionArchived || out["idempotent"] != nil || out["messageId"] != nil ||
			len(f.events.entries) != 0 {
			t.Fatalf("released claim incorrectly returned prior receipt: %v, events=%v", out, f.events.kinds())
		}
	})
}

func TestUnitSol95MutationStorageErrorsNeverPretendAnAdmission(t *testing.T) {
	for _, tc := range []struct {
		label string
		stage string
	}{
		{"claim failure after all attempts", "claim"},
		{"expiration cleanup failed before new claim", "cleanup"},
		{"initial lookup error", "read"},
		{"polling lookup error", "poll"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := unitLoop(t)
				failure := errors.New("mutation storage unavailable")
				switch tc.stage {
				case "claim":
					for range 3 {
						expectMutationClaim(f, mutationID, "owner", failure)
						mutationLookup(f, mutationID).WillReturnError(sql.ErrNoRows)
					}
				case "cleanup":
					f.sql.ExpectBegin()
					f.sql.ExpectExec("DELETE FROM client_mutations WHERE created_at").WithArgs(sqlmock.AnyArg()).
						WillReturnError(failure)
					f.sql.ExpectRollback()
					mutationLookup(f, mutationID).WillReturnError(failure)
				case "read":
					expectMutationClaim(f, mutationID, "owner", errors.New("unique mutation ID"))
					mutationLookup(f, mutationID).WillReturnError(failure)
				case "poll":
					expectMutationClaim(f, mutationID, "owner", errors.New("unique mutation ID"))
					mutationLookup(f, mutationID).WillReturnRows(mutationMessageRow(""))
					mutationLookup(f, mutationID).WillReturnError(failure)
				}
				id, repeated, err := f.m.startTurnIdempotent(t.Context(), mutationID, "owner", "核对清单", ClassRefine, nil, "", true)
				if !errors.Is(err, failure) || id != "" || repeated || len(f.events.entries) != 0 {
					t.Fatalf("storage error admitted a message: id=%q repeated=%v err=%v events=%v", id, repeated, err, f.events.kinds())
				}
			})
		})
	}
}

type mutationMemory struct {
	loopMemory
	writes      int
	beforeWrite func()
}

func (p *mutationMemory) Submit(ctx context.Context, candidate coreMemory.Candidate) (coreMemory.SubmitResult, error) {
	p.beforeWrite()
	p.writes++
	return p.loopMemory.Submit(ctx, candidate)
}

func TestUnitSol95ChatAdmissionCommitsReceiptBeforeMemoryAndBlocksDuplicateExecution(t *testing.T) {
	for _, receipt := range []bool{false, true} {
		name := "optional receipt omitted"
		if receipt {
			name = "durable receipt enables retry"
		}
		t.Run(name, func(t *testing.T) {
			f := unitLoop(t)
			f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "owner", Title: "Review"}}}
			const text = "记住：周一对账"
			body := map[string]any{"sessionId": "owner", "text": text}
			if receipt {
				body["clientMutationId"] = mutationID
				expectMutationClaim(f, mutationID, "owner", nil)
			}
			user, reply := &sol30GeneratedID{prefix: "msg-"}, &sol30GeneratedID{prefix: "msg-"}
			memory := &mutationMemory{beforeWrite: func() {
				for _, event := range f.events.entries {
					if msg, ok := event.data.(Message); event.typ == eventlog.TypeMessageCreated && ok && msg.ID == user.id {
						return
					}
				}
				t.Fatal("memory write was attempted before the admission transaction committed")
			}}
			f.m.memory = memory
			turn := &sol30GeneratedID{prefix: "turn-"}
			f.sql.ExpectBegin()
			f.record("INSERT INTO turns", turn, "owner", "running", sqlmock.AnyArg(), 0)
			f.record("INSERT INTO messages", user, "owner", RoleUser, text, sqlmock.AnyArg(), StatusDone, "", "", "", "", "", "")
			f.record("INSERT INTO messages", reply, "owner", RoleAgent, "", sqlmock.AnyArg(), StatusStreaming, "", "", "", "", "", "")
			if receipt {
				f.record("UPDATE client_mutations SET message_id", user, sqlmock.AnyArg(), mutationID)
			}
			f.sql.ExpectCommit()
			f.write("INSERT INTO decisions")
			f.write("UPDATE messages SET category", CategoryConsultation, reply)
			f.write("UPDATE messages SET text = text", "已记住。", reply)
			f.terminalWrites(reply, turn, StatusDone, "ended", true)
			raw := sol30JSON(t, body)
			first := sol30Request(t, f.m, "POST", "/api/chat", raw, "", 202)
			f.m.wg.Wait()
			if first["messageId"] != user.id || first["id"] != user.id || first["idempotent"] != nil ||
				memory.writes != 1 || memory.candidate.Content != "周一对账" ||
				!slices.Contains(memory.candidate.Refs, "message:"+user.id) {
				t.Fatalf("initial chat admission lost receipt or remembered wrong text: %v, candidate=%+v", first, memory.candidate)
			}
			if !receipt {
				return
			}
			before := len(f.events.entries)
			expectMutationClaim(f, mutationID, "owner", errors.New("unique mutation ID"))
			mutationLookup(f, mutationID).WillReturnRows(mutationMessageRow(user.id))
			replay := sol30Request(t, f.m, "POST", "/api/chat", raw, "", 202)
			if replay["messageId"] != user.id || replay["idempotent"] != true || memory.writes != 1 || len(f.events.entries) != before {
				t.Fatalf("retry replayed message or memory effects: %v, writes=%d events=%v", replay, memory.writes, f.events.kinds())
			}
		})
	}
}
