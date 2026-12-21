package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"mcproxy/internal/proxy"

	"github.com/sandertv/gophertunnel/minecraft/realms"
)

type fixtureRealms struct {
	id int
}

func (r *fixtureRealms) ActiveID() int { return r.id }
func (r *fixtureRealms) List(context.Context) ([]realms.Realm, error) {
	return []realms.Realm{
		{ID: 1, Name: "Example", State: "OPEN", OwnerUUID: "private-owner-id"},
		{ID: 2, Name: "Private test", State: "OPEN"},
		{ID: 3, Name: "Closed realm", State: "CLOSED"},
	}, nil
}
func (r *fixtureRealms) Select(_ context.Context, id int) (realms.Realm, error) {
	if id == 3 {
		return realms.Realm{}, proxy.ErrRealmClosed
	}
	if id != 2 {
		return realms.Realm{}, proxy.ErrRealmNotFound
	}
	r.id = id
	return realms.Realm{ID: id, Name: "Private test"}, nil
}

type fixtureDevice struct {
	link   string
	port   int
	err    error
	health *BridgeHealth
}

func (d *fixtureDevice) PrepareRealm(_ context.Context, port int) error {
	d.port = port
	return d.err
}
func (d *fixtureDevice) Open(_ context.Context, link string) error {
	d.link = link
	return d.err
}
func (d *fixtureDevice) Worlds(context.Context) ([]World, error) {
	return []World{{ID: "A+b/=", Name: "My local save"}}, d.err
}
func (d *fixtureDevice) Health(_ context.Context, _ int) BridgeHealth {
	if d.health != nil {
		return *d.health
	}
	if d.err != nil {
		return BridgeHealth{Status: "offline", Detail: d.err.Error()}
	}
	return BridgeHealth{ADBConnected: true, TCPReverse: true, UDPRelay: true, Status: "healthy", Detail: "ready"}
}

type fixtureRuntime struct {
	sessions int
	modules  []proxy.ModuleInfo
}

func (f *fixtureRuntime) ActiveSessions() int { return f.sessions }
func (f *fixtureRuntime) ActiveModuleCatalog() []proxy.ModuleInfo {
	return f.modules
}

func TestLauncherShowsRealmsAndLocalWorlds(t *testing.T) {
	h, _ := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, nil, nil)
	for _, tt := range []struct{ path, want string }{
		{"/", `<title>mcproxy</title>`},
		{"/api/realms", `"active_id":1`},
		{"/api/worlds", "My local save"},
		{"/api/status", `"menu_command":".mods"`},
		{"/api/modules", `"id":"xray"`},
	} {
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787"+tt.path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), tt.want) || strings.Contains(w.Body.String(), "private-owner-id") {
			t.Fatalf("%s returned %d %s", tt.path, w.Code, w.Body.String())
		}
	}
}

func TestLauncherModuleSearchAndStatusDiagnostics(t *testing.T) {
	rt := &fixtureRuntime{
		sessions: 1,
		modules: []proxy.ModuleInfo{
			{ID: "xray", Name: "X-ray", Category: "Render", State: "On (Overworld)", Available: true, ProxyControlled: true, Command: ".xray"},
			{ID: "addon_nofall", Name: "NoFall (Survival Add-on)", Category: "Realm Add-on", State: "Pack controlled", Available: false, ProxyControlled: false, Command: "/example:menu"},
		},
	}
	d := &fixtureDevice{health: &BridgeHealth{ADBConnected: true, TCPReverse: true, UDPRelay: false, Status: "degraded", Detail: "UDP relay missing"}}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, d, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Search by query returns matching module only.
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/modules?q=nofall", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var modResp struct {
		TargetID string             `json:"target_id"`
		Items    []proxy.ModuleInfo `json:"items"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &modResp) != nil || len(modResp.Items) != 1 || modResp.Items[0].ID != "addon_nofall" {
		t.Fatalf("module search failed: %d %s", w.Code, w.Body.String())
	}
	if modResp.TargetID != "realm:1" {
		t.Fatalf("expected target_id realm:1, got %q", modResp.TargetID)
	}

	// Bridge recovery refuses to interrupt an active gameplay session (409 Conflict).
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/bridge/recover", strings.NewReader(`{}`))
	req.Header.Set("Origin", "http://127.0.0.1:8787")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusConflict || d.port != 0 {
		t.Fatalf("bridge recover should refuse during active session: %d %s", w.Code, w.Body.String())
	}

	// Once player disconnects, bridge recovery succeeds!
	rt.sessions = 0
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/bridge/recover", strings.NewReader(`{}`))
	req.Header.Set("Origin", "http://127.0.0.1:8787")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || d.port != 19135 {
		t.Fatalf("bridge recover failed when idle: %d %s", w.Code, w.Body.String())
	}
}

func TestLauncherRequiresLoopbackAndValidPorts(t *testing.T) {
	for _, test := range []struct {
		address string
		port    int
	}{
		{"0.0.0.0:8787", 19135},
		{"127.0.0.1:0", 19135},
		{"127.0.0.1:65536", 19135},
		{"127.0.0.1:8787", 0},
		{"127.0.0.1:8787", 65536},
	} {
		if _, err := New(test.address, test.port, &fixtureRealms{}, &fixtureDevice{}, nil, nil, nil); err == nil {
			t.Errorf("accepted launcher address %s and game port %d", test.address, test.port)
		}
	}
}

func TestLauncherPlayAndAccessChecks(t *testing.T) {
	for _, tt := range []struct {
		name, path, host, origin, body string
		wantLink                       string
		wantPort, code                 int
	}{
		{"realm", "/api/realm/play", "127.0.0.1:8787", "http://127.0.0.1:8787", `{"id":2}`, "minecraft://connect/?serverUrl=127.0.0.1&serverPort=19135", 19135, 200},
		{"closed realm", "/api/realm/play", "127.0.0.1:8787", "http://127.0.0.1:8787", `{"id":3}`, "", 0, 409},
		{"world", "/api/world/play", "127.0.0.1:8787", "http://127.0.0.1:8787", `{"id":"A+b/="}`, "minecraft://connect?localLevelId=A%2Bb%2F%3D", 0, 200},
		{"open minecraft", "/api/minecraft/open", "127.0.0.1:8787", "http://127.0.0.1:8787", `{}`, "", 0, 200},
		{"unknown realm", "/api/realm/play", "127.0.0.1:8787", "http://127.0.0.1:8787", `{"id":7}`, "", 0, 404},
		{"unknown world", "/api/world/play", "127.0.0.1:8787", "http://127.0.0.1:8787", `{"id":"../"}`, "", 0, 404},
		{"bad input", "/api/realm/play", "127.0.0.1:8787", "http://127.0.0.1:8787", `{"id":0}`, "", 0, 400},
		{"unexpected input", "/api/realm/play", "127.0.0.1:8787", "http://127.0.0.1:8787", `{"id":2,"host":"bad"}`, "", 0, 400},
		{"foreign origin", "/api/realm/play", "127.0.0.1:8787", "https://unrelated.example", `{"id":2}`, "", 0, 403},
		{"foreign origin bridge recover", "/api/bridge/recover", "127.0.0.1:8787", "https://unrelated.example", `{}`, "", 0, 403},
		{"missing origin", "/api/realm/play", "127.0.0.1:8787", "", `{"id":2}`, "", 0, 403},
		{"foreign host", "/api/realm/play", "unrelated.example:8787", "http://unrelated.example:8787", `{"id":2}`, "", 0, 403},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := &fixtureDevice{}
			r := &fixtureRealms{id: 1}
			h, _ := New("127.0.0.1:8787", 19135, r, d, nil, nil, nil)
			req := httptest.NewRequest(http.MethodPost, "http://"+tt.host+tt.path, strings.NewReader(tt.body))
			req.Header.Set("Origin", tt.origin)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tt.code || d.link != tt.wantLink || d.port != tt.wantPort {
				t.Fatalf("status/launch mismatch: %d %q %d (%s)", w.Code, d.link, d.port, w.Body.String())
			}
		})
	}
}

func TestLauncherRecoversFromOfflineMuMu(t *testing.T) {
	device := &fixtureDevice{err: errors.New("MuMu is offline")}
	realms := &fixtureRealms{id: 1}
	h, _ := New("127.0.0.1:8787", 19135, realms, device, nil, nil, nil)
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/worlds", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "MuMu is offline") {
		t.Fatalf("unexpected offline response: %d %s", w.Code, w.Body.String())
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/realm/play", strings.NewReader(`{"id":2}`))
	req.Header.Set("Origin", "http://127.0.0.1:8787")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || device.link != "" {
		t.Fatalf("offline bridge unexpectedly launched: %d %s", w.Code, w.Body.String())
	}
}

func TestLauncherListsHacksWithSettingsAndCommandGuide(t *testing.T) {
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787"+path, nil))
		return w
	}

	// Without a game session the hack modules are still listed, with their settings.
	w := get("/api/modules?q=killaura")
	var resp struct {
		Items []proxy.ModuleInfo `json:"items"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil {
		t.Fatalf("modules: %d %s", w.Code, w.Body.String())
	}
	var ka *proxy.ModuleInfo
	for i := range resp.Items {
		if resp.Items[i].ID == "hack_killaura" {
			ka = &resp.Items[i]
		}
	}
	if ka == nil {
		t.Fatalf("killaura missing from offline catalog: %s", w.Body.String())
	}
	if ka.Command != ".t killaura" || ka.State != "Join to use" || ka.Category != "Hacks · Combat" {
		t.Fatalf("unexpected killaura entry: %+v", *ka)
	}
	if ka.Settings["range"] == "" || ka.Settings["hostile"] != "true" {
		t.Fatalf("killaura settings not exposed: %+v", ka.Settings)
	}

	// The page carries every view's anchors; Help is generated from core.js COMMANDS by system.js.
	page := get("/").Body.String()
	for _, want := range []string{`id="help-commands"`, `id="panel"`, `id="log-viewport"`, `id="current-play"`, `id="job-strip"`, `id="running"`, `data-job="build"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("index page missing %q", want)
		}
	}
	for path, want := range map[string]string{"/core.js": `cmd: ".panic"`, "/system.js": "helpSections(COMMANDS)"} {
		if js := get(path); js.Code != http.StatusOK || !strings.Contains(js.Body.String(), want) {
			t.Fatalf("%s missing %q (code %d)", path, want, js.Code)
		}
	}
	if js := get("/ui.js"); js.Code != http.StatusOK || !strings.Contains(js.Body.String(), "data-copy") {
		t.Fatalf("ui.js not served with copy handler: %d", js.Code)
	}
	// Every script the page loads must be served, including the keybinds UI.
	scripts := regexp.MustCompile(`<script src="(/[a-z]+\.js)"`).FindAllStringSubmatch(page, -1)
	seen := map[string]bool{}
	for _, m := range scripts {
		seen[m[1]] = true
		if js := get(m[1]); js.Code != http.StatusOK || js.Body.Len() == 0 {
			t.Fatalf("script %s not served: %d", m[1], js.Code)
		}
	}
	if !seen["/binds.js"] || !strings.Contains(page, `id="binds-section"`) || !strings.Contains(page, `id="bind-sneak"`) {
		t.Fatalf("keybinds UI missing from index page (scripts %v)", seen)
	}
	css := get("/style.css")
	for _, path := range []string{"/fonts/handjet.woff2", "/fonts/atkinson-next.woff2"} {
		if font := get(path); font.Code != http.StatusOK || !strings.HasPrefix(font.Body.String(), "wOF2") {
			t.Fatalf("%s not served: %d", path, font.Code)
		}
		if css.Code != http.StatusOK || !strings.Contains(css.Body.String(), path) {
			t.Fatalf("style.css does not load %s: %d", path, css.Code)
		}
	}

	// The favicon and the rail mark are the same served SVG logo.
	if !strings.Contains(page, `<link rel="icon" type="image/svg+xml" href="/img/logo.svg">`) || !strings.Contains(page, `class="logo" src="/img/logo.svg"`) {
		t.Fatal("index page does not use /img/logo.svg for both the favicon and the rail logo")
	}

	// Every image the served page or stylesheet references must be served as a real image.
	refs := map[string]bool{}
	for _, page := range []string{"/", "/style.css", "/icons.css", "/views.css"} {
		for _, m := range regexp.MustCompile(`/img/[a-z0-9-]+\.(?:png|webp|svg)`).FindAllString(get(page).Body.String(), -1) {
			refs[m] = true
		}
	}
	for ref := range refs {
		img := get(ref)
		body := img.Body.String()
		isPNG := strings.HasPrefix(body, "\x89PNG\r\n\x1a\n")
		isWebP := len(body) > 12 && body[:4] == "RIFF" && body[8:12] == "WEBP"
		isSVG := strings.HasPrefix(body, "<svg") && strings.HasPrefix(img.Header().Get("Content-Type"), "image/svg+xml")
		if img.Code != http.StatusOK || !(isPNG || isWebP || isSVG) {
			t.Fatalf("%s not served as an image: code %d", ref, img.Code)
		}
	}
	if missing := get("/img/nope.png"); missing.Code != http.StatusNotFound {
		t.Fatalf("missing image returned %d, want 404", missing.Code)
	}
}

func TestLauncherShutdownEndpoint(t *testing.T) {
	const addr = "127.0.0.1:8787"
	const origin = "http://" + addr

	// Without a wired callback, POST /api/shutdown returns 503.
	unwired, err := New(addr, 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/shutdown", strings.NewReader(`{}`))
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	unwired.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired shutdown: got %d, want 503", w.Code)
	}

	var calls atomic.Int32
	called := make(chan struct{}, 1)
	h, err := New(addr, 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, nil, func() {
		calls.Add(1)
		select {
		case called <- struct{}{}:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}

	// Foreign origin rejected with 403.
	req = httptest.NewRequest(http.MethodPost, origin+"/api/shutdown", strings.NewReader(`{}`))
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("foreign origin shutdown: got %d, want 403", w.Code)
	}

	// Missing Content-Type rejected with 415.
	req = httptest.NewRequest(http.MethodPost, origin+"/api/shutdown", strings.NewReader(`{}`))
	req.Header.Set("Origin", origin)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("missing content-type shutdown: got %d, want 415", w.Code)
	}

	// Valid POST triggers callback exactly once.
	for i := range 2 {
		req = httptest.NewRequest(http.MethodPost, origin+"/api/shutdown", strings.NewReader(`{}`))
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("shutdown call %d: got %d (%s), want 200", i, w.Code, w.Body.String())
		}
	}
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("shutdown callback was not invoked")
	}
	time.Sleep(30 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("shutdown callback count = %d, want 1", got)
	}
}

func TestLauncherDefaultsAndUTF8Charset(t *testing.T) {
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787"+path, nil))
		return w
	}

	// /api/modules includes defaults map with killaura.range.
	w := get("/api/modules")
	var modResp struct {
		Defaults map[string]map[string]string `json:"defaults"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &modResp) != nil {
		t.Fatalf("GET /api/modules: %d %s", w.Code, w.Body.String())
	}
	if got := modResp.Defaults["killaura"]["range"]; got != "3.6" {
		t.Fatalf("defaults.killaura.range = %q, want 3.6", got)
	}

	// Text and JSON responses include charset=utf-8; binary PNG does not.
	for _, path := range []string{"/", "/hacks", "/hacks/", "/control", "/control/", "/settings", "/settings/", "/map.html", "/map", "/social.html", "/social", "/macros.html", "/macros", "/mods", "/more", "/play", "/ui.js", "/mods.js", "/home.js", "/jobs.js", "/system.js", "/style.css", "/api/status"} {
		rec := get(path)
		ct := strings.ToLower(rec.Header().Get("Content-Type"))
		if rec.Code != http.StatusOK || !strings.Contains(ct, "charset=utf-8") {
			t.Fatalf("GET %s Content-Type = %q, want charset=utf-8 (code %d)", path, ct, rec.Code)
		}
		if !utf8.Valid(rec.Body.Bytes()) {
			t.Fatalf("GET %s returned invalid UTF-8", path)
		}
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "http://127.0.0.1:8787/map.html", nil))
		if w.Code != http.StatusOK || (w.Body.Len() == 0) != (method == http.MethodHead) {
			t.Fatalf("%s /map.html returned %d with %d bytes", method, w.Code, w.Body.Len())
		}
	}
	if font := get("/fonts/handjet.woff2"); font.Code != http.StatusOK || !strings.Contains(font.Header().Get("Content-Type"), "woff2") {
		t.Fatalf("GET /fonts/handjet.woff2 Content-Type = %q, want a woff2 font type", font.Header().Get("Content-Type"))
	}

	// All shell routes serve the single-page app shell and have no duplicate id attributes.
	for _, route := range []string{"/", "/hacks", "/control", "/settings", "/map.html", "/social.html", "/macros.html", "/mods", "/more", "/play", "/home", "/modules", "/jobs", "/system"} {
		rec := get(route)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, `data-view="map"`) {
			t.Fatalf("shell route %s failed: %d", route, rec.Code)
		}
	}
	rootBody := get("/").Body.String()
	idMatches := regexp.MustCompile(`\bid="([^"]+)"`).FindAllStringSubmatch(rootBody, -1)
	seenIDs := map[string]int{}
	for _, m := range idMatches {
		seenIDs[m[1]]++
		if seenIDs[m[1]] > 1 {
			t.Fatalf("duplicate HTML id %q in index.html", m[1])
		}
	}
}

func TestDecodeAllows64KiBAndRejectsLarger(t *testing.T) {
	const origin = "http://127.0.0.1:8787"
	rt := &controlRuntime{fixtureRuntime: fixtureRuntime{sessions: 1}}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 20 KiB command body (well above old 1 KiB cap, under 64 KiB cap) succeeds.
	bigLine := "." + strings.Repeat("a", 20*1024)
	body := `{"line":"` + bigLine + `"}`
	if rec := postJSON(h, "/api/command", origin, body); rec.Code != http.StatusOK {
		t.Fatalf("20 KiB command rejected: %d %s", rec.Code, rec.Body.String())
	}

	// 65 KiB command body is rejected with 400.
	tooBig := `{"line":".` + strings.Repeat("b", 65*1024) + `"}`
	if rec := postJSON(h, "/api/command", origin, tooBig); rec.Code != http.StatusBadRequest {
		t.Fatalf("65 KiB command got %d, want 400", rec.Code)
	}
}

func TestLauncherSecFetchSiteMiddleware(t *testing.T) {
	const origin = "http://127.0.0.1:8787"
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		method string
		path   string
		sfs    string
		want   int
	}{
		{"GET api no header allowed", http.MethodGet, "/api/status", "", http.StatusOK},
		{"GET api same-origin allowed", http.MethodGet, "/api/status", "same-origin", http.StatusOK},
		{"GET api none allowed", http.MethodGet, "/api/status", "none", http.StatusOK},
		{"GET api cross-site forbidden", http.MethodGet, "/api/status", "cross-site", http.StatusForbidden},
		{"GET api same-site forbidden", http.MethodGet, "/api/status", "same-site", http.StatusForbidden},
		{"POST api no header allowed", http.MethodPost, "/api/realm/play", "", http.StatusOK},
		{"POST api same-origin allowed", http.MethodPost, "/api/realm/play", "same-origin", http.StatusOK},
		{"POST api none allowed", http.MethodPost, "/api/realm/play", "none", http.StatusOK},
		{"POST api cross-site forbidden", http.MethodPost, "/api/realm/play", "cross-site", http.StatusForbidden},
		{"POST api same-site forbidden", http.MethodPost, "/api/realm/play", "same-site", http.StatusForbidden},
		{"GET shell cross-site allowed", http.MethodGet, "/", "cross-site", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body *strings.Reader
			if tc.method == http.MethodPost {
				body = strings.NewReader(`{"id":2}`)
			} else {
				body = strings.NewReader("")
			}
			req := httptest.NewRequest(tc.method, origin+tc.path, body)
			if tc.method == http.MethodPost {
				req.Header.Set("Origin", origin)
				req.Header.Set("Content-Type", "application/json")
			}
			if tc.sfs != "" {
				req.Header.Set("Sec-Fetch-Site", tc.sfs)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("%s: got %d (%s), want %d", tc.name, w.Code, w.Body.String(), tc.want)
			}
		})
	}
}

type slowHealthDevice struct {
	fixtureDevice
	delay time.Duration
}

func (d *slowHealthDevice) Health(ctx context.Context, _ int) BridgeHealth {
	select {
	case <-time.After(d.delay):
		return BridgeHealth{ADBConnected: true, TCPReverse: true, UDPRelay: true, Status: "healthy", Detail: "late"}
	case <-ctx.Done():
		return BridgeHealth{Status: "offline", Detail: ctx.Err().Error()}
	}
}

func TestLauncherNilDeviceReturns503(t *testing.T) {
	const origin = "http://127.0.0.1:8787"
	realms := &fixtureRealms{id: 1}
	h, err := New("127.0.0.1:8787", 19135, realms, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// GET /api/worlds
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, origin+"/api/worlds", nil))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "No MuMu device configured.") {
		t.Fatalf("GET /api/worlds with nil device: got %d %s, want 503", w.Code, w.Body.String())
	}

	// POST /api/realm/play must return 503 without changing the active realm.
	w = postJSON(h, "/api/realm/play", origin, `{"id":2}`)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "No MuMu device configured.") {
		t.Fatalf("POST /api/realm/play with nil device: got %d %s, want 503", w.Code, w.Body.String())
	}
	if realms.ActiveID() != 1 {
		t.Fatalf("active realm changed to %d despite nil device", realms.ActiveID())
	}

	// POST /api/world/play
	w = postJSON(h, "/api/world/play", origin, `{"id":"world1"}`)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "No MuMu device configured.") {
		t.Fatalf("POST /api/world/play with nil device: got %d %s, want 503", w.Code, w.Body.String())
	}

	// POST /api/minecraft/open (calls openLink)
	w = postJSON(h, "/api/minecraft/open", origin, `{}`)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "No MuMu device configured.") {
		t.Fatalf("POST /api/minecraft/open with nil device: got %d %s, want 503", w.Code, w.Body.String())
	}

	// Direct openLink call returns an error instead of panicking.
	raw := &handler{realms: realms, port: 19135}
	if err := raw.openLink(t.Context(), "minecraft://connect/?serverUrl=127.0.0.1&serverPort=19135"); err == nil || !strings.Contains(err.Error(), "No MuMu device configured.") {
		t.Fatalf("openLink with nil device returned %v, want error", err)
	}
}

func TestLauncherStatusUsesBridgeHealthSoon(t *testing.T) {
	d := &slowHealthDevice{delay: 5 * time.Second}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, d, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/status", nil))
	elapsed := time.Since(start)
	if elapsed >= 2*time.Second {
		t.Fatalf("/api/status blocked for %v, expected bridgeHealthSoon timeout", elapsed)
	}
	var resp struct {
		Bridge BridgeHealth `json:"bridge"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil {
		t.Fatalf("GET /api/status: %d %s", w.Code, w.Body.String())
	}
	if resp.Bridge.Status != "checking" {
		t.Fatalf("bridge.status = %q, want checking", resp.Bridge.Status)
	}
}
