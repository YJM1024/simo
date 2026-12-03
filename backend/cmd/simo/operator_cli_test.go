package main

import (
	"net/http"
	"testing"
)

func TestUnitCLIOperatorCredentialStaysOnLocalRequests(t *testing.T) {
	t.Setenv("SIMO_ACCESS_TOKEN", "operator-fixture")
	for target, expected := range map[string]string{
		"http://localhost:18787/api/actions":       "Bearer operator-fixture",
		"http://127.0.0.1:18787/api/actions":       "Bearer operator-fixture",
		"http://[::1]:18787/api/actions":           "Bearer operator-fixture",
		"https://provider.example/api/actions":     "",
		"http://user:secret@localhost/api/actions": "",
	} {
		request, err := http.NewRequest(http.MethodGet, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		addCLIOperatorAuthorization(request)
		if got := request.Header.Get("Authorization"); got != expected {
			t.Fatalf("request %s operator credential condition mismatch", request.URL.Redacted())
		}
	}
}
