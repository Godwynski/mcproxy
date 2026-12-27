package launcher

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/hack"
)

type sharePaths struct {
	RuntimeProvider
	path string
}

func (s sharePaths) HacksPath() string { return s.path }

func shareCall(t *testing.T, path, method, url, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	h := &handler{runtime: sharePaths{path: path}}
	mux := http.NewServeMux()
	h.registerShareRoutes(mux)
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestHistoryAPI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")
	rec, out := shareCall(t, path, "POST", "/api/history", `{"action":"add","runs":[{"id":"miner","at":5,"ms":9000},{"id":"miner","at":6,"ms":1}]}`)
	if rec.Code != 200 || len(out["runs"].([]any)) != 1 {
		t.Fatal(rec.Code, out)
	}
	if _, out = shareCall(t, path, "POST", "/api/history", `{"action":"clear"}`); len(out["removed"].([]any)) != 1 || len(out["runs"].([]any)) != 0 {
		t.Fatal(out)
	}
	if _, out = shareCall(t, path, "GET", "/api/history", ""); len(out["runs"].([]any)) != 0 {
		t.Fatal(out)
	}
	if rec, _ = shareCall(t, path, "POST", "/api/history", `{"action":"burn"}`); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
	if rec, _ = shareCall(t, "", "GET", "/api/history", ""); rec.Code != 503 {
		t.Fatal(rec.Code)
	}
}

func TestPresetShareAPI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")
	file := `{"mcproxy_preset":1,"name":"night shift","modules":{"killaura":{"enabled":true},"nope":{}}}`
	rec, out := shareCall(t, path, "POST", "/api/presets/import", `{"file":`+file+`}`)
	if rec.Code != 200 || out["name"] != "night shift" || out["skipped"].([]any)[0] != "module nope" {
		t.Fatal(rec.Code, out)
	}
	if rec, out = shareCall(t, path, "POST", "/api/presets/import", `{"file":`+file+`}`); rec.Code != 409 || out["name"] != "night shift" {
		t.Fatal(rec.Code, out)
	}
	if rec, _ = shareCall(t, path, "POST", "/api/presets/import", `{"file":`+file+`,"replace":true}`); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if rec, _ = shareCall(t, path, "POST", "/api/presets/import", `{"file":{"x":1}}`); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
	broken := filepath.Join(t.TempDir(), "hacks.json")
	if err := os.WriteFile(hack.PresetsPath(broken), []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Only a taken name is a conflict: the page offers to replace on that.
	if rec, _ = shareCall(t, broken, "POST", "/api/presets/import", `{"file":`+file+`}`); rec.Code != 500 {
		t.Fatal(rec.Code)
	}
	rec, out = shareCall(t, path, "GET", "/api/presets/export?name=night+shift", "")
	if rec.Code != 200 || out["name"] != "night shift" || rec.Header().Get("Content-Disposition") != `attachment; filename="preset-night-shift.json"` {
		t.Fatal(rec.Code, out, rec.Header())
	}
	if rec, _ = shareCall(t, path, "GET", "/api/presets/export?name=missing", ""); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}
