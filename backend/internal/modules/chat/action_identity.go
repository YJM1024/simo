package chat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
)

// Scope receipts to the selected session, action and effective permissions.
// Keep only hashes in the key fields, never the action body or user token.
func actionRequestIdentity(sessionID, name string, args map[string]any, perms permissionSettings) (key, fingerprint string, err error) {
	invalid := &actionError{Code: "INVALID_ACTION_ARGS", Message: "动作参数或幂等键无效", Status: http.StatusBadRequest}
	if name == "agent:team.owner.set" && strings.TrimSpace(stringArg(args, "sessionId")) == "" {
		return "", "", invalid
	}
	input := make(map[string]any, len(args))
	var explicit string
	for arg, v := range args {
		switch arg {
		case "sessionId":
			// A lead acts on another session. The target belongs to the
			// business input, independent of the authenticated caller above.
			if name == "agent:team.owner.set" {
				input[arg] = v
			}
		case "session", "_positional", "dryRun", "dry_run":
			continue
		case "idempotencyKey":
			raw, ok := v.(string)
			if !ok || strings.TrimSpace(raw) == "" || len(raw) > 256 {
				return "", "", invalid
			}
			explicit = raw
		default:
			input[arg] = v
		}
	}
	hash := func(value any) (string, error) {
		b, e := json.Marshal([]any{sessionID, name, perms, value})
		if e != nil {
			return "", invalid
		}
		digest := sha256.Sum256(b)
		return hex.EncodeToString(digest[:]), nil
	}
	fingerprint, err = hash(input)
	if err != nil {
		return "", "", err
	}
	if explicit == "" {
		return fingerprint, fingerprint, nil
	}
	key, err = hash(explicit)
	return key, fingerprint, err
}
