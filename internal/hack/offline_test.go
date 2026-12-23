package hack

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func findInfo(infos []Info, id string) (Info, bool) {
	for _, in := range infos {
		if in.ID == id {
			return in, true
		}
	}
	return Info{}, false
}

func TestOfflineToggleSettingPanicAndJoin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")

	// Empty path must fail loudly instead of silently doing nothing.
	if err := SetEnabledFile("", "fastmine", true); !errors.Is(err, ErrNoConfigPath) {
		t.Fatalf("empty path toggle = %v, want ErrNoConfigPath", err)
	}
	if err := SetSettingFile("", "fastmine", "level", "4"); !errors.Is(err, ErrNoConfigPath) {
		t.Fatalf("empty path set = %v, want ErrNoConfigPath", err)
	}
	if err := PanicFile(""); !errors.Is(err, ErrNoConfigPath) {
		t.Fatalf("empty path panic = %v, want ErrNoConfigPath", err)
	}

	// Before any file exists, SavedInfos reports defaults + transient flags.
	initial := SavedInfos(path)
	if fm, ok := findInfo(initial, "fastmine"); !ok || fm.Enabled || fm.Transient {
		t.Fatalf("initial fastmine = %+v", fm)
	}
	if fc, ok := findInfo(initial, "freecam"); !ok || fc.Enabled || !fc.Transient {
		t.Fatalf("initial freecam = %+v, want transient=true", fc)
	}

	// Configure modules and settings while offline.
	if err := SetEnabledFile(path, "fastmine", true); err != nil {
		t.Fatalf("enable fastmine: %v", err)
	}
	if err := SetSettingFile(path, "fastmine", "level", "5"); err != nil {
		t.Fatalf("set fastmine.level: %v", err)
	}
	if err := SetEnabledFile(path, "lavaguard", true); err != nil {
		t.Fatalf("enable lavaguard: %v", err)
	}
	if err := SetSettingFile(path, "autoleave", "health", "10"); err != nil {
		t.Fatalf("set autoleave.health: %v", err)
	}

	// Transient modules cannot be pre-enabled offline, but their settings are editable.
	if err := SetEnabledFile(path, "freecam", true); err == nil {
		t.Fatal("expected error pre-enabling transient module freecam offline")
	}
	if err := SetEnabledFile(path, "freecam", false); err != nil {
		t.Fatalf("disabling transient module offline should succeed: %v", err)
	}
	if err := SetSettingFile(path, "freecam", "speed", "0.25"); err != nil {
		t.Fatalf("set freecam.speed offline: %v", err)
	}

	// Invalid module, setting, or value must fail without losing saved changes.
	if err := SetEnabledFile(path, "nosuchmod", true); err == nil {
		t.Fatal("expected error for unknown module")
	}
	if err := SetSettingFile(path, "fastmine", "nosuch", "1"); err == nil {
		t.Fatal("expected error for unknown setting")
	}
	if err := SetSettingFile(path, "fastmine", "level", "notanint"); err == nil {
		t.Fatal("expected error for invalid int value")
	}

	saved := SavedInfos(path)
	fm, _ := findInfo(saved, "fastmine")
	if !fm.Enabled || fm.Settings["level"] != "5" {
		t.Fatalf("saved fastmine = %+v, want enabled level=5", fm)
	}
	lg, _ := findInfo(saved, "lavaguard")
	if !lg.Enabled {
		t.Fatalf("saved lavaguard = %+v, want enabled", lg)
	}
	al, _ := findInfo(saved, "autoleave")
	if al.Enabled || al.Settings["health"] != "10" {
		t.Fatalf("saved autoleave = %+v, want disabled health=10", al)
	}
	fc, _ := findInfo(saved, "freecam")
	if fc.Enabled || fc.Settings["speed"] != "0.25" {
		t.Fatalf("saved freecam = %+v, want disabled speed=0.25", fc)
	}

	// Joining a real session loads the offline config and runs OnEnable immediately.
	ctx := &fakeCtx{}
	mgr := NewManager(ctx, testWorld(), path, All())
	mgr.Start()
	modFM, _ := mgr.Module("fastmine")
	if !modFM.Enabled() {
		t.Fatal("fastmine was not enabled on join")
	}
	effects := sentTo[*packet.MobEffect](ctx.toClient)
	foundHaste := false
	for _, fx := range effects {
		if fx.EffectType == packet.EffectHaste && fx.Amplifier == 4 {
			foundHaste = true
		}
	}
	if !foundHaste {
		t.Fatalf("expected Haste amplifier 4 sent on join, got %+v", effects)
	}
	modFC, _ := mgr.Module("freecam")
	if modFC.Enabled() {
		t.Fatal("transient freecam must stay off on join")
	}
	mgr.Stop()
	if !mgr.Stopped() {
		t.Fatal("Stopped() should be true after Stop()")
	}

	// PanicFile disables all modules while preserving custom settings.
	if err := PanicFile(path); err != nil {
		t.Fatalf("PanicFile: %v", err)
	}
	afterPanic := SavedInfos(path)
	for _, in := range afterPanic {
		if in.Enabled {
			t.Fatalf("module %s still enabled after PanicFile", in.ID)
		}
	}
	fmAfter, _ := findInfo(afterPanic, "fastmine")
	if fmAfter.Settings["level"] != "5" {
		t.Fatalf("PanicFile lost fastmine.level: %+v", fmAfter)
	}
}

func TestOfflinePresetsSaveLoadAndTransientWarning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")

	if err := SetEnabledFile(path, "lavaguard", true); err != nil {
		t.Fatal(err)
	}
	if err := SetEnabledFile(path, "fastmine", true); err != nil {
		t.Fatal(err)
	}
	if err := SetSettingFile(path, "fastmine", "level", "6"); err != nil {
		t.Fatal(err)
	}
	if err := SavePresetFile(path, "rescue", map[string]bool{"xray": true, "hud": false}); err != nil {
		t.Fatalf("SavePresetFile: %v", err)
	}

	if err := PanicFile(path); err != nil {
		t.Fatal(err)
	}
	if err := SetSettingFile(path, "fastmine", "level", "1"); err != nil {
		t.Fatal(err)
	}

	warnings, world, err := LoadPresetFile(path, "rescue")
	if err != nil {
		t.Fatalf("LoadPresetFile: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if on, ok := world["hud"]; !world["xray"] || !ok || on {
		t.Fatalf("world tools saved offline came back as %v", world)
	}
	saved := SavedInfos(path)
	lg, _ := findInfo(saved, "lavaguard")
	fm, _ := findInfo(saved, "fastmine")
	if !lg.Enabled || !fm.Enabled || fm.Settings["level"] != "6" {
		t.Fatalf("after LoadPresetFile: lavaguard=%+v fastmine=%+v", lg, fm)
	}

	// Preset with a transient module enabled skips enabling it offline with a warning.
	liveMgr := NewManager(&fakeCtx{}, testWorld(), path, All())
	liveMgr.Start()
	_ = liveMgr.SetEnabled("freecam", true)
	if err := liveMgr.SavePreset("with_transient"); err != nil {
		t.Fatal(err)
	}
	liveMgr.Stop()

	warnings, _, err = LoadPresetFile(path, "with_transient")
	if err != nil {
		t.Fatalf("LoadPresetFile(with_transient): %v", err)
	}
	foundWarn := false
	for _, w := range warnings {
		if strings.Contains(w, "freecam") {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("expected transient warning for freecam, got %v", warnings)
	}
	fc, _ := findInfo(SavedInfos(path), "freecam")
	if fc.Enabled {
		t.Fatal("freecam must remain disabled after offline preset load")
	}

	if _, _, err := LoadPresetFile(path, "missing"); !errors.Is(err, ErrPresetNotFound) {
		t.Fatalf("missing preset = %v, want ErrPresetNotFound", err)
	}
	if err := SavePresetFile(path, "../bad", nil); !errors.Is(err, ErrInvalidPresetName) {
		t.Fatalf("bad name = %v, want ErrInvalidPresetName", err)
	}
}
