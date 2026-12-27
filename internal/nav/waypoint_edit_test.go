package nav

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUpdateWaypointInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "waypoints.json")
	s, err := NewWaypointStore(path)
	if err != nil {
		t.Fatal(err)
	}
	home, _ := s.Add("w", "Home", 1, 2, 3, 0)
	if _, err := s.Add("w", "Cave", 4, 5, 6, 0); err != nil {
		t.Fatal(err)
	}
	str := func(v string) *string { return &v }
	num := func(v float32) *float32 { return &v }
	nan := float32(math.NaN())
	nether := int32(DimensionNether)
	for name, tc := range map[string]struct {
		id    string
		patch WaypointPatch
		want  error
	}{
		"missing":   {"nope", WaypointPatch{}, ErrWaypointNotFound},
		"empty":     {home.ID, WaypointPatch{Name: str(" ")}, ErrInvalidWaypointName},
		"duplicate": {home.ID, WaypointPatch{Name: str("cave")}, ErrWaypointExists},
		"partial":   {home.ID, WaypointPatch{X: num(1)}, ErrInvalidCoordinates},
		"nan":       {home.ID, WaypointPatch{X: &nan, Y: num(1), Z: num(1)}, ErrInvalidCoordinates},
	} {
		if _, err := s.Update("w", tc.id, tc.patch); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	if got, _ := s.Find("w", home.ID); got != home {
		t.Fatalf("a refused edit changed it: %+v", got)
	}
	if _, err := s.Update("w", home.ID, WaypointPatch{Name: str("HOME"), X: num(9), Y: num(8), Z: num(7), Dimension: &nether}); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewWaypointStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := reopened.Find("w", home.ID)
	if got.Name != "HOME" || got.X != 9 || got.Z != 7 || got.Dimension != nether || !got.CreatedAt.Equal(home.CreatedAt) || len(reopened.List("w")) != 2 {
		t.Fatalf("after update: %+v", got)
	}
}

func TestDeathHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "waypoints.json")
	old := `{"version":1,"targets":{},"last_deaths":{"w":{"x":1,"y":2,"z":3,"dimension":0,"timestamp":"2026-01-01T00:00:00Z","valid":true}}}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewWaypointStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Deaths("w"); len(got) != 1 || got[0].X != 1 {
		t.Fatalf("old file: %+v", got)
	}
	base := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	die := func(x float32, after time.Duration) {
		t.Helper()
		if err := s.SetLastDeath("w", DeathLocation{X: x, Y: 2, Z: 3, Timestamp: base.Add(after), Valid: true}); err != nil {
			t.Fatal(err)
		}
	}
	die(100, 0)
	die(101, 5*time.Second) // the same death again
	if got := s.Deaths("w"); len(got) != 2 || got[0].X != 101 {
		t.Fatalf("repeat death: %+v", got)
	}
	die(101, time.Minute)   // same spot, later
	die(200, time.Minute+1) // far off, at once
	die(300, time.Hour)
	die(400, 2*time.Hour)
	reopened, err := NewWaypointStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got := reopened.Deaths("w")
	if len(got) != MaxDeathHistory || got[0].X != 400 || got[4].X != 101 || reopened.LastDeath("w").X != 400 {
		t.Fatalf("history: %+v", got)
	}
	if len(reopened.Deaths("other")) != 0 {
		t.Fatal("deaths leaked between worlds")
	}
}
