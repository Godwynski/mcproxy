package proxy

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/config"
	"mcproxy/internal/hack"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type stubHackCtx struct {
	said []string
}

func (c *stubHackCtx) SendToServer(packet.Packet) error { return nil }
func (c *stubHackCtx) SendToClient(packet.Packet) error { return nil }
func (c *stubHackCtx) Say(msg string) error {
	c.said = append(c.said, msg)
	return nil
}

func TestAutoPresetAppliedOnJoin(t *testing.T) {
	hacksPath := filepath.Join(t.TempDir(), "hacks.json")
	w := hack.NewWorld(minecraft.GameData{EntityRuntimeID: 1, EntityUniqueID: 1})

	// Seed a saved preset with fullbright enabled.
	seed := hack.NewManager(&stubHackCtx{}, w, hacksPath, hack.All())
	if err := seed.SetEnabled("fullbright", true); err != nil {
		t.Fatal(err)
	}
	if err := seed.SavePreset("night"); err != nil {
		t.Fatal(err)
	}
	seed.Stop()

	p := &Proxy{hacksPath: hacksPath, sessions: map[*session]struct{}{}}
	p.SetAutoPresets(map[string]string{
		"realm:42":           "night",
		"play.example.net:1": "night",
	})

	// Matching Realm target loads preset.
	fresh1 := hack.NewManager(&stubHackCtx{}, w, hacksPath, hack.All())
	defer fresh1.Stop()
	s1 := &session{target: Target{ID: "realm:42", IsRealm: true, RealmID: 42}, hacks: fresh1}
	p.applyAutoPreset(s1)
	fb, _ := fresh1.Module("fullbright")
	if !fb.Enabled() {
		t.Fatalf("expected fullbright enabled via realm:42 auto-preset")
	}

	// Matching server address (by Name) loads preset.
	fresh2 := hack.NewManager(&stubHackCtx{}, w, hacksPath, hack.All())
	defer fresh2.Stop()
	s2 := &session{target: Target{ID: "server:play.example.net:1", Name: "play.example.net:1"}, hacks: fresh2}
	p.applyAutoPreset(s2)
	fb2, _ := fresh2.Module("fullbright")
	if !fb2.Enabled() {
		t.Fatalf("expected fullbright enabled via server address auto-preset")
	}

	// Unmapped target leaves fullbright off.
	fresh3 := hack.NewManager(&stubHackCtx{}, w, hacksPath, hack.All())
	defer fresh3.Stop()
	s3 := &session{target: Target{ID: "realm:99", IsRealm: true, RealmID: 99}, hacks: fresh3}
	p.applyAutoPreset(s3)
	fb3, _ := fresh3.Module("fullbright")
	if fb3.Enabled() {
		t.Fatalf("unmapped target should not load preset")
	}

	// Missing preset name is a safe no-op.
	p.SetAutoPresets(map[string]string{"realm:99": "does_not_exist"})
	p.applyAutoPreset(s3)
	if fb3.Enabled() {
		t.Fatalf("missing preset should leave state unchanged")
	}
}

func TestProxyAliasExpansionAndHotUpdate(t *testing.T) {
	hacksPath := filepath.Join(t.TempDir(), "hacks.json")
	w := hack.NewWorld(minecraft.GameData{EntityRuntimeID: 1, EntityUniqueID: 1})
	hctx := &stubHackCtx{}
	mgr := hack.NewManager(hctx, w, hacksPath, hack.All())
	defer mgr.Stop()

	p := &Proxy{hacksPath: hacksPath, sessions: map[*session]struct{}{}}
	p.SetAliases(map[string]string{
		"fb":   ".t fullbright",
		"loop": ".loop",
	})
	s := &session{hacks: mgr, expandAlias: p.expandAlias}

	if err := s.command(".fb"); err != nil {
		t.Fatalf(".fb command: %v", err)
	}
	fb, _ := mgr.Module("fullbright")
	if !fb.Enabled() {
		t.Fatalf("alias .fb did not toggle fullbright")
	}

	// Hot-update aliases: rebind .fb to turn it back off via .preset save/list.
	p.SetAliases(map[string]string{"pl": ".preset list"})
	if err := s.command(".pl"); err != nil {
		t.Fatalf(".pl command: %v", err)
	}
	if len(hctx.said) == 0 || !strings.Contains(hctx.said[len(hctx.said)-1], "No presets") {
		t.Fatalf("hot-updated alias output = %v", hctx.said)
	}
}

func TestProxyPresetsWithoutActiveSession(t *testing.T) {
	hacksPath := filepath.Join(t.TempDir(), "hacks.json")
	w := hack.NewWorld(minecraft.GameData{EntityRuntimeID: 1, EntityUniqueID: 1})
	seed := hack.NewManager(&stubHackCtx{}, w, hacksPath, hack.All())
	if err := seed.SetEnabled("fullbright", true); err != nil {
		t.Fatal(err)
	}
	_ = seed.SavePreset("base")
	seed.Stop()

	p := &Proxy{hacksPath: hacksPath, sessions: map[*session]struct{}{}}
	p.SetConfiguredTargets([]config.TargetConfig{{Name: "main", RemoteAddr: "a:1", Default: true}}, "main")

	// With hacksPath configured, SavePreset and LoadPreset work offline on hacks.json.
	if err := p.HackSetEnabled("fullbright", false); err != nil {
		t.Fatalf("offline HackSetEnabled: %v", err)
	}
	if err := p.SavePreset("dark"); err != nil {
		t.Fatalf("SavePreset offline: %v", err)
	}
	if _, err := p.LoadPreset("base"); err != nil {
		t.Fatalf("LoadPreset offline: %v", err)
	}
	fb, ok := findModule(p.ActiveModuleCatalog(), "hack_fullbright")
	if !ok || fb.State != "On" {
		t.Fatalf("LoadPreset offline did not arm fullbright: %+v", fb)
	}
	list, err := p.ListPresets()
	if err != nil || len(list) != 2 || list[0] != "base" || list[1] != "dark" {
		t.Fatalf("ListPresets offline = %v, err=%v", list, err)
	}
	if err := p.DeletePreset("base"); err != nil {
		t.Fatalf("DeletePreset offline: %v", err)
	}
	if id, name := p.CurrentWorld(); id != "" || name != "" {
		t.Fatalf("a world before one is picked: %q %q", id, name)
	}
	p.target = Target{ID: "realm:7", Name: "Realm Home"}
	if id, name := p.CurrentWorld(); id != "realm:7" || name != "Realm Home" {
		t.Fatalf("CurrentWorld = %q %q", id, name)
	}
	targets, active := p.ConfiguredTargets()
	if len(targets) != 1 || active != "main" {
		t.Fatalf("ConfiguredTargets = %+v active=%q", targets, active)
	}

	// Without hacksPath, SavePreset and LoadPreset still refuse offline with ErrNotInGame.
	noPath := &Proxy{sessions: map[*session]struct{}{}}
	if err := noPath.SavePreset("x"); !errors.Is(err, ErrNotInGame) {
		t.Fatalf("SavePreset without path = %v, want ErrNotInGame", err)
	}
	if _, err := noPath.LoadPreset("base"); !errors.Is(err, ErrNotInGame) {
		t.Fatalf("LoadPreset without path = %v, want ErrNotInGame", err)
	}
}
