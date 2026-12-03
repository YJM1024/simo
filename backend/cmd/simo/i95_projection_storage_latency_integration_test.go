package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"runtime"
	"runtime/pprof"
	"strings"
	"testing"
	"time"

	"simo/internal/modules/chat"
)

func TestIntegrationI95ProjectionConcurrentConversationStorage(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	child := i95Decode[struct{ Session struct{ ID string } }](t,
		i95HTTP(t, site, http.MethodPost, "/api/sessions", map[string]any{
			"parentId": "main", "title": "现场采购核查", "draft": false,
		}, http.StatusCreated)).Session.ID
	if child == "" || child == "main" {
		t.Fatalf("expected a separate child session, got %q", child)
	}
	const planPrompt = "请按以下三步核对采购清单。1. 整理三月账目 2. 对比预算和支出 3. 汇总差额及原因。"
	const messages = "/api/messages?limit=100&sessionId="
	admitted := make(map[string]map[string]string)
	type probe struct {
		method, route string
		code          int
		body          any
	}
	type result struct {
		probe
		status   int
		response []byte
		err      error
		elapsed  time.Duration
	}
	// One browser can have these session-scoped reads and cursor writes in
	// flight when a conversation turn is admitted. No lock or delay is injected.
	for round, owner := range []string{"main", child, "main", child} {
		prompt := fmt.Sprintf("请回复：采购核查编号 %d 已收到。", round+1)
		if round == 3 {
			prompt = planPrompt
		}
		probes := []probe{
			{http.MethodGet, messages + "main", http.StatusOK, nil},
			{http.MethodGet, messages + child, http.StatusOK, nil},
			{http.MethodGet, "/api/sessions/main/spec-projection?taskLimit=3", http.StatusOK, nil},
			{http.MethodGet, "/api/sessions/" + child + "/spec-projection?taskLimit=3", http.StatusOK, nil},
			{http.MethodGet, "/api/sessions/tree", http.StatusOK, nil},
			{http.MethodGet, "/api/sessions/" + owner + "/deliverables?limit=50", http.StatusOK, nil},
			{http.MethodPost, "/api/sessions/" + owner + "/read", http.StatusOK, nil},
			{http.MethodGet, "/api/permissions?sessionId=" + owner, http.StatusOK, nil},
			{http.MethodGet, "/api/health", http.StatusOK, nil},
			{http.MethodPost, "/api/chat", http.StatusAccepted, map[string]string{"sessionId": owner, "text": prompt}},
		}
		ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
		start := make(chan struct{})
		results := make(chan result, len(probes))
		for _, request := range probes {
			go func() {
				<-start
				began := time.Now()
				status, response, err := i95HTTPCall(ctx, site, request.method, request.route, request.body)
				results <- result{request, status, response, err, time.Since(began)}
			}()
		}
		began := time.Now()
		close(start)
		watch := time.NewTimer(750 * time.Millisecond)
		var snapshots int
		for pending := len(probes); pending > 0; {
			select {
			case reply := <-results:
				pending--
				t.Logf("http latency round=%d os=%s method=%s path=%s status=%d elapsed=%s", round+1, runtime.GOOS,
					reply.method, reply.route, reply.status, reply.elapsed.Round(time.Microsecond))
				if reply.err != nil || reply.status != reply.code {
					t.Errorf("%s %s returned HTTP %d, want %d: %s (%v)", reply.method, reply.route, reply.status, reply.code, reply.response, reply.err)
					continue
				}
				if reply.route == "/api/chat" {
					id := i95Decode[struct{ MessageID string }](t, reply.response).MessageID
					if id == "" {
						t.Error("accepted conversation turn has no message ID")
						continue
					}
					if admitted[owner] == nil {
						admitted[owner] = make(map[string]string)
					}
					admitted[owner][id] = prompt
				}
			case <-watch.C:
				t.Logf("in-flight diagnostic round=%d pending=%d elapsed=%s\n%s",
					round+1, pending, time.Since(began).Round(time.Millisecond), i95StorageWaitStacks())
				snapshots++
				if snapshots < 2 {
					watch.Reset(2250 * time.Millisecond)
				}
			}
		}
		watch.Stop()
		cancel()
	}
	for _, owner := range []string{"main", child} {
		views := i95Decode[struct{ Messages []chat.Message }](t,
			i95HTTP(t, site, http.MethodGet, messages+owner, nil, http.StatusOK)).Messages
		found := make(map[string]string)
		for _, message := range views {
			if message.Role == "user" {
				if message.SessionID != owner {
					t.Fatalf("message %q from %s was returned for %s", message.ID, message.SessionID, owner)
				}
				found[message.ID] = message.Text
			}
		}
		if len(found) != 2 || len(admitted[owner]) != 2 {
			t.Fatalf("%s has %d persisted user messages and %d accepted IDs; expected two each", owner, len(found), len(admitted[owner]))
		}
		for id, prompt := range admitted[owner] {
			if found[id] != prompt {
				t.Fatalf("%s: message %s has text %q, want %q", owner, id, found[id], prompt)
			}
		}
	}
	// Conversation analysis continues after the 202 receipt. Check the plan
	// through the same session projection the browser reads.
	i95AwaitWithin(t, "pending purchase plan in the child session", 35*time.Second, func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		status, payload, err := i95HTTPCall(ctx, site, http.MethodGet, "/api/sessions/"+child+"/spec-projection", nil)
		if err != nil || status != http.StatusOK {
			return false
		}
		projection := i95Decode[struct{ OldestPendingPlanAt *int64 }](t, payload)
		return projection.OldestPendingPlanAt != nil && *projection.OldestPendingPlanAt > 0
	})
}

func i95StorageWaitStacks() string {
	var profile bytes.Buffer
	if err := pprof.Lookup("goroutine").WriteTo(&profile, 2); err != nil {
		return err.Error()
	}
	var matched []string
	for stack := range strings.SplitSeq(profile.String(), "\n\n") {
		if strings.Contains(stack, "database/sql.(*DB).conn(") || strings.Contains(stack, "modernc.org/sqlite/lib._winSync(") ||
			strings.Contains(stack, "internal/platform/sqlite.(*DB).Flush(") ||
			strings.Contains(stack, "internal/core/eventlog.(*Logger).AppendWith(") {
			matched = append(matched, stack)
		}
	}
	if len(matched) == 0 {
		return "no active SQLite connection acquisition, checkpoint, or event append stack"
	}
	return strings.Join(matched, "\n\n")
}
