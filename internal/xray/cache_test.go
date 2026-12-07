package xray

import (
	"bytes"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func makeLevelChunk(dim, x, z int32, payload []byte, subChunks uint32) *packet.LevelChunk {
	return &packet.LevelChunk{
		Dimension:     dim,
		Position:      protocol.ChunkPos{x, z},
		SubChunkCount: subChunks,
		RawPayload:    payload,
	}
}

func TestChunkCacheBoundsAndLRUEviction(t *testing.T) {
	c := NewChunkCache(3)
	if st := c.Stats(); st.MaxColumns != 3 || st.Current != 0 || st.Peak != 0 {
		t.Fatalf("initial stats = %+v", st)
	}

	raw := join([]byte{8, 1}, layer(1, stone, diamond))
	c.Observe(makeLevelChunk(packet.DimensionOverworld, 0, 0, raw, 1))
	c.Observe(makeLevelChunk(packet.DimensionOverworld, 1, 0, raw, 1))
	c.Observe(makeLevelChunk(packet.DimensionOverworld, 2, 0, raw, 1))

	// Refresh (0,0) so (1,0) becomes least-recently-used.
	c.Observe(makeLevelChunk(packet.DimensionOverworld, 0, 0, raw, 1))
	if c.Len() != 3 {
		t.Fatalf("updating existing key changed len to %d", c.Len())
	}

	// Inserting (3,0) must evict (1,0), keeping (3,0), (0,0), (2,0).
	c.Observe(makeLevelChunk(packet.DimensionOverworld, 3, 0, raw, 1))
	st := c.Stats()
	if st.Current != 3 || st.Peak != 3 || st.Evictions != 1 {
		t.Fatalf("stats after LRU eviction = %+v, want Current=3 Peak=3 Evictions=1", st)
	}

	pks := c.RedrawPackets(nil)
	if len(pks) != 3 {
		t.Fatalf("len(RedrawPackets) = %d, want 3", len(pks))
	}
	seen := make(map[protocol.ChunkPos]bool, 3)
	for _, pk := range pks {
		lc := pk.(*packet.LevelChunk)
		seen[lc.Position] = true
	}
	if seen[protocol.ChunkPos{1, 0}] {
		t.Fatal("expected LRU column (1,0) to be evicted")
	}
	for _, want := range []protocol.ChunkPos{{0, 0}, {2, 0}, {3, 0}} {
		if !seen[want] {
			t.Fatalf("expected column %v to remain cached", want)
		}
	}
}

func TestChunkCacheDefaultMaxColumns(t *testing.T) {
	c := NewChunkCache(0)
	if got := c.Stats().MaxColumns; got != DefaultMaxColumns {
		t.Fatalf("default MaxColumns = %d, want %d", got, DefaultMaxColumns)
	}
}

func TestChunkCachePublisherPruningAndDimensionClear(t *testing.T) {
	c := NewChunkCache(64)
	raw := join([]byte{8, 1}, layer(1, stone, diamond))

	// Populate a 7x7 grid around (0,0) -> 49 columns.
	for x := int32(-3); x <= 3; x++ {
		for z := int32(-3); z <= 3; z++ {
			c.Observe(makeLevelChunk(packet.DimensionOverworld, x, z, raw, 1))
		}
	}
	if c.Len() != 49 || c.Peak() != 49 {
		t.Fatalf("len=%d peak=%d, want 49/49", c.Len(), c.Peak())
	}

	// Publisher moves far away: center (10,10) in chunks (160,160 in blocks), radius 32 blocks (2 chunks + 2 margin = 4).
	// None of [-3..3] are within 4 chunks of (10,10), so all 49 should be pruned.
	c.Observe(&packet.NetworkChunkPublisherUpdate{
		Position: protocol.BlockPos{160, 64, 160},
		Radius:   32,
	})
	if c.Len() != 0 {
		t.Fatalf("expected all distant columns pruned, got %d remaining", c.Len())
	}
	if c.Peak() != 49 {
		t.Fatalf("peak should stay 49 after prune, got %d", c.Peak())
	}

	// Add 3 chunks around (10,10) and 1 chunk out of range (20,20).
	c.Observe(makeLevelChunk(packet.DimensionOverworld, 10, 10, raw, 1))
	c.Observe(makeLevelChunk(packet.DimensionOverworld, 11, 10, raw, 1))
	c.Observe(makeLevelChunk(packet.DimensionOverworld, 12, 10, raw, 1))
	c.Observe(makeLevelChunk(packet.DimensionOverworld, 20, 20, raw, 1))
	c.Observe(&packet.NetworkChunkPublisherUpdate{
		Position: protocol.BlockPos{160, 64, 160},
		Radius:   32,
	})
	if c.Len() != 3 {
		t.Fatalf("expected 3 in-radius chunks, got %d", c.Len())
	}

	// Dimension change clears cache completely and increments DimensionClears while keeping Peak.
	c.Observe(&packet.ChangeDimension{Dimension: packet.DimensionNether})
	st := c.Stats()
	if st.Current != 0 || st.DimensionClears != 1 || st.Peak != 49 {
		t.Fatalf("stats after ChangeDimension = %+v", st)
	}
}

func TestChunkCacheImmutabilityAndPresetToggleAndParseFailures(t *testing.T) {
	c := NewChunkCache(16)
	coal := Hash("minecraft:coal_ore", nil)
	rawGood := join([]byte{9, 1, 0x00}, layer(2, stone, coal, diamond, water))
	origGood := bytes.Clone(rawGood)
	src := makeLevelChunk(packet.DimensionOverworld, 0, 0, rawGood, 1)
	c.Observe(src)

	// Mutating source packet after caching must not affect cached copy.
	src.RawPayload[0] = 0xFF

	// Also cache one malformed chunk to verify parse-failure counting & pass-through.
	rawBad := []byte{7, 1}
	c.Observe(makeLevelChunk(packet.DimensionOverworld, 1, 0, rawBad, 1))

	diamondOnly, err := NewFilter(Config{Preset: PresetCustom, SelectedOres: map[string]bool{"diamond": true}})
	if err != nil {
		t.Fatal(err)
	}
	overworld, err := NewFilter(Config{Preset: PresetOverworld})
	if err != nil {
		t.Fatal(err)
	}

	// Toggle ON (diamond only).
	onPks := c.RedrawPackets(diamondOnly)
	if len(onPks) != 2 {
		t.Fatalf("len(onPks) = %d, want 2", len(onPks))
	}
	if st := c.Stats(); st.ParseFailures != 1 || st.Redraws != 2 {
		t.Fatalf("stats after ON redraw = %+v, want ParseFailures=1 Redraws=2", st)
	}
	wantDiamond := join([]byte{9, 1, 0x00}, layer(2, GlassID(), GlassID(), diamond, water))
	for _, pk := range onPks {
		lc := pk.(*packet.LevelChunk)
		if lc.Position == (protocol.ChunkPos{0, 0}) {
			if !bytes.Equal(lc.RawPayload, wantDiamond) {
				t.Fatal("diamond-only redraw mismatch")
			}
			// Mutate emitted slice to ensure cache stays pristine.
			lc.RawPayload[0] = 0xEE
		} else if !bytes.Equal(lc.RawPayload, rawBad) {
			t.Fatal("malformed chunk did not pass through intact")
		}
	}

	// Switch preset to Overworld (coal becomes visible again!).
	owPks := c.RedrawPackets(overworld)
	wantOverworld := join([]byte{9, 1, 0x00}, layer(2, GlassID(), coal, diamond, water))
	for _, pk := range owPks {
		lc := pk.(*packet.LevelChunk)
		if lc.Position == (protocol.ChunkPos{0, 0}) && !bytes.Equal(lc.RawPayload, wantOverworld) {
			t.Fatal("overworld preset redraw did not restore coal ore from pristine raw cache")
		}
	}

	// Toggle OFF (filter == nil) restores exact original raw payload.
	offPks := c.RedrawPackets(nil)
	for _, pk := range offPks {
		lc := pk.(*packet.LevelChunk)
		if lc.Position == (protocol.ChunkPos{0, 0}) && !bytes.Equal(lc.RawPayload, origGood) {
			t.Fatal("OFF redraw did not restore exact raw payload")
		}
	}

	// Live FilterPacket also counts parse failures when given a bad SubChunk packet.
	badSub := &packet.SubChunk{
		SubChunkEntries: []protocol.SubChunkEntry{
			{Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option([]byte{8, 1, 2 << 1})},
		},
	}
	before := c.Stats().ParseFailures
	_ = c.FilterPacket(diamondOnly, badSub)
	if c.Stats().ParseFailures != before+1 {
		t.Fatalf("expected ParseFailures to increment to %d, got %d", before+1, c.Stats().ParseFailures)
	}
}

func TestChunkCacheStressRepeatedTogglesAndDimensionChanges(t *testing.T) {
	const maxCols = 256
	c := NewChunkCache(maxCols)
	overworldFilter, err := NewFilter(Config{Preset: PresetOverworld})
	if err != nil {
		t.Fatal(err)
	}
	netherFilter, err := NewFilter(Config{Preset: PresetNether})
	if err != nil {
		t.Fatal(err)
	}
	diamondFilter, err := NewFilter(Config{Preset: PresetCustom, SelectedOres: map[string]bool{"diamond": true}})
	if err != nil {
		t.Fatal(err)
	}

	owRaw := join([]byte{9, 2, 0x00}, layer(2, stone, Hash("minecraft:coal_ore", nil), diamond, water), layer(0, water))
	netherRaw := join([]byte{9, 1, 0x00}, layer(2, Hash("minecraft:netherrack", nil), Hash("minecraft:ancient_debris", nil), Hash("minecraft:quartz_ore", nil), Hash("minecraft:lava", map[string]any{"liquid_depth": int32(0)})))

	// Simulate exploring 600 chunks in Overworld with publisher updates and repeated preset toggles,
	// switching to Nether, exploring 400 chunks, toggling again, and returning to Overworld.
	for step := int32(0); step < 60; step++ {
		cx := step * 2
		for dx := int32(-2); dx <= 2; dx++ {
			for dz := int32(-1); dz <= 0; dz++ {
				c.Observe(makeLevelChunk(packet.DimensionOverworld, cx+dx, dz, owRaw, 1))
			}
		}
		if step%5 == 0 {
			c.Observe(&packet.NetworkChunkPublisherUpdate{
				Position: protocol.BlockPos{cx << 4, 64, 0},
				Radius:   128, // 8 chunks + 2 margin = 10 chunks
			})
		}
		if step%10 == 0 {
			_ = c.RedrawPackets(overworldFilter)
			_ = c.RedrawPackets(diamondFilter)
			_ = c.RedrawPackets(nil)
		}
		if c.Len() > maxCols {
			t.Fatalf("cache exceeded maxCols bound: %d > %d", c.Len(), maxCols)
		}
	}

	// Switch to Nether.
	c.Observe(&packet.ChangeDimension{Dimension: packet.DimensionNether})
	if c.Len() != 0 {
		t.Fatalf("cache not empty after dimension change: %d", c.Len())
	}

	for step := int32(0); step < 40; step++ {
		cx := step * 2
		for dx := int32(-2); dx <= 2; dx++ {
			for dz := int32(-1); dz <= 0; dz++ {
				c.Observe(makeLevelChunk(packet.DimensionNether, cx+dx, dz, netherRaw, 1))
			}
		}
		if step%10 == 0 {
			_ = c.RedrawPackets(netherFilter)
			_ = c.RedrawPackets(nil)
		}
		if c.Len() > maxCols {
			t.Fatalf("cache exceeded maxCols bound in Nether: %d > %d", c.Len(), maxCols)
		}
	}

	// Return to Overworld.
	c.Observe(&packet.ChangeDimension{Dimension: packet.DimensionOverworld})

	st := c.Stats()
	if st.Peak == 0 || st.Peak > maxCols {
		t.Fatalf("unexpected peak %d (max %d)", st.Peak, maxCols)
	}
	if st.DimensionClears != 2 {
		t.Fatalf("DimensionClears = %d, want 2", st.DimensionClears)
	}
	if st.ParseFailures != 0 {
		t.Fatalf("ParseFailures = %d, want 0", st.ParseFailures)
	}
	if st.Redraws == 0 {
		t.Fatal("expected non-zero redraws during stress test")
	}
	t.Logf("stress stats: max=%d peak=%d evictions=%d dim_clears=%d redraws=%d parse_failures=%d",
		st.MaxColumns, st.Peak, st.Evictions, st.DimensionClears, st.Redraws, st.ParseFailures)
}

func BenchmarkChunkCacheRedrawToggle(b *testing.B) {
	c := NewChunkCache(DefaultMaxColumns)
	raw := join([]byte{9, 2, 0x00}, layer(2, stone, Hash("minecraft:iron_ore", nil), diamond, water), layer(0, water))
	for x := int32(0); x < 16; x++ {
		for z := int32(0); z < 16; z++ {
			c.Observe(makeLevelChunk(packet.DimensionOverworld, x, z, raw, 1))
		}
	}
	f, err := NewFilter(Config{Preset: PresetOverworld})
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			_ = c.RedrawPackets(f)
		} else {
			_ = c.RedrawPackets(nil)
		}
	}
}

func TestChunkCacheSubChunkRequestModeRedrawAndRestore(t *testing.T) {
	c := NewChunkCache(1) // maxSubChunks = 24
	planks := Hash("minecraft:cherry_planks", nil)
	chest := Hash("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"})
	rawSub := join(
		[]byte{9, 1, 0x04},
		buildPalettedLayer(2, []uint32{planks, stone, diamond, chest}, map[[3]int]int{
			{1, 2, 3}: 2, // diamond at (33, 66, 51)
			{4, 5, 6}: 3, // chest at (36, 69, 54)
		}),
	)
	origSub := bytes.Clone(rawSub)

	// Request-mode LevelChunk (SubChunkCount == 0, biomes only) followed by SubChunk response.
	c.Observe(&packet.LevelChunk{
		Dimension:     packet.DimensionOverworld,
		Position:      protocol.ChunkPos{2, 3},
		SubChunkCount: 0,
		SubChunkLimit: protocol.Option[int32](24),
		RawPayload:    []byte{0x01, 0x02},
	})
	subPk := &packet.SubChunk{
		Dimension: packet.DimensionOverworld,
		Position:  protocol.SubChunkPos{2, 4, 3},
		SubChunkEntries: []protocol.SubChunkEntry{
			{
				Offset:     protocol.SubChunkOffset{0, 0, 0},
				Result:     protocol.SubChunkResultSuccess,
				RawPayload: protocol.Option(rawSub),
			},
			{
				Offset: protocol.SubChunkOffset{0, 1, 0},
				Result: protocol.SubChunkResultSuccessAllAir,
			},
		},
	}
	c.Observe(subPk)

	// Mutating source slice after Observe must not corrupt cached data.
	rawSub[0] = 0xFF

	if c.SubChunkLen() != 1 {
		t.Fatalf("SubChunkLen = %d, want 1", c.SubChunkLen())
	}

	// TargetsNear must find both indexed targets.
	near := c.TargetsNear(packet.DimensionOverworld, 34, 67, 52, 16)
	if len(near) != 2 {
		t.Fatalf("TargetsNear = %+v, want 2 (diamond + chest)", near)
	}

	wallsFilter, err := NewFilter(Config{Preset: PresetAll, ThroughWalls: true})
	if err != nil {
		t.Fatal(err)
	}

	// Redraw ON must re-send the request-mode LevelChunk shell so Bedrock issues SubChunkRequest
	// (Bedrock 1.26 silently ignores unsolicited SubChunk packets for loaded chunks).
	onPks := c.RedrawPackets(wallsFilter)
	if len(onPks) != 1 {
		t.Fatalf("len(RedrawPackets(wallsFilter)) = %d, want 1 LevelChunk shell", len(onPks))
	}
	lc, ok := onPks[0].(*packet.LevelChunk)
	if !ok || lc.SubChunkCount != 0 || lc.Position != (protocol.ChunkPos{2, 3}) {
		t.Fatalf("expected request-mode *packet.LevelChunk shell at {2,3}, got %#v", onPks[0])
	}

	// Local SubChunkRequest replay answers both terrain (filtered) and cached AllAir entries.
	req := &packet.SubChunkRequest{
		Dimension: packet.DimensionOverworld,
		Position:  protocol.SubChunkPos{2, 4, 3},
		Offsets:   []protocol.SubChunkOffset{{0, 0, 0}, {0, 1, 0}},
	}
	scOn, answered := c.AnswerSubChunkRequest(req, wallsFilter)
	if !answered || scOn == nil || len(scOn.SubChunkEntries) != 2 {
		t.Fatalf("AnswerSubChunkRequest(wallsFilter) = (%+v, %v), want 2 entries", scOn, answered)
	}
	gotFiltered, _ := scOn.SubChunkEntries[0].RawPayload.Value()
	wantFiltered := join(
		[]byte{9, 1, 0x04},
		buildPalettedLayer(2, []uint32{GlassID(), GlassID(), diamond, chest}, map[[3]int]int{
			{1, 2, 3}: 2,
			{4, 5, 6}: 3,
		}),
	)
	if !bytes.Equal(gotFiltered, wantFiltered) {
		t.Fatalf("ThroughWalls AnswerSubChunkRequest payload mismatch")
	}
	if scOn.SubChunkEntries[1].Result != protocol.SubChunkResultSuccessAllAir {
		t.Fatalf("entry 1 result = %d, want SubChunkResultSuccessAllAir", scOn.SubChunkEntries[1].Result)
	}

	// Local replay with nil filter restores exact pristine original sub-chunk payload.
	scOff, answered := c.AnswerSubChunkRequest(req, nil)
	if !answered || scOff == nil {
		t.Fatalf("AnswerSubChunkRequest(nil) failed: %v", answered)
	}
	rawOut, _ := scOff.SubChunkEntries[0].RawPayload.Value()
	if !bytes.Equal(rawOut, origSub) {
		t.Fatalf("OFF AnswerSubChunkRequest did not restore original SubChunk payload")
	}

	// A block changes inside that sub-chunk: the cached copy is stale, so the request must go to the server.
	c.ObserveUpdateBlock(&packet.UpdateBlock{Position: protocol.BlockPos{34, 66, 52}, NewBlockRuntimeID: 7})
	if _, answered := c.AnswerSubChunkRequest(req, nil); answered {
		t.Fatal("answered a sub-chunk request from a copy older than a block edit (ghost blocks)")
	}
	// Fresh data from the server makes the cache usable again.
	c.Observe(&packet.SubChunk{Dimension: packet.DimensionOverworld, Position: protocol.SubChunkPos{2, 4, 3},
		SubChunkEntries: []protocol.SubChunkEntry{{Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option(origSub)}}})
	if _, answered := c.AnswerSubChunkRequest(req, nil); !answered {
		t.Fatal("fresh server data did not clear the stale mark")
	}

	// Cache miss on uncached offset returns (nil, false) so proxy forwards to upstream Realm.
	missReq := &packet.SubChunkRequest{
		Dimension: packet.DimensionOverworld,
		Position:  protocol.SubChunkPos{2, 4, 3},
		Offsets:   []protocol.SubChunkOffset{{0, 0, 0}, {0, 2, 0}},
	}
	if resp, ok := c.AnswerSubChunkRequest(missReq, wallsFilter); ok || resp != nil {
		t.Fatalf("expected cache miss for uncached offset, got (%+v, %v)", resp, ok)
	}

	// Live UpdateBlock mining the diamond removes it from TargetsNear; UpdateSubChunkBlocks adds one back.
	c.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{33, 66, 51}, NewBlockRuntimeID: stone, Layer: 0})
	if got := c.TargetsNear(packet.DimensionOverworld, 34, 67, 52, 16); len(got) != 1 || got[0].Kind != TargetChest {
		t.Fatalf("TargetsNear after UpdateBlock = %+v, want only chest", got)
	}
	c.Observe(&packet.UpdateSubChunkBlocks{
		Blocks: []protocol.BlockChangeEntry{
			{BlockPos: protocol.BlockPos{35, 66, 51}, BlockRuntimeID: diamond},
		},
	})
	if got := c.TargetsNear(packet.DimensionOverworld, 34, 67, 52, 16); len(got) != 2 {
		t.Fatalf("TargetsNear after UpdateSubChunkBlocks = %+v, want 2", got)
	}

	// All-air update at (2,4,3) must evict the previously cached sub-chunk and its targets.
	c.Observe(&packet.SubChunk{
		Dimension: packet.DimensionOverworld,
		Position:  protocol.SubChunkPos{2, 4, 3},
		SubChunkEntries: []protocol.SubChunkEntry{
			{Offset: protocol.SubChunkOffset{0, 0, 0}, Result: protocol.SubChunkResultSuccessAllAir},
		},
	})
	if c.SubChunkLen() != 0 {
		t.Fatalf("all-air update did not evict sub-chunk: len=%d", c.SubChunkLen())
	}
	if got := c.TargetsNear(packet.DimensionOverworld, 34, 67, 52, 16); len(got) != 0 {
		t.Fatalf("all-air update did not clear sub-chunk targets: %+v", got)
	}

	// LRU bound check: maxColumns=1 -> maxSubChunks=24; inserting 30 distinct sub-chunks caps at 24.
	for y := int32(0); y < 30; y++ {
		c.Observe(&packet.SubChunk{
			Dimension: packet.DimensionOverworld,
			Position:  protocol.SubChunkPos{2, y, 3},
			SubChunkEntries: []protocol.SubChunkEntry{
				{Offset: protocol.SubChunkOffset{0, 0, 0}, Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option(origSub)},
			},
		})
	}
	if c.SubChunkLen() != 24 {
		t.Fatalf("SubChunk LRU cap = %d, want 24", c.SubChunkLen())
	}

	// Publisher pruning removes far sub-chunks (pos 2,3 is outside radius 32 around chunk 20,20).
	c.Observe(&packet.NetworkChunkPublisherUpdate{
		Position: protocol.BlockPos{20 << 4, 64, 20 << 4},
		Radius:   32,
	})
	if c.SubChunkLen() != 0 {
		t.Fatalf("publisher update did not prune distant sub-chunks: len=%d", c.SubChunkLen())
	}

	// ChangeDimension clears sub-chunks too.
	c.Observe(&packet.SubChunk{
		Dimension: packet.DimensionOverworld,
		Position:  protocol.SubChunkPos{20, 4, 20},
		SubChunkEntries: []protocol.SubChunkEntry{
			{Offset: protocol.SubChunkOffset{0, 0, 0}, Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option(origSub)},
		},
	})
	if c.SubChunkLen() != 1 {
		t.Fatalf("expected 1 cached sub-chunk before dimension change, got %d", c.SubChunkLen())
	}
	c.Observe(&packet.ChangeDimension{Dimension: packet.DimensionNether})
	if c.SubChunkLen() != 0 {
		t.Fatalf("ChangeDimension did not clear sub-chunks: len=%d", c.SubChunkLen())
	}
}

func TestTargetsNearNegativeChunkBorder(t *testing.T) {
	c := NewChunkCache(8)
	chest := Hash("minecraft:chest", map[string]any{"minecraft:cardinal_direction": "north"})
	// Block x=-17 is in chunk -2. A player at x=-0.5 with radius 16 reaches it (centre -16.5 is 16 away),
	// but truncating -16.5 toward zero gave chunk -1, so it was missed.
	c.ObserveUpdateBlock(&packet.UpdateBlock{Position: protocol.BlockPos{-17, 64, 0}, NewBlockRuntimeID: chest})
	if got := c.TargetsNear(packet.DimensionOverworld, -0.5, 64.5, 0.5, 16); len(got) != 1 {
		t.Fatalf("TargetsNear = %+v, want the chest at x=-17", got)
	}
}

func TestChunkCacheRevisionAndSphereFiltering(t *testing.T) {
	c := NewChunkCache(8)
	r0 := c.Revision()

	// Read-only queries do not bump Revision.
	_ = c.Len()
	_ = c.Stats()
	_ = c.TargetsNear(packet.DimensionOverworld, 0, 0, 0, 16)
	if c.Revision() != r0 {
		t.Fatalf("read-only operations changed revision from %d to %d", r0, c.Revision())
	}

	c.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{3, 64, 3}, NewBlockRuntimeID: diamond})
	r1 := c.Revision()
	if r1 <= r0 {
		t.Fatalf("UpdateBlock did not bump revision (%d -> %d)", r0, r1)
	}

	raw := join([]byte{9, 1, 0x04}, buildPalettedLayer(1, []uint32{stone, diamond}, map[[3]int]int{{15, 0, 15}: 1}))
	c.Observe(&packet.SubChunk{
		Dimension: packet.DimensionOverworld,
		Position:  protocol.SubChunkPos{0, 4, 0},
		SubChunkEntries: []protocol.SubChunkEntry{
			{Offset: protocol.SubChunkOffset{0, 0, 0}, Result: protocol.SubChunkResultSuccess, RawPayload: protocol.Option(raw)},
		},
	})
	r2 := c.Revision()
	if r2 <= r1 {
		t.Fatalf("PutSubChunk did not bump revision (%d -> %d)", r1, r2)
	}

	// SubChunk (0,4,0) contains diamond at (15,64,15) whose center (15.5,64.5,15.5) is ~17.68m from (3,64.5,3).
	// Radius 12 intersects subchunk (0,4,0) AABB, so sphere-AABB check must still exclude out-of-radius (15,64,15).
	hits := c.BlocksMatchingWithIDNear(packet.DimensionOverworld, 3, 64.5, 3, 12, func(id uint32) bool { return id == diamond })
	if len(hits) != 0 {
		t.Fatalf("expected 0 hits within radius 12 for (15,64,15), got %+v", hits)
	}
	// Increasing radius to 20 includes (15,64,15).
	hits = c.BlocksMatchingWithIDNear(packet.DimensionOverworld, 3, 64.5, 3, 20, func(id uint32) bool { return id == diamond })
	if len(hits) != 1 || hits[0].X != 15 {
		t.Fatalf("expected diamond at (15,64,15) within radius 20, got %+v", hits)
	}

	c.Clear()
	if c.Revision() <= r2 {
		t.Fatalf("Clear did not bump revision (%d -> %d)", r2, c.Revision())
	}
}

// The client loads the nearest chunks first. When the server's view held more columns than
// the cache, LRU evicted exactly the chunks around the player (AutoBuild then saw its whole
// build site as unloaded). The publisher radius must grow the cache to fit the view.
func TestPublisherRadiusGrowsCacheSoNearChunksSurvive(t *testing.T) {
	c := NewChunkCache(3)
	c.Observe(&packet.NetworkChunkPublisherUpdate{Radius: 5 * 16}) // 5-chunk view: (2*7+1)^2 columns
	if st := c.Stats(); st.MaxColumns != 15*15 {
		t.Fatalf("MaxColumns = %d after a 5-chunk publisher radius, want %d", st.MaxColumns, 15*15)
	}
	raw := join([]byte{9, 1, 0xFC}, buildPalettedLayer(0, []uint32{stone}, nil))
	// Nearest first, then outward, as the client requests them.
	for x := int32(0); x < 5; x++ {
		for z := int32(0); z < 5; z++ {
			c.Observe(makeLevelChunk(packet.DimensionOverworld, x, z, raw, 1))
		}
	}
	if st := c.Stats(); st.Current != 25 || st.Evictions != 0 {
		t.Fatalf("stats = %+v, want all 25 columns kept with no evictions", st)
	}
	if got, ok := c.BlockAt(1, -60, 1); !ok || got != stone {
		t.Fatalf("first-loaded column was lost: BlockAt = %#x, %v", got, ok)
	}

	// The radius never shrinks the cache, and growth is capped.
	c.Observe(&packet.NetworkChunkPublisherUpdate{Radius: 16})
	if st := c.Stats(); st.MaxColumns != 15*15 {
		t.Fatalf("a smaller radius shrank MaxColumns to %d", st.MaxColumns)
	}
	c.Observe(&packet.NetworkChunkPublisherUpdate{Radius: 1000 * 16})
	if st := c.Stats(); st.MaxColumns != maxPublisherColumns {
		t.Fatalf("MaxColumns = %d for a huge radius, want cap %d", st.MaxColumns, maxPublisherColumns)
	}
}
