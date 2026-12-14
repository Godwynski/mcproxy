package launcher

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/proxy"
)

// controlRuntime is a fixture proxy that records hack control calls.
type controlRuntime struct {
	fixtureRuntime
	calls []string
}

func (c *controlRuntime) HackSetEnabled(id string, on bool) error {
	if id == "missing" {
		return errors.New("unknown module \"missing\"")
	}
	if on {
		c.calls = append(c.calls, "on "+id)
	} else {
		c.calls = append(c.calls, "off "+id)
	}
	return nil
}

func (c *controlRuntime) HackSet(id, setting, value string) error {
	if setting == "nosuch" {
		return errors.New("no setting")
	}
	c.calls = append(c.calls, "set "+id+" "+setting+"="+value)
	return nil
}

func (c *controlRuntime) RunCommand(line string) error {
	if !strings.HasPrefix(line, ".") {
		return errors.New("commands start with a dot")
	}
	c.calls = append(c.calls, "cmd "+line)
	return nil
}

func postJSON(h http.Handler, path, origin, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787"+path, strings.NewReader(body))
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestLauncherTogglesAndTunesHacks(t *testing.T) {
	const local = "http://127.0.0.1:8787"
	rt := &controlRuntime{fixtureRuntime: fixtureRuntime{sessions: 1}}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	if w := postJSON(h, "/api/hack/toggle", local, `{"id":"killaura","on":true}`); w.Code != http.StatusOK {
		t.Fatalf("toggle on: %d %s", w.Code, w.Body.String())
	}
	if w := postJSON(h, "/api/hack/toggle", local, `{"id":"killaura","on":false}`); w.Code != http.StatusOK {
		t.Fatalf("toggle off: %d %s", w.Code, w.Body.String())
	}
	if w := postJSON(h, "/api/hack/set", local, `{"id":"fastmine","setting":"level","value":"6"}`); w.Code != http.StatusOK {
		t.Fatalf("set: %d %s", w.Code, w.Body.String())
	}
	if w := postJSON(h, "/api/command", local, `{"line":".xray storage"}`); w.Code != http.StatusOK {
		t.Fatalf("command: %d %s", w.Code, w.Body.String())
	}
	want := []string{"on killaura", "off killaura", "set fastmine level=6", "cmd .xray storage"}
	if strings.Join(rt.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", rt.calls, want)
	}

	for _, tt := range []struct {
		name, path, origin, body string
		code                     int
	}{
		{"foreign site cannot toggle", "/api/hack/toggle", "https://evil.example", `{"id":"killaura","on":true}`, 403},
		{"foreign site cannot set", "/api/hack/set", "https://evil.example", `{"id":"fastmine","setting":"level","value":"10"}`, 403},
		{"missing id", "/api/hack/toggle", local, `{"on":true}`, 400},
		{"missing setting", "/api/hack/set", local, `{"id":"fastmine","value":"3"}`, 400},
		{"unknown field", "/api/hack/toggle", local, `{"id":"x","on":true,"cmd":"rm"}`, 400},
		{"unknown module", "/api/hack/toggle", local, `{"id":"missing","on":true}`, 409},
		{"unknown setting", "/api/hack/set", local, `{"id":"fastmine","setting":"nosuch","value":"1"}`, 409},
		{"foreign site cannot run commands", "/api/command", "https://evil.example", `{"line":".panic"}`, 403},
		{"empty command", "/api/command", local, `{"line":"  "}`, 400},
		{"chat is not a command", "/api/command", local, `{"line":"hello everyone"}`, 409},
	} {
		before := len(rt.calls)
		if w := postJSON(h, tt.path, tt.origin, tt.body); w.Code != tt.code {
			t.Fatalf("%s: %d %s, want %d", tt.name, w.Code, w.Body.String(), tt.code)
		}
		if len(rt.calls) != before {
			t.Fatalf("%s: rejected request still reached the proxy: %v", tt.name, rt.calls)
		}
	}

	// The page ships the control panel and its script.
	for path, want := range map[string]string{"/": `id="panel"`, "/mods.js": "/api/hack/toggle"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787"+path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s: %d, missing %q", path, w.Code, want)
		}
	}

	// A launcher without a running proxy reports that instead of crashing.
	plain, _ := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, nil, nil)
	if w := postJSON(plain, "/api/hack/toggle", local, `{"id":"killaura","on":true}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no proxy: %d %s", w.Code, w.Body.String())
	}
}

func TestLauncherOfflineHackConfigAndInGameFlag(t *testing.T) {
	const local = "http://127.0.0.1:8787"
	p, err := proxy.Listen("127.0.0.1:0", proxy.Target{ID: "realm:1", Name: "Test Realm", IsRealm: true, RealmID: 1}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	p.SetHacksPath(filepath.Join(t.TempDir(), "hacks.json"))

	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, p, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// GET /api/modules offline reports in_game=false with saved On/Off hack states.
	rec := getReq(h, "/api/modules")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/modules: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		InGame bool               `json:"in_game"`
		Items  []proxy.ModuleInfo `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.InGame {
		t.Fatal("expected in_game=false while offline")
	}
	byID := map[string]proxy.ModuleInfo{}
	for _, it := range resp.Items {
		byID[it.ID] = it
	}
	if lg := byID["hack_lavaguard"]; lg.State != "Off" || lg.Transient {
		t.Fatalf("offline lavaguard = %+v, want State=Off Transient=false", lg)
	}
	if fc := byID["hack_freecam"]; fc.State != "Off" || !fc.Transient {
		t.Fatalf("offline freecam = %+v, want State=Off Transient=true", fc)
	}

	// Toggle, setting, preset save/load, and .panic all work offline over HTTP.
	if w := postJSON(h, "/api/hack/toggle", local, `{"id":"lavaguard","on":true}`); w.Code != http.StatusOK {
		t.Fatalf("offline toggle lavaguard: %d %s", w.Code, w.Body.String())
	}
	if w := postJSON(h, "/api/hack/set", local, `{"id":"autoleave","setting":"health","value":"10"}`); w.Code != http.StatusOK {
		t.Fatalf("offline set autoleave.health: %d %s", w.Code, w.Body.String())
	}
	if w := postJSON(h, "/api/presets", local, `{"action":"save","name":"escape"}`); w.Code != http.StatusOK {
		t.Fatalf("offline preset save: %d %s", w.Code, w.Body.String())
	}
	if w := postJSON(h, "/api/command", local, `{"line":".panic"}`); w.Code != http.StatusOK {
		t.Fatalf("offline .panic: %d %s", w.Code, w.Body.String())
	}
	if w := postJSON(h, "/api/presets", local, `{"action":"load","name":"escape"}`); w.Code != http.StatusOK {
		t.Fatalf("offline preset load: %d %s", w.Code, w.Body.String())
	}

	// Confirm persisted changes show up in GET /api/modules.
	rec = getReq(h, "/api/modules")
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	byID = map[string]proxy.ModuleInfo{}
	for _, it := range resp.Items {
		byID[it.ID] = it
	}
	if lg := byID["hack_lavaguard"]; lg.State != "On" {
		t.Fatalf("after preset load lavaguard = %+v, want On", lg)
	}
	if al := byID["hack_autoleave"]; al.Settings["health"] != "10" {
		t.Fatalf("after preset load autoleave = %+v, want health=10", al)
	}

	// Transient toggle and non-panic live commands are rejected offline; foreign origins stay forbidden.
	if w := postJSON(h, "/api/hack/toggle", local, `{"id":"freecam","on":true}`); w.Code != http.StatusConflict {
		t.Fatalf("offline toggle freecam = %d %s, want 409", w.Code, w.Body.String())
	}
	if w := postJSON(h, "/api/command", local, `{"line":".xray outline"}`); w.Code != http.StatusConflict {
		t.Fatalf("offline .xray = %d %s, want 409", w.Code, w.Body.String())
	}
	if w := postJSON(h, "/api/hack/toggle", "https://evil.example", `{"id":"lavaguard","on":false}`); w.Code != http.StatusForbidden {
		t.Fatalf("foreign origin offline toggle = %d, want 403", w.Code)
	}
}
