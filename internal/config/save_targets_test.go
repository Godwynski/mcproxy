package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readKeys(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestSaveTargetsTurnsTheTopLevelFormIntoAList(t *testing.T) {
	path := write(t, `{"remote_addr":"old.example.net:19132","remote_transport":"nethernet","listen_addr":"127.0.0.1:19135","_note":"mine","auto_presets":{"realm:1":"mining"}}`)
	before, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	list := before.TargetList()
	list = append(list, TargetConfig{Name: "home", Realm: "Made Up Realm"})
	if err := SaveTargets(path, list); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("saved config does not load: %v", err)
	}
	if len(c.Targets) != 2 || c.Targets[0].RemoteAddr != "old.example.net:19132" || c.Targets[0].RemoteTransport != "nethernet" || c.Targets[1].Realm != "Made Up Realm" {
		t.Fatalf("targets=%+v", c.Targets)
	}
	doc := readKeys(t, path)
	for _, gone := range []string{"remote_addr", "remote_transport", "realm"} {
		if _, ok := doc[gone]; ok {
			t.Errorf("%s left in the file", gone)
		}
	}
	if doc["_note"] != "mine" || c.ListenAddr != "127.0.0.1:19135" || c.AutoPresets["realm:1"] != "mining" {
		t.Fatalf("other keys changed: %v", doc)
	}
}

func TestSaveTargetsKeepsAListsOwnTopLevelTransport(t *testing.T) {
	path := write(t, `{"remote_transport":"nethernet","targets":[{"name":"a","remote_addr":"a.example.net:19132"}]}`)
	if err := SaveTargets(path, []TargetConfig{{Name: "b", RemoteAddr: "b.example.net:19132", Default: true}}); err != nil {
		t.Fatal(err)
	}
	if doc := readKeys(t, path); doc["remote_transport"] != "nethernet" {
		t.Fatalf("remote_transport lost: %v", doc)
	}
}

func TestSaveTargetsRefusesWhatLoadWouldAndLeavesTheFile(t *testing.T) {
	const body = `{"targets":[{"name":"a","remote_addr":"a.example.net:19132"}]}`
	path := write(t, body)
	ok := TargetConfig{Name: "a", RemoteAddr: "a.example.net:19132"}
	for name, tc := range map[string]struct {
		list []TargetConfig
		want string
	}{
		"empty":            {nil, "at least one"},
		"spaces in name":   {[]TargetConfig{{Name: "my server", Realm: "R"}}, "name"},
		"long name":        {[]TargetConfig{{Name: strings.Repeat("x", 65), Realm: "R"}}, "name"},
		"duplicate":        {[]TargetConfig{ok, {Name: "A", Realm: "R"}}, "duplicate"},
		"no port":          {[]TargetConfig{{Name: "a", RemoteAddr: "a.example.net"}}, "remote_addr"},
		"port too high":    {[]TargetConfig{{Name: "a", RemoteAddr: "a.example.net:70000"}}, "port"},
		"both kinds":       {[]TargetConfig{{Name: "a", Realm: "R", RemoteAddr: "a.example.net:1"}}, "not both"},
		"two defaults":     {[]TargetConfig{{Name: "a", Realm: "R", Default: true}, {Name: "b", Realm: "S", Default: true}}, "default"},
		"bad transport":    {[]TargetConfig{{Name: "a", RemoteAddr: "a.example.net:1", RemoteTransport: "udp"}}, "raknet"},
		"bad second entry": {[]TargetConfig{ok, {Name: "b"}}, "targets[1]"},
	} {
		if err := SaveTargets(path, tc.list); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err=%v, want %q", name, err, tc.want)
		}
	}
	if data, _ := os.ReadFile(path); string(data) != body {
		t.Fatalf("a refused save changed the file: %s", data)
	}
}

func TestSaveTargetsChecksEveryEntryCanBeSelected(t *testing.T) {
	// A LAN-reachable RakNet listener is only refused for a server, so a non-default server entry must be checked too.
	path := write(t, `{"listen_addr":"127.0.0.2:19132","targets":[{"name":"s","remote_addr":"s.example.net:19132"}]}`)
	err := SaveTargets(path, []TargetConfig{{Name: "s", RemoteAddr: "s.example.net:19132", Default: true}, {Name: "r", Realm: "R"}})
	if err == nil || !strings.Contains(err.Error(), "targets[1]") {
		t.Fatalf("err=%v", err)
	}
}

func TestSaveTargetsNeedsAReadableFile(t *testing.T) {
	list := []TargetConfig{{Name: "a", Realm: "R"}}
	if err := SaveTargets(filepath.Join(t.TempDir(), "none.json"), list); err == nil {
		t.Error("missing file accepted")
	}
	for _, body := range []string{"{broken", "null"} {
		path := write(t, body)
		if err := SaveTargets(path, list); err == nil {
			t.Errorf("%q overwritten", body)
		}
	}
}
