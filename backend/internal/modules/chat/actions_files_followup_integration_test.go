package chat

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strings"
	"testing"

	"simo/internal/modules/tasks"
)

func TestIntegrationBinaryUploadActionRoundTripsExactBytesAsBase64(t *testing.T) {
	_, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Binary upload exact bytes")
	var pngBytes bytes.Buffer
	imageData := image.NewRGBA(image.Rect(0, 0, 1, 1))
	imageData.Set(0, 0, color.RGBA{R: 0x17, G: 0x42, B: 0xA9, A: 0xFF})
	if err := png.Encode(&pngBytes, imageData); err != nil {
		t.Fatal(err)
	}
	contents := pngBytes.String()
	upload := i95ChatUpload(t, mux, owner, map[string]string{"binary.png": contents}, http.StatusOK)
	attachments := upload["attachments"].([]any)
	if len(attachments) != 1 {
		t.Fatalf("binary upload receipt = %v", upload)
	}
	id := stringArg(sol30Object(t, attachments[0]), "id")
	read := i95ChatObjectAction(t, mux, "file.upload-get", map[string]any{"sessionId": owner, "id": id})
	if read["encoding"] != "base64" || read["content"] != nil {
		t.Fatalf("binary upload was not represented as base64: %#v", read)
	}
	encoded, ok := read["contentBase64"].(string)
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if !ok || err != nil || string(decoded) != contents {
		t.Fatalf("base64 read did not preserve original bytes: %x (%v)", decoded, err)
	}
	files := i95ChatObjectAction(t, mux, "session.files", map[string]any{"sessionId": owner, "kind": "upload"})
	if files["total"] != float64(1) || len(files["files"].([]any)) != 1 {
		t.Fatalf("binary upload missing from current-session file listing: %#v", files)
	}
}

func TestIntegrationFileActionsFailClosedDuringSessionStoreOutageAndRecover(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Session file store outage")
	m.taskSvc.(*tasks.Module).SetSessions(m.sessions)
	if err := m.store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`ALTER TABLE sessions RENAME TO action_test_sessions`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	renamed := true
	defer func() {
		if renamed {
			if err := m.store.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.Exec(`ALTER TABLE action_test_sessions RENAME TO sessions`)
				return err
			}); err != nil {
				t.Errorf("restore sessions table after injected outage: %v", err)
			}
		}
	}()
	for _, tc := range []struct{ name, path, body string }{
		{"session file list", "/api/actions/session.files", `{"sessionId":"` + owner + `"}`},
		{"session deliverables", "/api/actions/session.deliverables", `{"sessionId":"` + owner + `"}`},
	} {
		response := i95ChatRaw(t, mux, http.MethodPost, tc.path, strings.NewReader(tc.body), true, http.StatusInternalServerError)
		errData := sol30Object(t, response["error"])
		if response["ok"] != false || errData["code"] != "ACTION_INTERNAL" || strings.Contains(errData["message"].(string), "action_test_sessions") {
			t.Fatalf("%s did not fail closed with a sanitized retryable error: %#v", tc.name, response)
		}
	}
	if err := m.store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`ALTER TABLE action_test_sessions RENAME TO sessions`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	renamed = false
	files := i95ChatObjectAction(t, mux, "session.files", map[string]any{"sessionId": owner})
	if files["total"] != float64(0) || len(files["files"].([]any)) != 0 {
		t.Fatalf("session file listing did not recover after restoring SQLite: %#v", files)
	}
	deliverables := i95ChatObjectAction(t, mux, "session.deliverables", map[string]any{"sessionId": owner})
	if deliverables["total"] != float64(0) || len(deliverables["groups"].([]any)) != 0 {
		t.Fatalf("session deliverables did not recover after restoring SQLite: %#v", deliverables)
	}
}
