package main

import (
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// SIP engine (Go, tiny binary for low-space routers).
// Config from env: PANEL_URL + ENGINE_TOKEN (panel sync via wget),
// or SIP_HOST/SIP_USER/SIP_PASS + config/trunks.json + config/users.json.
func mustExe() string { exe, _ := os.Executable(); return exe }

func main() {
	// Log timestamps are UTC; the panel converts them to browser-local time.
	log.SetFlags(log.LstdFlags | log.LUTC)
	installLogCapture(filepath.Join(filepath.Dir(mustExe()), "engine.log"))
	exe, _ := os.Executable()
	base := filepath.Dir(exe)
	if wd, err := os.Getwd(); err == nil {
		if _, err := os.Stat(filepath.Join(wd, "sounds")); err == nil {
			base = wd
		}
	}
	cfg := Config{
		SipHost:       os.Getenv("SIP_HOST"),
		SipUser:       os.Getenv("SIP_USER"),
		SipPass:       os.Getenv("SIP_PASS"),
		PanelURL:      os.Getenv("PANEL_URL"),
		EngineToken:   os.Getenv("ENGINE_TOKEN"),
		PanelLocal:    os.Getenv("PANEL_LOCAL") == "1",
		AdminPassword: os.Getenv("ADMIN_PASSWORD"),
		GwPublicIP:    os.Getenv("GW_PUBLIC_IP"),
		GwPublicIP6:   os.Getenv("GW_PUBLIC_IP6"),
		SoundsDir:     filepath.Join(base, "sounds"),
		UsersFile:     filepath.Join(base, "config", "users.json"),
		TrunksFile:    filepath.Join(base, "config", "trunks.json"),
	}
	if v := os.Getenv("SIP_PORT"); v != "" {
		cfg.SipPort, _ = strconv.Atoi(v)
	}
	if v := os.Getenv("LOCAL_PORT"); v != "" {
		cfg.LocalPort, _ = strconv.Atoi(v)
	}
	if v := os.Getenv("SIP_USER_AGENT"); v != "" {
		cfg.UserAgent = v
	}
	if v := os.Getenv("RTP_MAX"); v != "" {
		cfg.RtpMax, _ = strconv.Atoi(v)
	}
	if v := os.Getenv("GW_SIP_PORT"); v != "" {
		cfg.GwSipPort, _ = strconv.Atoi(v)
	}
	if v := os.Getenv("GW_RTP_PORT"); v != "" {
		cfg.GwRtpPort, _ = strconv.Atoi(v)
	}
	cfg.TrunkProxy = os.Getenv("TRUNK_PROXY")
	cfg.SharedRTP = os.Getenv("SHARED_RTP") == "1"
	cfg.PanelUnix = os.Getenv("PANEL_UNIX")
	cfg.TrunkMediaProxy = os.Getenv("TRUNK_MEDIA_PROXY")
	if v := os.Getenv("PANEL_PORT"); v != "" {
		cfg.PanelPort, _ = strconv.Atoi(v)
	}
	if v := os.Getenv("RTP_PORTS"); v != "" {
		for _, p := range strings.Split(v, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && n > 0 {
				cfg.RtpPorts = append(cfg.RtpPorts, n)
			}
		}
	}
	if v := os.Getenv("ALLOWED_NUMBERS"); v != "" {
		cfg.Allowed = map[string]bool{}
		for _, n := range strings.Split(v, ",") {
			cfg.Allowed[strings.TrimSpace(n)] = true
		}
	}
	srv := NewServer(cfg)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-sig
		srv.Stop()
	}()
	if err := srv.ServeForever(); err != nil {
		log.Fatalf("engine failed: %v", err)
	}
}
