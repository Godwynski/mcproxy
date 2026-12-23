package config

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func TestSaveSettingsKeepsTheRestOfTheConfig(t *testing.T) {
	path := write(t, `{"realm":"My Realm","listen_addr":"127.0.0.1:19135","hot_reload":true,"_note":"mine","aliases":{"old":".hud"}}`)

	if err := SaveSettings(path, map[string]string{"x": ".xray on"}, map[string]string{"realm:12": "mining"}); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("saved config does not load: %v", err)
	}
	if c.Realm != "My Realm" || c.ListenAddr != "127.0.0.1:19135" || !c.HotReload {
		t.Fatalf("other settings changed: %+v", c)
	}
	if !maps.Equal(c.Aliases, map[string]string{"x": ".xray on"}) || !maps.Equal(c.AutoPresets, map[string]string{"realm:12": "mining"}) {
		t.Fatalf("aliases=%v auto_presets=%v", c.Aliases, c.AutoPresets)
	}
	var doc map[string]any
	data, _ := os.ReadFile(path)
	if json.Unmarshal(data, &doc) != nil || doc["_note"] != "mine" {
		t.Fatalf("unknown key lost: %s", data)
	}

	// nil leaves a setting alone; empty removes it.
	if err := SaveSettings(path, nil, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if c, err = Load(path); err != nil || len(c.AutoPresets) != 0 || c.Aliases["x"] != ".xray on" {
		t.Fatalf("after clearing presets: %+v err=%v", c, err)
	}
}

func TestSaveSettingsRefusesBadValuesAndFiles(t *testing.T) {
	const body = `{"realm":"R"}`
	path := write(t, body)
	for name, tc := range map[string][2]map[string]string{
		"alias without dot":  {{"x": "xray"}, nil},
		"alias with space":   {{"my x": ".xray"}, nil},
		"alias twice":        {{"x": ".xray", ".X": ".hud"}, nil},
		"bad target id":      {nil, {"realm 12": "mining"}},
		"bad preset name":    {nil, {"realm:12": "../mining"}},
		"good and bad mixed": {{"x": ".xray"}, {"": "mining"}},
	} {
		if err := SaveSettings(path, tc[0], tc[1]); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if data, _ := os.ReadFile(path); string(data) != body {
		t.Fatalf("a refused save changed the file: %s", data)
	}
	if err := SaveSettings(filepath.Join(t.TempDir(), "none.json"), map[string]string{"x": ".xray"}, nil); err == nil {
		t.Error("missing file accepted")
	}
	if err := SaveSettings(write(t, `{broken`), map[string]string{"x": ".xray"}, nil); err == nil {
		t.Error("broken file overwritten")
	}
}
