package nav

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestWaypointsStayInsideTheWorld(t *testing.T) {
	type place struct {
		x, y, z float32
		dim     int32
	}
	good := map[string]place{
		"origin": {0, 64, 0, DimensionOverworld}, "far corner": {30_000_000, 64, -30_000_000, DimensionOverworld},
		"nether": {1, 2, 3, DimensionNether}, "end": {1, 2, 3, DimensionEnd},
	}
	bad := map[string]struct {
		place
		want error
	}{
		"dimension 3":   {place{0, 64, 0, 3}, ErrInvalidDimension},
		"dimension -1":  {place{0, 64, 0, -1}, ErrInvalidDimension},
		"too far east":  {place{30_000_002, 64, 0, 0}, ErrInvalidCoordinates},
		"too far north": {place{0, 64, -30_000_002, 0}, ErrInvalidCoordinates},
		"too high":      {place{0, 3e38, 0, 0}, ErrInvalidCoordinates},
		"not a number":  {place{float32(math.NaN()), 64, 0, 0}, ErrInvalidCoordinates},
	}
	path := filepath.Join(t.TempDir(), "waypoints.json")
	s, err := NewWaypointStore(path)
	if err != nil {
		t.Fatal(err)
	}
	home, err := s.Add("w", "Home", 1, 64, 1, DimensionOverworld)
	if err != nil {
		t.Fatal(err)
	}
	update := func(p place) error {
		_, err := s.Update("w", home.ID, WaypointPatch{X: &p.x, Y: &p.y, Z: &p.z, Dimension: &p.dim})
		return err
	}
	backup := func(p place) map[string][]Waypoint {
		return map[string][]Waypoint{"w": {{Name: "Spot", X: p.x, Y: p.y, Z: p.z, Dimension: p.dim}}}
	}

	for name, tc := range bad {
		if _, err := s.Add("w", name, tc.x, tc.y, tc.z, tc.dim); !errors.Is(err, tc.want) {
			t.Errorf("add %s: %v, want %v", name, err, tc.want)
		}
		if err := update(tc.place); !errors.Is(err, tc.want) {
			t.Errorf("update %s: %v, want %v", name, err, tc.want)
		}
		if err := s.ReplaceAll(backup(tc.place)); !errors.Is(err, tc.want) {
			t.Errorf("restore %s: %v, want %v", name, err, tc.want)
		}
	}
	if list := s.List("w"); len(list) != 1 || list[0] != home {
		t.Fatalf("a refused place changed the list: %+v", list)
	}
	for name, p := range good {
		if _, err := s.Add("w", name, p.x, p.y, p.z, p.dim); err != nil {
			t.Errorf("add %s: %v", name, err)
		}
		if err := update(p); err != nil {
			t.Errorf("update %s: %v", name, err)
		}
		if _, err := s.Check(backup(p)); err != nil {
			t.Errorf("restore %s: %v", name, err)
		}
	}
}

func TestImportSkipsPlacesOutsideTheWorld(t *testing.T) {
	list := []Waypoint{{Name: "Good", X: 5}, {Name: "Nowhere", Dimension: 99}, {Name: "Too far", Z: 3e8}}
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "in.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := NewWaypointStore("")
	added, skipped, err := s.Import("w", path)
	if err != nil || added != 1 || skipped != 2 || s.List("w")[0].Name != "Good" {
		t.Fatalf("import = %d added, %d skipped, %v: %+v", added, skipped, err, s.List("w"))
	}
}

// Whatever the store holds can go into a backup and come back, also when an older version saved the file.
func TestAnOldFileCanBeBackedUpAndRestored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "waypoints.json")
	old := `{"version":1,"targets":{"w":[{"id":"a","name":"Good","x":1,"y":2,"z":3},{"id":"b","name":"Nowhere","dimension":99}]}}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewWaypointStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceAll(s.All()); err != nil {
		t.Fatal(err)
	}
	if list := s.List("w"); len(list) != 1 || list[0].ID != "a" {
		t.Fatalf("after the round trip: %+v", list)
	}
}
