package chat

import (
	"database/sql"
	"errors"
	"net/http"
	"testing"

	taskmodule "simo/internal/modules/tasks"
)

func TestUnitScheduleActionMapsTypedFailuresWithoutLeakingStorageDetails(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code string
		want int
	}{
		{"missing schedule", errScheduleNotFound, "NOT_FOUND", http.StatusNotFound},
		{"invalid schedule", errScheduleInvalid, "INVALID_ACTION_ARGS", http.StatusBadRequest},
		{"storage failure", errors.New("database path /private/state.db is unavailable"), "ACTION_INTERNAL", http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mapped := scheduleActionError(tc.err)
			var got *actionError
			if !errors.As(mapped, &got) || got.Code != tc.code || got.Status != tc.want {
				t.Fatalf("mapped error = %#v, want %s/%d", mapped, tc.code, tc.want)
			}
			if tc.name == "storage failure" && got.Message == tc.err.Error() {
				t.Fatal("storage internals leaked through the public action error")
			}
		})
	}

	for _, sample := range []struct {
		err  error
		code string
		want int
	}{
		{&taskmodule.ConvError{Status: http.StatusForbidden, Code: "task_forbidden", Message: "not permitted"}, "task_forbidden", http.StatusForbidden},
		{sql.ErrNoRows, "NOT_FOUND", http.StatusNotFound},
		{errors.New("private query details"), "ACTION_INTERNAL", http.StatusInternalServerError},
	} {
		mapped := taskActionError(sample.err)
		var got *actionError
		if !errors.As(mapped, &got) || got.Code != sample.code || got.Status != sample.want {
			t.Errorf("task error %v mapped to %#v, want %s/%d", sample.err, mapped, sample.code, sample.want)
		}
	}
	if taskActionError(nil) != nil {
		t.Fatal("nil task error must remain nil")
	}
	if !actionTaskNotFound(taskmodule.ErrNotFound) {
		t.Fatal("canonical task not-found sentinel was not recognized")
	}
}

func TestUnitTaskActionParameterHelpersPreserveScopeAndRejectMalformedValues(t *testing.T) {
	for _, tc := range []struct {
		current, requested, want string
	}{
		{"owner", "", "owner"},
		{"owner", "owner", "owner"},
		{"owner", "foreign", "!forbidden"},
		{"", "operator-global", "operator-global"},
		{"", "", ""},
	} {
		if got := actionSessionTarget(tc.current, tc.requested); got != tc.want {
			t.Errorf("actionSessionTarget(%q,%q)=%q want %q", tc.current, tc.requested, got, tc.want)
		}
	}
	if _, err := requiredActionSession("owner", "foreign"); !errors.As(err, new(*actionError)) {
		t.Fatalf("foreign session was not rejected as a public not-found: %v", err)
	}
	if _, err := requiredActionSession("", " "); err == nil {
		t.Fatal("missing required session was accepted")
	}

	for _, tc := range []struct {
		value any
		want  int
		bad   bool
	}{
		{nil, 0, false},
		{"", 0, false},
		{"17", 17, false},
		{float64(4), 4, false},
		{float64(4.5), 0, true},
		{"many", 0, true},
	} {
		got, err := actionIntArg(map[string]any{"n": tc.value}, "n")
		if (err != nil) != tc.bad || (!tc.bad && got != tc.want) {
			t.Errorf("actionIntArg(%v)=(%d,%v), want (%d,bad=%v)", tc.value, got, err, tc.want, tc.bad)
		}
	}
	if actionTaskID(map[string]any{"taskId": " scoped ", "id": "legacy"}) != "scoped" || actionTaskID(map[string]any{"id": " legacy "}) != "legacy" {
		t.Fatal("task action id precedence or whitespace normalization changed")
	}
	var decoded struct {
		Limit int `json:"limit"`
	}
	if err := decodeActionArgs(map[string]any{"limit": 7}, &decoded); err != nil || decoded.Limit != 7 {
		t.Fatalf("valid action args did not decode: %+v (%v)", decoded, err)
	}
	if decodeActionArgs(map[string]any{"bad": make(chan int)}, &decoded) == nil {
		t.Fatal("unencodable local action arguments were accepted")
	}
	for _, err := range []error{invalidActionArgs(), actionUnsupported("not available"), scheduleActionNotFound()} {
		var public *actionError
		if !errors.As(err, &public) || public.Status < 400 || public.Code == "" {
			t.Errorf("action helper did not return bounded public error: %#v", err)
		}
	}
}
