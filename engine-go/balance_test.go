package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseBalanceAndToken(t *testing.T) {
	b, err := parseBalance([]byte(`{"id":1,"balance":123.45}`))
	if err != nil || b != 123.45 {
		t.Fatalf("balance %v %v", b, err)
	}
	if _, err := parseBalance([]byte(`{"id":1}`)); err == nil {
		t.Fatal("missing balance must error")
	}
	tok, err := parseToken([]byte(`{"token":"abc"}`))
	if err != nil || tok != "abc" {
		t.Fatalf("token %q %v", tok, err)
	}
}

func TestFetchProviderBalanceViaProxy(t *testing.T) {
	var sawHost, sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawHost = r.Host
		switch r.URL.Path {
		case "/api/login":
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			if body["username"] != "0964" || body["password"] != "secret" {
				t.Errorf("login body wrong")
			}
			w.Write([]byte(`{"token":"tok123"}`))
		case "/api/clients/me":
			sawAuth = r.Header.Get("Authorization")
			w.Write([]byte(`{"balance":42.5}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	b, err := fetchProviderBalance(srv.URL, "0964", "secret")
	if err != nil || b != 42.5 {
		t.Fatalf("fetch %v %v", b, err)
	}
	if sawHost != "balance.local" {
		t.Fatalf("host %q, want balance.local (router proxy routing)", sawHost)
	}
	if sawAuth != "Bearer tok123" {
		t.Fatalf("auth header wrong")
	}
}

func TestBalanceSpeechAndTones(t *testing.T) {
	if got := balanceSpeechText(0.01); got != "0.01" {
		t.Fatalf("got %s", got)
	}
	if got := balanceSpeechText(123.456); got != "123.46" {
		t.Fatalf("got %s", got)
	}
	frames := digitToneFrames("12.5")
	if len(frames) == 0 {
		t.Fatal("no tone frames")
	}
	for _, f := range frames {
		if len(f) != 160 {
			t.Fatalf("frame len %d", len(f))
		}
	}
}

func TestIvrCodesAndInfo(t *testing.T) {
	if !isIvrCode("000", "000") || !isIvrCode("001", "000") ||
		!isIvrCode("002", "000") || !isIvrCode("003", "000") || isIvrCode("004", "000") {
		t.Fatal("ivr code routing wrong")
	}
	s := &Server{prompts: map[string][][]byte{}}
	sp, err := s.ivrInfo("001", "alice", GwUser{MaxMinutes: 10, UsedSeconds: 90}, nil)
	if err != nil || sp.amount != 8.5 {
		t.Fatalf("001: %+v %v", sp, err)
	}
	sp, _ = s.ivrInfo("001", "alice", GwUser{}, nil)
	if !sp.unlimited {
		t.Fatalf("001 unlimited: %+v", sp)
	}
	trunk := &Trunk{User: "09649000001", Enabled: true, Registered: true}
	sp, err = s.ivrInfo("002", "alice", GwUser{}, trunk)
	if err != nil || sp.digits != "09649000001.1" {
		t.Fatalf("002: %+v %v", sp, err)
	}
	s.cdr = []map[string]interface{}{
		{"user": "alice", "dest": "000", "duration_sec": int64(59)},
		{"user": "alice", "dest": "+8801700000001", "duration_sec": int64(75)},
	}
	sp, err = s.ivrInfo("003", "alice", GwUser{}, nil)
	if err != nil || sp.amount != 75 {
		t.Fatalf("003 must skip IVR entries: %+v %v", sp, err)
	}
}

func TestPickBalanceTrunk(t *testing.T) {
	s := &Server{trunks: []*Trunk{
		{User: "111", Enabled: true},
		{User: "222", Enabled: true, ApiUser: "u", ApiPass: "p"},
	}}
	if got := s.pickBalanceTrunk(GwUser{}); got == nil || got.User != "222" {
		t.Fatalf("shared pick %+v", got)
	}
	if got := s.pickBalanceTrunk(GwUser{AssignedTrunk: "111"}); got != nil {
		t.Fatalf("assigned without creds must be nil, got %+v", got)
	}
	if got := s.pickBalanceTrunk(GwUser{AssignedTrunk: "111", AllowFallback: true}); got == nil || got.User != "222" {
		t.Fatalf("fallback pick %+v", got)
	}
	if strings.Contains(balanceSpeechText(-1.5), " ") {
		t.Fatal("speech text format")
	}
}

func TestFetchBalanceTokenCacheAndRetry(t *testing.T) {
	logins, mes := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/login":
			logins++
			w.Write([]byte(`{"token":"tok-cache"}`))
		case "/api/clients/me":
			mes++
			if mes == 1 {
				w.WriteHeader(500) // first attempt fails, retry must succeed
				return
			}
			w.Write([]byte(`{"balance":7.25}`))
		}
	}))
	defer srv.Close()
	b, err := fetchProviderBalance(srv.URL, "cache-user", "secret")
	if err != nil || b != 7.25 {
		t.Fatalf("retry fetch %v %v", b, err)
	}
	if _, err := fetchProviderBalance(srv.URL, "cache-user", "secret"); err != nil {
		t.Fatal(err)
	}
	if logins != 1 {
		t.Fatalf("logins %d, want 1 (token cached)", logins)
	}
}

func TestParseBalanceStreamStopsEarly(t *testing.T) {
	// Huge CDR tail after balance must not be needed.
	body := `{"id":1,"balance":42.5,"cdr":[` + strings.Repeat(`{"x":1},`, 10000) + `{}]}`
	bal, err := parseBalanceStream(strings.NewReader(body))
	if err != nil || bal != 42.5 {
		t.Fatalf("bal=%v err=%v", bal, err)
	}
}

func TestBalanceCacheFresh(t *testing.T) {
	storeBalanceCache("cache-test-user", 7.25)
	bal, ok := cachedBalanceFresh("cache-test-user")
	if !ok || bal != 7.25 {
		t.Fatalf("bal=%v ok=%v", bal, ok)
	}
	if _, ok := cachedBalanceFresh("no-such-user"); ok {
		t.Fatal("unexpected cache hit")
	}
	// Cached fetch must not hit the network at all.
	bal, err := fetchProviderBalance("http://127.0.0.1:1", "cache-test-user", "x")
	if err != nil || bal != 7.25 {
		t.Fatalf("cached fetch bal=%v err=%v", bal, err)
	}
}
