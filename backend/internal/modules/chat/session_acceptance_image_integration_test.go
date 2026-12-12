package chat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationSessionAcceptanceApprovalOfInvalidImageKeepsLastPublishedFile(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	old, err := m.publishDelivery(ctx, "main", "封面.png", "text/plain", strings.NewReader("印刷原稿"), int64(len("印刷原稿")))
	if err != nil {
		t.Fatal(err)
	}
	// These imported documents reach the actual approval endpoint. Their invalid
	// dimensions or XML must be rejected before the renderer starts.
	for _, tc := range []struct{ name, svg, reason string }{
		{"invalid trailing comment", `<svg xmlns="http://www.w3.org/2000/svg"/><!--`, "XML"},
		{"additional root", `<svg xmlns="http://www.w3.org/2000/svg"/><more/>`, "根元素"},
		{"unknown drawing namespace", `<svg xmlns="urn:other"/>`, "命名空间"},
		{"incomplete viewbox", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1"/>`, "4 个数"},
		{"non-numeric viewbox", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 X 5"/>`, "viewBox"},
		{"zero intrinsic height", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 4 0"/>`, "viewBox"},
		{"unsupported print unit", `<svg xmlns="http://www.w3.org/2000/svg" width="3yards"/>`, "长度单位"},
		{"negative explicit height", `<svg xmlns="http://www.w3.org/2000/svg" height="-3"/>`, "尺寸无效"},
		{"excessive canvas", `<svg xmlns="http://www.w3.org/2000/svg" width="32768" height="4"/>`, "画布过大"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := m.createApproval(ctx, "main", "make_image", map[string]any{"svg": tc.svg, "filename": "封面.png"}, "R3", sandboxWorkspaceWrite)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/approvals/"+a.ID+"?sessionId=main", strings.NewReader(`{"decision":"allow_once"}`))
			req.RemoteAddr = "127.0.0.1:13579"
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			var reply struct {
				Approval Approval
				Result   string
			}
			if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
				t.Fatal(err)
			}
			if w.Code != http.StatusOK || reply.Approval.ID != a.ID || reply.Approval.Status != "approved" || !strings.Contains(reply.Result, "code=svg_failed") || !strings.Contains(reply.Result, tc.reason) {
				t.Fatalf("visible approval %d %s", w.Code, w.Body)
			}
			stored, err := m.getApproval(ctx, a.ID)
			if err != nil || stored.Result != reply.Result {
				t.Fatalf("durable approval result: %+v, %v", stored, err)
			}
			var delivery struct{ Total int }
			if err := json.Unmarshal(generationHTTP(t, mux, "/api/deliverables").Body.Bytes(), &delivery); err != nil || delivery.Total != 1 {
				t.Fatalf("deliverable count %+v, %v", delivery, err)
			}
			if contents := generationHTTP(t, mux, old.DownloadURL).Body.String(); contents != "印刷原稿" {
				t.Fatalf("previously published bytes changed: %q", contents)
			}
			left, err := os.ReadDir(filepath.Join(m.sandbox.Home, "tmp"))
			if err != nil || len(left) != 0 {
				t.Errorf("partial image left in staging directory: %v %v", left, err)
			}
		})
	}
}
