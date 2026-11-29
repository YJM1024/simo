package chat

import (
	"context"
	"database/sql/driver"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
	"simo/internal/platform/llm"
)

type entrySessions struct {
	coresession.Service
	created []string
	fail    bool
}

func (s *entrySessions) Get(_ context.Context, id string) (coresession.Session, error) {
	if id == "main" {
		return coresession.Session{ID: id, Title: "项目入口", OwnerAgentID: "owner-main"}, nil
	}
	return coresession.Session{ID: id, ParentID: "main", Title: "预算核对", OwnerAgentID: "owner-child"}, nil
}
func (s *entrySessions) Create(_ context.Context, parent, title string) (coresession.Session, error) {
	s.created = append(s.created, parent+"/"+title)
	if s.fail {
		return coresession.Session{}, errors.New("cannot create")
	}
	return coresession.Session{ID: "child", ParentID: parent, Title: title}, nil
}
func (f loopFixture) children(id, title string) {
	rows := sqlmock.NewRows([]string{"id", "title"})
	if id != "" {
		rows.AddRow(id, title)
	}
	f.sql.ExpectQuery("SELECT id,title FROM sessions").WithArgs("main").WillReturnRows(rows)
	if id != "" {
		f.sql.ExpectQuery("SELECT goal,current,notes FROM session_overviews").WithArgs(id).WillReturnRows(sqlmock.NewRows([]string{"goal", "current", "notes"}).AddRow("", "", ""))
		f.sql.ExpectQuery("SELECT text FROM messages WHERE session_id").WithArgs(id).WillReturnRows(sqlmock.NewRows([]string{"text"}))
	}
}
func (f loopFixture) record(q string, args ...driver.Value) {
	e := f.sql.ExpectExec(q)
	if len(args) > 0 {
		e.WithArgs(args...)
	}
	e.WillReturnResult(sqlmock.NewResult(1, 1))
}

func TestUnitP1LoopEntryRoutes(t *testing.T) {
	const original = "main"
	for _, mode := range []string{"explicit", "internal", "existing", "new", "same title", "rejected target", "low confidence", "create failed", "no sessions", "legacy create", "legacy failure", "memory command", "reply to child"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("SIMO_AUTO_ROUTE", "1")
			f := unitLoop(t)
			sessions := &entrySessions{}
			f.m.sessions = sessions
			text := "资料在这里"
			inputSession := original
			scope := original
			route := ""
			replyTo := ""
			explicit := false
			internal := mode == "internal"
			answer := "已收到"
			routeJSON := ""
			created := false
			switch mode {
			case "explicit":
				explicit = true
			case "internal":
				text = "[内部] 请仅说明"
			case "existing", "rejected target", "reply to child":
				if mode == "reply to child" {
					replyTo = "prior"
					f.sql.ExpectQuery("SELECT role, text, session_id FROM messages").WithArgs(replyTo).WillReturnRows(sqlmock.NewRows([]string{"role", "text", "session"}).AddRow("agent", "上一次回答", "child"))
					f.sql.ExpectQuery("SELECT COUNT.*FROM sessions WHERE id").WithArgs("child", "main").WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
				} else {
					f.children("", "")
					routeJSON = `{"route":"existing:child","confidence":0.98}`
				}
				active := 1
				if mode == "rejected target" {
					active = 0
				} else {
					scope = "child"
					route = "existing"
				}
				f.sql.ExpectQuery("SELECT COUNT.*FROM sessions WHERE id").WithArgs("child", "main").WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(active))
			case "new", "same title", "create failed", "no sessions":
				routeJSON = `{"route":"new:预算核对","confidence":0.99}`
				f.children("", "")
				if mode == "same title" {
					f.children("child", "预算核对")
					scope = "child"
					route = "existing"
				} else {
					f.children("", "")
					switch mode {
					case "new":
						scope = "child"
						route = "created"
						created = true
					case "create failed":
						sessions.fail = true
						created = true
					case "no sessions":
						f.m.sessions = nil
					}
				}
			case "low confidence":
				f.children("", "")
				routeJSON = `{"route":"new:新问题","confidence":0.1}`
			case "legacy create", "legacy failure":
				f.children("", "")
				text = "新建需求：核验"
				created = true
				if mode == "legacy failure" {
					sessions.fail = true
					answer = "创建子会话失败，已留在主会话继续处理。"
				} else {
					scope = "child"
				}
			case "memory command":
				explicit = true
				text = "记住：会议在周一"
				answer = "已记住。"
				f.m.memory = &loopMemory{}
			}
			modelCalls := 0
			if mode == "legacy create" || mode == "legacy failure" {
				mock := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{answer}})
				f.m.provider = mock
			} else {
				f.m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
					modelCalls++
					if routeJSON != "" && modelCalls == 1 {
						return loopStream(loopDelta(routeJSON)), nil
					}
					if internal && (req.Messages[len(req.Messages)-1].Role != "user" || req.Messages[len(req.Messages)-1].Content != text) {
						t.Errorf("missing internal prompt %+v", req.Messages)
					}
					if mode == "new" {
						var hadNote bool
						for _, msg := range req.Messages {
							if strings.Contains(msg.Content, "子会话已由系统自动创建") {
								hadNote = true
							}
						}
						if !hadNote {
							t.Error("new branch can try to create itself again")
						}
					}
					return loopStream(loopDelta(answer)), nil
				}}
			}
			anyArg := sqlmock.AnyArg()
			f.sql.ExpectBegin()
			f.record("INSERT INTO turns", anyArg, scope, "running", anyArg, 0)
			if !internal {
				f.record("INSERT INTO messages", anyArg, scope, RoleUser, text, anyArg, StatusDone, "", "", "", "", "", replyTo)
			}
			f.record("INSERT INTO messages", anyArg, scope, RoleAgent, "", anyArg, StatusStreaming, "", "", "", "", "", "")
			if route != "" {
				for range 2 {
					f.record("INSERT INTO message_routes", anyArg, original, scope, route, anyArg)
				}
			}
			f.sql.ExpectCommit()
			f.write("INSERT INTO decisions")
			model := mode != "legacy failure" && mode != "memory command"
			if model {
				f.emptyHistory(scope)
			}
			f.write("UPDATE messages SET category", CategoryConsultation, anyArg)
			var chunks []string
			if model {
				chunks = []string{answer}
			} else {
				chunks = splitRunes(answer, 8)
			}
			for _, delta := range chunks {
				f.write("UPDATE messages SET text = text", delta, anyArg)
			}
			if model {
				f.write("UPDATE messages SET reasoning_content", "", anyArg)
			}
			f.terminalWrites(anyArg, anyArg, StatusDone, "ended", true)
			var first Message
			var err error
			if internal {
				first, err = f.m.startTurnInternal(nil, inputSession, text, "", nil, replyTo)
			} else {
				first, err = f.m.startTurnExplicit(context.Background(), inputSession, text, "", nil, replyTo, explicit)
			}
			if err != nil {
				t.Fatal(err)
			}
			f.m.wg.Wait()
			if first.SessionID != scope || (route != "" && (first.RoutedFrom != original || first.RoutedTo != scope)) || (route == "" && first.RoutedFrom != "") || (first.Role == RoleAgent) != internal || (len(sessions.created) != 0) != created {
				t.Fatalf("returned=%+v sessions=%v", first, sessions.created)
			}
			var messages []Message
			var routeEvent bool
			var body strings.Builder
			for _, ev := range f.events.entries {
				switch ev.typ {
				case eventlog.TypeMessageCreated:
					messages = append(messages, ev.data.(Message))
				case eventlog.TypeMessageRouted:
					routeEvent = true
				case eventlog.TypeReplyDelta:
					body.WriteString(ev.data.(deltaPayload).Delta)
				}
			}
			if body.String() != answer || routeEvent != (route != "") || len(messages) != map[bool]int{false: 2, true: 1}[internal] || messages[len(messages)-1].Role != RoleAgent {
				t.Fatalf("messages=%+v body=%q kinds=%v", messages, body.String(), f.events.kinds())
			}
			if replyTo != "" && (first.ReplyTo == nil || first.ReplyTo.ID != replyTo || first.ReplyTo.Text != "上一次回答") {
				t.Fatal(first.ReplyTo)
			}
		})
	}
}

func TestUnitP1LoopEntryFailures(t *testing.T) {
	for _, mode := range []string{"quote", "attachment", "turn", "user", "user event", "decision", "placeholder", "reply event", "agent event", "thinking event", "intent event", "decision event"} {
		t.Run(mode, func(t *testing.T) {
			f := unitLoop(t)
			scope := "child"
			text := "内容"
			replyTo := ""
			var ids []string
			ctx := context.Background()
			expectedError := true
			anyArg := sqlmock.AnyArg()
			internal := mode == "agent event"
			if mode == "quote" {
				replyTo = "missing"
				f.sql.ExpectQuery("SELECT role, text, session_id").WithArgs("missing").WillReturnRows(sqlmock.NewRows([]string{"role", "text", "session"}))
			}
			if mode == "attachment" {
				ids = []string{"other-upload"}
				f.sql.ExpectQuery("SELECT id, session_id, name, rel_path").WithArgs("other-upload", scope).WillReturnRows(sqlmock.NewRows([]string{"id"}))
			}
			if mode != "quote" && mode != "attachment" {
				fault := errors.New("admission failed")
				f.sql.ExpectBegin()
				if mode == "turn" {
					f.sql.ExpectExec("INSERT INTO turns").WillReturnError(fault)
				} else {
					f.record("INSERT INTO turns")
					if !internal {
						if mode == "user" {
							f.sql.ExpectExec("INSERT INTO messages").WillReturnError(fault)
						} else {
							f.record("INSERT INTO messages")
						}
					}
					if mode != "user" {
						if mode == "placeholder" {
							f.sql.ExpectExec("INSERT INTO messages").WillReturnError(fault)
						} else {
							f.record("INSERT INTO messages")
						}
					}
				}
				switch mode {
				case "user event", "agent event":
					f.events.fail = eventlog.TypeMessageCreated
				case "reply event":
					f.events.fail = eventlog.TypeReplyCreated
				case "intent event":
					f.events.fail = eventlog.TypeIntentFrame
				case "decision event":
					f.events.fail = eventlog.TypeDecisionRecord
				case "thinking event":
					f.events.fail = eventlog.TypeStatus
				}
				switch mode {
				case "turn", "user", "user event", "placeholder", "reply event", "agent event":
					f.sql.ExpectRollback()
				default:
					expectedError = false
					f.sql.ExpectCommit()
					if mode == "decision" {
						f.writeError("INSERT INTO decisions")
					} else {
						f.write("INSERT INTO decisions")
					}
					f.emptyHistory(scope)
					f.m.provider = ownerProviderError{}
					f.terminalWrites(anyArg, anyArg, StatusError, "error", true)
				}
			}
			var err error
			if internal {
				_, err = f.m.startTurnInternal(ctx, scope, text, "", ids, replyTo)
			} else {
				_, err = f.m.startTurnExplicit(ctx, scope, text, "", ids, replyTo, true)
			}
			if (err != nil) != expectedError {
				t.Fatalf("expected error=%t, got %v", expectedError, err)
			}
			f.m.wg.Wait()
			if len(f.m.active) != 0 {
				t.Fatal(f.m.active)
			}
		})
	}
}

func TestUnitP1LoopTerminalStorageAndEvents(t *testing.T) {
	for _, stage := range []string{"finish update", "finish reply", "finish compat", "fail reply", "fail compat", "retract write", "retract event", "emit store", "emit reply", "emit legacy", "idle event"} {
		t.Run(stage, func(t *testing.T) {
			f := unitLoop(t)
			ctx := context.Background()
			a := &activeTurn{ID: "turn", SessionID: "child", ReplyID: "reply"}
			switch {
			case strings.HasPrefix(stage, "finish"), strings.HasPrefix(stage, "fail"):
				status, turnStatus := StatusDone, "ended"
				if strings.HasPrefix(stage, "fail") {
					status, turnStatus = StatusError, "error"
				}
				if stage == "finish update" {
					f.writeError("UPDATE messages SET status")
					f.write("UPDATE messages SET status", StatusError, "reply")
					turnStatus = "error"
				} else {
					f.write("UPDATE messages SET status", status, "reply")
				}
				if strings.HasSuffix(stage, "reply") {
					f.events.fail = eventlog.TypeReplyDone
				}
				if strings.HasSuffix(stage, "compat") {
					f.events.fail = eventlog.TypeMessageDone
				}
				f.write("UPDATE turns SET status", turnStatus, sqlmock.AnyArg(), "turn")
				f.write("INSERT OR IGNORE INTO turn_metrics")
				if status == StatusDone {
					f.m.finish(ctx, a)
				} else {
					f.m.fail(ctx, a, errors.New("provider failed"))
				}
				if !reflect.DeepEqual(f.events.kinds(), filterLoopEvents([]string{eventlog.TypeReplyDone, eventlog.TypeMessageDone}, f.events.fail)) {
					t.Fatal(f.events.kinds())
				}
			case strings.HasPrefix(stage, "retract"):
				turnStatus := "retracted"
				if stage == "retract write" {
					turnStatus = "error"
					f.writeError("UPDATE messages SET text = '', status")
					f.write("UPDATE messages SET status", StatusError, "reply")
				} else {
					f.write("UPDATE messages SET text = '', status", StatusRetracted, "reply")
					f.events.fail = eventlog.TypeReplyRetracted
				}
				f.write("UPDATE turns SET status", turnStatus, sqlmock.AnyArg(), "turn")
				f.write("INSERT OR IGNORE INTO turn_metrics")
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				f.m.retract(cancelled, a, "explicit_stop")
				if stage == "retract write" && f.events.entries[0].data.(donePayload).Status != StatusError {
					t.Fatal(f.events.entries)
				}
			case strings.HasPrefix(stage, "emit"):
				if stage == "emit store" {
					f.writeError("UPDATE messages SET text = text")
				} else {
					f.delta("🙂")
					f.events.fail = eventlog.TypeReplyDelta
					if stage == "emit legacy" {
						f.events.fail = eventlog.TypeMessageDelta
					}
				}
				if err := f.m.emitDelta(ctx, a, "🙂"); err == nil {
					t.Fatal("failed delivery reported success")
				}
				want := int64(1)
				if stage == "emit store" {
					want = 0
				}
				if a.replyRunes.Load() != want {
					t.Fatalf("counted %d stored %d", a.replyRunes.Load(), want)
				}
			case stage == "idle event":
				a = f.registerActive(ctx, "reply")
				f.events.fail = eventlog.TypeStatus
				f.m.finishActive(a)
				if a.ctx.Err() == nil || len(f.m.active) != 0 {
					t.Fatal("failed idle notification prevented cleanup")
				}
			}
		})
	}
}
func filterLoopEvents(events []string, drop string) []string {
	var out []string
	for _, v := range events {
		if v != drop {
			out = append(out, v)
		}
	}
	return out
}

func TestUnitP1LoopAdmissionCommitsReceiptAndAttachments(t *testing.T) {
	for _, fault := range []string{"", "attachment", "route", "receipt", "expired receipt", "checkpoint"} {
		t.Run(fault, func(t *testing.T) {
			f := unitLoop(t)
			user := Message{ID: "user", Role: RoleUser, SessionID: "child", RoutedFrom: "main", RoutedTo: "child", Status: StatusDone, Attachments: []Attachment{{ID: "upload", Name: "凭证.txt", Mime: "text/plain", Size: 12}}}
			reply := Message{ID: "reply", Role: RoleAgent, SessionID: "child", Status: StatusStreaming}
			turn := TurnRecord{ID: "turn", SessionID: "child", Status: "running", StartedAt: 42}
			f.sql.ExpectBegin()
			f.record("INSERT INTO turns")
			f.record("INSERT INTO messages")
			if fault == "attachment" {
				f.sql.ExpectExec("INSERT INTO message_attachments").WillReturnError(errors.New("attachment failure"))
			} else {
				f.record("INSERT INTO message_attachments", sqlmock.AnyArg(), "user", "upload", "凭证.txt", "", "text/plain", 12, 0)
				f.record("INSERT INTO messages")
				if fault == "route" {
					f.sql.ExpectExec("INSERT INTO message_routes").WillReturnError(errors.New("foreign key"))
				} else {
					for _, id := range []string{"user", "reply"} {
						f.record("INSERT INTO message_routes", id, "main", "child", "existing", 42)
					}
					receipt := f.sql.ExpectExec("UPDATE client_mutations SET message_id").WithArgs("user", 42, "client")
					switch fault {
					case "receipt":
						receipt.WillReturnError(errors.New("receipt unavailable"))
					case "expired receipt":
						receipt.WillReturnResult(sqlmock.NewResult(0, 0))
					default:
						receipt.WillReturnResult(sqlmock.NewResult(0, 1))
					}
				}
			}
			accepted := fault == "" || fault == "checkpoint"
			if accepted {
				f.sql.ExpectCommit()
			} else {
				f.sql.ExpectRollback()
			}
			if fault == "checkpoint" {
				f.events.checkpointErr = errors.New("post-commit checkpoint failed")
			}
			err := f.m.admitTurn(context.WithValue(context.Background(), clientMutationKey{}, "client"), turn, user, reply, "existing")
			if (err == nil) != accepted {
				t.Fatal(err)
			}
			published := accepted && fault != "checkpoint"
			if published && !reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeMessageRouted, eventlog.TypeMessageCreated, eventlog.TypeReplyCreated, eventlog.TypeMessageCreated}) || !published && len(f.events.entries) != 0 {
				t.Fatal(f.events.entries)
			}
		})
	}
}
