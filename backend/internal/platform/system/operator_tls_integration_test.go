package system

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"simo/internal/platform/httpserver"
)

func TestIntegrationP8ForwardedMaintenanceRequiresAnOperatorAndTheActualTLSOrigin(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "ledger confirmed by local operator")
	const backupRoute, credential = "/api/system/backups", "tls-maintenance-fixture-key"
	withCredential := httptest.NewTLSServer(httpserver.ProtectOperator(fixture.mux, credential))
	t.Cleanup(withCredential.Close)
	localOnly := httptest.NewTLSServer(httpserver.ProtectOperator(fixture.mux, ""))
	t.Cleanup(localOnly.Close)
	maintenanceOnly := httptest.NewTLSServer(fixture.mux)
	t.Cleanup(maintenanceOnly.Close)

	call := func(server *httptest.Server, method, path, origin string, authenticated bool, status int) []byte {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		// Represent a proxy on the same machine, so TCP loopback alone cannot
		// establish that the original browser is the local operator.
		request.Header.Set("X-Forwarded-For", "192.0.2.45")
		request.Header.Set("Origin", origin)
		if authenticated {
			request.SetBasicAuth("simo", credential)
		}
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != status || bytes.Contains(body, []byte(credential)) {
			t.Fatalf("%s %s: HTTP %d, read %v, expected %d, body %q", method, path, response.StatusCode, err, status, body)
		}
		return body
	}
	for _, rejected := range []struct {
		server        *httptest.Server
		origin        string
		authenticated bool
		code          string
	}{
		{localOnly, localOnly.URL, false, "local_only"},
		{maintenanceOnly, maintenanceOnly.URL, true, "local_only"},
		{withCredential, "http://" + strings.TrimPrefix(withCredential.URL, "https://"), true, "origin_denied"},
		{withCredential, withCredential.URL + "/settings", true, "origin_denied"},
	} {
		if body := call(rejected.server, http.MethodPost, backupRoute, rejected.origin, rejected.authenticated, http.StatusForbidden); !bytes.Contains(body, []byte(rejected.code)) {
			t.Fatalf("rejected maintenance request has the wrong receipt: %s", body)
		}
	}
	decodeBackup := func(body []byte) systemBackupResponse {
		t.Helper()
		var result systemBackupResponse
		if err := json.Unmarshal(body, &result); err != nil {
			t.Fatalf("invalid maintenance response: %v (%s)", err, body)
		}
		return result
	}
	checkInventory := func() []backupSummary {
		t.Helper()
		body := call(withCredential, http.MethodGet, backupRoute, withCredential.URL, true, http.StatusOK)
		return decodeBackup(body).Backups
	}
	if inventory := checkInventory(); len(inventory) != 0 {
		t.Fatalf("rejected requests created a real backup: %+v", inventory)
	}
	created := call(withCredential, http.MethodPost, backupRoute, withCredential.URL, true, http.StatusCreated)
	backup := decodeBackup(created).Backup
	if inventory := checkInventory(); len(inventory) != 1 || backup.ID == "" || inventory[0].ID != backup.ID || !inventory[0].Available {
		t.Fatalf("valid TLS origin did not create exactly one usable backup: %+v (%+v)", inventory, backup)
	}
	file := call(withCredential, http.MethodGet, backupRoute+"/"+backup.ID+"/download", withCredential.URL, true, http.StatusOK)
	if !bytes.HasPrefix(file, []byte("PK\x03\x04")) || int64(len(file)) != backup.Size {
		t.Fatalf("downloaded backup does not match published ZIP metadata: %d bytes, expected %d", len(file), backup.Size)
	}
}
