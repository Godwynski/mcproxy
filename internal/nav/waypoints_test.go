package nav

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWaypointStoreCRUDAndPersistence(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "waypoints.json")

	store, err := NewWaypointStore(storePath)
	if err != nil {
		t.Fatalf("NewWaypointStore failed: %v", err)
	}

	// Add waypoints across two targets and multiple dimensions.
	wpHome, err := store.Add("realm:12345", "  Home Base  ", -120.5, 64, 305.25, DimensionOverworld)
	if err != nil {
		t.Fatalf("Add Home Base failed: %v", err)
	}
	if wpHome.Name != "Home Base" || wpHome.ID == "" || wpHome.CreatedAt.IsZero() {
		t.Fatalf("unexpected waypoint fields: %+v", wpHome)
	}

	wpFort, err := store.Add("realm:12345", "Blaze Spawner", -15, 72, 38, DimensionNether)
	if err != nil {
		t.Fatalf("Add Blaze Spawner failed: %v", err)
	}

	_, err = store.Add("server:play.example.com:19132", "Spawn", 0, 70, 0, DimensionOverworld)
	if err != nil {
		t.Fatalf("Add server Spawn failed: %v", err)
	}

	// Duplicate name (case-insensitive) in same target must be rejected.
	if _, err := store.Add("realm:12345", "home base", 1, 2, 3, DimensionOverworld); err == nil {
		t.Fatalf("expected duplicate waypoint name error, got nil")
	}

	// Scoping: realm:12345 must not see server:play.example.com:19132 waypoints.
	if list := store.List("realm:12345"); len(list) != 2 {
		t.Fatalf("realm:12345 List len = %d, want 2", len(list))
	}
	if list := store.List("server:play.example.com:19132"); len(list) != 1 {
		t.Fatalf("server List len = %d, want 1", len(list))
	}
	if list := store.ListInDimension("realm:12345", DimensionNether); len(list) != 1 || list[0].ID != wpFort.ID {
		t.Fatalf("ListInDimension(Nether) = %+v, want Blaze Spawner", list)
	}

	// Find is case-insensitive.
	found, ok := store.Find("realm:12345", "BLAZE SPAWNER")
	if !ok || found.ID != wpFort.ID {
		t.Fatalf("Find failed: got (%+v, %v)", found, ok)
	}

	// Reload from disk into a brand-new store instance.
	reloaded, err := NewWaypointStore(storePath)
	if err != nil {
		t.Fatalf("reload NewWaypointStore failed: %v", err)
	}
	if list := reloaded.List("realm:12345"); len(list) != 2 {
		t.Fatalf("reloaded List len = %d, want 2", len(list))
	}

	// Remove by name and verify persistence.
	removed, err := reloaded.Remove("realm:12345", "home base")
	if err != nil || !removed {
		t.Fatalf("Remove failed: removed=%v err=%v", removed, err)
	}
	removedAgain, err := reloaded.Remove("realm:12345", "home base")
	if err != nil || removedAgain {
		t.Fatalf("expected second Remove to return (false, nil), got (%v, %v)", removedAgain, err)
	}

	reloaded2, err := NewWaypointStore(storePath)
	if err != nil {
		t.Fatalf("second reload failed: %v", err)
	}
	list := reloaded2.List("realm:12345")
	if len(list) != 1 || list[0].Name != "Blaze Spawner" {
		t.Fatalf("expected only Blaze Spawner after remove+reload, got %+v", list)
	}

	// Mutating returned slice must not mutate store internals.
	list[0].Name = "Mutated"
	if check, ok := reloaded2.Find("realm:12345", "Blaze Spawner"); !ok || check.Name != "Blaze Spawner" {
		t.Fatalf("List slice mutation leaked into store: %+v", check)
	}

	// Atomic write must leave no temporary files behind.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file after atomic save: %s", e.Name())
		}
	}
}

func TestWaypointRenamePersistsAndRollsBackOnWriteFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "waypoints.json")
	store, err := NewWaypointStore(path)
	if err != nil {
		t.Fatal(err)
	}
	wp, err := store.Add("world", "Base", 1, 64, -3, DimensionOverworld)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Rename("world", wp.ID, "Café"); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewWaypointStore(path)
	if err != nil {
		t.Fatal(err)
	}
	want := wp
	want.Name = "Café"
	if got, ok := reopened.Find("world", wp.ID); !ok || got != want {
		t.Fatalf("persisted rename changed waypoint data: %+v", got)
	}
	store.path = filepath.Join(path, "blocked.json")
	if _, err := store.Rename("world", wp.ID, "Unsaved"); err == nil {
		t.Fatal("expected write failure")
	}
	if got, ok := store.Find("world", wp.ID); !ok || got != want {
		t.Fatalf("failed rename mutated the waypoint: %+v", got)
	}
}

func TestWaypointValidationAndBounds(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "waypoints.json")
	store, err := NewWaypointStore(storePath)
	if err != nil {
		t.Fatalf("NewWaypointStore failed: %v", err)
	}

	t.Run("sanitization_rejects_invalid_names", func(t *testing.T) {
		badNames := []string{
			"",
			"   ",
			"bad\nname",
			"bad\rname",
			"bad\tname",
			"trailing\n",
			"\tleading",
			"null\x00byte",
			"esc\x1bseq",
			strings.Repeat("a", MaxWaypointNameLength+1),
		}
		for _, name := range badNames {
			if _, err := store.Add("realm:1", name, 0, 64, 0, DimensionOverworld); err == nil {
				t.Errorf("expected error for invalid waypoint name %q", name)
			}
		}

		// Exactly MaxWaypointNameLength runes must be accepted.
		exact := strings.Repeat("x", MaxWaypointNameLength)
		if _, err := store.Add("realm:1", exact, 0, 64, 0, DimensionOverworld); err != nil {
			t.Fatalf("expected %d-char name to succeed, got %v", MaxWaypointNameLength, err)
		}
	})

	t.Run("rejects_invalid_target_and_nan_coords", func(t *testing.T) {
		if _, err := store.Add("", "Valid", 0, 64, 0, DimensionOverworld); err == nil {
			t.Errorf("expected error for empty targetID")
		}
		if _, err := store.Add("realm:1\n", "Valid", 0, 64, 0, DimensionOverworld); err == nil {
			t.Errorf("expected error for control char in targetID")
		}
		if _, err := store.Add("realm:2", "NaNSpot", float32(math.NaN()), 64, 0, DimensionOverworld); err == nil {
			t.Errorf("expected error for NaN coordinate")
		}
	})

	t.Run("enforces_max_waypoints_per_target", func(t *testing.T) {
		target := "realm:bounded"
		for i := 0; i < MaxWaypointsPerTarget; i++ {
			if _, err := store.Add(target, fmt.Sprintf("WP-%02d", i), float32(i), 64, 0, DimensionOverworld); err != nil {
				t.Fatalf("Add %d failed unexpectedly: %v", i, err)
			}
		}
		if _, err := store.Add(target, "Overflow", 99, 64, 0, DimensionOverworld); err == nil {
			t.Fatalf("expected limit error on %dth waypoint", MaxWaypointsPerTarget+1)
		}
		if got := len(store.List(target)); got != MaxWaypointsPerTarget {
			t.Fatalf("List len = %d, want %d", got, MaxWaypointsPerTarget)
		}
	})

	t.Run("corrupted_json_returns_error", func(t *testing.T) {
		badPath := filepath.Join(t.TempDir(), "broken.json")
		if err := os.WriteFile(badPath, []byte("{not valid json"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := NewWaypointStore(badPath); err == nil {
			t.Fatalf("expected error loading corrupted JSON")
		}
	})
}

func TestWaypointGuidanceDirectionsAndDimensions(t *testing.T) {
	t.Run("same_dimension_relative_directions", func(t *testing.T) {
		// Player at origin facing North (yaw = 180, looking toward -Z).
		// North (-Z) = Ahead, East (+X) = Right, South (+Z) = Behind, West (-X) = Left.
		cases := []struct {
			name     string
			wp       Waypoint
			wantCard string
			wantRel  string
			wantArr  string
			wantDist float32
		}{
			{"ahead_north", Waypoint{X: 0, Y: 64, Z: -100, Dimension: DimensionOverworld}, "N", "Ahead", "↑", 100},
			{"right_east", Waypoint{X: 50, Y: 64, Z: 0, Dimension: DimensionOverworld}, "E", "Right", "→", 50},
			{"behind_south", Waypoint{X: 0, Y: 64, Z: 80, Dimension: DimensionOverworld}, "S", "Behind", "↓", 80},
			{"left_west", Waypoint{X: -30, Y: 64, Z: 0, Dimension: DimensionOverworld}, "W", "Left", "←", 30},
			{"diagonal_3d", Waypoint{X: 3, Y: 68, Z: 0, Dimension: DimensionOverworld}, "E", "Right", "→", 5},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				g := Guidance(0, 64, 0, 180, DimensionOverworld, tc.wp)
				if !g.SameDimension {
					t.Fatalf("expected SameDimension=true")
				}
				if g.Cardinal != tc.wantCard || g.Relative != tc.wantRel || g.Arrow != tc.wantArr {
					t.Fatalf("got cardinal=%q rel=%q arrow=%q; want %q %q %q", g.Cardinal, g.Relative, g.Arrow, tc.wantCard, tc.wantRel, tc.wantArr)
				}
				if !almostEqual(g.Distance, tc.wantDist, 0.01) {
					t.Fatalf("distance = %v, want %v", g.Distance, tc.wantDist)
				}
			})
		}
	})

	t.Run("overworld_nether_mismatch_provides_converted_coords_only", func(t *testing.T) {
		wp := Waypoint{Name: "OverworldHome", X: -80, Y: 64, Z: 160, Dimension: DimensionOverworld}
		g := Guidance(0, 64, 0, 0, DimensionNether, wp)
		if g.SameDimension {
			t.Fatalf("expected SameDimension=false")
		}
		if !g.HasConverted || g.ConvertedX != -10 || g.ConvertedZ != 20 {
			t.Fatalf("expected converted Nether coords (-10, 20), got (%d, %d, ok=%v)", g.ConvertedX, g.ConvertedZ, g.HasConverted)
		}
		if g.Distance != 0 || g.Relative != "" {
			t.Fatalf("cross-dimension guidance must not report direct distance/relative: %+v", g)
		}
	})

	t.Run("end_dimension_never_converts", func(t *testing.T) {
		wpEnd := Waypoint{Name: "EndPortal", X: 100, Y: 64, Z: 100, Dimension: DimensionEnd}
		g := Guidance(0, 64, 0, 0, DimensionOverworld, wpEnd)
		if g.SameDimension || g.HasConverted {
			t.Fatalf("End mismatch must not match or convert: %+v", g)
		}

		wpOW := Waypoint{Name: "Home", X: 100, Y: 64, Z: 100, Dimension: DimensionOverworld}
		g2 := Guidance(0, 64, 0, 0, DimensionEnd, wpOW)
		if g2.SameDimension || g2.HasConverted {
			t.Fatalf("from End to OW must not match or convert: %+v", g2)
		}
	})
}

func TestWaypointExportImportRoundTripAndBadFiles(t *testing.T) {
	dir := t.TempDir()
	srcStore, err := NewWaypointStore(filepath.Join(dir, "src.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srcStore.Add("realm:10", "Base", 10, 64, -20, DimensionOverworld); err != nil {
		t.Fatal(err)
	}
	if _, err := srcStore.Add("realm:10", "Fortress", -50, 70, 80, DimensionNether); err != nil {
		t.Fatal(err)
	}

	exportPath, err := ResolveDataFile(srcStore.Dir(), "backup")
	if err != nil {
		t.Fatalf("ResolveDataFile failed: %v", err)
	}
	if filepath.Base(exportPath) != "backup.json" {
		t.Fatalf("expected backup.json, got %s", exportPath)
	}
	n, err := srcStore.Export("realm:10", exportPath)
	if err != nil || n != 2 {
		t.Fatalf("Export = (%d, %v), want (2, nil)", n, err)
	}

	// Import into a second store and different target.
	dstStore, err := NewWaypointStore(filepath.Join(dir, "dst.json"))
	if err != nil {
		t.Fatal(err)
	}
	added, skipped, err := dstStore.Import("realm:20", exportPath)
	if err != nil || added != 2 || skipped != 0 {
		t.Fatalf("Import = (%d, %d, %v), want (2, 0, nil)", added, skipped, err)
	}
	// Re-importing the same file skips duplicates cleanly.
	added2, skipped2, err := dstStore.Import("realm:20", exportPath)
	if err != nil || added2 != 0 || skipped2 != 2 {
		t.Fatalf("duplicate Import = (%d, %d, %v), want (0, 2, nil)", added2, skipped2, err)
	}
	// Verify reloaded from disk.
	reloaded, err := NewWaypointStore(filepath.Join(dir, "dst.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(reloaded.List("realm:20")); got != 2 {
		t.Fatalf("reloaded len = %d, want 2", got)
	}

	// Raw JSON array import with one invalid entry (empty name) skips bad entry and imports valid one.
	arrPath := filepath.Join(dir, "array.json")
	if err := os.WriteFile(arrPath, []byte(`[{"name":"","x":0,"y":64,"z":0,"dimension":0},{"name":"EndGate","x":5,"y":60,"z":5,"dimension":2}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	addedArr, skippedArr, err := dstStore.Import("realm:20", arrPath)
	if err != nil || addedArr != 1 || skippedArr != 1 {
		t.Fatalf("array Import = (%d, %d, %v), want (1, 1, nil)", addedArr, skippedArr, err)
	}

	// Bad files return errors.
	badCases := []struct {
		name    string
		content string
	}{
		{"empty", "   "},
		{"malformed", "{bad json"},
		{"missing_field", `{"version":1}`},
	}
	for _, tc := range badCases {
		p := filepath.Join(dir, tc.name+".json")
		if err := os.WriteFile(p, []byte(tc.content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := dstStore.Import("realm:20", p); err == nil {
			t.Errorf("expected error for bad import file %q", tc.name)
		}
	}
	if _, _, err := dstStore.Import("realm:20", filepath.Join(dir, "missing.json")); err == nil {
		t.Errorf("expected error for missing file")
	}

	// ResolveDataFile rejects traversal and invalid names.
	for _, bad := range []string{"", "../escape.json", `a\b.json`, "sub/file.json", "/abs/path.json", "..", "bad\nname"} {
		if _, err := ResolveDataFile(dir, bad); err == nil {
			t.Errorf("ResolveDataFile(%q) should have failed", bad)
		}
	}
}

func TestWaypointExportNamedLikeStoreKeepsStore(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "waypoints.json")
	store, err := NewWaypointStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"realm:1", "realm:2"} {
		if _, err := store.Add(target, "Base", 1, 64, 1, DimensionOverworld); err != nil {
			t.Fatal(err)
		}
	}
	full, err := ResolveDataFile(store.Dir(), "waypoints")
	if err != nil {
		t.Fatal(err)
	}
	if full == storePath {
		t.Fatalf("export path %s is the live store file", full)
	}
	if _, err := store.Export("realm:1", full); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewWaypointStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.List("realm:1")) != 1 || len(reloaded.List("realm:2")) != 1 {
		t.Fatalf("store lost waypoints after export: %v / %v", reloaded.List("realm:1"), reloaded.List("realm:2"))
	}
}

func TestWaypointNearest(t *testing.T) {
	store, err := NewWaypointStore(filepath.Join(t.TempDir(), "wp.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Add 6 overworld waypoints at known distances and 1 nether waypoint at distance 1.
	for i := 1; i <= 6; i++ {
		if _, err := store.Add("realm:1", fmt.Sprintf("WP%d", i), 0, 64, float32(-i*10), DimensionOverworld); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Add("realm:1", "NetherClose", 1, 64, 0, DimensionNether); err != nil {
		t.Fatal(err)
	}

	near := store.Nearest("realm:1", 0, 64, 0, 180, DimensionOverworld, 5)
	if len(near) != 5 {
		t.Fatalf("Nearest len = %d, want 5", len(near))
	}
	if near[0].Waypoint.Name != "WP1" || near[4].Waypoint.Name != "WP5" {
		t.Fatalf("unexpected order: first=%s last=%s", near[0].Waypoint.Name, near[4].Waypoint.Name)
	}
	if near[0].Guidance.Cardinal != "N" || near[0].Guidance.Arrow != "↑" || !almostEqual(near[0].Guidance.Distance, 10, 0.01) {
		t.Fatalf("unexpected guidance: %+v", near[0].Guidance)
	}
	if empty := store.Nearest("realm:1", 0, 64, 0, 0, DimensionEnd, 5); len(empty) != 0 {
		t.Fatalf("expected empty list for End dimension, got %+v", empty)
	}
}

func TestWaypointStoreLastDeathPersistenceDoesNotAffectWaypoints(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wp.json")
	store, err := NewWaypointStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add("realm:1", "Home", 10, 64, 20, DimensionOverworld); err != nil {
		t.Fatal(err)
	}
	if d := store.LastDeath("realm:1"); d.Valid {
		t.Fatalf("expected no initial LastDeath, got %+v", d)
	}

	deathTime := time.Date(2026, 11, 26, 15, 30, 0, 0, time.UTC)
	want := DeathLocation{X: 244.5, Y: -27, Z: -2515.7, Dimension: DimensionOverworld, Timestamp: deathTime, Valid: true}
	if err := store.SetLastDeath("realm:1", want); err != nil {
		t.Fatalf("SetLastDeath: %v", err)
	}

	reloaded, err := NewWaypointStore(path)
	if err != nil {
		t.Fatalf("reload store: %v", err)
	}
	got := reloaded.LastDeath("realm:1")
	if !got.Valid || got.Dimension != DimensionOverworld || !almostEqual(got.X, want.X, 0.001) || !almostEqual(got.Y, want.Y, 0.001) || !almostEqual(got.Z, want.Z, 0.001) || !got.Timestamp.Equal(deathTime) {
		t.Fatalf("reloaded LastDeath = %+v, want %+v", got, want)
	}
	if list := reloaded.List("realm:1"); len(list) != 1 || list[0].Name != "Home" {
		t.Fatalf("SetLastDeath modified saved waypoints: %+v", list)
	}
}
