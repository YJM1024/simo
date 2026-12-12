package chat

import (
	"net/http"
	"strings"
	"testing"

	"simo/internal/modules/tasks"
)

func TestIntegrationDeliverablesActionsValidatePublicPaginationAndSessionScope(t *testing.T) {
	m, mux := generationSite(t)
	m.taskSvc.(*tasks.Module).SetSessions(m.sessions)

	defaultPage := i95ChatObjectAction(t, mux, "file.deliverables", map[string]any{})
	if defaultPage["ok"] != true || defaultPage["limit"] != float64(20) || defaultPage["offset"] != float64(0) || defaultPage["total"] != float64(0) {
		t.Fatalf("default public page did not return the empty real catalog with stable defaults: %#v", defaultPage)
	}

	for _, tc := range []struct {
		name, action, body string
	}{
		{"string limit", "file.deliverables", `{"limit":"20"}`},
		{"fractional offset", "file.deliverables", `{"offset":0.5}`},
		{"string offset", "file.deliverables", `{"offset":"0"}`},
		{"invalid current session", "session.deliverables", `{"sessionId":"../outside"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := i95ChatRaw(t, mux, http.MethodPost, "/api/actions/"+tc.action,
				strings.NewReader(tc.body), true, http.StatusBadRequest)
			sol30ErrorCode(t, response, "INVALID_ACTION_ARGS")
		})
	}
}
