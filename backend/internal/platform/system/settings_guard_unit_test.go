package system

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/platform/config"
)

func TestUnitP8SystemSettingsProjectEffectiveLocksAndReportStorageFailures(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	cfg.Addr = "127.0.0.1:8787"
	cfg.ModelMode = config.ModelMock
	cfg.LLM = config.LLMConfig{Model: "installed-model", APIKey: "private-fixture-key", MaxOutputTokens: 768}
	cfg.AccessToken = "private-operator-token"
	database, _ := openUnitSystemDatabase(t, cfg.DBPath)
	s := New(cfg, database, nil)
	fixture := systemFixture{cfg: cfg, db: database, service: s, mux: http.NewServeMux()}
	s.Register(fixture.mux)
	raw := fixture.call(t, http.MethodGet, "/api/system/info", nil, http.StatusOK)
	info := decodeSystem[map[string]any](t, raw)
	if info["databasePath"] != cfg.DBPath || info["dataDirectory"] != cfg.Home || info["localOnly"] != false ||
		strings.Contains(raw.Body.String(), "private-") {
		t.Fatalf("operator information exposed protected configuration or lost paths: %s", raw.Body)
	}
	const route = "/api/settings/model"
	model := func() modelState {
		t.Helper()
		response := fixture.call(t, http.MethodGet, route, nil, http.StatusOK)
		if strings.Contains(response.Body.String(), cfg.LLM.APIKey) {
			t.Fatal("operator response included the provider credential")
		}
		return decodeSystem[struct{ Model modelState }](t, response).Model
	}
	if active := model(); active.Mode != "mock" || active.Name != "mock-provider" || !active.CredentialConfigured ||
		active.MaxOutputTokens != 768 || active.Pending != nil || !active.Editable {
		t.Fatalf("initial active settings are incorrect: %+v", active)
	}
	if err := config.SaveModelSelection(cfg.Home, config.ModelSelection{Mode: "real", Name: "queued-model"}); err != nil {
		t.Fatal(err)
	}
	s.cfg.ModelModeLocked = true
	if pending := model(); pending.ModeEditable || !pending.NameEditable || pending.Pending == nil ||
		pending.Pending.Mode != "mock" || pending.Pending.Name != "queued-model" || !pending.RestartRequired {
		t.Fatalf("mode lock changed the editable model name or exposed the overridden choice: %+v", pending)
	}
	s.cfg.ModelNameLocked = true
	if locked := model(); locked.Editable || locked.Pending != nil || locked.RestartRequired {
		t.Fatalf("settings claimed that an entirely overridden choice would be applied: %+v", locked)
	}
	fixture.call(t, http.MethodPut, route, []byte(`{"mode":42}`), http.StatusBadRequest)
	s.mu.Lock()
	response := fixture.call(t, http.MethodPut, route, []byte(`{"mode":"mock","name":"mock-provider"}`), http.StatusConflict)
	s.mu.Unlock()
	if !strings.Contains(response.Body.String(), "maintenance_busy") {
		t.Fatalf("model update bypassed the maintenance lock: %s", response.Body)
	}
	state := filepath.Join(cfg.Home, config.ModelSelectionFile)
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	fixture.call(t, http.MethodGet, route, nil, http.StatusInternalServerError)
	fixture.call(t, http.MethodPut, route, []byte(`{"mode":"mock"}`), http.StatusInternalServerError)
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	fixture.call(t, http.MethodPut, route, []byte(`{"mode":"mock"}`), http.StatusOK)
	stored, err := config.ReadModelSelection(cfg.Home)
	if err != nil || stored.Name != cfg.LLM.Model || model().Pending != nil {
		t.Fatalf("repair did not preserve the installed mock selector: %+v (%v)", stored, err)
	}
}
