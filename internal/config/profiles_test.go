package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func TestProfileStoreIsolationAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	store, err := OpenProfileStore(path)
	if err != nil {
		t.Fatal(err)
	}

	// Unseen target returns clean default profile.
	def := store.Get("realm:100")
	if def.XrayPreset != "all" || def.Coordinates != nil || def.Daylight || def.ClearWeather || def.NightVision || def.HUD {
		t.Fatalf("unexpected default profile: %+v", def)
	}

	// Saving profile for realm:100 must NOT affect realm:200.
	p1 := WorldProfile{
		XrayPreset:   "nether",
		XrayOres:     map[string]bool{"ancient_debris": true, "nether_quartz": false},
		Coordinates:  boolPtr(false),
		Daylight:     true,
		ClearWeather: true,
		NightVision:  false,
		HUD:          true,
		Favorites:    []string{"xray", "hud"},
	}
	if err := store.Save("realm:100", p1); err != nil {
		t.Fatal(err)
	}

	other := store.Get("realm:200")
	if other.XrayPreset != "all" || other.Coordinates != nil || other.Daylight || other.HUD {
		t.Fatalf("realm:100 leaked into realm:200: %+v", other)
	}

	// Mutating the returned copy must not mutate stored state.
	got := store.Get("realm:100")
	got.XrayOres["ancient_debris"] = false
	got.Favorites[0] = "tampered"
	gotAgain := store.Get("realm:100")
	if !gotAgain.XrayOres["ancient_debris"] || gotAgain.Favorites[0] != "xray" {
		t.Fatalf("returned profile aliased internal state: %+v", gotAgain)
	}

	// Reopening from disk preserves exact data.
	reopened, err := OpenProfileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	loaded := reopened.Get("realm:100")
	if loaded.XrayPreset != "nether" || loaded.Coordinates == nil || *loaded.Coordinates != false ||
		!loaded.Daylight || !loaded.ClearWeather || loaded.NightVision || !loaded.HUD ||
		!loaded.XrayOres["ancient_debris"] || !slices.Equal(loaded.Favorites, []string{"xray", "hud"}) {
		t.Fatalf("reopened profile mismatch: %+v", loaded)
	}
}

func TestProfileStoreExplicitCopyAndValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	store, err := OpenProfileStore(path)
	if err != nil {
		t.Fatal(err)
	}

	src := WorldProfile{
		XrayPreset:  "overworld",
		Coordinates: boolPtr(true),
		HUD:         true,
		Favorites:   []string{"xray"},
	}
	if err := store.Save("realm:1", src); err != nil {
		t.Fatal(err)
	}
	if err := store.Copy("realm:1", "realm:2"); err != nil {
		t.Fatal(err)
	}
	copied := store.Get("realm:2")
	if copied.XrayPreset != "overworld" || copied.Coordinates == nil || !*copied.Coordinates || !copied.HUD {
		t.Fatalf("copied profile mismatch: %+v", copied)
	}

	// Copy from missing source fails cleanly.
	if err := store.Copy("realm:missing", "realm:3"); err == nil {
		t.Fatal("copy from missing target should fail")
	}
	// Invalid target IDs rejected.
	for _, badID := range []string{"", "   ", "../evil", "realm:\n1"} {
		if err := store.Save(badID, src); err == nil {
			t.Errorf("accepted invalid target ID %q", badID)
		}
	}
	// Invalid preset rejected.
	badPreset := src
	badPreset.XrayPreset = "invalid_preset"
	if err := store.Save("realm:1", badPreset); err == nil {
		t.Fatal("accepted invalid xray preset")
	}
	// XrayStyle persistence and validation.
	styled := src
	styled.XrayStyle = "outline"
	if err := store.Save("realm:1", styled); err != nil {
		t.Fatalf("save valid XrayStyle failed: %v", err)
	}
	if got := store.Get("realm:1").XrayStyleOrDefault(); got != "outline" {
		t.Fatalf("XrayStyleOrDefault = %q, want outline", got)
	}
	if got := store.Get("realm:unseen").XrayStyleOrDefault(); got != "outline" {
		t.Fatalf("default XrayStyleOrDefault = %q, want outline", got)
	}
	badStyle := src
	badStyle.XrayStyle = "bogus_style"
	if err := store.Save("realm:1", badStyle); err == nil {
		t.Fatal("accepted invalid xray style")
	}
}

func TestProfileStoreMalformedFileQuarantined(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	raw := `{"profiles": {bad json`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenProfileStore(path)
	if err != nil {
		t.Fatalf("malformed profile JSON should quarantine and return empty store, got err: %v", err)
	}
	if ids := store.ListIDs(); len(ids) != 0 {
		t.Fatalf("expected empty store after quarantine, got %v", ids)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("corrupt profiles.json should have been moved aside, stat err=%v", err)
	}
	badData, err := os.ReadFile(path + ".bad")
	if err != nil {
		t.Fatalf("expected quarantined file at %s.bad: %v", path, err)
	}
	if string(badData) != raw {
		t.Fatalf("quarantined content = %q, want %q", string(badData), raw)
	}
}

func TestProfileStoreVersionMigrationAndFutureRejection(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "v0_unversioned",
			body: `{"profiles":{"realm:1":{"xray_preset":"all","xray_style":"both"},"realm:2":{"xray_preset":"nether","xray_style":"glass"}}}`,
		},
		{
			name: "v1_legacy_styles",
			body: `{"version":1,"profiles":{"realm:1":{"xray_preset":"all","xray_style":"both"},"realm:2":{"xray_preset":"nether","xray_style":"glass"}}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "profiles.json")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			store, err := OpenProfileStore(path)
			if err != nil {
				t.Fatalf("OpenProfileStore: %v", err)
			}
			if got := store.Get("realm:1").XrayStyle; got != "outline" {
				t.Fatalf("realm:1 XrayStyle = %q, want outline", got)
			}
			if got := store.Get("realm:2").XrayStyle; got != "outline" {
				t.Fatalf("realm:2 XrayStyle = %q, want outline", got)
			}
		})
	}

	// Future unknown version must be rejected without clobbering the file on disk.
	futurePath := filepath.Join(t.TempDir(), "profiles.json")
	futureBody := `{"version":99,"profiles":{"realm:future":{"xray_preset":"all","xray_style":"outline"}}}`
	if err := os.WriteFile(futurePath, []byte(futureBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenProfileStore(futurePath); err == nil {
		t.Fatal("expected error for future profiles version 99")
	}
	after, err := os.ReadFile(futurePath)
	if err != nil || string(after) != futureBody {
		t.Fatalf("future profiles file was modified or removed: err=%v body=%q", err, string(after))
	}

	// Negative version must also be rejected.
	negPath := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(negPath, []byte(`{"version":-1,"profiles":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenProfileStore(negPath); err == nil {
		t.Fatal("expected error for negative profiles version")
	}
}
