package llm

import (
	"context"
	"testing"
	"testing/synctest"
)

func TestUnitMockStreamExitsWhenCancellationInterruptsBackpressuredFrames(t *testing.T) {
	for _, phase := range []string{"reasoning", "text", "tool", "usage"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				script := MockScript{}
				var expected string
				for range 17 {
					switch phase {
					case "reasoning":
						script.ReasoningDeltas = append(script.ReasoningDeltas, "review")
						expected = KindReasoning
					case "text":
						script.Deltas = append(script.Deltas, "piece")
						expected = KindDelta
					case "tool":
						script.ToolCalls = append(script.ToolCalls, ToolCall{
							ID: "read-current", Type: "function", Function: FunctionCall{Name: "read_file", Arguments: `{"path":"notes.txt"}`},
						})
						expected = KindToolCall
					}
				}
				if phase == "usage" {
					for range 16 {
						script.Deltas = append(script.Deltas, "piece")
					}
					script.Usage = &Usage{PromptTokens: 2, CompletionTokens: 3}
					expected = KindDelta
				}
				stream, err := NewMockWithScripts(script).Stream(ctx, ChatRequest{})
				if err != nil {
					t.Fatal(err)
				}

				synctest.Wait()
				if len(stream) != 16 {
					t.Fatalf("%s producer did not reach stream backpressure: buffered = %d", phase, len(stream))
				}
				cancel()
				synctest.Wait()

				for i := range 16 {
					select {
					case event, open := <-stream:
						if !open || event.Kind != expected {
							t.Fatalf("frame %d = %+v, open = %t, want %s", i, event, open, expected)
						}
					default:
						t.Fatalf("frame %d is missing", i)
					}
				}
				select {
				case event, open := <-stream:
					if open {
						t.Fatalf("cancelled stream published %+v", event)
					}
				default:
					t.Fatal("cancelled stream did not close")
				}
			})
		})
	}
}
