package launcher

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"mcproxy/internal/keybind"
)

type bindFixtureRuntime struct {
	fixtureRuntime
	store *keybind.Store
}

func (r *bindFixtureRuntime) Keybinds() (keybind.Binds, bool, error) {
	return r.store.Snapshot(), true, nil
}
func (r *bindFixtureRuntime) BindKey(action, key string) (string, error) {
	return r.store.Bind(action, key)
}
func (r *bindFixtureRuntime) UnbindKey(key string) error  { return r.store.Unbind(key) }
func (r *bindFixtureRuntime) SetSneakBind(a string) error { return r.store.SetSneakDoubleTap(a) }

type bindsBody struct {
	Keys      map[string]string `json:"keys"`
	Sneak     string            `json:"sneak_double_tap"`
	Supported bool              `json:"supported"`
	Error     string            `json:"error"`
}

func readBinds(t *testing.T, w *httptest.ResponseRecorder) bindsBody {
	t.Helper()
	var b bindsBody
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatalf("bad JSON %q: %v", w.Body.String(), err)
	}
	return b
}

func TestLauncherBindsAPI(t *testing.T) {
	const local = "http://127.0.0.1:8787"
	store, _ := keybind.Open("")
	rt := &bindFixtureRuntime{fixtureRuntime: fixtureRuntime{sessions: 1}, store: store}
	h, err := NewWithRuntime("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt)
	if err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, local+"/api/binds", nil))
	if b := readBinds(t, w); w.Code != http.StatusOK || b.Keys["F12"] != ".panic" || b.Sneak != "autowalk" || !b.Supported {
		t.Fatalf("GET defaults: %d %+v", w.Code, b)
	}

	w = postJSON(h, "/api/binds", local, `{"action":"killaura","key":"alt+k"}`)
	if b := readBinds(t, w); w.Code != http.StatusOK || b.Keys["Alt+K"] != "killaura" || b.Keys["F6"] != "" {
		t.Fatalf("bind: %d %+v", w.Code, b)
	}
	w = postJSON(h, "/api/binds", local, `{"action":"killaura","key":"ctrl"}`)
	if b := readBinds(t, w); w.Code != http.StatusBadRequest || b.Error == "" {
		t.Fatalf("bad key: %d %+v", w.Code, b)
	}
	w = postJSON(h, "/api/binds", local, `{"unbind":"F12"}`)
	if b := readBinds(t, w); w.Code != http.StatusOK || b.Keys["F12"] != "" {
		t.Fatalf("unbind: %d %+v", w.Code, b)
	}
	w = postJSON(h, "/api/binds", local, `{"sneak":""}`)
	if b := readBinds(t, w); w.Code != http.StatusOK || b.Sneak != "" {
		t.Fatalf("sneak off: %d %+v", w.Code, b)
	}
	w = postJSON(h, "/api/binds", local, `{"action":"autowalk","key":""}`)
	if b := readBinds(t, w); w.Code != http.StatusOK || b.Keys["F9"] != "" {
		t.Fatalf("clear action: %d %+v", w.Code, b)
	}
	if w := postJSON(h, "/api/binds", local, `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("empty request: %d", w.Code)
	}
	// Cross-site writes are refused.
	if w := postJSON(h, "/api/binds", "http://evil.example", `{"action":"fly","key":"F1"}`); w.Code != http.StatusForbidden {
		t.Fatalf("foreign origin: %d", w.Code)
	}
	if store.KeyFor("fly") != "" {
		t.Fatal("foreign origin changed binds")
	}
}

func TestLauncherBindsNeedProxy(t *testing.T) {
	h, err := NewWithRuntime("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, &fixtureRuntime{})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/binds", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET without bind support: %d", w.Code)
	}
}
