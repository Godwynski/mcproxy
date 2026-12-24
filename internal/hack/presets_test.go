package hack

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPresetsSaveLoadListDeleteDisk(t *testing.T) {
	dir := t.TempDir()
	hacksPath := filepath.Join(dir, "hacks.json")
	ctx := &fakeCtx{}
	w := testWorld()
	a := newMgrTestMod("alpha", "Alpha", CatCombat)
	b := newMgrTestMod("beta", "Beta", CatMovement)
	m := NewManager(ctx, w, hacksPath, []Module{a, b})

	// Configure alpha ON with custom settings, beta OFF.
	if err := m.SetEnabled("alpha", true); err != nil {
		t.Fatal(err)
	}
	if err := m.Set("alpha", "speed", "25"); err != nil {
		t.Fatal(err)
	}
	if err := m.Set("alpha", "mode", "Safe"); err != nil {
		t.Fatal(err)
	}
	if err := m.SavePreset("mining_1"); err != nil {
		t.Fatalf("SavePreset: %v", err)
	}

	// Verify presets.json exists next to hacks.json and no temp files remain.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	foundPresets := false
	for _, e := range entries {
		if e.Name() == "presets.json" {
			foundPresets = true
		}
		if strings.HasPrefix(e.Name(), ".presets-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
	if !foundPresets {
		t.Fatalf("presets.json not created next to hacks.json")
	}

	// Mutate live state, then save a second preset.
	_ = m.SetEnabled("alpha", false)
	_ = m.SetEnabled("beta", true)
	_ = m.Set("alpha", "speed", "5")
	_ = m.SavePreset("pvp")

	names, err := m.ListPresets()
	if err != nil || strings.Join(names, ",") != "mining_1,pvp" {
		t.Fatalf("ListPresets = %v, err=%v", names, err)
	}

	// Load mining_1 and verify state is restored.
	warnings, err := m.LoadPreset("mining_1")
	if err != nil || len(warnings) != 0 {
		t.Fatalf("LoadPreset: warnings=%v err=%v", warnings, err)
	}
	if !a.Enabled() || b.Enabled() || a.speed.Value != 25 || a.mode.String() != "Safe" {
		t.Fatalf("state not restored: a.on=%v b.on=%v speed=%v mode=%s", a.Enabled(), b.Enabled(), a.speed.Value, a.mode.String())
	}

	// Delete preset and confirm removal.
	if err := m.DeletePreset("pvp"); err != nil {
		t.Fatalf("DeletePreset: %v", err)
	}
	if err := m.DeletePreset("pvp"); !errors.Is(err, ErrPresetNotFound) {
		t.Fatalf("delete missing preset: got %v, want ErrPresetNotFound", err)
	}

	// Standalone file helpers work without a Manager.
	fileNames, err := ListPresetsFile(hacksPath)
	if err != nil || strings.Join(fileNames, ",") != "mining_1" {
		t.Fatalf("ListPresetsFile = %v, err=%v", fileNames, err)
	}
	if err := DeletePresetFile(hacksPath, "mining_1"); err != nil {
		t.Fatalf("DeletePresetFile: %v", err)
	}
	fileNames, err = ListPresetsFile(hacksPath)
	if err != nil || len(fileNames) != 0 {
		t.Fatalf("after delete ListPresetsFile = %v, err=%v", fileNames, err)
	}
}

func TestPresetsUnknownModulesAndSettingsReported(t *testing.T) {
	dir := t.TempDir()
	hacksPath := filepath.Join(dir, "hacks.json")
	presetsPath := PresetsPath(hacksPath)
	raw := `{
		"version": 1,
		"presets": {
			"legacy": {
				"modules": {
					"alpha": {"enabled": true, "settings": {"speed": "30", "ghost_setting": "1", "count": "notanint"}},
					"removed_mod": {"enabled": true, "settings": {"x": "1"}}
				}
			}
		}
	}`
	if err := os.WriteFile(presetsPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := &fakeCtx{}
	a := newMgrTestMod("alpha", "Alpha", CatCombat)
	b := newMgrTestMod("beta", "Beta", CatMovement)
	m := NewManager(ctx, testWorld(), hacksPath, []Module{a, b})
	_ = m.SetEnabled("beta", true)

	warnings, err := m.LoadPreset("legacy")
	if err != nil {
		t.Fatalf("LoadPreset: %v", err)
	}
	if !a.Enabled() || b.Enabled() || a.speed.Value != 30 {
		t.Fatalf("valid parts not applied: a.on=%v b.on=%v speed=%v", a.Enabled(), b.Enabled(), a.speed.Value)
	}
	joined := strings.Join(warnings, " | ")
	for _, want := range []string{"removed_mod", "ghost_setting", "alpha.count"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("warnings %q missing %q", joined, want)
		}
	}
}

func TestPresetNameValidationAndErrors(t *testing.T) {
	m := NewManager(&fakeCtx{}, testWorld(), "", []Module{newMgrTestMod("alpha", "Alpha", CatCombat)})
	badNames := []string{"", " ", " lead", "trail ", "two  spaces", "tab\there", "../escape", "a/b", "a.b", strings.Repeat("a", 49)}
	for _, name := range badNames {
		if err := m.SavePreset(name); !errors.Is(err, ErrInvalidPresetName) {
			t.Fatalf("SavePreset(%q) = %v, want ErrInvalidPresetName", name, err)
		}
		if _, err := m.LoadPreset(name); !errors.Is(err, ErrInvalidPresetName) {
			t.Fatalf("LoadPreset(%q) = %v, want ErrInvalidPresetName", name, err)
		}
		if err := m.DeletePreset(name); !errors.Is(err, ErrInvalidPresetName) {
			t.Fatalf("DeletePreset(%q) = %v, want ErrInvalidPresetName", name, err)
		}
	}

	if _, err := m.LoadPreset("nope"); !errors.Is(err, ErrPresetNotFound) {
		t.Fatalf("LoadPreset missing = %v, want ErrPresetNotFound", err)
	}

	// Stopped manager refuses save/load.
	m.Stop()
	if err := m.SavePreset("ok"); !errors.Is(err, errStopped) {
		t.Fatalf("stopped SavePreset = %v, want errStopped", err)
	}
	if _, err := m.LoadPreset("ok"); !errors.Is(err, errStopped) {
		t.Fatalf("stopped LoadPreset = %v, want errStopped", err)
	}
}

func TestPresetChatCommands(t *testing.T) {
	ctx := &fakeCtx{}
	a := newMgrTestMod("alpha", "Alpha", CatCombat)
	m := NewManager(ctx, testWorld(), filepath.Join(t.TempDir(), "hacks.json"), []Module{a})

	run := func(line string) string {
		t.Helper()
		before := len(ctx.said)
		handled, err := m.Command(line)
		if !handled || err != nil {
			t.Fatalf("Command(%q): handled=%v err=%v", line, handled, err)
		}
		if len(ctx.said) <= before {
			return ""
		}
		return ctx.said[len(ctx.said)-1]
	}

	if got := run(".preset list"); !strings.Contains(got, "No presets") {
		t.Fatalf("empty list: %q", got)
	}
	_ = m.SetEnabled("alpha", true)
	if got := run(".preset save night"); !strings.Contains(got, `Saved preset "night"`) {
		t.Fatalf("save: %q", got)
	}
	if got := run(".preset list"); !strings.Contains(got, "night") {
		t.Fatalf("list: %q", got)
	}
	_ = m.SetEnabled("alpha", false)
	if got := run(".preset load night"); !strings.Contains(got, `Loaded preset "night"`) || !a.Enabled() {
		t.Fatalf("load: %q enabled=%v", got, a.Enabled())
	}
	if got := run(".preset save my base 2"); !strings.Contains(got, `Saved preset "my base 2"`) {
		t.Fatalf("a name of several words: %q", got)
	}
	if got := run(".preset load  my   base 2"); !strings.Contains(got, `Loaded preset "my base 2"`) {
		t.Fatalf("load a name of several words: %q", got)
	}
	if got := run(".preset delete my base 2"); !strings.Contains(got, `Deleted preset "my base 2"`) {
		t.Fatalf("delete a name of several words: %q", got)
	}
	if got := run(".preset delete night"); !strings.Contains(got, `Deleted preset "night"`) {
		t.Fatalf("delete: %q", got)
	}
	if got := run(".preset bogus"); !strings.Contains(got, "unknown action") {
		t.Fatalf("bogus: %q", got)
	}
}

func TestPresetSummariesFileAndMemory(t *testing.T) {
	// Empty hacksPath returns empty slice without error.
	if got, err := PresetSummariesFile(""); err != nil || len(got) != 0 {
		t.Fatalf("PresetSummariesFile(\"\") = %v, %v", got, err)
	}

	// File-backed summaries.
	dir := t.TempDir()
	hacksPath := filepath.Join(dir, "hacks.json")
	a := newMgrTestMod("alpha", "Alpha", CatCombat)
	b := newMgrTestMod("beta", "Beta", CatMovement)
	m := NewManager(&fakeCtx{}, testWorld(), hacksPath, []Module{a, b})
	_ = m.SetEnabled("alpha", true)
	_ = m.Set("alpha", "speed", "12")
	if err := m.SavePreset("combat"); err != nil {
		t.Fatal(err)
	}
	_ = m.SetEnabled("alpha", false)
	_ = m.SetEnabled("beta", true)
	if err := m.SavePreset("travel"); err != nil {
		t.Fatal(err)
	}

	summaries, err := PresetSummariesFile(hacksPath)
	if err != nil {
		t.Fatalf("PresetSummariesFile: %v", err)
	}
	if len(summaries) != 2 || summaries[0].Name != "combat" || summaries[1].Name != "travel" {
		t.Fatalf("unexpected summaries: %+v", summaries)
	}
	if strings.Join(summaries[0].Enabled, ",") != "alpha" || summaries[0].Settings["alpha"]["speed"] != "12" {
		t.Fatalf("combat summary = %+v", summaries[0])
	}
	if strings.Join(summaries[1].Enabled, ",") != "beta" {
		t.Fatalf("travel summary = %+v", summaries[1])
	}

	// In-memory manager summaries.
	mem := NewManager(&fakeCtx{}, testWorld(), "", []Module{
		newMgrTestMod("alpha", "Alpha", CatCombat),
		newMgrTestMod("beta", "Beta", CatMovement),
	})
	_ = mem.SetEnabled("alpha", true)
	_ = mem.SetEnabled("beta", true)
	if err := mem.SavePreset("both"); err != nil {
		t.Fatal(err)
	}
	memSums, err := mem.PresetSummaries()
	if err != nil || len(memSums) != 1 || strings.Join(memSums[0].Enabled, ",") != "alpha,beta" {
		t.Fatalf("mem PresetSummaries = %+v, err=%v", memSums, err)
	}
}
