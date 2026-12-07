package launcher

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/macro"
)

func TestLauncherNavigationLightThemeAndMutationMiddleware(t *testing.T) {
	const addr = "127.0.0.1:8787"
	dir := t.TempDir()
	rt := &macroTestRuntime{
		fixtureRuntime: fixtureRuntime{sessions: 1},
		path:           filepath.Join(dir, "macros.json"),
		engine:         macro.NewEngine(nil),
	}
	h, err := NewWithRuntime(addr, 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt)
	if err != nil {
		t.Fatal(err)
	}

	// Main page links to every view and loads style.css. The UI is light only: no theme script or toggle.
	indexRec := getReq(h, "/")
	if indexRec.Code != http.StatusOK {
		t.Fatalf("GET /: %d", indexRec.Code)
	}
	for _, want := range []string{`href="/mods"`, `href="/map"`, `href="/more"`, `href="/autobuild"`, `href="/"`, `href="/style.css"`} {
		if !strings.Contains(indexRec.Body.String(), want) {
			t.Fatalf("index.html missing %s", want)
		}
	}

	// Legacy subpage URLs serve the same shell: style.css, a link back to "/", and no theme switch.
	for _, page := range []string{"/map.html", "/social.html", "/macros.html"} {
		rec := getReq(h, page)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d", page, rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{`href="/style.css"`, `href="/"`} {
			if !strings.Contains(body, want) {
				t.Fatalf("%s missing %s", page, want)
			}
		}
		for _, gone := range []string{`data-theme-toggle`, `src="/theme.js"`} {
			if strings.Contains(body, gone) {
				t.Fatalf("%s still offers a theme switch (%s)", page, gone)
			}
		}
	}

	// The stylesheet has a single light palette.
	css := getReq(h, "/style.css").Body.String()
	if !strings.Contains(css, "color-scheme: light") || strings.Contains(css, "color-scheme: dark") {
		t.Fatalf("style.css should be light only")
	}

	// Middleware enforces Origin and Content-Type: application/json on ALL non-GET/HEAD methods.
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		// Missing Content-Type -> 415 Unsupported Media Type.
		req := httptest.NewRequest(method, "http://127.0.0.1:8787/api/macros/file", strings.NewReader(`{"macros":[]}`))
		req.Header.Set("Origin", "http://127.0.0.1:8787")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("%s without Content-Type: got %d, want 415", method, rec.Code)
		}

		// Foreign Origin -> 403 Forbidden.
		req = httptest.NewRequest(method, "http://127.0.0.1:8787/api/macros/file", strings.NewReader(`{"macros":[]}`))
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("Content-Type", "application/json")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s with foreign Origin: got %d, want 403", method, rec.Code)
		}

		// Missing Origin -> 403 Forbidden.
		req = httptest.NewRequest(method, "http://127.0.0.1:8787/api/macros/file", strings.NewReader(`{"macros":[]}`))
		req.Header.Set("Content-Type", "application/json")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s with missing Origin: got %d, want 403", method, rec.Code)
		}
	}

	// HEAD passes without Origin or Content-Type.
	headRec := httptest.NewRecorder()
	h.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, "http://127.0.0.1:8787/", nil))
	if headRec.Code != http.StatusOK {
		t.Fatalf("HEAD /: got %d, want 200", headRec.Code)
	}

	// PUT /api/macros/file works over localhost:<port> as well as 127.0.0.1:<port> with application/json.
	req := httptest.NewRequest(http.MethodPut, "http://localhost:8787/api/macros/file", strings.NewReader(`{"macros":[]}`))
	req.Header.Set("Origin", "http://localhost:8787")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT localhost /api/macros/file: got %d (%s), want 200", rec.Code, rec.Body.String())
	}
}
