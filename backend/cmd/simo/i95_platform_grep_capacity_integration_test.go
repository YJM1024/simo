package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	coretask "simo/internal/core/task"
)

func TestIntegrationNativeTaskGrepBoundsWorkspaceSearchAndRetainsItsReceipt(t *testing.T) {
	matched := make(chan string, 1)
	var calls atomic.Int32
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid model request", http.StatusBadRequest)
			return
		}
		switch calls.Add(1) {
		case 1:
			i95ModelEvents(w, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tally","type":"function","function":{"name":"grep","arguments":"{\"pattern\":\"^Tally\",\"path\":\"stock\",\"include\":\"*.txt\"}"}}]},"finish_reason":"tool_calls"}]}`, "[DONE]")
		case 2:
			for _, message := range request.Messages {
				if message.Role == "tool" {
					matched <- message.Content
					break
				}
			}
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"已复核仓库的 250 条可用盘点记录"}}]}`, "[DONE]")
		default:
			http.Error(w, "unexpected repeat search", http.StatusBadRequest)
		}
	}))
	i95WorkflowService(t, site).StartDelay = 0
	path := filepath.Join(site.sandbox.Workspace, "stock")
	if err := os.MkdirAll(filepath.Join(path, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	var ledger strings.Builder
	for n := 1; n <= 260; n++ {
		fmt.Fprintf(&ledger, "Tally %03d\n", n)
	}
	for name, contents := range map[string]string{
		"00-oversized.txt": "Tally import too large\n" + strings.Repeat("X", 2<<20),
		"01-inventory.txt": ledger.String(),
		"00-supplier.csv":  "Tally unmatched format\n",
		".git/ignored.txt": "Tally revision metadata\n",
	} {
		if err := os.WriteFile(filepath.Join(path, filepath.FromSlash(name)), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	task := i95StartTask(t, site, "复核已授权的仓库盘点记录")
	select {
	case results := <-matched:
		lines := strings.Split(strings.TrimSpace(results), "\n")
		if len(lines) != 250 {
			t.Fatalf("native model got %d search matches, expected 250", len(lines))
		}
		for i, line := range lines {
			want := fmt.Sprintf("stock/01-inventory.txt:%d: Tally %03d", i+1, i+1)
			if filepath.ToSlash(line) != want {
				t.Fatalf("search match %d = %q, want %q", i+1, line, want)
			}
		}
	case <-time.After(8 * time.Second):
		t.Fatalf("real tool response did not reach the native model (calls=%d)", calls.Load())
	}
	finished := i95ReadTask(t, site, task.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
	var audit, decision string
	if err := site.db.QueryRow(t.Context(), `SELECT json_extract(payload,'$.result'),json_extract(payload,'$.decision') FROM events
		WHERE type='tool.call' AND json_extract(payload,'$.tool')='grep' AND json_extract(payload,'$.sessionId')='main'`).Scan(&audit, &decision); err != nil ||
		decision != "allow" || !strings.Contains(filepath.ToSlash(audit), "stock/01-inventory.txt:1: Tally 001") || strings.Contains(audit, "too large") {
		t.Fatalf("authorized tool receipt did not describe its bounded search: %q %q / %v", decision, audit, err)
	}
	var actions int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM task_traces WHERE task_id=? AND category='action'`, task.ID).Scan(&actions); err != nil ||
		actions != 1 || finished.Attempt != 1 || !strings.Contains(finished.Summary, "250 条") || calls.Load() != 2 {
		t.Fatalf("search did not produce one durable task receipt: %+v / %d / %v", finished, actions, err)
	}
}
