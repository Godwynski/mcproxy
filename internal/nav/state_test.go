package nav

import (
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func almostEqual(a, b, eps float32) bool {
	return float32(math.Abs(float64(a-b))) <= eps
}

func TestCardinalHeadingAndYawNormalization(t *testing.T) {
	cases := []struct {
		name string
		yaw  float32
		want string
	}{
		{"south_zero", 0, "S"},
		{"south_360", 360, "S"},
		{"south_neg_10", -10, "S"},
		{"southwest", 45, "SW"},
		{"west", 90, "W"},
		{"northwest", 135, "NW"},
		{"north_180", 180, "N"},
		{"north_neg_180", -180, "N"},
		{"northeast_225", 225, "NE"},
		{"northeast_neg_135", -135, "NE"},
		{"east_270", 270, "E"},
		{"east_neg_90", -90, "E"},
		{"southeast_315", 315, "SE"},
		{"southeast_neg_45", -45, "SE"},
		{"wrapped_large_positive", 720 + 90, "W"},
		{"wrapped_large_negative", -720 - 90, "E"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CardinalHeading(tc.yaw); got != tc.want {
				t.Fatalf("CardinalHeading(%v) = %q, want %q", tc.yaw, got, tc.want)
			}
		})
	}
}

func TestCoordinateConversionsNegativeAndEndSeparation(t *testing.T) {
	t.Run("overworld_to_nether_negative_floor", func(t *testing.T) {
		// Mathematical floor division: -1/8 -> -1, -8/8 -> -1, -9/8 -> -2.
		cases := []struct {
			x, z      float32
			wantX, wz int
		}{
			{0, 0, 0, 0},
			{15.9, 16.0, 1, 2},
			{-0.1, -1.0, -1, -1},
			{-8.0, -8.1, -1, -2},
			{-9.0, -16.0, -2, -2},
			{-120.5, 305.2, -16, 38},
		}
		for _, tc := range cases {
			nx, nz := ToNether(tc.x, tc.z)
			if nx != tc.wantX || nz != tc.wz {
				t.Errorf("ToNether(%v, %v) = (%d, %d), want (%d, %d)", tc.x, tc.z, nx, nz, tc.wantX, tc.wz)
			}
		}
	})

	t.Run("nether_to_overworld_negative_floor", func(t *testing.T) {
		cases := []struct {
			x, z      float32
			wantX, wz int
		}{
			{0, 0, 0, 0},
			{10, -5, 80, -40},
			{-1.5, -1.1, -12, -9},
			{-16, 38, -128, 304},
		}
		for _, tc := range cases {
			ox, oz := ToOverworld(tc.x, tc.z)
			if ox != tc.wantX || oz != tc.wz {
				t.Errorf("ToOverworld(%v, %v) = (%d, %d), want (%d, %d)", tc.x, tc.z, ox, oz, tc.wantX, tc.wz)
			}
		}
	})

	t.Run("convert_coords_dimension_rules", func(t *testing.T) {
		nx, nz, dst, ok := ConvertCoords(-9, 16, DimensionOverworld)
		if !ok || dst != DimensionNether || nx != -2 || nz != 2 {
			t.Fatalf("ConvertCoords(OW) = (%d, %d, dim=%d, ok=%v), want (-2, 2, Nether, true)", nx, nz, dst, ok)
		}

		ox, oz, dst, ok := ConvertCoords(-2, 2, DimensionNether)
		if !ok || dst != DimensionOverworld || ox != -16 || oz != 16 {
			t.Fatalf("ConvertCoords(Nether) = (%d, %d, dim=%d, ok=%v), want (-16, 16, OW, true)", ox, oz, dst, ok)
		}

		_, _, _, ok = ConvertCoords(100, -200, DimensionEnd)
		if ok {
			t.Fatalf("ConvertCoords(End) returned ok=true, want ok=false")
		}
	})
}

func TestTrackerPositionEyeHeightSpeedAndCorrections(t *testing.T) {
	tr := NewTracker()
	t0 := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)

	// StartGame delivers feet position directly.
	tr.ObserveServerPacket(&packet.StartGame{
		EntityRuntimeID: 42,
		PlayerPosition:  mgl32.Vec3{-100.5, 64.0, 200.25},
		Yaw:             180,
		Pitch:           5,
		Dimension:       DimensionOverworld,
	}, t0)

	snap := tr.Snapshot()
	if !snap.HasPosition || snap.RuntimeEntityID != 42 {
		t.Fatalf("expected HasPosition=true and RuntimeEntityID=42, got %+v", snap)
	}
	if !almostEqual(snap.X, -100.5, 0.001) || !almostEqual(snap.Y, 64.0, 0.001) || !almostEqual(snap.Z, 200.25, 0.001) {
		t.Fatalf("StartGame feet position mismatch: got (%.3f, %.3f, %.3f)", snap.X, snap.Y, snap.Z)
	}
	if snap.Heading != "N" || snap.Dimension != DimensionOverworld || snap.Predicted {
		t.Fatalf("unexpected StartGame snapshot: %+v", snap)
	}

	// Client PlayerAuthInput carries eye height (+1.62); 4 blocks moved in 1 second -> 4.0 b/s.
	t1 := t0.Add(time.Second)
	tr.ObserveClientPacket(&packet.PlayerAuthInput{
		Position: mgl32.Vec3{-100.5, 64.0 + PlayerEyeHeight, 196.25},
		Yaw:      -90, // East
		Pitch:    -12,
	}, t1)

	snap = tr.Snapshot()
	if !almostEqual(snap.X, -100.5, 0.001) || !almostEqual(snap.Y, 64.0, 0.001) || !almostEqual(snap.Z, 196.25, 0.001) {
		t.Fatalf("PlayerAuthInput feet position mismatch: got (%.3f, %.3f, %.3f)", snap.X, snap.Y, snap.Z)
	}
	if snap.Heading != "E" || !almostEqual(snap.Speed, 4.0, 0.01) || !snap.Predicted {
		t.Fatalf("expected heading=E, speed=4.0, predicted=true; got %+v", snap)
	}

	// MovePlayer for a DIFFERENT player must be ignored.
	t2 := t1.Add(500 * time.Millisecond)
	tr.ObserveServerPacket(&packet.MovePlayer{
		EntityRuntimeID: 999,
		Position:        mgl32.Vec3{500, 90 + PlayerEyeHeight, 500},
		Yaw:             0,
		Mode:            packet.MoveModeNormal,
	}, t2)
	snap = tr.Snapshot()
	if !almostEqual(snap.X, -100.5, 0.001) || !almostEqual(snap.Z, 196.25, 0.001) {
		t.Fatalf("foreign MovePlayer overwrote player position: %+v", snap)
	}

	// Server teleport MovePlayer for our player updates position and clears speed spike.
	t3 := t2.Add(100 * time.Millisecond)
	tr.ObserveServerPacket(&packet.MovePlayer{
		EntityRuntimeID: 42,
		Position:        mgl32.Vec3{-250.0, 70.0 + PlayerEyeHeight, -300.0},
		Yaw:             90, // West
		Pitch:           0,
		Mode:            packet.MoveModeTeleport,
	}, t3)
	snap = tr.Snapshot()
	if !almostEqual(snap.X, -250.0, 0.001) || !almostEqual(snap.Y, 70.0, 0.001) || !almostEqual(snap.Z, -300.0, 0.001) {
		t.Fatalf("teleport MovePlayer position mismatch: %+v", snap)
	}
	if snap.Heading != "W" || snap.Speed != 0 || snap.Predicted {
		t.Fatalf("expected heading=W, speed=0, predicted=false after teleport; got %+v", snap)
	}

	// Server CorrectPlayerMovePrediction rewinds/snaps feet position and marks confirmed.
	t4 := t3.Add(50 * time.Millisecond)
	tr.ObserveServerPacket(&packet.CorrectPlayerMovePrediction{
		PredictionType: packet.PredictionTypePlayer,
		Position:       mgl32.Vec3{-248.5, 71.0 + PlayerEyeHeight, -299.0},
	}, t4)
	snap = tr.Snapshot()
	if !almostEqual(snap.X, -248.5, 0.001) || !almostEqual(snap.Y, 71.0, 0.001) || !almostEqual(snap.Z, -299.0, 0.001) {
		t.Fatalf("CorrectPlayerMovePrediction position mismatch: %+v", snap)
	}
	if snap.Predicted || snap.Speed != 0 {
		t.Fatalf("expected confirmed prediction with speed=0, got %+v", snap)
	}
}

func TestTrackerDimensionTransitionAndDeathPreservedAcrossRespawn(t *testing.T) {
	t.Run("death_via_attributes_then_deathinfo_and_cross_dim_respawn", func(t *testing.T) {
		tr := NewTracker()
		base := time.Date(2026, 11, 21, 13, 0, 0, 0, time.UTC)

		tr.ObserveServerPacket(&packet.StartGame{
			EntityRuntimeID: 7,
			PlayerPosition:  mgl32.Vec3{10, 64, 20},
			Dimension:       DimensionOverworld,
		}, base)

		// Enter Nether.
		tr.ObserveServerPacket(&packet.ChangeDimension{
			Dimension: DimensionNether,
			Position:  mgl32.Vec3{-45.5, 58.0, 12.25},
		}, base.Add(time.Second))

		if snap := tr.Snapshot(); snap.Dimension != DimensionNether || !almostEqual(snap.X, -45.5, 0.001) {
			t.Fatalf("expected Nether at -45.5, got %+v", snap)
		}

		// Foreign entity dying must NOT record player death.
		tr.ObserveServerPacket(&packet.UpdateAttributes{
			EntityRuntimeID: 888,
			Attributes: []protocol.Attribute{
				{AttributeValue: protocol.AttributeValue{Name: "minecraft:health", Value: 0}},
			},
		}, base.Add(2*time.Second))
		if tr.LastDeath().Valid {
			t.Fatalf("foreign entity death recorded as player death")
		}

		// Player dies in Nether via UpdateAttributes health <= 0.
		deathTime := base.Add(3 * time.Second)
		tr.ObserveServerPacket(&packet.UpdateAttributes{
			EntityRuntimeID: 7,
			Attributes: []protocol.Attribute{
				{AttributeValue: protocol.AttributeValue{Name: "minecraft:health", Value: 0}},
			},
		}, deathTime)

		// Subsequent DeathInfo and Respawn(SearchingForSpawn) arrive.
		tr.ObserveServerPacket(&packet.DeathInfo{Cause: "lava"}, base.Add(3100*time.Millisecond))
		tr.ObserveServerPacket(&packet.Respawn{
			EntityRuntimeID: 7,
			State:           packet.RespawnStateSearchingForSpawn,
			Position:        mgl32.Vec3{0, 0, 0},
		}, base.Add(3200*time.Millisecond))

		// Cross-dimension respawn back to Overworld bed.
		tr.ObserveServerPacket(&packet.ChangeDimension{
			Dimension: DimensionOverworld,
			Position:  mgl32.Vec3{120, 70, -80},
			Respawn:   true,
		}, base.Add(5*time.Second))
		tr.ObserveServerPacket(&packet.Respawn{
			EntityRuntimeID: 7,
			State:           packet.RespawnStateReadyToSpawn,
			Position:        mgl32.Vec3{120, 70, -80},
		}, base.Add(5100*time.Millisecond))
		tr.ObserveClientPacket(&packet.PlayerAuthInput{
			Position: mgl32.Vec3{121, 70 + PlayerEyeHeight, -80},
			Yaw:      0,
		}, base.Add(6*time.Second))

		// LastDeath MUST still point to Nether death spot!
		dl := tr.LastDeath()
		if !dl.Valid || dl.Dimension != DimensionNether || !almostEqual(dl.X, -45.5, 0.001) || !almostEqual(dl.Y, 58.0, 0.001) || !almostEqual(dl.Z, 12.25, 0.001) {
			t.Fatalf("LastDeath not preserved across respawn: %+v", dl)
		}
		if !dl.Timestamp.Equal(deathTime) {
			t.Fatalf("LastDeath timestamp = %v, want %v", dl.Timestamp, deathTime)
		}

		// A later second death updates LastDeath to the new Overworld spot.
		deathTime2 := base.Add(10 * time.Second)
		tr.ObserveServerPacket(&packet.DeathInfo{Cause: "fall"}, deathTime2)
		dl2 := tr.LastDeath()
		if !dl2.Valid || dl2.Dimension != DimensionOverworld || !almostEqual(dl2.X, 121, 0.001) {
			t.Fatalf("second death did not update LastDeath: %+v", dl2)
		}
	})

	t.Run("initial_join_respawn_does_not_record_false_death", func(t *testing.T) {
		tr := NewTracker()
		base := time.Date(2026, 11, 21, 14, 0, 0, 0, time.UTC)
		tr.ObserveServerPacket(&packet.StartGame{
			EntityRuntimeID: 11,
			PlayerPosition:  mgl32.Vec3{-12, 40, -88},
			Dimension:       DimensionEnd,
		}, base)
		// Bedrock sends Respawn(SearchingForSpawn) during normal initial login/spawn.
		tr.ObserveServerPacket(&packet.Respawn{
			EntityRuntimeID: 11,
			State:           packet.RespawnStateSearchingForSpawn,
		}, base.Add(time.Second))
		if tr.LastDeath().Valid {
			t.Fatalf("initial join Respawn(SearchingForSpawn) recorded false death: %+v", tr.LastDeath())
		}

		// A real death via DeathInfo records the End death coordinates.
		tr.ObserveServerPacket(&packet.DeathInfo{Cause: "void"}, base.Add(2*time.Second))
		dl := tr.LastDeath()
		if !dl.Valid || dl.Dimension != DimensionEnd || !almostEqual(dl.X, -12, 0.001) || !almostEqual(dl.Z, -88, 0.001) {
			t.Fatalf("expected End death recorded from DeathInfo, got %+v", dl)
		}
	})

	t.Run("seeded_last_death_does_not_block_new_death", func(t *testing.T) {
		tr := NewTracker()
		base := time.Date(2026, 11, 26, 15, 0, 0, 0, time.UTC)
		seeded := DeathLocation{X: -50, Y: 64, Z: 100, Dimension: DimensionOverworld, Timestamp: base, Valid: true}
		tr.SetLastDeath(seeded)
		if got := tr.LastDeath(); !got.Valid || !almostEqual(got.X, -50, 0.001) {
			t.Fatalf("SetLastDeath = %+v, want seeded", got)
		}
		tr.ObserveServerPacket(&packet.StartGame{EntityRuntimeID: 5, PlayerPosition: mgl32.Vec3{10, 70, 20}, Dimension: DimensionOverworld}, base.Add(time.Second))
		tr.ObserveServerPacket(&packet.DeathInfo{Cause: "lava"}, base.Add(2*time.Second))
		if got := tr.LastDeath(); !got.Valid || !almostEqual(got.X, 10, 0.001) || !almostEqual(got.Z, 20, 0.001) {
			t.Fatalf("seeded tracker failed to record subsequent death: %+v", got)
		}
	})
}

func TestTrackerSessionIsolation(t *testing.T) {
	now := time.Now()
	sessionA := NewTracker()
	sessionA.ObserveServerPacket(&packet.StartGame{
		EntityRuntimeID: 1,
		PlayerPosition:  mgl32.Vec3{-500, 65, 900},
		Yaw:             90,
		Dimension:       DimensionNether,
	}, now)
	sessionA.ObserveServerPacket(&packet.DeathInfo{Cause: "fall"}, now.Add(time.Second))

	// Fresh session B must have completely clean state and no leaked data from session A.
	sessionB := NewTracker()
	snapB := sessionB.Snapshot()
	if snapB.HasPosition || snapB.RuntimeEntityID != 0 || snapB.Dimension != DimensionOverworld || snapB.LastDeath.Valid {
		t.Fatalf("session B leaked state from session A: %+v", snapB)
	}
}

func TestFormatHUD(t *testing.T) {
	tr := NewTracker()
	now := time.Date(2026, 11, 21, 15, 0, 0, 0, time.UTC)
	tr.ObserveServerPacket(&packet.StartGame{
		EntityRuntimeID: 1,
		PlayerPosition:  mgl32.Vec3{-120.2, 64.0, 305.8},
		Yaw:             180, // North
		Dimension:       DimensionOverworld,
	}, now)

	t.Run("with_latency_no_waypoint", func(t *testing.T) {
		hud := tr.FormatHUD(nil, 42*time.Millisecond, true)
		for _, want := range []string{"-121", "64", "305", "N", "OW", "42ms"} {
			if !strings.Contains(hud, want) {
				t.Errorf("HUD %q missing %q", hud, want)
			}
		}
	})

	t.Run("unavailable_latency", func(t *testing.T) {
		hud := tr.FormatHUD(nil, 0, false)
		if want := "XYZ: -121, 64, 305 | N | OW | 0.0 b/s"; hud != want {
			t.Errorf("HUD = %q, want %q (no ping part while it is unknown)", hud, want)
		}
	})

	t.Run("no_position_yet", func(t *testing.T) {
		if hud := NewTracker().FormatHUD(nil, 42*time.Millisecond, true); hud != "XYZ: -- | OW | 42ms" {
			t.Errorf("HUD = %q", hud)
		}
	})

	t.Run("matching_dimension_waypoint", func(t *testing.T) {
		wp := &Waypoint{
			Name:      "Base",
			X:         -120.2,
			Y:         64.0,
			Z:         205.8, // 100 blocks due North (Ahead)
			Dimension: DimensionOverworld,
		}
		hud := tr.FormatHUD(wp, 30*time.Millisecond, true)
		for _, want := range []string{"Base", "100m", "N", "Ahead"} {
			if !strings.Contains(hud, want) {
				t.Errorf("HUD %q missing %q", hud, want)
			}
		}
	})

	t.Run("overworld_nether_mismatch_converted_hint", func(t *testing.T) {
		wp := &Waypoint{
			Name:      "Fortress",
			X:         -10,
			Y:         64,
			Z:         20,
			Dimension: DimensionNether,
		}
		hud := tr.FormatHUD(wp, 30*time.Millisecond, true)
		if !strings.Contains(hud, "Fortress") || !strings.Contains(hud, "-80") || !strings.Contains(hud, "160") {
			t.Errorf("expected converted Overworld hint (-80, 160) for Nether waypoint, got %q", hud)
		}
		if strings.Contains(hud, "Ahead") || strings.Contains(hud, "Behind") || strings.Contains(hud, "Left") || strings.Contains(hud, "Right") {
			t.Errorf("cross-dimension waypoint must not show direct bearing, got %q", hud)
		}
	})

	t.Run("end_mismatch_never_cross_converts", func(t *testing.T) {
		wpEnd := &Waypoint{
			Name:      "EndCity",
			X:         1000,
			Y:         64,
			Z:         -500,
			Dimension: DimensionEnd,
		}
		hud := tr.FormatHUD(wpEnd, 30*time.Millisecond, true)
		if strings.Contains(hud, "EndCity") || strings.Contains(hud, "125") || strings.Contains(hud, "8000") {
			t.Errorf("End waypoint must never be cross-converted or shown with OW bearing, got %q", hud)
		}
	})
}

func TestTrackerConcurrencySafety(t *testing.T) {
	tr := NewTracker()
	now := time.Now()
	tr.ObserveServerPacket(&packet.StartGame{
		EntityRuntimeID: 5,
		PlayerPosition:  mgl32.Vec3{0, 64, 0},
		Dimension:       DimensionOverworld,
	}, now)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				ts := now.Add(time.Duration(j*50) * time.Millisecond)
				tr.ObserveClientPacket(&packet.PlayerAuthInput{
					Position: mgl32.Vec3{float32(j), 64 + PlayerEyeHeight, float32(id)},
					Yaw:      float32(j % 360),
				}, ts)
				_ = tr.Snapshot()
				_ = tr.FormatHUD(nil, 25*time.Millisecond, true)
			}
		}(i)
	}
	wg.Wait()
}
