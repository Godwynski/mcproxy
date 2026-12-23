package hack

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
)

func TestRadar_Closest8DirectionsAndDedup(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld() // self at (0, 65.62, 0)
	mod := NewRadar()
	m := NewManager(ctx, w, "", []Module{mod})
	if err := m.Set("radar", "interval", "1"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled("radar", true); err != nil {
		t.Fatal(err)
	}
	ctx.said = nil

	// Passive mob and far-away hostile (>64m) must be ignored.
	spawnMob(w, 2, "minecraft:cow", mgl32.Vec3{0, 64, -5})
	spawnMob(w, 3, "minecraft:zombie", mgl32.Vec3{0, 64, -80})

	// 9 valid targets within 64 blocks: 8 compass directions + 1 extra farther away.
	spawnPlayer(w, 10, "NorthP", mgl32.Vec3{0, 65.62, -10})
	spawnPlayer(w, 11, "NorthEastP", mgl32.Vec3{10, 65.62, -10})
	spawnPlayer(w, 12, "EastP", mgl32.Vec3{15, 65.62, 0})
	spawnMob(w, 13, "minecraft:skeleton", mgl32.Vec3{15, 64, 15})           // SE
	spawnMob(w, 14, "minecraft:creeper", mgl32.Vec3{0, 64, 25})             // S
	spawnMob(w, 15, "minecraft:spider", mgl32.Vec3{-20, 64, 20})            // SW
	spawnMob(w, 16, "minecraft:zombie_villager_v2", mgl32.Vec3{-30, 64, 0}) // W
	spawnMob(w, 17, "minecraft:blaze", mgl32.Vec3{-25, 64, -25})            // NW
	spawnPlayer(w, 18, "FarP", mgl32.Vec3{0, 65.62, -60})                   // 9th closest -> excluded

	// 19 ticks: nothing printed yet.
	for range 19 {
		_ = mod.OnTick(ctx, w)
	}
	if len(ctx.said) != 0 {
		t.Fatalf("expected no radar output before interval, got %v", ctx.said)
	}

	// 20th tick: prints 8 closest with compass directions.
	_ = mod.OnTick(ctx, w)
	if len(ctx.said) != 1 {
		t.Fatalf("expected 1 radar message, got %d", len(ctx.said))
	}
	msg := ctx.said[0]
	for _, want := range []string{"Radar (9, nearest 8)", "NorthP", " N", "NorthEastP", " NE", "EastP", " E", "skeleton", " SE", "creeper", " S", "spider", " SW", "zombie villager ", " W", "blaze", " NW"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("expected %q in radar output %q", want, msg)
		}
	}
	for _, unwanted := range []string{"cow", "FarP"} {
		if strings.Contains(msg, unwanted) {
			t.Fatalf("unexpected %q in radar output %q", unwanted, msg)
		}
	}

	// Unchanged world after another interval: should NOT re-print.
	for range 20 {
		_ = mod.OnTick(ctx, w)
	}
	if len(ctx.said) != 1 {
		t.Fatalf("expected no duplicate output when unchanged, got %v", ctx.said)
	}

	// World changes (new closer entity) -> prints again.
	spawnPlayer(w, 19, "NearP", mgl32.Vec3{0, 65.62, -3})
	for range 20 {
		_ = mod.OnTick(ctx, w)
	}
	if len(ctx.said) != 2 || !strings.Contains(ctx.said[1], "NearP") {
		t.Fatalf("expected updated radar message with NearP, got %v", ctx.said)
	}
}
