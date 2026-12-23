package xray

import (
	"maps"
	"slices"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func anyID(t *testing.T, name string) uint32 {
	t.Helper()
	ids := slices.Sorted(maps.Keys(ResolveBlockHashes(name)))
	if len(ids) == 0 {
		t.Fatalf("no block %q", name)
	}
	return ids[0]
}

func waterID(t *testing.T, depth int32) uint32 {
	t.Helper()
	for id := range ResolveBlockHashes("water") {
		if _, states, _ := BlockState(id); states["liquid_depth"] == depth {
			return id
		}
	}
	t.Fatalf("no water of depth %d", depth)
	return 0
}

func TestLiquidRules(t *testing.T) {
	for _, tc := range []struct {
		name               string
		holds, water, lava bool
	}{
		{"minecraft:stone", false, true, true},
		{"oak_slab", true, true, true},
		{"minecraft:oak_fence", true, true, true},
		{"minecraft:glass", false, true, true},
		{"minecraft:torch", false, false, false},
		{"minecraft:air", false, false, false},
		{"minecraft:water", false, false, false},
		{"", false, false, false},
	} {
		if HoldsWater(tc.name) != tc.holds || StopsFluid(tc.name, "water") != tc.water || StopsFluid(tc.name, "lava") != tc.lava {
			t.Errorf("%q: holds water %v, stops water %v, stops lava %v, want %+v", tc.name, HoldsWater(tc.name), StopsFluid(tc.name, "water"), StopsFluid(tc.name, "lava"), tc)
		}
	}
}

func TestWaterloggedAtReadsTheSecondBlockLayer(t *testing.T) {
	const dim = packet.DimensionOverworld
	fence, still, running, air := anyID(t, "oak_fence"), waterID(t, 0), waterID(t, 3), anyID(t, "air")
	raw := join([]byte{9, 2, 0}, buildPalettedLayer(1, []uint32{air, fence}, map[[3]int]int{{1, 2, 3}: 1, {2, 2, 3}: 1, {3, 2, 3}: 1}),
		buildPalettedLayer(2, []uint32{air, still, running}, map[[3]int]int{{1, 2, 3}: 1, {2, 2, 3}: 2}))
	c := NewChunkCache(8)
	if c.WaterloggedAt(1, 2, 3) {
		t.Fatal("waterlogged in a chunk nobody has seen")
	}
	publishSubChunk(c, dim, 0, 0, 0, protocol.SubChunkResultSuccess, raw)
	for x, want := range map[int32]bool{0: false, 1: true, 2: false, 3: false} {
		if got := c.WaterloggedAt(x, 2, 3); got != want {
			t.Errorf("x %d: waterlogged %v, want %v", x, got, want)
		}
	}
	// A block that changes beside it leaves it alone, and new chunk data replaces everything.
	c.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{5, 2, 3}, NewBlockRuntimeID: stone})
	if !c.WaterloggedAt(1, 2, 3) {
		t.Error("dry after another block changed")
	}
	publishSubChunk(c, dim, 0, 0, 0, protocol.SubChunkResultSuccess, join([]byte{9, 1, 0}, buildPalettedLayer(0, []uint32{fence}, nil)))
	if c.WaterloggedAt(1, 2, 3) {
		t.Error("still waterlogged after the chunk came again without water")
	}
}

func TestWaterloggedAtFollowsBlockUpdates(t *testing.T) {
	const dim = packet.DimensionOverworld
	fence, still, running, air := anyID(t, "oak_fence"), waterID(t, 0), waterID(t, 3), anyID(t, "air")
	type change struct{ layer, id uint32 }
	for _, tc := range []struct {
		name    string
		changes []change
		want    bool
	}{
		{"placed into still water", []change{{0, still}, {0, fence}}, true},
		{"placed into running water", []change{{0, running}, {0, fence}}, false},
		{"placed on land", []change{{0, fence}}, false},
		{"a block that takes the place of the water", []change{{0, still}, {0, stone}}, false},
		{"a bucket on it", []change{{0, fence}, {1, still}}, true},
		{"its water taken", []change{{0, still}, {0, fence}, {1, air}}, false},
		{"broken, then placed again on land", []change{{0, still}, {0, fence}, {0, air}, {0, fence}}, false},
		{"broken, its water left", []change{{0, still}, {0, fence}, {0, still}, {0, fence}}, true},
		{"another state of the same block", []change{{0, still}, {0, fence}, {0, anyID(t, "spruce_fence")}}, true},
		{"water told for a plain block", []change{{0, stone}, {1, still}}, false},
	} {
		for _, bulk := range []bool{false, true} {
			c := NewChunkCache(8)
			publishSubChunk(c, dim, 0, 0, 0, protocol.SubChunkResultSuccess, join([]byte{9, 1, 0}, buildPalettedLayer(0, []uint32{air}, nil)))
			for _, ch := range tc.changes {
				at := protocol.BlockPos{4, 5, 6}
				entry := []protocol.BlockChangeEntry{{BlockPos: at, BlockRuntimeID: ch.id}}
				switch {
				case !bulk:
					c.Observe(&packet.UpdateBlock{Position: at, NewBlockRuntimeID: ch.id, Layer: ch.layer})
				case ch.layer == 1:
					c.Observe(&packet.UpdateSubChunkBlocks{Extra: entry})
				default:
					c.Observe(&packet.UpdateSubChunkBlocks{Blocks: entry})
				}
			}
			if got := c.WaterloggedAt(4, 5, 6); got != tc.want {
				t.Errorf("%s (bulk %v): waterlogged %v, want %v", tc.name, bulk, got, tc.want)
			}
			c.Clear()
			if c.WaterloggedAt(4, 5, 6) || len(c.wet) != 0 {
				t.Errorf("%s: remembered after Clear", tc.name)
			}
		}
	}
}
