package sessions

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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
const selectArchiveStatus = "SELECT status FROM specs WHERE session_id = ?"
const updateArchiveStatus = "UPDATE specs SET status = ?, version = version + 1, updated_at = ? WHERE session_id = ?"
const updateArchiveFlag = "UPDATE sessions SET archived = ? WHERE id = ?"

func (f sessionUnit) archiveStatus(id, status string) {
	f.query(selectArchiveStatus, id).WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(status))
}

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
	f.find(child.ID, child)
	f.exec(updateArchiveFlag, 1, child.ID).WillReturnResult(sqlmock.NewResult(0, 1))
	f.archiveStatus(child.ID, spec.Status)
	f.exec(updateArchiveStatus, corespec.StatusArchived, sqlmock.AnyArg(), child.ID).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	archived := child
	archived.Archived = 1
	f.oneCount(child.ID, 11)
	res := f.request(t, "POST", archiveRoute, "", "")
	got := sol30Decode[sessionHTTPMutation](t, res, 200)
	if !got.OK || got.Session.Archived != 1 || got.Session.ID != child.ID || got.Session.ParentID != root.ID || got.Session.MessageCount != 11 {
		t.Fatalf("archiving changed session lineage, retained messages, or read-only flag: %+v", got)
	}
	f.find(child.ID, archived)
	f.mock.ExpectBegin()
	f.find(child.ID, archived)
	f.archiveStatus(child.ID, corespec.StatusArchived)
	f.mock.ExpectCommit()
	f.has("messages", true)
	f.query("SELECT COUNT(*) FROM messages WHERE session_id = ? AND internal = 0", child.ID).WillReturnError(errors.New("count briefly unavailable"))
	got = sol30Decode[sessionHTTPMutation](t, f.request(t, "POST", archiveRoute, "", ""), 200)
	if !got.OK || got.Session.Archived != 1 || got.Session.ID != child.ID {
		t.Fatalf("retry on archived session should remain safely read-only even when counts are unavailable: %+v", got)
	}
	f.mock.ExpectBegin()
	f.find(child.ID, archived)
	f.exec(updateArchiveFlag, 0, child.ID).WillReturnResult(sqlmock.NewResult(0, 1))
	f.archiveStatus(child.ID, corespec.StatusArchived)
	f.exec(updateArchiveStatus, corespec.StatusConfirmed, sqlmock.AnyArg(), child.ID).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	f.oneCount(child.ID, 11)
	got = sol30Decode[sessionHTTPMutation](t, f.request(t, "POST", unarchiveRoute, "", ""), 200)
	if !got.OK || got.Session.Archived != 0 || got.Session.ID != child.ID || got.Session.Title != child.Title || got.Session.MessageCount != 11 {
		t.Fatalf("restore did not return writable original session: %+v", got)
	}
	f.mock.ExpectBegin()
	f.find(child.ID, child)
	f.archiveStatus(child.ID, corespec.StatusConfirmed)
	f.mock.ExpectCommit()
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
				f.mock.ExpectBegin()
			}
			if tc.want == 404 {
				f.find(child.ID)
			} else {
				f.find(child.ID, child)
			}
			switch tc.mode {
			case "restore missing target":
				f.mock.ExpectRollback()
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
				f.find(child.ID, child)
				f.exec(updateArchiveFlag, 1, child.ID).WillReturnError(cause)
				f.mock.ExpectRollback()
			case "restore write":
				f.exec(updateArchiveFlag, 0, child.ID).WillReturnError(cause)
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

func TestUnitSessionArchiveAndRestoreRollBackSpecFailuresAndMirrorOnlyAfterRetry(t *testing.T) {
	fault := errors.New("private spec update fault")
	for _, archive := range []bool{true, false} {
		for _, failure := range []string{"spec read", "spec write", "commit"} {
			path := unarchiveRoute
			var beforeFlag, afterFlag int64 = 1, 0
			beforeStatus, afterStatus := corespec.StatusArchived, corespec.StatusConfirmed
			if archive {
				path = archiveRoute
				beforeFlag, afterFlag = 0, 1
				beforeStatus, afterStatus = corespec.StatusExecuting, corespec.StatusArchived
			}
			t.Run(path+"/"+failure, func(t *testing.T) {
				policy := unitSessionWorkspace(t)
				f := newSessionUnit(t, Options{Workspace: policy})
				root, child := rootAndChild()
				child.Archived = beforeFlag
				spec := childSpec()
				spec.Status = beforeStatus
				keys, evidence := `["payment"]`, `["payment"]`
				begin := func() {
					if archive {
						f.find(child.ID, child)
						f.spec(spec, keys, evidence, `[]`)
						f.checkArchive(spec, keys, evidence)
					}
					f.mock.ExpectBegin()
					f.find(child.ID, child)
					f.exec(updateArchiveFlag, afterFlag, child.ID).WillReturnResult(sqlmock.NewResult(0, 1))
				}

				begin()
				if failure == "spec read" {
					f.query(selectArchiveStatus, child.ID).WillReturnError(fault)
				} else {
					f.archiveStatus(child.ID, beforeStatus)
					write := f.exec(updateArchiveStatus, afterStatus, sqlmock.AnyArg(), child.ID)
					if failure == "spec write" {
						write.WillReturnError(fault)
					} else {
						write.WillReturnResult(sqlmock.NewResult(0, 1))
					}
				}
				if failure == "commit" {
					f.mock.ExpectCommit().WillReturnError(fault)
				} else {
					f.mock.ExpectRollback()
				}
				res := f.request(t, "POST", path, "", "")
				got := sol30Decode[sol30SessionError](t, res, 500)
				if got.OK || got.Error == "" || strings.Contains(res.Body.String(), fault.Error()) {
					t.Fatalf("failed transition was acknowledged or leaked storage: %+v", got)
				}
				mirror := filepath.Join(policy.Specs, "main", "conversations", child.ID, "spec.md")
				if _, err := os.Stat(mirror); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("failed transition published a mirror: %v", err)
				}

				begin()
				f.archiveStatus(child.ID, beforeStatus)
				f.exec(updateArchiveStatus, afterStatus, sqlmock.AnyArg(), child.ID).WillReturnResult(sqlmock.NewResult(0, 1))
				f.mock.ExpectCommit()
				f.mirrorSpec(child.ID, afterStatus, spec.Version+1, "保留复核历史", "", evidence)
				f.mirrorParent(child.ID, root.ID)
				f.oneCount(child.ID, 11)
				mutation := sol30Decode[sessionHTTPMutation](t, f.request(t, "POST", path, "", ""), 200)
				if !mutation.OK || mutation.Session.Archived != afterFlag || mutation.Session.ID != child.ID ||
					mutation.Session.ParentID != root.ID || mutation.Session.MessageCount != 11 {
					t.Fatalf("retry changed the session identity or history: %+v", mutation)
				}
				content, err := os.ReadFile(mirror)
				if err != nil || !strings.Contains(string(content), "状态："+afterStatus) ||
					!strings.Contains(string(content), "保留复核历史") || !strings.Contains(string(content), evidence) {
					t.Fatalf("successful retry mirror contradicts DB state: %q / %v", content, err)
				}
			})
		}
	}
}

func TestUnitSessionArchiveRetriesRepairLegacySplitWithoutMutatingANormalActiveSpec(t *testing.T) {
	for _, tc := range []struct {
		name, path, beforeStatus, afterStatus string
		archived                              int64
		insert                                bool
	}{
		{"archive was partially applied", archiveRoute, corespec.StatusExecuting, corespec.StatusArchived, 1, false},
		{"restore was partially applied", unarchiveRoute, corespec.StatusArchived, corespec.StatusConfirmed, 0, false},
		{"legacy archive lacks spec", archiveRoute, "", corespec.StatusArchived, 1, true},
		{"normal active draft", unarchiveRoute, corespec.StatusDraft, corespec.StatusDraft, 0, false},
		{"normal active session without a spec", unarchiveRoute, "", "", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, child := rootAndChild()
			child.Archived = tc.archived
			f := newSessionUnit(t, Options{})
			if tc.path == archiveRoute {
				f.find(child.ID, child)
			}
			f.mock.ExpectBegin()
			f.find(child.ID, child)
			if tc.beforeStatus == "" {
				f.query(selectArchiveStatus, child.ID).WillReturnError(sql.ErrNoRows)
			} else {
				f.archiveStatus(child.ID, tc.beforeStatus)
			}
			switch {
			case tc.insert:
				f.exec("INSERT INTO specs(", specID(child.ID), child.ID, tc.afterStatus, 2, child.CreatedAt, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
			case tc.beforeStatus != tc.afterStatus:
				f.exec(updateArchiveStatus, tc.afterStatus, sqlmock.AnyArg(), child.ID).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			f.mock.ExpectCommit()
			f.oneCount(child.ID, 11)
			got := sol30Decode[sessionHTTPMutation](t, f.request(t, "POST", tc.path, "", ""), 200)
			if !got.OK || got.Session.Archived != tc.archived || got.Session.ID != child.ID || got.Session.MessageCount != 11 {
				t.Fatalf("same-operation retry changed the existing session or history: %+v", got)
			}
		})
	}
}

func TestUnitArchiveRetryThatRacesWithRestoreRechecksTaskGate(t *testing.T) {
	taskReads := 0
	f := newSessionUnit(t, Options{Tasks: sessionUnitTasks{list: func(_ context.Context, id string) ([]coretask.Task, error) {
		taskReads++
		if id != "child" {
			t.Fatalf("unexpected session in archive gate: %q", id)
		}
		return []coretask.Task{{ID: "new-work", Status: coretask.StatusRunning}}, nil
	}}})
	_, child := rootAndChild()
	archived := child
	archived.Archived = 1
	f.find(child.ID, archived)
	f.mock.ExpectBegin()
	f.find(child.ID, child)
	f.mock.ExpectRollback()
	spec := childSpec()
	f.spec(spec, `[]`, `[]`, `[]`)
	f.checkArchive(spec, `[]`, `[]`)
	got := sol30Decode[sol30SessionError](t, f.request(t, "POST", archiveRoute, "", ""), 409)
	if got.OK || got.Code != "archive_blocked" || taskReads != 1 || !slices.Equal(got.Blockers, []string{"task:new-work is running"}) {
		t.Fatalf("archive retry bypassed current task gate: %+v, task reads=%d", got, taskReads)
	}
}
