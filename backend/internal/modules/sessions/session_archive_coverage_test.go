package sessions

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	corespec "simo/internal/core/spec"
	coretask "simo/internal/core/task"
)

func childSpec() corespec.Spec {
	return corespec.Spec{ID: "spec-child", SessionID: "child", Status: corespec.StatusExecuting, Version: 3, CreatedAt: 20, UpdatedAt: 21}
}

const archiveRoute = "/api/sessions/child/archive"
const unarchiveRoute = "/api/sessions/child/unarchive"

func TestUnitSessionArchiveReportsScopedBlockersAndHonorsAlreadyCompletedEvidence(t *testing.T) {
	taskReads := 0
	f := newSessionUnit(t, Options{Tasks: sessionUnitTasks{list: func(_ context.Context, id string) ([]coretask.Task, error) {
		taskReads++
		if id != "child" {
			t.Fatalf("archive check consulted another session %q", id)
		}
		return []coretask.Task{
			{ID: "done", Status: coretask.StatusDone}, {ID: "reading", Status: coretask.StatusRunning},
			{ID: "queued", Status: coretask.StatusQueued}, {ID: "unused", Status: coretask.StatusCancelled},
		}, nil
	}}})
	_, child := rootAndChild()
	spec := childSpec()
	keys := `["task:done","existing","owner-signoff"]`
	evidence := `["existing"]`
	f.find(child.ID, child)
	f.spec(spec, keys, evidence, `[]`)
	f.checkArchive(spec, keys, evidence)
	res := f.request(t, "POST", archiveRoute, "", "")
	got := sol30Decode[sol30SessionError](t, res, 409)
	want := []string{"task:reading is running", "task:queued is queued", "missing evidence: owner-signoff"}
	if got.OK || got.Code != "archive_blocked" || !slices.Equal(got.Blockers, want) || taskReads != 1 {
		t.Fatalf("archive blockers either leaked, double-counted satisfied keys, or omitted active tasks: %+v", got)
	}
	f.find(child.ID, child)
	f.spec(spec, keys, evidence, `[]`)
	f.checkArchive(spec, keys, evidence)
	_, err := f.Archive(t.Context(), child.ID)
	var blockers *ArchiveBlockersError
	if !errors.Is(err, ErrArchiveBlocked) || !errors.As(err, &blockers) || !slices.Equal(blockers.Blockers, want) || strings.TrimSpace(err.Error()) == "" {
		t.Fatalf("archive consumers lost typed blockers: %+v", err)
	}
}

func TestUnitSessionArchiveTreatsUnknownTaskStateAsBlockedRatherThanCleared(t *testing.T) {
	cause := errors.New("task provider timeout")
	f := newSessionUnit(t, Options{Tasks: sessionUnitTasks{list: func(_ context.Context, id string) ([]coretask.Task, error) {
		if id != "child" {
			t.Fatalf("wrong provider scope: %q", id)
		}
		return nil, cause
	}}})
	spec := childSpec()
	f.checkArchive(spec, `[]`, `[]`)
	check, err := f.CanArchive(t.Context(), spec.ID)
	if err != nil || check.Allowed || !slices.Equal(check.Blockers, []string{"任务列表不可用: task provider timeout"}) {
		t.Fatalf("archive accepted unavailable task list: %+v %v", check, err)
	}
}

func TestUnitSessionArchiveAndRestoreUpdateReadOnlyAndSpecWhileKeepingOwnMessages(t *testing.T) {
	f := newSessionUnit(t, Options{})
	root, child := rootAndChild()
	spec := childSpec()
	f.find(root.ID, root)
	protected := sol30Decode[sol30SessionError](t, f.request(t, "POST", "/api/sessions/main/archive", "", ""), 409)
	if protected.OK || protected.Code != "main_session_protected" || !slices.Equal(protected.Blockers, []string{"主会话不可归档"}) {
		t.Fatalf("main entry protection returned wrong code: %+v", protected)
	}
	keys := `["owner-confirmed"]`
	f.find(child.ID, child)
	f.spec(spec, keys, keys, `[]`)
	f.checkArchive(spec, keys, keys)
	f.mock.ExpectBegin()
	f.exec("UPDATE sessions SET archived = 1 WHERE id = ?", child.ID).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	f.mock.ExpectBegin()
	f.updateSpecRead(spec, keys, keys)
	spec.Status = corespec.StatusArchived
	spec.Version++
	f.updateSpecWrite(spec, keys, keys).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	archived := child
	archived.Archived = 1
	f.find(child.ID, archived)
	f.oneCount(child.ID, 11)
	res := f.request(t, "POST", archiveRoute, "", "")
	got := sol30Decode[sessionHTTPMutation](t, res, 200)
	if !got.OK || got.Session.Archived != 1 || got.Session.ID != child.ID || got.Session.ParentID != root.ID || got.Session.MessageCount != 11 {
		t.Fatalf("archiving changed session lineage, retained messages, or read-only flag: %+v", got)
	}
	f.find(child.ID, archived)
	f.has("messages", true)
	f.query("SELECT COUNT(*) FROM messages WHERE session_id = ? AND internal = 0", child.ID).WillReturnError(errors.New("count briefly unavailable"))
	got = sol30Decode[sessionHTTPMutation](t, f.request(t, "POST", archiveRoute, "", ""), 200)
	if !got.OK || got.Session.Archived != 1 || got.Session.ID != child.ID || got.Session.MessageCount != 0 {
		t.Fatalf("retry on archived session should remain safely read-only even when counts are unavailable: %+v", got)
	}
	f.find(child.ID, archived)
	f.mock.ExpectBegin()
	f.exec("UPDATE sessions SET archived = 0 WHERE id = ?", child.ID).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	f.mock.ExpectBegin()
	f.updateSpecRead(spec, keys, keys)
	spec.Status = corespec.StatusConfirmed
	spec.Version++
	f.updateSpecWrite(spec, keys, keys).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	f.find(child.ID, child)
	f.oneCount(child.ID, 11)
	got = sol30Decode[sessionHTTPMutation](t, f.request(t, "POST", unarchiveRoute, "", ""), 200)
	if !got.OK || got.Session.Archived != 0 || got.Session.ID != child.ID || got.Session.Title != child.Title || got.Session.MessageCount != 11 {
		t.Fatalf("restore did not return writable original session: %+v", got)
	}
	f.find(child.ID, child)
	f.oneCount(child.ID, 11)
	got = sol30Decode[sessionHTTPMutation](t, f.request(t, "POST", unarchiveRoute, "", ""), 200)
	if !got.OK || got.Session.Archived != 0 || got.Session.MessageCount != 11 {
		t.Fatalf("repeated restore changed the session: %+v", got)
	}
}

func TestUnitSessionArchiveRepairsMissingLegacySpecBeforeCheckingEligibility(t *testing.T) {
	f := newSessionUnit(t, Options{Tasks: sessionUnitTasks{list: func(_ context.Context, id string) ([]coretask.Task, error) {
		if id != "child" {
			t.Fatalf("legacy archive check consulted another session %q", id)
		}
		return []coretask.Task{{ID: "proof", Status: coretask.StatusRunning}}, nil
	}}})
	_, child := rootAndChild()
	spec := specFromSession(child)
	f.find(child.ID, child)
	f.missingSpec(child.ID)
	f.mock.ExpectBegin()
	f.insertSpec(child.ID, child.CreatedAt).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	f.checkArchive(spec, `[]`, `[]`)
	got := sol30Decode[sol30SessionError](t, f.request(t, "POST", archiveRoute, "", ""), 409)
	if got.Code != "archive_blocked" || got.OK || !slices.Equal(got.Blockers, []string{"task:proof is running"}) {
		t.Fatalf("legacy spec repair bypassed acceptance gate: %+v", got)
	}
}

func TestUnitSessionArchiveReturnsErrorBeforeFlippingStateWhenPreconditionsFail(t *testing.T) {
	cause := errors.New("private archive fault")
	for _, tc := range []struct {
		mode string
		want int
	}{
		{"missing target", 404}, {"restore missing target", 404}, {"spec read", 500}, {"spec create", 500}, {"archive check read", 500},
		{"archive spec absent during check", 500}, {"archive write", 500}, {"restore write", 500},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f := newSessionUnit(t, Options{})
			_, child := rootAndChild()
			spec := childSpec()
			path := archiveRoute
			if strings.HasPrefix(tc.mode, "restore") {
				child.Archived = 1
				path = unarchiveRoute
			}
			if tc.want == 404 {
				f.find(child.ID)
			} else {
				f.find(child.ID, child)
			}
			switch tc.mode {
			case "spec read":
				f.query(specLookup, child.ID).WillReturnError(cause)
			case "spec create":
				f.missingSpec(child.ID)
				f.mock.ExpectBegin()
				f.insertSpec(child.ID, child.CreatedAt).WillReturnError(cause)
				f.mock.ExpectRollback()
			case "archive check read", "archive spec absent during check":
				f.spec(spec, `[]`, `[]`, `[]`)
				err := cause
				if tc.mode == "archive spec absent during check" {
					err = sql.ErrNoRows
				}
				f.query("FROM specs WHERE id = ?", spec.ID).WillReturnError(err)
			case "archive write":
				f.spec(spec, `[]`, `[]`, `[]`)
				f.checkArchive(spec, `[]`, `[]`)
				f.mock.ExpectBegin()
				f.exec("UPDATE sessions SET archived = 1 WHERE id = ?", child.ID).WillReturnError(cause)
				f.mock.ExpectRollback()
			case "restore write":
				f.mock.ExpectBegin()
				f.exec("UPDATE sessions SET archived = 0 WHERE id = ?", child.ID).WillReturnError(cause)
				f.mock.ExpectRollback()
			}
			res := f.request(t, "POST", path, "", "")
			got := sol30Decode[sol30SessionError](t, res, tc.want)
			if got.OK || got.Error == "" || strings.Contains(res.Body.String(), cause.Error()) {
				t.Fatalf("failed archive operation exposed storage or succeeded: %+v", got)
			}
		})
	}
}
