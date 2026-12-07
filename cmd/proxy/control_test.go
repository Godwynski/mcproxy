package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type recordRunner struct {
	lines []string
	err   error
}

func (r *recordRunner) RunCommand(line string) error { r.lines = append(r.lines, line); return r.err }

func TestControlRunsCommandFromLoopback(t *testing.T) {
	rr := &recordRunner{}
	req := httptest.NewRequest("POST", "/api/command", strings.NewReader(`{"line":".miner probe"}`))
	req.RemoteAddr = "127.0.0.1:5555"
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	controlHandler(rr).ServeHTTP(w, req)
	if w.Code != http.StatusOK || len(rr.lines) != 1 || rr.lines[0] != ".miner probe" {
		t.Fatalf("code %d lines %v body %s", w.Code, rr.lines, w.Body)
	}
}

func TestControlRejectsRemoteEmptyAndErrors(t *testing.T) {
	for _, tc := range []struct {
		remote, body string
		err          error
		want         int
	}{
		{"10.0.0.5:1", `{"line":".x"}`, nil, http.StatusForbidden},
		{"127.0.0.1:1", `{"line":"  "}`, nil, http.StatusBadRequest},
		{"127.0.0.1:1", `nope`, nil, http.StatusBadRequest},
		{"127.0.0.1:1", `{"line":".x"}`, errors.New("no session"), http.StatusConflict},
	} {
		rr := &recordRunner{err: tc.err}
		req := httptest.NewRequest("POST", "/api/command", strings.NewReader(tc.body))
		req.RemoteAddr = tc.remote
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		controlHandler(rr).ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("%+v: code %d, want %d", tc, w.Code, tc.want)
		}
	}
	if checkControlAddr("0.0.0.0:8788") == nil || checkControlAddr("127.0.0.1:8788") != nil {
		t.Fatal("checkControlAddr accepted a non-loopback bind or rejected loopback")
	}
}

// A web page can POST text/plain to localhost without a preflight; neither that nor any
// request carrying an Origin header may run a command.
func TestControlRejectsBrowserRequests(t *testing.T) {
	for name, set := range map[string]func(*http.Request){
		"text/plain":      func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
		"no content type": func(r *http.Request) {},
		"cross-site json": func(r *http.Request) {
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", "https://evil.example")
		},
	} {
		rr := &recordRunner{}
		req := httptest.NewRequest("POST", "/api/command", strings.NewReader(`{"line":".miner start"}`))
		req.RemoteAddr = "127.0.0.1:1"
		set(req)
		w := httptest.NewRecorder()
		controlHandler(rr).ServeHTTP(w, req)
		if w.Code != http.StatusForbidden || len(rr.lines) != 0 {
			t.Fatalf("%s: code %d ran %v", name, w.Code, rr.lines)
		}
	}
}
