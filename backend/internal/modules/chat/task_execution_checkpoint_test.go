package chat

import (
	"reflect"
	"simo/internal/platform/llm"
	"testing"
)

func TestUnitTaskCheckpointKeepsOnlyCompletedOperations(t *testing.T) {
	a := llm.ToolCall{ID: "read"}
	b := llm.ToolCall{ID: "approval"}
	source := llm.Message{Role: "user", Content: "补充资料"}
	asked := llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{a, b}, ReasoningContent: "上一个工具回合"}
	read := llm.Message{Role: "tool", ToolCallID: "read", Content: "资料"}
	pending := llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{b}}
	history := completedTaskMessages([]llm.Message{{Role: "tool"}, source, asked, read, pending})
	doneAsk := asked
	doneAsk.ToolCalls = []llm.ToolCall{a}
	if !reflect.DeepEqual(history, []llm.Message{source, doneAsk, read}) || len(asked.ToolCalls) != 2 {
		t.Fatal(history)
	}
	receipt := []llm.Message{pending, {Role: "tool", ToolCallID: "approval", Content: "写入完成"}}
	merged := appendApprovalHistory(history, receipt)
	if !reflect.DeepEqual(merged, append(history, receipt...)) || !reflect.DeepEqual(appendApprovalHistory(merged, receipt), merged) {
		t.Fatal(merged)
	}
}
