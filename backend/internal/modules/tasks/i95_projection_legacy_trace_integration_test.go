package tasks_test

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/modules/tasks"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionLegacyDetailRestoresRealToolTraceAfterArchiveReturns(t *testing.T) {
	const original = "final invoice total: 52"
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: []llm.ToolCall{{ID: "existing-invoice", Type: "function", Function: llm.FunctionCall{
			Name: "read_file", Arguments: `{"path":"original-invoice.txt"}`,
		}}}},
		llm.MockScript{Deltas: []string{"已复核，发票总额为 52。"}},
	)
	site := newTaskSiteWithProvider(t, nil, model)
	owner := site.child("已留存的工具回执")
	file := filepath.Join(site.workspace, "original-invoice.txt")
	if err := os.WriteFile(file, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	base := "/api/sessions/" + owner + "/tasks"
	created := convStoreRequest[coretask.BatchCreateResult](t, site, "POST", base, coretask.BatchCreateInput{
		Mode: "react", Title: "复核本地原始发票", Payload: "读取原始发票 original-invoice.txt 并报告金额",
	}, http.StatusCreated)
	id := created.Tasks[0].ID
	complete := site.awaitTask(id, func(task coretask.Task) bool { return task.EndMessageID != "" })
	requests := model.Requests()
	if complete.Status != coretask.StatusDone || len(requests) != 2 || !slices.ContainsFunc(requests[1].Messages, func(msg llm.Message) bool {
		return msg.Role == "tool" && msg.ToolCallID == "existing-invoice" && msg.Content == original
	}) {
		t.Fatalf("real task did not complete from its selected file: %+v (%d model requests)", complete, len(requests))
	}
	legacyPath := "/api/tasks/" + id + "?sessionId=" + owner
	full := convStoreRequest[tasks.ConvDetail](t, site, "GET", base+"/"+id, nil, http.StatusOK)
	if !slices.ContainsFunc(full.Traces, func(trace tasks.ConvTrace) bool {
		return trace.TaskID == id && trace.Tool == "read" && trace.StepID != ""
	}) {
		t.Fatalf("user trace omitted the executed read: %+v", full.Traces)
	}
	readLegacy := func() tasks.ConvDetail {
		t.Helper()
		return convStoreRequest[tasks.ConvDetail](t, site, "GET", legacyPath, nil, http.StatusOK)
	}
	if legacy := readLegacy(); legacy.Task.ID != id || !slices.Equal(legacy.Traces, full.Traces) || legacy.TracesHasMore != full.TracesHasMore {
		t.Fatalf("legacy response lost the actual trace: %+v", legacy)
	}
	planSQL(t, site, "ALTER TABLE task_traces RENAME TO retained_user_trace")
	i95TaskHTTP(t, site, "GET", base+"/"+id, "", http.StatusInternalServerError, nil)
	degraded := readLegacy()
	if degraded.Task.EndMessageID != complete.EndMessageID || degraded.Task.Status != coretask.StatusDone || len(degraded.Traces) != 0 || degraded.TracesHasMore {
		t.Fatalf("older detail published unverified traces or hid the committed task: %+v", degraded)
	}
	planSQL(t, site, "ALTER TABLE retained_user_trace RENAME TO task_traces")
	if legacy := readLegacy(); legacy.Task.EndMessageID != complete.EndMessageID || !slices.Equal(legacy.Traces, full.Traces) || len(model.Requests()) != 2 {
		t.Fatalf("recovery did not restore original receipts without re-executing the task: %+v", legacy)
	}
}
