package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// No action arguments cross this boundary. A failed or outdated preflight
// never falls through to an execution request.
func cliRecordPolicyRefusal(baseURL, name, session string) int {
	unconfirmed := func() int { return cliError(4, "DENIED_NEVER", "never 策略拒绝该动作，未确认审计记录") }
	endpoint := strings.TrimRight(baseURL, "/") + "/api/actions/" + url.PathEscape(name) + "/refusal?sessionId=" + url.QueryEscape(session)
	r, err := http.NewRequest(http.MethodPost, endpoint, nil)
	if err != nil {
		return unconfirmed()
	}
	addCLIOperatorAuthorization(r)
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(r)
	if err != nil {
		return unconfirmed()
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusConflict {
		return cliError(4, "DENIED_NEVER", "预检被 never 策略拒绝，当前策略已变化，本次仍未执行")
	}
	var body struct {
		AuditRecorded bool
		Error         struct{ Code string }
	}
	if res.StatusCode != http.StatusForbidden || json.NewDecoder(http.MaxBytesReader(nil, res.Body, 4096)).Decode(&body) != nil || !body.AuditRecorded || body.Error.Code != "DENIED_NEVER" {
		return unconfirmed()
	}
	return cliError(4, "DENIED_NEVER", "never 策略拒绝该动作，已记录拒绝审计")
}
