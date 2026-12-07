package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
)

// commandRunner is the part of *proxy.Proxy the control endpoint needs.
type commandRunner interface{ RunCommand(line string) error }

// controlHandler serves POST /api/command {"line": ".miner probe"} for scripted testing against
// non-Realm targets, where the World Launcher is unavailable. Loopback callers only.
func controlHandler(p commandRunner) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/command", func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			http.Error(w, "loopback only", http.StatusForbidden)
			return
		}
		// Browsers always send Origin on cross-site POSTs and can only send JSON with a preflight,
		// so these two checks keep web pages from driving the client.
		if r.Header.Get("Origin") != "" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "send Content-Type: application/json with no Origin", http.StatusForbidden)
			return
		}
		var in struct{ Line string }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil || strings.TrimSpace(in.Line) == "" {
			http.Error(w, "body must be {\"line\": \"...\"}", http.StatusBadRequest)
			return
		}
		if err := p.RunCommand(in.Line); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		fmt.Fprintln(w, `{"ok":true}`)
	})
	return mux
}

// checkControlAddr only allows binding the control endpoint to 127.0.0.1.
func checkControlAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" {
		return fmt.Errorf("-control must be 127.0.0.1:<port>, got %q", addr)
	}
	return nil
}
