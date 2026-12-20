package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBalanceProxyAllowlist(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("auth not forwarded")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"balance":1}`))
	}))
	defer upstream.Close()
	h := balanceProxyHandler(upstream.URL)

	req := httptest.NewRequest("GET", "/api/clients/me", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "balance") {
		t.Fatalf("allowed path: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest("GET", "/api/admin/users", nil)
	rec = httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("blocked path: %d", rec.Code)
	}
}

func TestBalanceProxyEgressIP(t *testing.T) {
	egress := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("203.0.113.20"))
	}))
	defer egress.Close()
	h := balanceProxyHandlerWithEgress("https://provider.example.com", egress.URL)
	req := httptest.NewRequest("GET", "/egress-ip", nil)
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != 200 || rec.Body.String() != "203.0.113.20" {
		t.Fatalf("egress-ip: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest("POST", "/egress-ip", nil)
	rec = httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("egress-ip POST: %d", rec.Code)
	}
	req = httptest.NewRequest("GET", "/egress-ip/extra", nil)
	rec = httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("egress-ip extra path: %d", rec.Code)
	}
}

func TestBalanceProxyStreamsLargeBody(t *testing.T) {
	large := strings.Repeat("x", 1<<20)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			t.Errorf("gzip not offered: %q", r.Header.Get("Accept-Encoding"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"balance":1,"pad":"` + large + `"}`))
	}))
	defer upstream.Close()
	h := balanceProxyHandler(upstream.URL)
	req := httptest.NewRequest("GET", "/api/clients/me", nil)
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != 200 || rec.Body.Len() < 1<<20 {
		t.Fatalf("code=%d len=%d", rec.Code, rec.Body.Len())
	}
}

func TestProviderConfigEndpoint(t *testing.T) {
	h := balanceProxyHandler("https://old.example")
	req := httptest.NewRequest("POST", "/provider-config", strings.NewReader(`{"provider_host":"sip.provider.test","provider_api_base":"https://portal.provider.test"}`))
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != 200 || providerHost() != "sip.provider.test" || providerAPIBase() != "https://portal.provider.test" {
		t.Fatalf("provider config: %d host=%s base=%s", rec.Code, providerHost(), providerAPIBase())
	}
}
