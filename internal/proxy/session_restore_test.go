package proxy

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/config"
	"mcproxy/internal/hack"
	"mcproxy/internal/nav"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
)

func liveSession(t *testing.T, p *Proxy) *session {
	t.Helper()
	eventually(t, "a session", func() bool { return p.activeSession() != nil })
	return p.activeSession()
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(timeout); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// A block search carried over a reconnect must not replace the ores the player saved.
func TestReconnectDuringABlockSearchKeepsTheSavedOres(t *testing.T) {
	profiles := profileStore(t)
	saved := config.WorldProfile{XrayPreset: "custom", XrayOres: map[string]bool{"diamond": true}}
	if err := profiles.Save("realm:5", saved); err != nil {
		t.Fatal(err)
	}
	search, err := searchFilter("ancient debris")
	if err != nil {
		t.Fatal(err)
	}
	s := newSession()
	s.profiles, s.target, s.outlines, s.nav = profiles, Target{ID: "realm:5"}, xray.NewOutlineTracker(), nav.NewTracker()
	s.xrayFilter = search
	s.restoreTools()

	s.mu.Lock()
	s.hudEnabled = true
	s.saveToolsLocked()
	s.mu.Unlock()
	got := profiles.Get("realm:5")
	if !got.HUD || got.XrayPreset != "custom" || len(got.XrayOres) != 1 || !got.XrayOres["diamond"] {
		t.Fatalf("saved = %+v, want the HUD on and the ores untouched", got)
	}
}

func TestPanicHidesWaypointLabelsAndTheChoiceIsKept(t *testing.T) {
	wps, err := nav.NewWaypointStore(filepath.Join(t.TempDir(), "w.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wps.Add("realm:5", "Home", 20, 64, 0, nav.DimensionOverworld); err != nil {
		t.Fatal(err)
	}
	profiles := profileStore(t)
	gd := minecraft.GameData{EntityRuntimeID: 10, PlayerPosition: mgl32.Vec3{0, 64, 0}, UseBlockNetworkIDHashes: true}
	id := login.IdentityData{DisplayName: "T"}
	drawn := func(s *session) int { // as the once-a-second redraw does it
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.syncBeaconsLocked(); err != nil {
			t.Error(err)
		}
		return len(s.beacons.active)
	}
	rejoin := func(p *Proxy) (*minecraft.Conn, *Proxy) {
		if p != nil {
			p.Close()
		}
		c, _, next := joinWithStores(t, gd, "realm:5", false, id, profiles, wps)
		liveSession(t, next)
		return c, next
	}

	c, p := rejoin(nil)
	if !p.WorldBeaconsEnabled() || drawn(p.activeSession()) != 1 {
		t.Fatal("labels are on by default")
	}
	act(t, c, ".panic")
	if p.WorldBeaconsEnabled() || drawn(p.activeSession()) != 0 {
		t.Fatal("the labels came back after panic")
	}
	c, p = rejoin(p)
	if p.WorldBeaconsEnabled() {
		t.Fatal("off was forgotten on the next join")
	}
	act(t, c, ".wp beacons on")
	_, p = rejoin(p)
	if !p.WorldBeaconsEnabled() {
		t.Fatal("on was forgotten on the next join")
	}

	// Copying another world's setup takes its choice, also in a running game.
	if err := profiles.Save("realm:6", config.WorldProfile{HideWaypointLabels: true}); err != nil {
		t.Fatal(err)
	}
	if applied, err := p.CopyWorldProfile("realm:6"); err != nil || !applied || p.WorldBeaconsEnabled() {
		t.Fatalf("copy: applied=%v err=%v labels=%v", applied, err, p.WorldBeaconsEnabled())
	}

	// Panic with no game running covers them too.
	if err := profiles.Save("realm:7", config.WorldProfile{}); err != nil {
		t.Fatal(err)
	}
	offline := &Proxy{hacksPath: filepath.Join(t.TempDir(), "hacks.json"), sessions: map[*session]struct{}{}, profiles: profiles, target: Target{ID: "realm:7"}}
	if err := offline.RunCommand(".panic"); err != nil || !profiles.Get("realm:7").HideWaypointLabels {
		t.Fatalf("offline panic: err=%v saved=%+v", err, profiles.Get("realm:7"))
	}
}

// The preset a world loads by itself may set tasks up, but only the player starts one.
func TestAutoPresetOnJoinStartsNoTask(t *testing.T) {
	dir := t.TempDir()
	const presets = `{"version":1,"presets":{"p":{"modules":{
		"autowalk":{"enabled":true,"settings":{"mode":"packet"}},"freecam":{"enabled":true},
		"diamondminer":{"enabled":true},"fullbright":{"enabled":true}}}}}`
	if err := os.WriteFile(filepath.Join(dir, "presets.json"), []byte(presets), 0o600); err != nil {
		t.Fatal(err)
	}
	m := hack.NewManager(&stubHackCtx{}, hack.NewWorld(minecraft.GameData{EntityRuntimeID: 1, EntityUniqueID: 1}), filepath.Join(dir, "hacks.json"), hack.All())
	defer m.Stop()
	p := &Proxy{sessions: map[*session]struct{}{}}
	p.SetAutoPresets(map[string]string{"realm:42": "p"})
	on := func(id string) bool {
		mod, ok := m.Module(id)
		if !ok {
			t.Fatalf("no module %s", id)
		}
		return mod.Enabled()
	}

	p.applyAutoPreset(&session{target: Target{ID: "realm:42"}, hacks: m})
	for _, id := range []string{"autowalk", "freecam", "diamondminer"} {
		if on(id) {
			t.Errorf("%s started by itself on join", id)
		}
	}
	if !on("fullbright") {
		t.Error("the preset's ordinary modules must come on")
	}
	for _, in := range m.Infos() {
		if in.ID == "autowalk" && in.Settings["mode"] != "packet" {
			t.Errorf("autowalk mode = %q, want the preset's", in.Settings["mode"])
		}
	}
	if _, err := m.LoadPreset("p"); err != nil || !on("diamondminer") {
		t.Errorf("loading it by hand must start them: err=%v", err)
	}
}

func joinWithMacros(t *testing.T, macros string, profiles *config.ProfileStore) (*minecraft.Conn, *Proxy) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(macros), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hacks.json"), []byte(`{"modules":{"macro":{"enabled":true}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	addr, _ := fakeServer(t, minecraft.GameData{EntityRuntimeID: 10, UseBlockNetworkIDHashes: true})
	p := startProxyTarget(t, Target{ID: "realm:5", Name: "T", Resolve: func(context.Context) (minecraft.Network, string, error) {
		return minecraft.RakNet{Logger: slog.New(slog.DiscardHandler)}, addr, nil
	}})
	p.SetHacksPath(filepath.Join(dir, "hacks.json"))
	p.SetStores(profiles, nil)
	c := dial(t, p.Addr().String())
	if err := c.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	liveSession(t, p)
	return c, p
}

func TestMacroStepsReachTheSessionsOwnActions(t *testing.T) {
	profiles := profileStore(t)
	err := profiles.Save("realm:5", config.WorldProfile{HUD: true})
	if err != nil {
		t.Fatal(err)
	}
	c, p := joinWithMacros(t, `{"macros":[
		{"name":"join","trigger":{"type":"on_join"},"steps":[{"type":"cmd","cmd":".daylight on"}]},
		{"name":"weather","steps":[{"type":"cmd","cmd":".weather on"}]},
		{"name":"panic","steps":[{"type":"cmd","cmd":".panic"}]},
		{"name":"cut","steps":[{"type":"cmd","cmd":".cut now"}]}]}`, profiles)

	eventually(t, "the join macro", func() bool { return profiles.Get("realm:5").Daylight })
	if got := profiles.Get("realm:5"); !got.HUD {
		t.Fatalf("the join macro lost the saved tools: %+v", got)
	}
	if err := p.MacroRun("weather"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "clear weather", func() bool { return profiles.Get("realm:5").ClearWeather })
	if err := p.MacroRun("panic"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "panic", func() bool {
		got := profiles.Get("realm:5")
		return !got.Daylight && !got.ClearWeather && !got.HUD
	})
	for _, st := range p.MacroStatus() {
		if st.LastError != "" {
			t.Errorf("%s: %s", st.Name, st.LastError)
		}
	}
	if err := p.MacroRun("cut"); err != nil { // panic switched the module off
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(timeout))
	for err == nil {
		_, err = c.ReadPacket()
	}
	if !strings.Contains(err.Error(), "Cut at") {
		t.Fatalf("disconnected with %v", err)
	}
	eventually(t, "the session to finish saving", func() bool { return p.ActiveSessions() == 0 })
}
