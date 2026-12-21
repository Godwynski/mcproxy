package proxy

import (
	"testing"

	"mcproxy/internal/config"
	"mcproxy/internal/hack"
)

func TestHackModuleInfosStatesAndSettings(t *testing.T) {
	infos := []hack.Info{
		{ID: "esp", Name: "ESP", Category: "Render", Description: "boxes", Enabled: true, Settings: map[string]string{"walls": "on"}},
		{ID: "fly", Name: "Fly", Category: "Movement", Enabled: false},
	}
	live := hackModuleInfos(infos, true)
	if len(live) != 2 {
		t.Fatalf("got %d entries", len(live))
	}
	if e := live[0]; e.ID != "hack_esp" || e.State != "On" || e.Command != ".t esp" || e.Category != "Hacks · Render" || e.Settings["walls"] != "on" || !e.Available || !e.ProxyControlled {
		t.Fatalf("unexpected live esp entry: %+v", e)
	}
	if live[1].State != "Off" {
		t.Fatalf("disabled module state = %q, want Off", live[1].State)
	}

	// Without a session the saved toggles are unknown, so every hack says to join first.
	for _, e := range hackModuleInfos(infos, false) {
		if e.State != "Join to use" {
			t.Fatalf("offline state = %q, want Join to use", e.State)
		}
	}
}

func TestDefaultCatalogIncludesEveryHack(t *testing.T) {
	cat := DefaultModuleCatalog(Target{ID: "realm:1", IsRealm: true, RealmID: 1}, config.DefaultProfile())
	ids := map[string]ModuleInfo{}
	for _, m := range cat {
		ids[m.ID] = m
	}
	for _, mod := range hack.All() {
		e, ok := ids["hack_"+mod.ID()]
		if !ok {
			t.Fatalf("default catalog missing hack %s", mod.ID())
		}
		if len(mod.Settings()) > 0 && len(e.Settings) != len(mod.Settings()) {
			t.Fatalf("%s: %d settings exposed, module has %d", mod.ID(), len(e.Settings), len(mod.Settings()))
		}
	}
	if _, ok := ids["xray"]; !ok {
		t.Fatal("built-in modules must still be listed")
	}
}

func TestWorldToolsShareTheRenderCategory(t *testing.T) {
	cat := DefaultModuleCatalog(Target{ID: "realm:1", IsRealm: true, RealmID: 1}, config.DefaultProfile())
	render := map[string]bool{}
	for _, m := range cat {
		if m.ID == "hostile_radar" {
			t.Fatalf("the .mods menu row must not be a module: %+v", m)
		}
		if m.Category == "Render" {
			render[m.ID] = true
		}
	}
	for _, id := range []string{"xray", "daylight", "clear_weather", "coordinates", "hud"} {
		if !render[id] {
			t.Errorf("%s is not in Render", id)
		}
	}
	for _, removed := range []string{"night_vision", "waypoints", "addon_nofall", "addon_killaura", "addon_glide"} {
		if render[removed] {
			t.Errorf("%s should not be in catalog", removed)
		}
	}
}
