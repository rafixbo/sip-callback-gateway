package main

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// In-memory log ring: panel Logs must work even when the engine was
// started hidden (Windows installer) with stdout discarded and no
// engine.log file written by a shell redirect.
var panelLogRing = &logRing{max: 500}

type logRing struct {
	mu    sync.Mutex
	lines []string
	max   int
}

func (r *logRing) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if line == "" {
			continue
		}
		r.lines = append(r.lines, line)
		if len(r.lines) > r.max {
			r.lines = r.lines[len(r.lines)-r.max:]
		}
	}
	return len(b), nil
}

func (r *logRing) Lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.lines...)
}

var logCaptureOnce sync.Once

func installLogCapture(logPath string) {
	logCaptureOnce.Do(func() {
		writers := []io.Writer{os.Stderr, panelLogRing}
		if logPath != "" {
			os.MkdirAll(filepath.Dir(logPath), 0755)
			if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
				writers = append(writers, f)
			}
		}
		log.SetOutput(io.MultiWriter(writers...))
	})
}
