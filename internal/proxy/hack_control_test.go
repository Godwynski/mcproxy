package proxy

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func findModule(items []ModuleInfo, id string) (ModuleInfo, bool) {
	for _, m := range items {
		if m.ID == id {
			return m, true
		}
	}
	return ModuleInfo{}, false
}

func TestHackControlsDriveTheLiveSession(t *testing.T) {
	addr, conns := fakeServer(t, minecraft.GameData{EntityRuntimeID: 42})
	p := startProxy(t, addr)

	// Nobody connected: controls refuse instead of silently doing nothing.
	if err := p.HackSetEnabled("fastmine", true); !errors.Is(err, ErrNotInGame) {
		t.Fatalf("toggle with no session: %v, want ErrNotInGame", err)
	}
	if err := p.RunCommand(".xray"); !errors.Is(err, ErrNotInGame) {
		t.Fatalf("command with no session: %v, want ErrNotInGame", err)
	}
	if err := p.HackSet("fastmine", "level", "4"); !errors.Is(err, ErrNotInGame) {
		t.Fatalf("set with no session: %v, want ErrNotInGame", err)
	}

	client := dial(t, p.Addr().String())
	if err := client.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	within(t, conns, "upstream join")

	// The session registers just after spawn; wait for it.
	deadline := time.Now().Add(timeout)
	for p.HackSet("fastmine", "level", "4") != nil {
		if time.Now().After(deadline) {
			t.Fatal("session never became controllable")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := p.HackSetEnabled("fastmine", true); err != nil {
		t.Fatal(err)
	}
	// The game really gets the effect and the chat notice.
	if fx := next[*packet.MobEffect](t, client); fx.EffectType != packet.EffectHaste || fx.Amplifier != 3 {
		t.Fatalf("effect = %+v, want Haste amplifier 3", fx)
	}
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Fast Mine") {
		t.Fatalf("chat = %q", msg)
	}

	m, ok := findModule(p.ActiveModuleCatalog(), "hack_fastmine")
	if !ok || m.State != "On" || m.HackID != "fastmine" || m.Settings["level"] != "4" {
		t.Fatalf("catalog entry = %+v", m)
	}
	if len(m.Controls) != 1 || m.Controls[0].Type != "int" || m.Controls[0].Min != 1 || m.Controls[0].Max != 10 || m.Controls[0].Value != "4" {
		t.Fatalf("controls = %+v, want one int slider 1..10 at 4", m.Controls)
	}

	// Quick-action commands run in game, with the reply in game chat; plain chat is refused.
	if err := p.RunCommand("hello everyone"); err == nil {
		t.Fatal("plain chat accepted as a command")
	}
	if err := p.RunCommand(".pos"); err != nil {
		t.Fatal(err)
	}
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "[proxy]") {
		t.Fatalf(".pos reply = %q", msg)
	}

	if err := p.HackSetEnabled("nosuchhack", true); err == nil {
		t.Fatal("unknown module accepted")
	}
	if err := p.HackSet("fastmine", "nosuch", "1"); err == nil {
		t.Fatal("unknown setting accepted")
	}
}

func TestOfflineHackConfigAppliesImmediatelyOnJoin(t *testing.T) {
	addr, conns := fakeServer(t, minecraft.GameData{EntityRuntimeID: 42})
	p := startProxy(t, addr)
	p.SetHacksPath(filepath.Join(t.TempDir(), "hacks.json"))

	// Logged out: hacks can be configured and tuned immediately via hacks.json.
	if err := p.HackSet("fastmine", "level", "5"); err != nil {
		t.Fatalf("offline HackSet: %v", err)
	}
	if err := p.HackSetEnabled("fastmine", true); err != nil {
		t.Fatalf("offline HackSetEnabled(fastmine): %v", err)
	}
	if err := p.HackSetEnabled("nofall", true); err != nil {
		t.Fatalf("offline HackSetEnabled(nofall): %v", err)
	}
	if err := p.HackSetEnabled("freecam", true); err == nil {
		t.Fatal("offline HackSetEnabled(freecam, true) should fail for transient module")
	}
	if err := p.HackSet("freecam", "speed", "0.25"); err != nil {
		t.Fatalf("offline HackSet(freecam.speed): %v", err)
	}
	// Non-panic live commands still require an active session.
	if err := p.RunCommand(".xray"); !errors.Is(err, ErrNotInGame) {
		t.Fatalf("offline .xray = %v, want ErrNotInGame", err)
	}

	// Catalog reflects saved offline states and transient metadata before joining.
	cat := p.ActiveModuleCatalog()
	fm, ok := findModule(cat, "hack_fastmine")
	if !ok || fm.State != "On" || fm.Settings["level"] != "5" || fm.Transient {
		t.Fatalf("offline catalog fastmine = %+v", fm)
	}
	fc, ok := findModule(cat, "hack_freecam")
	if !ok || fc.State != "Off" || !fc.Transient || fc.Settings["speed"] != "0.25" {
		t.Fatalf("offline catalog freecam = %+v", fc)
	}

	// Join through the proxy: pre-enabled FastMine must activate immediately on spawn without extra toggles.
	client := dial(t, p.Addr().String())
	if err := client.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	srv := within(t, conns, "upstream join")
	if fx := next[*packet.MobEffect](t, client); fx.EffectType != packet.EffectHaste || fx.Amplifier != 4 {
		t.Fatalf("join effect = %+v, want Haste amplifier 4 from pre-configured FastMine", fx)
	}
	if nf, ok := findModule(p.ActiveModuleCatalog(), "hack_nofall"); !ok || nf.State != "On" {
		t.Fatalf("live catalog nofall = %+v, want On", nf)
	}

	// Disconnect and wait for session teardown to finish.
	_ = client.Close()
	_ = srv.Close()
	deadline := time.Now().Add(timeout)
	for p.ActiveSessions() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("session did not tear down")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Offline edits after logout persist and .panic disables every saved module.
	if err := p.HackSetEnabled("fullbright", true); err != nil {
		t.Fatalf("post-logout enable fullbright: %v", err)
	}
	if fb, ok := findModule(p.ActiveModuleCatalog(), "hack_fullbright"); !ok || fb.State != "On" {
		t.Fatalf("post-logout catalog fullbright = %+v, want On", fb)
	}
	if err := p.RunCommand(".panic"); err != nil {
		t.Fatalf("offline .panic: %v", err)
	}
	for _, m := range p.ActiveModuleCatalog() {
		if m.HackID != "" && m.State == "On" {
			t.Fatalf("module %s still On after offline .panic", m.HackID)
		}
	}
}
