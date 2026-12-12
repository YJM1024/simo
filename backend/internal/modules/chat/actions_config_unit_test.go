package chat

import "testing"

func TestUnitConfigActionChecksTheWholeUpdateAndPreservesRuntimeOnRefusal(t *testing.T) {
	f := unitLoop(t)
	set := func(raw string, status int) {
		t.Helper()
		body := sol30Request(t, f.m, "POST", "/api/actions/config.set", raw, "", status)
		if status != 200 {
			sol30ErrorCode(t, body, "INVALID_ACTION_ARGS")
		}
	}
	set(`{"workflowTokenBudget":789,"approvalTtlMs":3000}`, 200)
	want := f.m.runtimeConfigSnapshot()
	for _, raw := range []string{`{}`, `{"workflowTokenBudget":5,"stallWarnMs":12}`, `{"key":"missing","value":3}`, `{"key":"approvalTtlMs"}`, `{"workflowTokenBudget":9,"key":"approvalTtlMs","value":3}`, `{"workflowTokenBudget":-1}`, `{"workflowTokenBudget":456,"approvalTtlMs":0}`, `{"key":"workflowTokenBudget","value":3.14}`, `{"key":"approvalTtlMs","value":9223372036855}`} {
		set(raw, 400)
		if got := f.m.runtimeConfigSnapshot(); got != want {
			t.Fatalf("refusal changed the runtime: %s: %+v", raw, got)
		}
	}
	set(`{"key":"workflowTokenBudget","value":2100}`, 200)
	set(`{"key":"approvalTtlMs","value":12000}`, 200)
	if got := f.m.runtimeConfigSnapshot(); got.WorkflowTokenBudget != 2100 || got.ApprovalTTLMs != 12000 {
		t.Fatal(got)
	}
}

func TestUnitConfigActionPreservesIntegerTypesUsedByLocalCalls(t *testing.T) {
	f := unitLoop(t)
	if _, err := f.m.updateRuntimeSettings(map[string]any{"workflowTokenBudget": int(1001), "approvalTtlMs": int64(2002)}); err != nil {
		t.Fatal(err)
	}
	if got := f.m.runtimeConfigSnapshot(); got.WorkflowTokenBudget != 1001 || got.ApprovalTTLMs != 2002 {
		t.Fatal(got)
	}
}
