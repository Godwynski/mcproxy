package proxy

import (
	"errors"
	"strings"
	"testing"

	"mcproxy/internal/config"
	"mcproxy/internal/nav"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
)

func TestCopyWorldProfileOfflineAndLive(t *testing.T) {
	profiles := profileStore(t)
	on := true
	if err := profiles.Save("realm:1", config.WorldProfile{Xray: true, XrayPreset: "nether", Daylight: true, HUD: true, Coordinates: &on, Favorites: []string{"xray"}}); err != nil {
		t.Fatal(err)
	}
	offline := &Proxy{sessions: map[*session]struct{}{}, profiles: profiles, target: Target{ID: "realm:2"}}
	for from, want := range map[string]error{"realm:9": config.ErrProfileNotFound, "realm:2": config.ErrInvalidTargetID, "a b": config.ErrInvalidTargetID} {
		if _, err := offline.CopyWorldProfile(from); !errors.Is(err, want) {
			t.Errorf("copy %q: %v, want %v", from, err, want)
		}
	}
	if profiles.Has("realm:2") {
		t.Fatal("a refused copy wrote something")
	}
	if applied, err := offline.CopyWorldProfile("realm:1"); err != nil || applied || !profiles.Get("realm:2").Daylight {
		t.Fatalf("offline copy: applied=%v err=%v", applied, err)
	}
	current, items := offline.WorldProfiles()
	if current != "realm:2" || len(items) != 2 || items[0].ID != "realm:1" || items[1].ID != "realm:2" {
		t.Fatalf("list: %q %+v", current, items)
	}
	none := &Proxy{sessions: map[*session]struct{}{}, profiles: profiles}
	if _, err := none.CopyWorldProfile("realm:1"); !errors.Is(err, ErrNotInGame) {
		t.Fatalf("no world picked: %v", err)
	}

	gd := minecraft.GameData{UseBlockNetworkIDHashes: true, EntityRuntimeID: 11}
	c, _, p := joinWithStores(t, gd, "realm:3", false, login.IdentityData{DisplayName: "Tester"}, profiles, nil)
	settle(t, c)
	if applied, err := p.CopyWorldProfile("realm:1"); err != nil || !applied {
		t.Fatalf("live copy: applied=%v err=%v", applied, err)
	}
	settle(t, c)
	for tool, want := range map[string]string{"xray": "On", "daylight": "On", "hud": "On", "coordinates": "On"} {
		if got := toolState(t, p, tool); !strings.HasPrefix(got, want) {
			t.Errorf("%s = %q, want %q", tool, got, want)
		}
	}
	if got := profiles.Get("realm:3"); got.XrayPreset != "nether" || !got.Xray || len(got.Favorites) != 1 {
		t.Fatalf("saved after the live copy: %+v", got)
	}
}

func TestTrackingFollowsAnEditedWaypoint(t *testing.T) {
	client, p, saved := joinInTheEnd(t)
	settle(t, client)
	id := saved["Gateway"].ID
	x, y, z := float32(5), float32(6), float32(7)
	patch := nav.WaypointPatch{X: &x, Y: &y, Z: &z}
	if err := p.WorldSelectWaypoint("realm:9", id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := p.WorldUpdateWaypoint("realm:1", id, patch); err == nil {
		t.Fatal("an edit for another world was taken")
	}
	if _, err := p.WorldUpdateWaypoint("realm:9", id, patch); err != nil {
		t.Fatal(err)
	}
	for s := range p.sessions {
		s.mu.Lock()
		if s.selectedWP == nil || s.selectedWP.ID != id || s.selectedWP.X != 5 {
			t.Errorf("tracked = %+v", s.selectedWP)
		}
		s.mu.Unlock()
	}
}

func TestRenamePresetRepointsAutoPresets(t *testing.T) {
	p := &Proxy{hacksPath: t.TempDir() + "/hacks.json", sessions: map[*session]struct{}{}}
	if err := p.SavePreset("base"); err != nil {
		t.Fatal(err)
	}
	p.SetAutoPresets(map[string]string{"realm:1": "base", "realm:2": "other"})
	if err := p.RenamePreset("gone", "x"); err == nil {
		t.Fatal("renamed a missing preset")
	}
	if err := p.RenamePreset("base", "home"); err != nil {
		t.Fatal(err)
	}
	if got := p.AutoPresets(); got["realm:1"] != "home" || got["realm:2"] != "other" {
		t.Fatalf("auto presets = %v", got)
	}
}
