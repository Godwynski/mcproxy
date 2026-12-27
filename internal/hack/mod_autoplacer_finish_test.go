package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// runPlacer starts filling the box between two corners and plays 20 seconds of it.
func runPlacer(t *testing.T, w *World, from, to string) *AutoPlacer {
	t.Helper()
	w.Inventory[0] = blockItem(10, 64)
	ap, ctx := NewAutoPlacer(), &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{ap})
	for _, line := range []string{".place pos1 " + from, ".place pos2 " + to, ".place start"} {
		if _, err := m.Command(line); err != nil {
			t.Fatal(err)
		}
	}
	if !ap.Enabled() {
		t.Fatalf("not started: %v", ctx.said)
	}
	for i := range 400 {
		m.HandleClient(authInput(w.Self.Pos, uint64(i+1), 0))
	}
	return ap
}

// A block this version has no name for is still a block: the cell is filled.
func TestAutoPlacerFinishesNextToABlockItCannotName(t *testing.T) {
	for name, tc := range map[string]struct {
		loaded, running bool
	}{
		"loaded, unknown id": {true, false},
		"not loaded":         {false, true},
	} {
		t.Run(name, func(t *testing.T) {
			w := placerTestWorld(protocol.BlockPos{12, 64, 0}, map[protocol.BlockPos]string{
				{14, 64, 0}: "minecraft:stone_bricks", {15, 64, 0}: "minecraft:stone_bricks"})
			known := w.BlockAt
			w.BlockAt = func(x, y, z int32) (string, bool) {
				if x == 16 {
					return "", false
				}
				return known(x, y, z)
			}
			w.BlockIDAt = func(x, _, _ int32) (uint32, bool) { return 0x7abcdef1, x != 16 || tc.loaded }
			if ap := runPlacer(t, w, "14 64 0", "16 64 0"); ap.Enabled() != tc.running {
				t.Errorf("still running = %v, want %v: %s", ap.Enabled(), tc.running, ap.statusText(w))
			}
		})
	}
}

// Nothing can be built above or below a dimension, so those cells are not left to do.
func TestAutoPlacerFinishesAtTheEdgeOfTheWorld(t *testing.T) {
	for name, tc := range map[string]struct {
		dim, top, bottom int32
		feet             int32
		from, to         string
	}{
		"overworld top": {packet.DimensionOverworld, 319, -64, 317, "4 318 6", "4 320 6"},
		"nether bottom": {packet.DimensionNether, 127, 0, 2, "4 -3 6", "4 1 6"},
		"nether top":    {packet.DimensionNether, 127, 0, 125, "4 126 6", "4 129 6"},
		"end top":       {packet.DimensionEnd, 255, 0, 253, "4 254 6", "4 256 6"},
	} {
		t.Run(name, func(t *testing.T) {
			w := placerTestWorld(protocol.BlockPos{4, tc.feet, 4}, nil)
			w.Self.Dimension = tc.dim
			w.BlockAt = func(_, y, _ int32) (string, bool) {
				if y < tc.bottom || y > tc.top {
					return "", false
				}
				return "minecraft:stone_bricks", true
			}
			if ap := runPlacer(t, w, tc.from, tc.to); ap.Enabled() {
				t.Errorf("never finishes: %s", ap.statusText(w))
			}
		})
	}
}

// The Nether's chunks can hold air above its roof, where the server takes no block.
func TestAutoPlacerPlacesNothingAboveTheNether(t *testing.T) {
	w := placerTestWorld(protocol.BlockPos{4, 126, 4}, nil)
	w.Self.Dimension = packet.DimensionNether
	ap, ctx := NewAutoPlacer(), &fakeCtx{}
	w.Inventory[0] = blockItem(10, 64)
	m := NewManager(ctx, w, "", []Module{ap})
	for _, line := range []string{".place pos1 6 127 4", ".place pos2 6 129 4", ".place start"} {
		_, _ = m.Command(line)
	}
	m.HandleClient(authInput(w.Self.Pos, 1, 0))
	placed, _ := placedPositions(ctx.toServer)
	if len(placed) != 1 || placed[0][1] > 127 {
		t.Fatalf("placed at %v, want only the cell at Y 127", placed)
	}
}
