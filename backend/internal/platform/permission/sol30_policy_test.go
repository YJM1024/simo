package permission

import (
	"context"
	"slices"
	"testing"
)

func TestUnitDefaultToolPolicyProtectsWritesAndRejectsUnknownTools(t *testing.T) {
	defaults := NewDefault()
	for _, tc := range []struct {
		tool string
		want Verdict
		rule string
	}{
		{"read_file", Allow, "allow:read_file"},
		{"list_dir", Allow, "allow:list_dir"},
		{"search_text", Allow, "allow:search_text"},
		{"write_file", Ask, "ask:write_file"},
		{"edit_document", Ask, "ask:edit_*"},
		{"DELETE_REPORT", Deny, "deny:delete_*"},
		{"shell", Deny, "deny:shell*"},
		{"unknown", Deny, "fallback"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			got := defaults.Evaluate(t.Context(), Request{Tool: tc.tool})
			if got.Verdict != tc.want || got.Rule != tc.rule || got.AutoApproved != (tc.want == Allow) ||
				got.ReachedCanUseTool || tc.want != Allow && got.Reason == "" {
				t.Fatalf("evaluation = %+v", got)
			}
		})
	}
	var absent *Policy
	if got := absent.Evaluate(t.Context(), Request{Tool: "read_file"}); got.Verdict != Deny || got.Rule != "no-policy" || got.AutoApproved {
		t.Fatalf("missing policy = %+v", got)
	}
}

func TestUnitToolHooksShortCircuitOnlyOnAnExplicitDeny(t *testing.T) {
	var order []string
	hook := func(label string, verdict Verdict, decided bool) Hook {
		return func(ctx context.Context, req Request) (Verdict, string, bool) {
			if ctx != t.Context() || req.Tool != "read_file" || req.Role != "reviewer" || req.Args["name"] != "notes.txt" {
				t.Fatalf("forwarded request = %+v", req)
			}
			order = append(order, label)
			return verdict, label, decided
		}
	}
	p := NewDefault()
	p.Hooks = []Hook{
		nil,
		hook("unrelated", Deny, false),
		hook("allow", Allow, true),
		hook("ask", Ask, true),
		hook("ownership", Deny, true),
		hook("later", Allow, true),
	}
	p.CanUseTool = func(context.Context, Request) (Verdict, string) {
		t.Fatal("explicit hook denial reached fallback")
		return Allow, ""
	}
	got := p.Evaluate(t.Context(), Request{Tool: "read_file", Role: "reviewer", Args: map[string]any{"name": "notes.txt"}, Mode: "bypass"})
	if got.Verdict != Deny || got.Rule != "hook" || got.Reason != "ownership" || got.AutoApproved || got.ReachedCanUseTool ||
		!slices.Equal(order, []string{"unrelated", "allow", "ask", "ownership"}) {
		t.Fatalf("evaluation = %+v, calls = %v", got, order)
	}
}

func TestUnitToolRulePrecedenceAndModeOverridesDoNotCallFallback(t *testing.T) {
	for _, tc := range []struct {
		name, tool, mode string
		want             Verdict
		rule             string
	}{
		{"deny beats mode and allow", "  Export_Private  ", "BYpAss", Deny, "deny:export_private*"},
		{"ask beats bypass and allow", "export_summary", "bypass", Ask, "ask:export_*"},
		{"policy mode when request empty", "unlisted", " ", Allow, "mode:bypass"},
		{"plan request overrides configured bypass", "unlisted", " PLan ", Deny, "mode:plan"},
		{"plan explicitly permitted tool", "read_notes", "plan", Allow, "allow:read_*"},
		{"ask mode retains explicit allow", "read_notes", "ask", Allow, "allow:read_*"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Policy{
				Hooks:      []Hook{func(context.Context, Request) (Verdict, string, bool) { return Allow, "", true }},
				DenyRules:  []string{"", "[broken", " export_private* "},
				AskRules:   []string{"export_*"},
				AllowRules: []string{"export_*", "read_*"},
				Mode:       "bypass",
				CanUseTool: func(context.Context, Request) (Verdict, string) {
					t.Fatal("decided policy reached fallback")
					return Deny, ""
				},
			}
			got := p.Evaluate(t.Context(), Request{Tool: tc.tool, Mode: tc.mode})
			if got.Verdict != tc.want || got.Rule != tc.rule || got.AutoApproved != (tc.want == Allow) || got.ReachedCanUseTool {
				t.Fatalf("evaluation = %+v", got)
			}
		})
	}
}

func TestUnitUndecidedToolPolicyCallsFallbackOnceAndDefaultsEmptyVerdictToDeny(t *testing.T) {
	for _, tc := range []struct {
		name         string
		answer, want Verdict
	}{
		{"manual approval", Ask, Ask},
		{"operator approved", Allow, Allow},
		{"empty response", "", Deny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			p := Policy{CanUseTool: func(ctx context.Context, req Request) (Verdict, string) {
				calls++
				if ctx != t.Context() || req.Tool != "unlisted" || req.Role != "owner" {
					t.Errorf("fallback request = %+v", req)
				}
				return tc.answer, "operator response"
			}}
			got := p.Evaluate(t.Context(), Request{Tool: "unlisted", Role: "owner"})
			if calls != 1 || got.Verdict != tc.want || got.Rule != "canUseTool" || got.Reason != "operator response" ||
				got.AutoApproved || !got.ReachedCanUseTool {
				t.Fatalf("evaluation = %+v, calls = %d", got, calls)
			}
		})
	}
}
