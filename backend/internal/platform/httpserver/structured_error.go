package httpserver

import "net/http"

// WriteStructuredError returns a machine-readable error together with the
// legacy top-level code consumed by existing upload clients.
func WriteStructuredError(w http.ResponseWriter, status int, code, message string) {
	if code == "" {
		code = codeForStatus(status)
	}
	WriteJSON(w, status, map[string]any{"ok": false, "code": code, "message": message,
		"error": map[string]string{"code": code, "message": message},
	})
}
