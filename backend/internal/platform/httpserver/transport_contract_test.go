package httpserver_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"simo/internal/platform/httpserver"
)

func TestUnitUnknownAPIAndFrontendNavigationHaveDistinctResponses(t *testing.T) {
	dist := fstest.MapFS{"index.html": {Data: []byte("<main>司墨</main>")}}
	handler := httpserver.NewHandler(nil, dist)
	for _, test := range []struct {
		path, contentType, content string
		status                     int
	}{
		{"/workspace", "text/html", "司墨", http.StatusOK},
		{"/api/missing", "application/json", `"code":"not_found"`, http.StatusNotFound},
	} {
		t.Run(test.path, func(t *testing.T) {
			out := httptest.NewRecorder()
			handler.ServeHTTP(out, httptest.NewRequest(http.MethodGet, test.path, nil))
			if out.Code != test.status || !strings.HasPrefix(out.Header().Get("Content-Type"), test.contentType) || !strings.Contains(out.Body.String(), test.content) {
				t.Fatalf("got %d %s %s", out.Code, out.Header().Get("Content-Type"), out.Body.String())
			}
		})
	}
}

func TestIntegrationWebSocketDeliversTaggedSessionUpdateAndCloseCode(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	mux := http.NewServeMux()
	finished := make(chan error, 1)
	mux.HandleFunc("GET /api/ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := httpserver.AcceptWS(w, r)
		if err != nil {
			finished <- err
			return
		}
		var request struct {
			SessionID string `json:"sessionId"`
		}
		payload, err := conn.Read(r.Context())
		if err == nil {
			err = json.Unmarshal(payload, &request)
		}
		if err == nil {
			err = conn.WriteJSON(r.Context(), map[string]string{"type": "session.updated", "sessionId": request.SessionID})
		}
		if closeErr := conn.Close(httpserver.CloseNormal, "complete"); err == nil {
			err = closeErr
		}
		finished <- err
	})
	srv := httptest.NewServer(httpserver.NewHandler(mux, nil))
	defer srv.Close()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"sessionId":"child-1"}`)); err != nil {
		t.Fatal(err)
	}
	kind, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var event map[string]string
	if err := json.Unmarshal(data, &event); err != nil {
		t.Fatal(err)
	}
	if kind != websocket.MessageText || event["sessionId"] != "child-1" || event["type"] != "session.updated" {
		t.Fatalf("unexpected update: %s %s", kind, data)
	}
	_, _, err = conn.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatalf("close status %v", err)
	}
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestIntegrationReadinessReportsDependencyFailureAndRecovery(t *testing.T) {
	ready := make(chan bool, 2)
	ready <- false
	ready <- true
	health := func(context.Context) httpserver.HealthReport {
		if <-ready {
			return httpserver.HealthReport{Ready: true, DB: "ok", Modules: []string{"sessions"}}
		}
		return httpserver.HealthReport{DB: "offline", Error: "database unavailable"}
	}
	srv := httptest.NewServer(httpserver.NewHandler(nil, nil, health))
	defer srv.Close()
	for _, want := range []int{http.StatusServiceUnavailable, http.StatusOK} {
		resp, err := srv.Client().Get(srv.URL + "/api/health")
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		var state struct {
			Ready  bool `json:"ready"`
			Checks struct {
				DB string `json:"db"`
			}
			Error string `json:"error"`
		}
		if err := json.Unmarshal(data, &state); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want || state.Ready != (want == http.StatusOK) || (state.Ready && state.Checks.DB != "ok") || (!state.Ready && state.Error != "database unavailable") {
			t.Fatalf("expected %d: %d %s", want, resp.StatusCode, data)
		}
	}
}
