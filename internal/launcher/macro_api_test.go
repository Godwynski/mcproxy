package launcher

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/macro"
)

type macroTestRuntime struct {
	fixtureRuntime
	path    string
	engine  *macro.Engine
	reloads int
}

func (m *macroTestRuntime) MacrosFilePath() string      { return m.path }
func (m *macroTestRuntime) MacroStatus() []macro.Status { return m.engine.Status() }
func (m *macroTestRuntime) MacroRun(name string) error  { return m.engine.Start(name) }
func (m *macroTestRuntime) MacroStop(name string) error { return m.engine.Stop(name) }
func (m *macroTestRuntime) MacroReload() error {
	m.reloads++
	f, err := macro.LoadFile(m.path)
	if err != nil {
		return err
	}
	m.engine.Load(f)
	return nil
}

func TestMacroAPIWorkflowAndValidation(t *testing.T) {
	const addr = "127.0.0.1:8787"
	const origin = "http://" + addr

	dir := t.TempDir()
	path := filepath.Join(dir, "macros.json")
	rt := &macroTestRuntime{
		fixtureRuntime: fixtureRuntime{sessions: 1},
		path:           path,
		engine:         macro.NewEngine(nil),
	}

	h, err := New(addr, 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// GET before file exists returns empty list.
	req := httptest.NewRequest(http.MethodGet, origin+"/api/macros", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/macros (empty): %d %s", w.Code, w.Body.String())
	}

	// PUT invalid JSON is rejected with 400 and does not create file.
	putReq := func(orig, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPut, origin+"/api/macros/file", strings.NewReader(body))
		r.Header.Set("Origin", orig)
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	if rec := putReq("https://evil.example", `{"macros":[]}`); rec.Code != http.StatusForbidden {
		t.Fatalf("foreign PUT: %d, want 403", rec.Code)
	}
	if rec := putReq(origin, `{"macros":[{"name":"bad","steps":[{"type":"cmd","cmd":"nodot"}]}]}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "must start with '.'") {
		t.Fatalf("invalid PUT: %d %s", rec.Code, rec.Body.String())
	}
	for _, emptyWrapped := range []string{`{"raw":""}`, `{"raw":"   \n\t  "}`} {
		if rec := putReq(origin, emptyWrapped); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "empty") {
			t.Fatalf("whitespace wrapped PUT %s: got %d %s, want 400 empty", emptyWrapped, rec.Code, rec.Body.String())
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("invalid PUT should not have created file")
	}

	// Wrapped valid {"raw": "..."} unwraps and saves.
	if rec := putReq(origin, `{"raw":"{\"macros\":[]}"}`); rec.Code != http.StatusOK {
		t.Fatalf("wrapped valid PUT: %d %s", rec.Code, rec.Body.String())
	}
	if rt.reloads != 1 {
		t.Fatalf("reloads after wrapped PUT = %d, want 1", rt.reloads)
	}

	// PUT valid macros.json saves atomically and reloads engine.
	valid := `{"macros":[{"name":"fish","description":"AFK fish","steps":[{"type":"wait","ms":500}]}]}`
	if rec := putReq(origin, valid); rec.Code != http.StatusOK {
		t.Fatalf("valid PUT: %d %s", rec.Code, rec.Body.String())
	}
	if rt.reloads != 2 {
		t.Fatalf("reloads = %d, want 2", rt.reloads)
	}

	// POST run -> GET shows running=true -> POST stop -> GET shows running=false.
	if rec := postJSON(h, "/api/macros", origin, `{"action":"run","name":"fish"}`); rec.Code != http.StatusOK {
		t.Fatalf("POST run: %d %s", rec.Code, rec.Body.String())
	}
	// Duplicate run rejected with 409.
	if rec := postJSON(h, "/api/macros", origin, `{"action":"run","name":"fish"}`); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate run: %d, want 409", rec.Code)
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, origin+"/api/macros", nil))
	var snap struct {
		Connected bool           `json:"connected"`
		Macros    []macro.Status `json:"macros"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if !snap.Connected || len(snap.Macros) != 1 || !snap.Macros[0].Running {
		t.Fatalf("GET after run = %+v", snap)
	}

	if rec := postJSON(h, "/api/macros", origin, `{"action":"stop","name":"fish"}`); rec.Code != http.StatusOK {
		t.Fatalf("POST stop: %d %s", rec.Code, rec.Body.String())
	}
	if rec := postJSON(h, "/api/macros", origin, `{"action":"reload"}`); rec.Code != http.StatusOK {
		t.Fatalf("POST reload: %d %s", rec.Code, rec.Body.String())
	}
	if rec := postJSON(h, "/api/macros", origin, `{"action":"bogus"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad action: %d, want 400", rec.Code)
	}
	if rec := postJSON(h, "/api/macros", "https://evil.example", `{"action":"run","name":"fish"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("foreign POST: %d, want 403", rec.Code)
	}

	// The legacy /macros.html URL serves the shell with the macros editor; jobs.js drives it.
	for p, want := range map[string]string{
		"/macros.html": `id="macros-editor"`,
		"/jobs.js":     "/api/macros/file",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, origin+p, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("GET %s: %d, missing %q", p, rec.Code, want)
		}
	}

	// Fallback when runtime only implements hackController (e.g. proxy.Proxy): POST dispatches .macro commands.
	hc := &controlRuntime{fixtureRuntime: fixtureRuntime{sessions: 1}}
	hFallback, err := New(addr, 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, hc, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rec := postJSON(hFallback, "/api/macros", origin, `{"action":"run","name":"fish"}`); rec.Code != http.StatusOK {
		t.Fatalf("fallback POST run: %d %s", rec.Code, rec.Body.String())
	}
	if len(hc.calls) != 1 || hc.calls[0] != "cmd .macro run fish" {
		t.Fatalf("fallback calls = %v", hc.calls)
	}

	// Fallback when no runtime is attached: POST /api/macros returns 503.
	plain, _ := New(addr, 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, nil, nil)
	if rec := postJSON(plain, "/api/macros", origin, `{"action":"reload"}`); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no proxy POST: %d, want 503", rec.Code)
	}
}
