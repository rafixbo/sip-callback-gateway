package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeApiBaseDefaultsToTrunkHost(t *testing.T) {
	cases := []struct{ host, apiBase, want string }{
		{"sip.provider.test", "", "https://sip.provider.test"},
		{"sip.provider.test", "https://panel.example.org", "https://sip.provider.test"},
		{"provider.test", "https://settings.other.test", "https://provider.test"},
		{"sip.provider.test", "https://portal.provider.test", "https://portal.provider.test"},
		{"sip.provider.test", "portal.provider.test/", "https://portal.provider.test"},
		{"sip.provider.test", "https://sip.provider.test", "https://sip.provider.test"},
		{"", "https://portal.provider.test", "https://portal.provider.test"},
	}
	for _, c := range cases {
		if got := normalizeApiBase(c.host, c.apiBase); got != c.want {
			t.Errorf("normalizeApiBase(%q,%q)=%q want %q", c.host, c.apiBase, got, c.want)
		}
	}
}

func TestSettingsProviderHostPersists(t *testing.T) {
	dir := t.TempDir()
	srv := &Server{cfg: Config{TrunksFile: filepath.Join(dir, "trunks.json")}}
	p := &panelServer{srv: srv}
	req := httptest.NewRequest("POST", "/api/settings", strings.NewReader(`{"provider_host":"sip.provider.test"}`))
	rec := httptest.NewRecorder()
	p.settings(rec, req)
	var resp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp["provider_host"] != "sip.provider.test" {
		t.Fatalf("settings response = %s err=%v", rec.Body.String(), err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil || !strings.Contains(string(data), "sip.provider.test") {
		t.Fatalf("settings.json = %s err=%v", data, err)
	}
	srv2 := &Server{cfg: Config{TrunksFile: filepath.Join(dir, "trunks.json")}}
	srv2.loadSettings()
	if srv2.providerHost() != "sip.provider.test" {
		t.Fatalf("reloaded provider host = %q", srv2.providerHost())
	}
}
