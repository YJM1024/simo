package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

func TestUnitSol30MemoryLegacyFlagUsesLegacyScopeAccess(t *testing.T) {
	t.Setenv("SIMO_MEMORY_V3", " v2 ")
	m := New(nil, nil, nil)
	got, err := m.Search(t.Context(), corememory.SearchRequest{SessionID: "project", AgentID: "keeper", Scopes: []string{"invalid"}})
	if err != nil || len(got.Scopes) != 0 || len(got.Items) != 0 {
		t.Fatalf("legacy search returned %#v, %v", got, err)
	}

	t.Setenv("SIMO_MEMORY_V3", "")
	m = New(nil, nil, nil)
	got, err = m.Search(t.Context(), corememory.SearchRequest{SessionID: "project", AgentID: "keeper", Scopes: []string{"invalid"}})
	if err != nil || !reflect.DeepEqual(got.Scopes, []string{"domain:session-project", "domain:agent-keeper"}) {
		t.Fatalf("default search returned %#v, %v", got, err)
	}
}

func TestUnitSol30OnlyCompletedTaskReportsFailedWriteback(t *testing.T) {
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "off")
	var log bytes.Buffer
	st := store.New(new(sqlite.DB))
	m := New(st, nil, slog.New(slog.NewJSONHandler(&log, nil)))
	input := []eventlog.Event{
		{Type: eventlog.TypeMessageCreated, Payload: json.RawMessage(`{"id":"message","sessionId":"main","role":"user","text":"部署任务","at":12}`)},
		{Type: eventlog.TypeToolCall, Payload: json.RawMessage(`{"tool":"search"}`)},
		{Type: eventlog.TypeTaskCreated, Payload: json.RawMessage(`{"id":"task-1","title":"部署"}`)},
		{Type: eventlog.TypeTaskCreated, Payload: json.RawMessage(`{"id":"","title":"无标识"}`)},
		{Type: eventlog.TypeTaskUpdated, Payload: json.RawMessage(`{"id":"pending","status":"running","title":"继续处理中"}`)},
		{Type: eventlog.TypeTaskUpdated, Payload: json.RawMessage(`{"id":"","status":"done"}`)},
		{Type: eventlog.TypeTaskUpdated, Payload: json.RawMessage(`{"id":"task-1","status":"done","summary":"验收通过"}`)},
		{Type: eventlog.TypeTaskUpdated, Payload: json.RawMessage(`{"id":"task-2","status":"done","executorAgentId":"agent:keeper"}`)},
	}
	ch := make(chan eventlog.Event, len(input))
	for _, ev := range input {
		ch <- ev
	}
	close(ch)
	m.wg.Add(1)
	m.consumeEvents(ch)
	if !reflect.DeepEqual(m.taskTitle, map[string]string{"task-1": "部署"}) {
		t.Fatalf("task title cache %#v", m.taskTitle)
	}
	var tasks []string
	for _, line := range strings.Split(strings.TrimSpace(log.String()), "\n") {
		var entry struct {
			Message string `json:"msg"`
			Level   string `json:"level"`
			TaskID  string `json:"taskId"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil || entry.Level != "WARN" || entry.Message != "Task done 写记忆候选失败" {
			t.Fatalf("unexpected writeback log %q (%v)", line, err)
		}
		tasks = append(tasks, entry.TaskID)
	}
	if !reflect.DeepEqual(tasks, []string{"task-1", "task-2"}) {
		t.Fatalf("writeback attempts for tasks %v", tasks)
	}
}

func TestUnitSol30MemoryStopsEventAndConsolidationWorkers(t *testing.T) {
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "on")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE_INTERVAL_SEC", "3600")
	st := store.New(new(sqlite.DB))
	events := eventlog.New(st)
	t.Cleanup(events.Close)
	m := New(st, events, slog.New(slog.DiscardHandler))
	if err := m.Start(nil); err != nil {
		t.Fatalf("start: %v", err)
	}
	stop, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := m.Stop(stop); err != nil {
		t.Fatalf("stop while workers are idle: %v", err)
	}
	if !errors.Is(m.ctx.Err(), context.Canceled) {
		t.Fatalf("worker context error %v", m.ctx.Err())
	}
}
