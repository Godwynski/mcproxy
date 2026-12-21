package xray

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestBlockAtReadsColumnsSubChunksAndUpdates(t *testing.T) {
	planks := Hash("minecraft:planks", nil)
	c := NewChunkCache(8)

	// Overworld column (0,0): a uniform stone sub-chunk at y index -4, then a two-layer
	// sub-chunk at y index 4 holding diamond and planks with water on layer 1.
	payload := join(
		[]byte{9, 1, 0xFC}, buildPalettedLayer(0, []uint32{stone}, nil),
		[]byte{9, 2, 4}, buildPalettedLayer(2, []uint32{stone, diamond, planks}, map[[3]int]int{{1, 2, 3}: 1, {5, 0, 7}: 2}),
		buildPalettedLayer(0, []uint32{water}, nil),
	)
	c.Put(makeLevelChunk(packet.DimensionOverworld, 0, 0, payload, 2))

	for _, tt := range []struct {
		x, y, z int32
		want    uint32
	}{
		{1, 66, 3, diamond},
		{5, 64, 7, planks},
		{0, 70, 0, stone},
		{2, -60, 2, stone},
	} {
		got, ok := c.BlockAt(tt.x, tt.y, tt.z)
		if !ok || got != tt.want {
			t.Fatalf("BlockAt(%d,%d,%d) = %#x, %v; want %#x", tt.x, tt.y, tt.z, got, ok, tt.want)
		}
	}
	if _, ok := c.BlockAt(0, 0, 0); ok {
		t.Fatal("sub-chunk absent from the column must report not cached")
	}
	if _, ok := c.BlockAt(100, 64, 100); ok {
		t.Fatal("uncached column must report not cached")
	}

	// A later block update wins over the cached payload.
	c.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{1, 66, 3}, NewBlockRuntimeID: stone})
	if got, _ := c.BlockAt(1, 66, 3); got != stone {
		t.Fatalf("block update ignored: %#x", got)
	}
	// Layer-1 updates (e.g. waterlogging) do not change the layer-0 block.
	c.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{5, 64, 7}, NewBlockRuntimeID: water, Layer: 1})
	if got, _ := c.BlockAt(5, 64, 7); got != planks {
		t.Fatalf("layer-1 update replaced layer-0 block: %#x", got)
	}
	// Fresh chunk data supersedes older updates.
	c.Put(makeLevelChunk(packet.DimensionOverworld, 0, 0, payload, 2))
	if got, _ := c.BlockAt(1, 66, 3); got != diamond {
		t.Fatalf("fresh column did not replace stale update: %#x", got)
	}

	// Request-mode sub-chunks are read the same way.
	sub := join([]byte{9, 1, 4}, buildPalettedLayer(1, []uint32{stone, planks}, map[[3]int]int{{2, 1, 2}: 1}))
	c.Observe(&packet.SubChunk{Dimension: packet.DimensionOverworld, Position: protocol.SubChunkPos{3, 4, 3},
		SubChunkEntries: []protocol.SubChunkEntry{{Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option(sub)}}})
	if got, ok := c.BlockAt(48+2, 65, 48+2); !ok || got != planks {
		t.Fatalf("sub-chunk BlockAt = %#x, %v; want planks", got, ok)
	}
	if got, _ := c.BlockAt(48, 64, 48); got != stone {
		t.Fatalf("sub-chunk default block = %#x, want stone", got)
	}

	// Changing dimension forgets everything.
	c.Observe(&packet.ChangeDimension{Dimension: packet.DimensionNether})
	if _, ok := c.BlockAt(1, 66, 3); ok {
		t.Fatal("blocks from the old dimension must be forgotten")
	}
}

func TestBlockAtUsesDecodedCacheAndEdits(t *testing.T) {
	c := NewChunkCache(8)
	payload := join([]byte{9, 1, 4}, buildPalettedLayer(1, []uint32{stone, diamond}, map[[3]int]int{{0, 0, 1}: 1}))
	c.Put(makeLevelChunk(packet.DimensionOverworld, 0, 0, payload, 1))

	// Populate decoded cache.
	ids, ok := c.SubChunkIDs(packet.DimensionOverworld, 0, 4, 0)
	if !ok || ids == nil {
		t.Fatal("SubChunkIDs failed")
	}
	// Mutate raw payload bytes in place inside cache entry to prove BlockAt serves from c.decoded,
	// not by re-parsing the raw sub-chunk bytes.
	c.mu.Lock()
	entry := c.entries[ChunkKey{Dimension: packet.DimensionOverworld, X: 0, Z: 0}].Value.(*cacheEntry)
	entry.pk.RawPayload[0] = 0xFF
	c.mu.Unlock()

	if got, ok := c.BlockAt(0, 64, 1); !ok || got != diamond {
		t.Fatalf("BlockAt(decoded clean) = (%#x, %v), want diamond", got, ok)
	}
	// Edit a different coordinate in the same sub-chunk (clears dec.ids while leaving dec.base intact).
	c.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{2, 64, 2}, NewBlockRuntimeID: glass})
	if got, ok := c.BlockAt(2, 64, 2); !ok || got != glass {
		t.Fatalf("BlockAt(edited) = (%#x, %v), want glass", got, ok)
	}
	if got, ok := c.BlockAt(0, 64, 1); !ok || got != diamond {
		t.Fatalf("BlockAt(decoded base after sibling edit) = (%#x, %v), want diamond", got, ok)
	}
}

func TestBlockNameLookupAndBlocksMatchingNear(t *testing.T) {
	cases := []struct {
		id   uint32
		want string
	}{
		{Hash("minecraft:stone", nil), "minecraft:stone"},
		{Hash("minecraft:diamond_ore", nil), "minecraft:diamond_ore"},
		{Hash("minecraft:deepslate", map[string]any{"pillar_axis": "y"}), "minecraft:deepslate"},
		{Hash("minecraft:oak_log", map[string]any{"pillar_axis": "x"}), "minecraft:oak_log"},
		{Hash("minecraft:air", nil), "minecraft:air"},
		{Hash("minecraft:lava", map[string]any{"liquid_depth": int32(0)}), "minecraft:lava"},
		{Hash("minecraft:mob_spawner", nil), "minecraft:mob_spawner"},
	}
	for _, tc := range cases {
		got, ok := BlockName(tc.id)
		if !ok || got != tc.want {
			t.Fatalf("BlockName(%#x) = (%q, %v), want (%q, true)", tc.id, got, ok, tc.want)
		}
	}
	if name, ok := BlockName(Hash("minecraft:not_a_real_block_xyz", nil)); ok || name != "" {
		t.Fatalf("unknown block hash returned (%q, %v), want empty/false", name, ok)
	}
	if name, states, ok := BlockState(Hash("minecraft:wheat", map[string]any{"growth": int32(7)})); !ok || name != "minecraft:wheat" || states["growth"] != int32(7) {
		t.Fatalf("BlockState(wheat growth=7) = (%q, %v, %v)", name, states, ok)
	}
	if name, states, ok := BlockState(Hash("minecraft:nether_wart", map[string]any{"age": int32(3)})); !ok || name != "minecraft:nether_wart" || states["age"] != int32(3) {
		t.Fatalf("BlockState(nether_wart age=3) = (%q, %v, %v)", name, states, ok)
	}

	c := NewChunkCache(8)
	spawner := Hash("minecraft:mob_spawner", nil)
	obsidian := Hash("minecraft:obsidian", nil)
	sub := join([]byte{9, 1, 4}, buildPalettedLayer(2, []uint32{stone, spawner, obsidian}, map[[3]int]int{
		{2, 2, 2}: 1,
		{4, 2, 4}: 2,
	}))
	c.Observe(&packet.SubChunk{
		Dimension: packet.DimensionOverworld,
		Position:  protocol.SubChunkPos{0, 4, 0},
		SubChunkEntries: []protocol.SubChunkEntry{
			{Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option(sub)},
		},
	})
	got := c.BlocksMatchingNear(packet.DimensionOverworld, 3, 66, 3, 16, func(id uint32) bool { return id == obsidian })
	if len(got) != 1 || got[0] != (BlockCoord{X: 4, Y: 66, Z: 4}) {
		t.Fatalf("BlocksMatchingNear(obsidian) = %+v, want [{4 66 4}]", got)
	}
	// Live UpdateBlock overrides cached block.
	c.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{4, 66, 4}, NewBlockRuntimeID: stone, Layer: 0})
	c.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{5, 66, 5}, NewBlockRuntimeID: obsidian, Layer: 0})
	got = c.BlocksMatchingNear(packet.DimensionOverworld, 3, 66, 3, 16, func(id uint32) bool { return id == obsidian })
	if len(got) != 1 || got[0] != (BlockCoord{X: 5, Y: 66, Z: 5}) {
		t.Fatalf("BlocksMatchingNear after edits = %+v, want [{5 66 5}]", got)
	}
}

// Bedrock leaves out empty sub-chunks above the highest non-empty one. A build in open sky
// sits in those sub-chunks, so they must read as air, not "not loaded".
func TestBlockAtTreatsSubChunksAboveTheServersTopAsAir(t *testing.T) {
	c := NewChunkCache(8)
	// Inline overworld column holding sub-chunks -4 and 4 only.
	payload := join(
		[]byte{9, 1, 0xFC}, buildPalettedLayer(0, []uint32{stone}, nil),
		[]byte{9, 1, 4}, buildPalettedLayer(0, []uint32{stone}, nil),
	)
	c.Put(makeLevelChunk(packet.DimensionOverworld, 0, 0, payload, 2))
	for _, y := range []int32{80, 150, 319} { // sub-chunks 5, 9 and 19: above the top one sent
		if got, ok := c.BlockAt(3, y, 3); !ok || got != airBlockID {
			t.Fatalf("BlockAt(3,%d,3) = %#x, %v; want air above the column's top", y, got, ok)
		}
	}
	if _, ok := c.BlockAt(3, 0, 3); ok {
		t.Fatal("a gap below the top sub-chunk is unknown, not air")
	}
	if _, ok := c.BlockAt(3, 320, 3); ok {
		t.Fatal("above the world height is not air the server declared")
	}
	if ids, ok := c.SubChunkIDs(packet.DimensionOverworld, 0, 9, 0); !ok || ids[0] != airBlockID || ids[4095] != airBlockID {
		t.Fatalf("SubChunkIDs above the top = %v; want an all-air sub-chunk", ok)
	}

	// Request mode: the column carries no blocks, only how many sub-chunks the client asks for.
	req := &packet.LevelChunk{Dimension: packet.DimensionOverworld, Position: protocol.ChunkPos{1, 0}, SubChunkLimit: protocol.Option(int32(12))}
	c.Put(req)
	if got, ok := c.BlockAt(16+2, 128, 2); !ok || got != airBlockID { // sub-chunk 8 = -4 + 12
		t.Fatalf("request mode above the limit = %#x, %v; want air", got, ok)
	}
	if _, ok := c.BlockAt(16+2, 127, 2); ok {
		t.Fatal("request mode below the limit stays unknown until its sub-chunk arrives")
	}
	// A real response above the limit still wins.
	sub := join([]byte{9, 1, 9}, buildPalettedLayer(0, []uint32{stone}, nil))
	c.Observe(&packet.SubChunk{Dimension: packet.DimensionOverworld, Position: protocol.SubChunkPos{1, 9, 0},
		SubChunkEntries: []protocol.SubChunkEntry{{Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option(sub)}}})
	if got, _ := c.BlockAt(16+2, 150, 2); got != stone {
		t.Fatalf("a sent sub-chunk above the limit = %#x, want stone", got)
	}
	// No limit (-1): the client asks for everything, so nothing is assumed.
	c.Put(&packet.LevelChunk{Dimension: packet.DimensionOverworld, Position: protocol.ChunkPos{2, 0}, SubChunkLimit: protocol.Option(int32(-1))})
	if _, ok := c.BlockAt(32+2, 200, 2); ok {
		t.Fatal("an unlimited request-mode column must not assume air")
	}

	// The Nether is 8 sub-chunks tall: y 200 is outside it.
	c.Observe(&packet.ChangeDimension{Dimension: packet.DimensionNether})
	c.Put(makeLevelChunk(packet.DimensionNether, 0, 0, join([]byte{9, 1, 0}, buildPalettedLayer(0, []uint32{stone}, nil)), 1))
	if got, ok := c.BlockAt(3, 100, 3); !ok || got != airBlockID {
		t.Fatalf("nether above the top = %#x, %v; want air", got, ok)
	}
	if _, ok := c.BlockAt(3, 200, 3); ok {
		t.Fatal("above the Nether ceiling is not declared air")
	}
}
