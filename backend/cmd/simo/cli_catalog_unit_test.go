package main

import (
	coreaction "simo/internal/core/action"
	"testing"
)

func TestUnitCLICatalogKeepsNamespaceAndTypedScalarArguments(t *testing.T) {
	for _, def := range coreaction.List() {
		if !cliNamespaces[def.Namespace] {
			t.Fatalf("namespace unavailable for %s", def.Name)
		}
	}
	for _, tc := range []struct {
		kind      string
		raw, want any
	}{
		{"boolean", "true", true}, {"boolean", false, false}, {"boolean", "ambiguous", nil},
		{"integer", "19", int64(19)}, {"integer", float64(2), int64(2)}, {"integer", "1.0", nil},
		{"integer", float64(2.3), nil}, {"integer", "0", nil}, {"integer", nil, nil}, {"integer", "24", nil},
		{"string", "0004", "0004"},
	} {
		got, err := cliTypedArg("test", tc.raw, map[string]any{"type": tc.kind, "minimum": float64(1), "maximum": float64(23)})
		if got != tc.want || (err != nil) != (tc.want == nil) {
			t.Errorf("%s %v: got %v, %v", tc.kind, tc.raw, got, err)
		}
	}
}

func TestUnitCLICatalogResolvesLegacySpellingsWithoutAmbiguousOverrides(t *testing.T) {
	for src, want := range map[string]string{"set_owner": "set-owner", "run_now": "run-now", "send-card": "send_card"} {
		if actual := legacyCLIActionName(src); actual != want {
			t.Fatalf("legacy %s became %s", src, actual)
		}
	}
	for src, want := range map[string]string{"idempotency_key": "idempotencyKey", "q": "q", "status": "status", "name": "name", "theme": "theme"} {
		if got := flagArgKey(src); got != want {
			t.Fatal(src, got)
		}
	}
	def := map[string]any{"params": map[string]any{"properties": map[string]any{"workflowTokenBudget": map[string]any{"type": "integer"}}}}
	typed := map[string]any{"workflow_token_budget": "3584"}
	if code := cliValidateArgs(def, typed); code != 0 || len(typed) != 1 || typed["workflowTokenBudget"] != int64(3584) {
		t.Fatal(code, typed)
	}
	duplicate := map[string]any{"workflow_token_budget": "3584", "workflowTokenBudget": "4096"}
	if code := cliValidateArgs(def, duplicate); code != 2 || len(duplicate) != 2 {
		t.Fatal(code, duplicate)
	}
}

func TestUnitCLICatalogUploadRequiresNewReceiptPerSubmission(t *testing.T) {
	def, ok := coreaction.Find("file.upload")
	if !ok || def.Idempotent {
		t.Fatal(def)
	}
	code, out, _ := sol30RunCLI(t, []string{"file", "upload", "--idempotency-key", "test", "--path", "not-read.txt", "--json"}, sol30Describe("/api/actions/file.upload", `{"risk":"R2","idempotent":false}`))
	sol30CLIError(t, code, out, 2, "ACTION_INVALID_ARGS", "不支持 --idempotency-key")
}
