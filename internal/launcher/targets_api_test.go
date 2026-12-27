package launcher

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/config"
)

// fileTargets edits a made-up config file through the real config package.
type fileTargets struct {
	fixtureRuntime
	path    string
	running []config.TargetConfig
}

func (f *fileTargets) FileTargets() ([]config.TargetConfig, []config.TargetConfig, error) {
	c, err := config.Load(f.path)
	if err != nil {
		return nil, nil, err
	}
	return c.TargetList(), f.running, nil
}

func (f *fileTargets) SaveFileTargets(t []config.TargetConfig) error {
	return config.SaveTargets(f.path, t)
}

func TestTargetsAPIEditsTheConfigAndSaysWhenToRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"realm":"Made Up Realm","_note":"mine"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := &fileTargets{path: path, running: []config.TargetConfig{{Name: "default", Realm: "Made Up Realm", Default: true}}}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	var got struct {
		Items   []config.TargetConfig `json:"items"`
		Restart bool                  `json:"restart_needed"`
		Error   string                `json:"error"`
	}
	read := func(method, body string, want int) {
		t.Helper()
		got.Items, got.Restart, got.Error = nil, false, ""
		res := getReq(h, "/api/config/targets")
		if method == "POST" {
			res = postJSON(h, "/api/config/targets", "http://127.0.0.1:8787", body)
		}
		if res.Code != want {
			t.Fatalf("%s %s: status %d: %s", method, body, res.Code, res.Body)
		}
		if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
	}

	read("GET", "", 200)
	if len(got.Items) != 1 || got.Restart {
		t.Fatalf("unchanged file: %+v", got)
	}
	read("POST", `{"items":[{"name":"default","realm":"Made Up Realm","default":true},{"name":"lan","remote_addr":"lan.example.net:19132"}]}`, 200)
	if len(got.Items) != 2 || !got.Restart {
		t.Fatalf("after adding: %+v", got)
	}
	read("POST", `{"items":[{"name":"default","realm":"Made Up Realm"},{"name":"bad name","realm":"R"}]}`, 400)
	if !strings.HasPrefix(got.Error, "Not saved: entry 2, name: ") {
		t.Fatalf("error=%q", got.Error)
	}
	read("POST", `{"items":[]}`, 400)
	read("POST", `{"items":[],"token_cache":"x"}`, 400)
	if c, err := config.Load(path); err != nil || len(c.Targets) != 2 {
		t.Fatalf("a refused request changed the file: %+v %v", c, err)
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	read("GET", "", 500)
	if !strings.HasPrefix(got.Error, "config.json could not be read") {
		t.Fatalf("error=%q", got.Error)
	}
}

func TestTargetsAPINeedsTheRunningProxy(t *testing.T) {
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{}, &fixtureDevice{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res := getReq(h, "/api/config/targets"); res.Code != 503 {
		t.Errorf("GET: %d %s", res.Code, res.Body)
	}
	if res := postJSON(h, "/api/config/targets", "http://127.0.0.1:8787", `{"items":[]}`); res.Code != 503 {
		t.Errorf("POST: %d %s", res.Code, res.Body)
	}
}
