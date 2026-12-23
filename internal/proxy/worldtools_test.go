package proxy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/config"
	"mcproxy/internal/nav"
	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func profileStore(t *testing.T) *config.ProfileStore {
	t.Helper()
	profiles, err := config.OpenProfileStore(filepath.Join(t.TempDir(), "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	return profiles
}

func toolState(t *testing.T, p *Proxy, id string) string {
	t.Helper()
	m, ok := findModule(p.ActiveModuleCatalog(), id)
	if !ok {
		t.Fatalf("no module %q in the catalog", id)
	}
	return m.State
}

func TestWorldToolsSaveByThemselvesAndComeBackOnJoin(t *testing.T) {
	profiles := profileStore(t)
	gd := minecraft.GameData{UseBlockNetworkIDHashes: true, EntityRuntimeID: 11}
	id := login.IdentityData{DisplayName: "Tester"}

	c1, _, p1 := joinWithStores(t, gd, "realm:5", false, id, profiles, nil)
	for _, line := range []string{".xray on", ".xray nether", ".daylight on", ".coords on", ".hud"} {
		chat(t, c1, line)
	}
	settle(t, c1)
	got := profiles.Get("realm:5")
	if !got.Xray || got.XrayPreset != "nether" || !got.Daylight || got.ClearWeather || !got.HUD || got.Coordinates == nil || !*got.Coordinates {
		t.Fatalf("not saved by itself: %+v", got)
	}
	// A one-block search is temporary: the saved ores stay.
	chat(t, c1, ".xray search diamond ore")
	settle(t, c1)
	if got := profiles.Get("realm:5").XrayPreset; got != "nether" {
		t.Fatalf("search replaced the saved preset with %q", got)
	}
	p1.Close()

	c2, _, p2 := joinWithStores(t, gd, "realm:5", false, id, profiles, nil)
	settle(t, c2)
	for tool, want := range map[string]string{"xray": "On", "daylight": "On", "hud": "On", "coordinates": "On", "clear_weather": "Off"} {
		if got := toolState(t, p2, tool); !strings.HasPrefix(got, want) {
			t.Errorf("%s after joining again = %q, want %q", tool, got, want)
		}
	}
	chat(t, c2, ".panic")
	settle(t, c2)
	if got := profiles.Get("realm:5"); got.Xray || got.Daylight || got.HUD {
		t.Fatalf("panic was not saved: %+v", got)
	}
}

func TestWorldToolsChangeWhileOffline(t *testing.T) {
	profiles := profileStore(t)
	hacksPath := filepath.Join(t.TempDir(), "hacks.json")
	p := &Proxy{hacksPath: hacksPath, sessions: map[*session]struct{}{}, profiles: profiles, target: Target{ID: "realm:5"}}

	for _, tool := range []string{"xray", "daylight", "clear_weather", "coordinates", "hud"} {
		if err := p.HackSetEnabled(tool, true); err != nil {
			t.Fatalf("turn on %s: %v", tool, err)
		}
		if got := toolState(t, p, tool); !strings.HasPrefix(got, "On") {
			t.Fatalf("%s = %q after turning it on offline", tool, got)
		}
	}
	if err := p.HackSet("xray", "preset", "nether"); err != nil || profiles.Get("realm:5").XrayPreset != "nether" {
		t.Fatalf("offline preset: %v %+v", err, profiles.Get("realm:5"))
	}
	for name, bad := range map[string][3]string{
		"unknown preset":   {"xray", "preset", "moon"},
		"unknown ore":      {"xray", "ore_cheese", "on"},
		"not on or off":    {"xray", "ore_diamond", "maybe"},
		"unknown setting":  {"xray", "colour", "red"},
		"search offline":   {"xray", "search", "stone"},
		"tool without any": {"hud", "size", "3"},
	} {
		if err := p.HackSet(bad[0], bad[1], bad[2]); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}

	// A preset saved offline brings the world tools back too.
	if err := p.SavePreset("night"); err != nil {
		t.Fatal(err)
	}
	if err := p.HackSetEnabled("daylight", false); err != nil {
		t.Fatal(err)
	}
	if _, err := p.LoadPreset("night"); err != nil || !profiles.Get("realm:5").Daylight {
		t.Fatalf("offline preset did not bring Daylight back: err=%v", err)
	}

	// Panic while offline turns the saved tools off as it does in game.
	if err := p.RunCommand(".panic"); err != nil {
		t.Fatal(err)
	}
	if got := profiles.Get("realm:5"); got.Xray || got.Daylight || got.ClearWeather || got.HUD || got.Coordinates != nil || got.XrayPreset != "nether" {
		t.Fatalf("after an offline panic: %+v", got)
	}

	none := &Proxy{hacksPath: hacksPath, sessions: map[*session]struct{}{}}
	if err := none.HackSetEnabled("xray", true); !errors.Is(err, ErrNotInGame) {
		t.Fatalf("without a saved world = %v, want ErrNotInGame", err)
	}
	if err := none.RunCommand(".panic"); err != nil {
		t.Fatalf("panic without a saved world: %v", err)
	}
}

func TestPickingAnXrayPresetTurnsItOnAndNamesIt(t *testing.T) {
	gd := minecraft.GameData{UseBlockNetworkIDHashes: true, EntityRuntimeID: 11}
	c, _, p := joinWithStores(t, gd, "realm:6", false, login.IdentityData{DisplayName: "Tester"}, profileStore(t), nil)
	for _, tc := range []struct{ line, state string }{
		{".xray nether", "On (Nether)"},
		{".xray storage", "On (Storage)"},
		{".xray search ancient debris", "On (Search: ancient_debris)"},
		{".xray all", "On (All ores)"},
		{".xray off", "Off (All ores)"},
	} {
		chat(t, c, tc.line)
		settle(t, c)
		if got := toolState(t, p, "xray"); got != tc.state {
			t.Errorf("after %s X-ray is %q, want %q", tc.line, got, tc.state)
		}
	}
}

func TestXrayAndHUDCommandsAnswerOnceAndDoWhatTheySay(t *testing.T) {
	gd := minecraft.GameData{UseBlockNetworkIDHashes: true, EntityRuntimeID: 11}
	c, _, p := joinWithStores(t, gd, "realm:7", false, login.IdentityData{DisplayName: "Tester"}, profileStore(t), nil)
	for _, tc := range []struct{ line, reply, tool, state string }{
		{".xray storage", "X-ray §aON§r: Storage. §e.xray all§r brings ores back.", "xray", "On (Storage)"},
		{".xray storage", "X-ray §aON§r: Storage. §e.xray all§r brings ores back.", "xray", "On (Storage)"},
		{".xray nether", "X-ray §aON§r: Nether.", "xray", "On (Nether)"},
		{".xray outline", "X-ray §aON§r: Nether.", "xray", "On (Nether)"},
		{".hud on", "Actionbar HUD §aON", "hud", "On"},
		{".hud on", "Actionbar HUD §aON", "hud", "On"},
		{".hud off", "Actionbar HUD §cOFF", "hud", "Off"},
		{".hud off", "Actionbar HUD §cOFF", "hud", "Off"},
		{".hud", "Actionbar HUD §aON", "hud", "On"},
		{".hud maybe", "Usage: .hud [on/off]", "hud", "On"},
	} {
		chat(t, c, tc.line)
		chat(t, c, ".ping")
		var got []string
		for {
			msg := next[*packet.Text](t, c).Message
			if strings.Contains(msg, "Ping to") {
				break
			}
			got = append(got, msg)
		}
		if len(got) != 1 || !strings.HasSuffix(got[0], tc.reply) {
			t.Errorf("%s answered %q, want just %q", tc.line, got, tc.reply)
		}
		if state := toolState(t, p, tc.tool); state != tc.state {
			t.Errorf("after %s %s is %q, want %q", tc.line, tc.tool, state, tc.state)
		}
	}
}

func TestPingIsTheRoundTrip(t *testing.T) {
	if got, ok := roundTrip(21 * time.Millisecond); !ok || got != 42*time.Millisecond {
		t.Fatalf("roundTrip(21ms) = %v %v, want 42ms", got, ok)
	}
	if _, ok := roundTrip(0); ok {
		t.Fatal("a connection that measured nothing must not show a ping")
	}
}

func TestImportingAMissingWaypointFileSaysWhichFolder(t *testing.T) {
	dir := t.TempDir()
	store, err := nav.NewWaypointStore(filepath.Join(dir, "waypoints.json"))
	if err != nil {
		t.Fatal(err)
	}
	c, _, _ := joinWithStores(t, minecraft.GameData{EntityRuntimeID: 11}, "realm:8", false, login.IdentityData{DisplayName: "Tester"}, profileStore(t), store)
	chat(t, c, ".wp import nosuch")
	if msg := next[*packet.Text](t, c).Message; !strings.Contains(msg, "there is no nosuch.json in "+dir) || strings.Contains(msg, "read waypoint import") {
		t.Fatalf("reply = %q", msg)
	}
}

func TestXrayFilterFor(t *testing.T) {
	storage, err := xrayFilterFor(defaultSessionXrayFilter(), "preset", "storage")
	if err != nil {
		t.Fatal(err)
	}
	for id, on := range storage.SelectedOres() {
		if on {
			t.Fatalf("Storage selects %s", id)
		}
	}
	custom, err := xrayFilterFor(storage, "preset", "custom")
	if err != nil || !custom.SelectedOres()["diamond"] {
		t.Fatalf("Custom from Storage: %v %v", custom.SelectedOres(), err)
	}
	one, err := xrayFilterFor(storage, "ore_diamond", "on")
	if err != nil || !one.SelectedOres()["diamond"] || one.SelectedOres()["iron"] {
		t.Fatalf("one ore: %v %v", one.SelectedOres(), err)
	}
	if f, err := xrayFilterFor(one, "search", "ancient debris"); err != nil || !strings.Contains(f.SearchBlock(), "ancient_debris") {
		t.Fatalf("search: %v", err)
	}
	if _, err := xrayFilterFor(one, "search", "no such block"); err == nil || !strings.Contains(err.Error(), "no such block") {
		t.Fatalf("unknown block: %v", err)
	}
	if f, err := xrayFilterFor(one, "search", ""); err != nil || f.Config().Preset != xray.PresetAll {
		t.Fatalf("clearing the search: %v", err)
	}
}

func TestXrayWithoutBlockHashesSaysWhy(t *testing.T) {
	profiles := profileStore(t)
	c, _, p := joinWithStores(t, minecraft.GameData{}, "realm:5", false, login.IdentityData{DisplayName: "Tester"}, profiles, nil)
	settle(t, c)
	if err := p.HackSetEnabled("xray", true); !errors.Is(err, errXrayUnsupported) {
		t.Fatalf("X-ray toggle = %v", err)
	}
	if err := p.HackSet("xray", "preset", "nether"); !errors.Is(err, errXrayUnsupported) {
		t.Fatalf("X-ray setting = %v", err)
	}
	chat(t, c, ".xray search no such block")
	if msg := next[*packet.Text](t, c).Message; !strings.Contains(msg, "block network ID hashes") {
		t.Fatalf("search reply = %q", msg)
	}
}

func TestUpdateConfigSettingsSavesThenApplies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"realm":"R"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Proxy{sessions: map[*session]struct{}{}}
	p.SetConfigPath(path)
	p.SetAliases(map[string]string{"old": ".hud"})

	if err := p.UpdateConfigSettings(map[string]string{"x": ".xray"}, map[string]string{"bad id": "mining"}); err == nil {
		t.Fatal("bad auto-preset accepted")
	}
	if p.Aliases()["old"] != ".hud" || len(p.AutoPresets()) != 0 {
		t.Fatalf("refused settings were applied: %v %v", p.Aliases(), p.AutoPresets())
	}
	if err := p.UpdateConfigSettings(map[string]string{"x": ".xray"}, nil); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(path)
	if err != nil || c.Aliases["x"] != ".xray" || c.Realm != "R" || p.Aliases()["x"] != ".xray" || p.Aliases()["old"] != "" {
		t.Fatalf("saved=%+v live=%v err=%v", c, p.Aliases(), err)
	}
}
