package launcher

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"mcproxy/internal/config"
	"mcproxy/internal/hack"
)

type presetFixtureRuntime struct {
	fixtureRuntime
	presets  map[string]bool
	targets  []config.TargetConfig
	active   string
	warnings []string
	offline  bool
}

func (r *presetFixtureRuntime) ListPresets() ([]string, error) {
	out := make([]string, 0, len(r.presets))
	for k := range r.presets {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

func (r *presetFixtureRuntime) SavePreset(name string) error {
	if r.offline {
		return errors.New("join the game through the proxy first")
	}
	r.presets[name] = true
	return nil
}

func (r *presetFixtureRuntime) LoadPreset(name string) ([]string, error) {
	if r.offline {
		return nil, errors.New("join the game through the proxy first")
	}
	if !r.presets[name] {
		return nil, hack.ErrPresetNotFound
	}
	return r.warnings, nil
}

func (r *presetFixtureRuntime) DeletePreset(name string) error {
	if !r.presets[name] {
		return hack.ErrPresetNotFound
	}
	delete(r.presets, name)
	return nil
}

func (r *presetFixtureRuntime) ConfiguredTargets() ([]config.TargetConfig, string) {
	return r.targets, r.active
}

func (r *presetFixtureRuntime) CurrentWorld() (string, string) { return "realm:7", "Realm Home" }

func TestLauncherPresetsAndTargetsAPI(t *testing.T) {
	const local = "http://127.0.0.1:8787"
	rt := &presetFixtureRuntime{
		fixtureRuntime: fixtureRuntime{sessions: 1},
		presets:        map[string]bool{"mining": true},
		warnings:       []string{`unknown module "old"`},
		targets: []config.TargetConfig{
			{Name: "main", RemoteAddr: "play.example.net:19132", Default: true},
			{Name: "realm", Realm: "Example Realm"},
		},
		active: "main",
	}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// GET /api/presets
	req := httptest.NewRequest(http.MethodGet, local+"/api/presets", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"mining"`) {
		t.Fatalf("GET /api/presets: %d %s", w.Code, w.Body.String())
	}

	// POST /api/presets save
	if w := postJSON(h, "/api/presets", local, `{"action":"save","name":"night"}`); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}

	// POST /api/presets load (returns warnings)
	w = postJSON(h, "/api/presets", local, `{"action":"load","name":"night"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "unknown module") {
		t.Fatalf("load: %d %s", w.Code, w.Body.String())
	}

	// POST /api/presets delete
	if w := postJSON(h, "/api/presets", local, `{"action":"delete","name":"night"}`); w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}

	// Error & security cases
	for _, tc := range []struct {
		name, origin, body string
		wantCode           int
	}{
		{"foreign origin", "https://evil.example", `{"action":"save","name":"x"}`, 403},
		{"bad action", local, `{"action":"export","name":"x"}`, 400},
		{"bad preset name", local, `{"action":"save","name":"../bad"}`, 400},
		{"unknown field", local, `{"action":"save","name":"ok","extra":1}`, 400},
		{"load missing", local, `{"action":"load","name":"missing"}`, 404},
		{"delete missing", local, `{"action":"delete","name":"missing"}`, 404},
	} {
		if w := postJSON(h, "/api/presets", tc.origin, tc.body); w.Code != tc.wantCode {
			t.Fatalf("%s: got %d %s, want %d", tc.name, w.Code, w.Body.String(), tc.wantCode)
		}
	}

	// Offline session returns 409 on save/load.
	rt.offline = true
	if w := postJSON(h, "/api/presets", local, `{"action":"save","name":"x"}`); w.Code != http.StatusConflict {
		t.Fatalf("offline save: got %d, want 409", w.Code)
	}

	// GET /api/targets
	req = httptest.NewRequest(http.MethodGet, local+"/api/targets", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var tgtResp struct {
		Active  string                `json:"active"`
		Items   []config.TargetConfig `json:"items"`
		Current struct{ ID, Name string }
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &tgtResp) != nil || tgtResp.Active != "main" || len(tgtResp.Items) != 2 ||
		tgtResp.Current.ID != "realm:7" || tgtResp.Current.Name != "Realm Home" {
		t.Fatalf("GET /api/targets: %d %s", w.Code, w.Body.String())
	}

	// Without preset runtime: GET/POST /api/presets -> 503, GET /api/targets -> 200 empty.
	plain, _ := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, nil, nil)
	req = httptest.NewRequest(http.MethodGet, local+"/api/presets", nil)
	w = httptest.NewRecorder()
	plain.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("plain GET /api/presets = %d, want 503", w.Code)
	}
	if w := postJSON(plain, "/api/presets", local, `{"action":"save","name":"ok"}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("plain POST /api/presets = %d, want 503", w.Code)
	}
	req = httptest.NewRequest(http.MethodGet, local+"/api/targets", nil)
	w = httptest.NewRecorder()
	plain.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatalf("plain GET /api/targets = %d %s", w.Code, w.Body.String())
	}

	// Runtime without presetSummarizer omits details.
	if w := getReq(h, "/api/presets"); strings.Contains(w.Body.String(), `"details"`) {
		t.Fatalf("unexpected details without presetSummarizer: %s", w.Body.String())
	}

	// Runtime with presetSummarizer returns details array alongside items.
	sumRT := &presetSummaryRuntime{
		presetFixtureRuntime: rt,
		details: []hack.PresetSummary{
			{Name: "mining", Enabled: []string{"fastmine", "xray"}},
		},
	}
	hs, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, sumRT, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	sw := getReq(hs, "/api/presets")
	var detailResp struct {
		Items   []string             `json:"items"`
		Details []hack.PresetSummary `json:"details"`
	}
	if sw.Code != http.StatusOK || json.Unmarshal(sw.Body.Bytes(), &detailResp) != nil ||
		len(detailResp.Items) != 1 || len(detailResp.Details) != 1 ||
		detailResp.Details[0].Name != "mining" || len(detailResp.Details[0].Enabled) != 2 {
		t.Fatalf("GET /api/presets with summarizer = %d %s", sw.Code, sw.Body.String())
	}
}

type presetSummaryRuntime struct {
	*presetFixtureRuntime
	details    []hack.PresetSummary
	detailsErr error
}

func (r *presetSummaryRuntime) PresetSummaries() ([]hack.PresetSummary, error) {
	return r.details, r.detailsErr
}

func TestPresetListStillWorksWhenPreviewIsUnavailable(t *testing.T) {
	rt := &presetSummaryRuntime{
		presetFixtureRuntime: &presetFixtureRuntime{presets: map[string]bool{"Mining": true}},
		detailsErr:           errors.New("details unavailable"),
	}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/presets", nil))
	var got struct {
		Items   []string
		Details []hack.PresetSummary
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Items) != 1 || got.Items[0] != "Mining" || got.Details != nil {
		t.Fatalf("legacy preset listing unavailable: %d %s", w.Code, w.Body.String())
	}
}

type configSettingsRuntime struct {
	*presetFixtureRuntime
	aliases     map[string]string
	autoPresets map[string]string
}

func (r *configSettingsRuntime) Aliases() map[string]string     { return r.aliases }
func (r *configSettingsRuntime) AutoPresets() map[string]string { return r.autoPresets }
func (r *configSettingsRuntime) UpdateConfigSettings(aliases, autoPresets map[string]string) error {
	if err := config.SaveSettings("", aliases, autoPresets); err != nil {
		return err
	}
	if aliases != nil {
		r.aliases = aliases
	}
	if autoPresets != nil {
		r.autoPresets = autoPresets
	}
	return nil
}

func TestConfigSettingsAPIValidatesAndUpdates(t *testing.T) {
	rt := &configSettingsRuntime{
		presetFixtureRuntime: &presetFixtureRuntime{},
		aliases:              map[string]string{"x": ".xray"},
		autoPresets:          map[string]string{"realm:1": "mining"},
	}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := getReq(h, "/api/config/settings")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"x":".xray"`) || !strings.Contains(w.Body.String(), `"realm:1":"mining"`) {
		t.Fatalf("GET /api/config/settings = %d %s", w.Code, w.Body.String())
	}
	bad := postJSON(h, "/api/config/settings", "http://127.0.0.1:8787", `{"aliases":{"x":"nodot"}}`)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid alias, got %d %s", bad.Code, bad.Body.String())
	}
	// One bad value must not save the good half.
	half := postJSON(h, "/api/config/settings", "http://127.0.0.1:8787", `{"aliases":{"d":".daylight"},"auto_presets":{"realm 2":"nether"}}`)
	if half.Code != http.StatusBadRequest || rt.aliases["d"] != "" || !strings.Contains(half.Body.String(), "Not saved") {
		t.Fatalf("half-valid settings = %d %s aliases=%v", half.Code, half.Body.String(), rt.aliases)
	}
	ok := postJSON(h, "/api/config/settings", "http://127.0.0.1:8787", `{"aliases":{".d":".daylight"},"auto_presets":{"realm:2":"nether"}}`)
	if ok.Code != http.StatusOK || rt.aliases["d"] != ".daylight" || rt.autoPresets["realm:2"] != "nether" {
		t.Fatalf("POST /api/config/settings = %d %s aliases=%v auto=%v", ok.Code, ok.Body.String(), rt.aliases, rt.autoPresets)
	}
}
