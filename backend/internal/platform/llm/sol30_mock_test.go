package llm

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"
)

func TestUnitSol30MockScriptSequencingRepeatAndRequestSnapshots(t *testing.T) {
	tool := ToolCall{ID: "one", Type: "function", Function: FunctionCall{Name: "read", Arguments: `{"path":"note.md"}`}}
	usage := &Usage{PromptTokens: 5, CompletionTokens: 3, ReasoningTokens: 1}
	failed := errors.New("scripted stage failure")
	p := NewMockWithScripts(MockScript{
		ReasoningDeltas: []string{"核对路径"}, Deltas: []string{"已", "完成"}, ToolCalls: []ToolCall{tool}, Usage: usage,
	}, MockScript{Err: failed})
	request := ChatRequest{Messages: []Message{{Role: "assistant", Content: "原始历史", ToolCalls: []ToolCall{tool}}}, Tools: []Tool{{Type: "function", Function: FunctionDef{Name: "read"}}}}
	stream := func() []Event {
		t.Helper()
		events, err := p.Stream(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		return sol30CollectLLM(events)
	}
	got := stream()
	wantKinds := []string{KindReasoning, KindDelta, KindDelta, KindToolCall, KindUsage, KindDone}
	if !slices.Equal(sol30LLMEventKinds(got), wantKinds) {
		t.Fatalf("initial script order = %v, want %v", sol30LLMEventKinds(got), wantKinds)
	}
	if got[0].ReasoningDelta != "核对路径" || got[1].Delta+got[2].Delta != "已完成" || got[3].ToolCall == nil || *got[3].ToolCall != tool || !got[5].Done {
		t.Fatalf("initial script changed the stream contents: %+v", got)
	}
	if got[4].Usage == nil || *got[4].Usage != (Usage{PromptTokens: 5, CompletionTokens: 3, ReasoningTokens: 1, TotalTokens: 8, Model: "mock-provider"}) || usage.TotalTokens != 0 || usage.Model != "" {
		t.Fatalf("reported usage=%+v source=%+v", got[4].Usage, usage)
	}
	request.Messages[0].Content = "新历史"
	request.Messages[0].ToolCalls[0].Function.Name = "next-tool"
	request.Tools[0].Function.Name = "next-tool"
	for i := 0; i < 2; i++ {
		got := stream()
		if len(got) != 1 || got[0].Kind != KindError || !errors.Is(got[0].Err, failed) {
			t.Fatalf("scripted failure should repeat once past the end, got %+v", got)
		}
	}
	p.SetScripts(MockScript{Deltas: []string{"重置后第一轮"}, Usage: &Usage{TotalTokens: 19, Model: "specific"}}, MockScript{Deltas: []string{"重置后第二轮"}})
	got = stream()
	if !slices.Equal(sol30LLMEventKinds(got), []string{KindDelta, KindUsage, KindDone}) || got[0].Delta != "重置后第一轮" || got[1].Usage == nil || got[1].Usage.TotalTokens != 19 || got[1].Usage.Model != "specific" {
		t.Fatalf("reset resumes from the wrong script or rewrites explicit usage: %+v", got)
	}
	recorded := p.Requests()
	if len(recorded) != 4 || recorded[0].Messages[0].Content != "原始历史" || recorded[0].Messages[0].ToolCalls[0].Function != tool.Function || recorded[0].Tools[0].Function.Name != "read" || recorded[3].Tools[0].Function.Name != "next-tool" {
		t.Fatalf("request capture lost submitted history: %+v", recorded)
	}
	recorded[0] = ChatRequest{}
	if p.Requests()[0].Messages[0].Content != "原始历史" {
		t.Fatal("editing the returned request list changed the stored request record")
	}
}

func TestUnitSol30MockDelayAndCancellationUseVirtualClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const initial, between = 30 * time.Second, 13 * time.Second
		provider := NewMockWithScripts(MockScript{Delay: initial, ChunkDelay: between, Deltas: []string{"first", "second"}})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		events, err := provider.Stream(ctx, ChatRequest{})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(initial - time.Millisecond)
		synctest.Wait()
		select {
		case event := <-events:
			t.Fatalf("event before initial delay elapsed: %+v", event)
		default:
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if first := <-events; first.Kind != KindDelta || first.Delta != "first" {
			t.Fatalf("first chunk missing at virtual delay: %+v", first)
		}
		time.Sleep(between - time.Millisecond)
		cancel()
		for _, event := range sol30CollectLLM(events) {
			if event.Kind != KindError || !errors.Is(event.Err, context.Canceled) {
				t.Errorf("cancellation between chunks emitted progress or completion: %+v", event)
			}
		}
	})
	synctest.Test(t, func(t *testing.T) {
		provider := NewMockWithScripts(MockScript{Delay: time.Minute, Deltas: []string{"too late"}})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		events, err := provider.Stream(ctx, ChatRequest{})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		cancel()
		for _, event := range sol30CollectLLM(events) {
			if event.Kind != KindError || !errors.Is(event.Err, context.Canceled) {
				t.Errorf("cancellation during initial delay emitted progress or completion: %+v", event)
			}
		}
	})
}

func TestUnitSol30MockCategoryUsesLatestUserAndSuppressesMarkerAfterTool(t *testing.T) {
	for _, tc := range []struct{ text, category string }{
		{"mock:category=REQUIREMENT；正文", "requirement"},
		{"mock:category=invalid mock:progress", "consultation"},
		{"mock:clarify 清点凭证", "clarification"},
		{"mock:requirement 复核", "requirement"},
		{"mock:progress 校验", "progress"},
		{"mock:workflow 核验", "progress"},
		{"普通咨询", "consultation"},
	} {
		t.Run(tc.text, func(t *testing.T) {
			messages := []Message{{Role: "user", Content: "旧输入"}, {Role: "assistant", Content: "无关回执"}, {Role: "user", Content: tc.text}}
			script := defaultMockScript(ChatRequest{Messages: messages})
			body := strings.Join(script.Deltas, "")
			if !strings.HasPrefix(body, "@@CATEGORY: "+tc.category+"\n\n") || !strings.Contains(body, tc.text) || strings.Contains(body, "旧输入") {
				t.Fatalf("mock emitted wrong category or replied to old text: %q", body)
			}
			for _, chunk := range script.Deltas {
				if !utf8.ValidString(chunk) || utf8.RuneCountInString(chunk) > 6 {
					t.Errorf("stream chunk is not a bounded UTF-8 prefix: %q", chunk)
				}
			}
		})
	}
	continued := defaultMockScript(ChatRequest{Messages: []Message{{Role: "user", Content: "mock:read 财务表"}, {Role: "tool", ToolCallID: "previous"}}})
	body := strings.Join(continued.Deltas, "")
	if strings.Contains(body, "@@CATEGORY:") || !strings.Contains(body, "已根据工具结果整理完毕") || len(continued.ToolCalls) != 0 {
		t.Fatalf("follow-up tool response tried to start another turn: %q, %+v", body, continued.ToolCalls)
	}
}

func TestUnitSol30MockToolRoutingProducesIsolatedJSONArguments(t *testing.T) {
	for _, tc := range []struct {
		prompt, name string
		strings      map[string]string
		numbers      map[string]float64
	}{
		{"mock:read：争议\"材料.md", "read", map[string]string{"file_path": `争议"材料.md`}, nil},
		{"mock:read", "read", map[string]string{"file_path": "README.md"}, nil},
		{"帮我读取资料", "read_file", map[string]string{"path": "README.md"}, nil},
		{"mock:write", "write_file", map[string]string{"path": "mock-write.txt", "content": "TODO\n"}, nil},
		{"写入这篇会议纪要", "write_file", map[string]string{"path": "notes.md", "content": "TODO\n"}, nil},
		{"mock:delete", "delete_file", map[string]string{"path": "secret.txt"}, nil},
		{"mock:glob：*.md", "glob", map[string]string{"pattern": "*.md"}, nil},
		{"mock:glob", "glob", map[string]string{"pattern": "**/*.go"}, nil},
		{"mock:grep：合计", "grep", map[string]string{"pattern": "合计"}, nil},
		{"mock:grep", "grep", map[string]string{"pattern": "package"}, nil},
		{"mock:web-fetch https://example.invalid/page", "web_fetch", map[string]string{"url": "https://example.invalid/page"}, nil},
		{"mock:web-fetch", "web_fetch", map[string]string{"url": "https://example.com"}, nil},
		{"mock:web-search 核验标准", "web_search", map[string]string{"query": "核验标准"}, map[string]float64{"count": 3}},
		{"mock:web-search", "web_search", map[string]string{"query": "simo"}, map[string]float64{"count": 3}},
		{"mock:action=lookup id=a=b ignore", "lookup", map[string]string{"id": "a=b"}, nil},
		{"mock:tool=lookup", "lookup", nil, nil},
		{"mock:make-pdf", "make_pdf", map[string]string{"filename": "m12-test.pdf"}, nil},
		{"mock:make-docx", "make_docx", map[string]string{"filename": "m12-test.docx"}, nil},
		{"mock:make-xlsx", "make_xlsx", map[string]string{"filename": "m12-test.xlsx"}, nil},
		{"mock:make-pptx", "make_pptx", map[string]string{"filename": "m12-test.pptx"}, nil},
		{"mock:make-image", "make_image", map[string]string{"filename": "m12-test.png"}, nil},
		{"mock:python: print(\"hello\")", "run_python", map[string]string{"code": `print("hello")`}, nil},
		{"mock:run-python path=tools/main.py", "run_python", map[string]string{"path": "tools/main.py"}, nil},
		{"mock:run-python code=print(3)", "run_python", map[string]string{"code": "print(3)"}, nil},
		{"mock:run-python print(4)", "run_python", map[string]string{"code": "print(4)"}, nil},
		{"mock:run-python", "run_python", map[string]string{"code": "print('hello from python')"}, nil},
		{"mock:python-sleep", "run_python", nil, map[string]float64{"timeout_ms": 1000}},
		{"mock:python-big", "run_python", map[string]string{"code": "print('x' * 100000)"}, nil},
		{"mock:python-outside", "run_python", map[string]string{"path": "../outside.py"}, nil},
		{"mock:pwsh", "pwsh", map[string]string{"command": "echo hi"}, nil},
		{"mock:pwsh：Write-Output ok", "pwsh", map[string]string{"command": "Write-Output ok"}, nil},
		{"mock:pwsh-sleep", "pwsh", nil, map[string]float64{"timeout_ms": 1000}},
		{"mock:write-outside", "write", map[string]string{"file_path": "../outside-m9.txt"}, nil},
		{"mock:escalate-jump", "write", map[string]string{"sandbox_permissions": "read-only"}, nil},
		{"mock:escalate EVALS-ESC-17，后一段", "write", map[string]string{"file_path": "escalated-17.txt"}, nil},
		{"mock:escalate", "write", map[string]string{"file_path": "escalated.txt"}, nil},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			// Only render the scripted protocol. None of the tools is invoked.
			script := defaultMockScript(ChatRequest{Messages: []Message{{Role: "user", Content: tc.prompt}}})
			if len(script.ToolCalls) != 1 || script.ToolCalls[0].ID == "" || script.ToolCalls[0].Type != "function" || script.ToolCalls[0].Function.Name != tc.name {
				t.Fatalf("tool selection = %+v, want %q", script.ToolCalls, tc.name)
			}
			var args map[string]any
			if err := json.Unmarshal([]byte(script.ToolCalls[0].Function.Arguments), &args); err != nil || args == nil {
				t.Fatalf("invalid tool argument object: %v", err)
			}
			for key, expected := range tc.strings {
				if args[key] != expected {
					t.Errorf("argument %s = %q, want %q", key, args[key], expected)
				}
			}
			for key, expected := range tc.numbers {
				if args[key] != expected {
					t.Errorf("argument %s = %v, want %v", key, args[key], expected)
				}
			}
			if _, leaked := args["ignore"]; leaked {
				t.Fatal("a free-standing argument leaked into the action payload")
			}
		})
	}
}

func TestUnitSol30MockDefaultProviderStreamsOfflineReplyAfterScriptsAreCleared(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mock := NewMock()
		mock.SetScripts(MockScript{Deltas: []string{"fixture override"}})
		mock.SetScripts()
		events, err := mock.Stream(t.Context(), ChatRequest{Messages: []Message{{Role: "user", Content: "复核入账日期"}}})
		if err != nil {
			t.Fatal(err)
		}
		stream := sol30CollectLLM(events)
		if len(stream) < 4 || stream[0].Kind != KindReasoning || !stream[len(stream)-1].Done {
			t.Fatalf("default provider did not produce a full reply: %+v", stream)
		}
		var text strings.Builder
		for _, event := range stream[1 : len(stream)-2] {
			if event.Kind != KindDelta {
				t.Fatalf("unexpected event in public reply: %+v", event)
			}
			text.WriteString(event.Delta)
		}
		if !strings.HasPrefix(text.String(), "@@CATEGORY: consultation\n\n") || !strings.Contains(text.String(), "复核入账日期") || strings.Contains(text.String(), "fixture override") {
			t.Fatalf("default reply ignored latest message or retained old script: %q", text.String())
		}
		usage := stream[len(stream)-2].Usage
		if usage == nil || usage.TotalTokens != 20 || usage.Model != mock.ModelName() || (&Mock{}).ModelName() != "mock-provider" {
			t.Fatalf("default reported usage=%+v (provider %q)", usage, mock.ModelName())
		}
	})
}
