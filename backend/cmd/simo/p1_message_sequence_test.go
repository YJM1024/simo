package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"simo/internal/platform/llm"
)

func TestIntegrationP1MessageSequenceSocketAndHistory(t *testing.T) {
	t.Setenv("SIMO_HOME", t.TempDir())
	s := startP1SessionServer(t, llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"已答复"}}))
	child := s.draft(t, "main", "顺序核验")
	live := p1SubscribeTo(t, s, child, true)
	created := s.send(t, child, "凭证顺序", "test-msg-order")
	type msg struct {
		ID, Role     string
		At, Sequence int64
	}
	read := func(c *websocket.Conn) map[string]msg {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		result := map[string]msg{}
		var reply string
		for {
			var frame struct {
				Type string
				Data msg
			}
			if err := wsjson.Read(ctx, c, &frame); err != nil {
				t.Fatal(err)
			}
			switch frame.Type {
			case "message.created", "reply.created":
				m := frame.Data
				if m.At <= 0 || m.Sequence <= 0 {
					t.Fatalf("creation missing durable order %+v", frame)
				}
				if prev, ok := result[m.ID]; ok && (prev.Sequence != m.Sequence || prev.At != m.At) {
					t.Fatal("compatibility event differs", prev, m)
				}
				result[m.ID] = m
				if m.Role == "agent" {
					reply = m.ID
				}
			case "reply.done":
				if frame.Data.ID == reply && reply != "" {
					return result
				}
			}
		}
	}
	online := read(live)
	replayed := read(p1SubscribeTo(t, s, child, true))
	for _, path := range []string{"/api/messages?sessionId=" + child, "/api/sessions/" + child + "/messages/all", "/api/messages?sessionId=" + child + "&limit=2", "/api/messages?sessionId=main&includeChildren=1"} {
		res, err := http.Get(s.server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		var body struct{ Messages []msg }
		err = json.NewDecoder(res.Body).Decode(&body)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || len(body.Messages) != 2 {
			t.Fatal(path, body, err)
		}
		if body.Messages[0].ID != created.MessageID || body.Messages[1].Role != "agent" || body.Messages[0].Sequence >= body.Messages[1].Sequence {
			t.Fatal(body.Messages)
		}
		for _, m := range body.Messages {
			if a, b := online[m.ID], replayed[m.ID]; a.Sequence != m.Sequence || a.At != m.At || b.Sequence != m.Sequence || b.At != m.At {
				t.Fatal("wire/history mismatch", m, a, b)
			}
		}
	}
}
