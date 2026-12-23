package xray

import (
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"mcproxy/internal/miner"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var newSubChunkBenchmarkClock = func() func() time.Duration {
	epoch := time.Now()
	return func() time.Duration { return time.Since(epoch) }
}

func publishSubChunk(c *ChunkCache, dim, sx, sy, sz int32, result byte, raw []byte) {
	entry := protocol.SubChunkEntry{Result: result}
	if len(raw) != 0 {
		entry.RawPayload = protocol.Option(raw)
	}
	c.PutSubChunk(&packet.SubChunk{Dimension: dim, Position: protocol.SubChunkPos{sx, sy, sz},
		SubChunkEntries: []protocol.SubChunkEntry{entry}})
}

// BenchmarkPlanToOresChunkCache40k compares the per-cell legacy read path
// against one decoded lookup per sub-chunk in the planner's cell cache.
func BenchmarkPlanToOresChunkCache40k(b *testing.B) {
	for _, tc := range []struct {
		name string
		bulk bool
	}{{"BlockAt", false}, {"SubChunkIDs", true}} {
		b.Run(tc.name, func(b *testing.B) {
			const dim = packet.DimensionOverworld
			c := NewChunkCache(32)
			materials := []string{"stone", "deepslate", "granite", "diorite", "andesite", "tuff",
				"cobbled_deepslate", "coal_ore", "iron_ore", "gold_ore", "copper_ore", "lapis_ore",
				"redstone_ore", "emerald_ore", "air", "diamond_ore"}
			var palette []uint32
			for _, name := range materials {
				ids := slices.Sorted(maps.Keys(ResolveBlockHashes(name)))
				if len(ids) == 0 {
					b.Fatalf("benchmark material %q has no runtime ID", name)
				}
				palette = append(palette, ids[0])
			}
			placements := map[[3]int]int{}
			for x := range 16 {
				for y := range 16 {
					for z := range 16 {
						placements[[3]int{x, y, z}] = (x*13 + y*11 + z*7) % (len(palette) - 2)
					}
				}
			}
			normal := join([]byte{9, 1, 0}, buildPalettedLayer(4, palette, placements))
			placements[[3]int{0, 4, 0}] = len(palette) - 2
			placements[[3]int{0, 5, 0}] = len(palette) - 2
			starting := join([]byte{9, 1, 0}, buildPalettedLayer(4, palette, placements))
			delete(placements, [3]int{0, 4, 0})
			delete(placements, [3]int{0, 5, 0})
			placements[[3]int{7, 4, 7}] = len(palette) - 1
			target := join([]byte{9, 1, 0}, buildPalettedLayer(4, palette, placements))
			for x := int32(-8); x <= 8; x++ {
				for z := int32(-8); z <= 8; z++ {
					raw := normal
					if x == 0 && z == 0 {
						raw = starting
					} else if x == 8 && z == 8 {
						raw = target
					}
					publishSubChunk(c, dim, x, 0, z, protocol.SubChunkResultSuccess, raw)
				}
			}
			opts := miner.DefaultOptions()
			opts.MinY, opts.MaxY, opts.MaxExpansions, opts.HeuristicWeight = 4, 4, 40000, 1
			opts.HorizontalHeuristic = true
			start := miner.Pos{Y: 4}
			ores := []miner.Pos{{X: 8*16 + 7, Y: 4, Z: 8*16 + 7}}
			b.ReportAllocs()
			planToOre := func() {
				var seen map[SubChunkKey]*[4096]uint32
				if tc.bulk {
					seen = make(map[SubChunkKey]*[4096]uint32)
				}
				grid := miner.NewCachedGrid(func(x, y, z int32) (string, bool) {
					if seen != nil {
						sk := SubChunkKey{Dimension: dim, X: x >> 4, Y: y >> 4, Z: z >> 4}
						ids, cached := seen[sk]
						if !cached {
							ids, _ = c.SubChunkIDs(dim, sk.X, sk.Y, sk.Z)
							seen[sk] = ids
						}
						if ids != nil {
							return BlockName(ids[blockStorageIndex(x, y, z)])
						}
					}
					id, ok := c.BlockAt(x, y, z)
					if !ok {
						return "", false
					}
					return BlockName(id)
				}, func(string) int { return 13 })
				plan, found := miner.PlanToOres(grid, start, miner.Pos{X: 1}, ores, opts)
				if found || plan.Expanded != opts.MaxExpansions {
					b.Fatalf("benchmark consumed %d expansions, want %d (found: %v)", plan.Expanded, opts.MaxExpansions, found)
				}
			}
			for b.Loop() {
				planToOre()
			}
			// Time lock holds separately so clock calls do not inflate ns/op.
			clear(c.decoded)
			c.decodedOrder.Init()
			c.mu.clock = newSubChunkBenchmarkClock()
			for range min(3, b.N) {
				planToOre()
			}
			c.mu.clock = nil
			b.ReportMetric(float64(c.mu.maxHold.Nanoseconds()), "max-lock-ns")
		})
	}
}

func TestSubChunkIDsReadsSerializedLayerZero(t *testing.T) {
	const dim = packet.DimensionOverworld
	c := NewChunkCache(8)
	raw := join(
		[]byte{8, 1}, buildPalettedLayer(0, []uint32{water}, nil),
		[]byte{9, 2, 0xfa},
		buildPalettedLayer(3, []uint32{stone, diamond, glass}, map[[3]int]int{{1, 2, 3}: 1, {15, 15, 15}: 2}),
		buildPalettedLayer(0, []uint32{water}, nil),
	)
	c.Put(makeLevelChunk(dim, -1, -2, raw, 2))
	ids, ok := c.SubChunkIDs(dim, -1, -6, -2)
	if !ok {
		t.Fatal("did not decode a loaded inline sub-chunk")
	}
	for x := int32(0); x < 16; x++ {
		for y := int32(0); y < 16; y++ {
			for z := int32(0); z < 16; z++ {
				got, ok := c.BlockAt(x-16, y-96, z-32)
				if !ok || got != ids[x<<8|z<<4|y] {
					t.Fatalf("cell (%d,%d,%d) bulk=%x legacy=%x (ok=%v)", x, y, z, ids[x<<8|z<<4|y], got, ok)
				}
			}
		}
	}
	if ids[1<<8|3<<4|2] != diamond || ids[4095] != glass || ids[0] != stone {
		t.Fatalf("wrong decoded palette entries: %x %x %x", ids[1<<8|3<<4|2], ids[4095], ids[0])
	}
	if again, ok := c.SubChunkIDs(dim, -1, -6, -2); !ok || again != ids {
		t.Fatal("second lookup did not reuse the decoded snapshot")
	}
	if _, ok := c.SubChunkIDs(packet.DimensionNether, -1, -6, -2); ok {
		t.Fatal("lookup crossed dimensions")
	}
}

func TestSubChunkIDsRefreshesDataWithoutChangingPublishedSnapshots(t *testing.T) {
	const dim = packet.DimensionOverworld
	c := NewChunkCache(8)
	raw := join([]byte{9, 1, 4}, buildPalettedLayer(0, []uint32{stone}, nil))
	c.Put(makeLevelChunk(dim, 0, 0, raw, 1))
	raw[0] = 0 // Cached input must be a defensive copy.
	base, ok := c.SubChunkIDs(dim, 0, 4, 0)
	if !ok || base[0] != stone {
		t.Fatal("cached input was changed by caller")
	}

	c.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{0, 64, 0}, NewBlockRuntimeID: diamond})
	c.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{0, 65, 0}, NewBlockRuntimeID: water, Layer: 1})
	c.Observe(&packet.UpdateSubChunkBlocks{Blocks: []protocol.BlockChangeEntry{
		{BlockPos: protocol.BlockPos{0, 66, 0}, BlockRuntimeID: glass},
	}})
	edited, ok := c.SubChunkIDs(dim, 0, 4, 0)
	if !ok || edited == base || edited[0] != diamond || edited[1] != stone || edited[2] != glass || base[0] != stone {
		t.Fatal("updates were omitted, a secondary layer replaced terrain, or an older snapshot changed")
	}

	// A newer request-mode payload supersedes the inline payload and edits.
	newRaw := join([]byte{9, 1, 10}, buildPalettedLayer(0, []uint32{glass}, nil))
	publishSubChunk(c, dim, 0, 4, 0, protocol.SubChunkResultSuccess, newRaw)
	fresh, ok := c.SubChunkIDs(dim, 0, 4, 0)
	if !ok || fresh[0] != glass || fresh[2] != glass || edited[0] != diamond {
		t.Fatal("replacement data failed to supersede edits or changed an older snapshot")
	}
	c.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{0, 64, 0}, NewBlockRuntimeID: diamond})
	publishSubChunk(c, dim, 0, 4, 0, protocol.SubChunkResultSuccessAllAir, nil)
	air, ok := c.SubChunkIDs(dim, 0, 4, 0)
	if want := Hash("minecraft:air", nil); !ok || air[0] != want || air[4095] != want {
		t.Fatal("fresh all-air status did not supersede older terrain and block edits")
	}
	if id, ok := c.BlockAt(0, 64, 0); !ok || id != air[0] {
		t.Fatal("per-cell and bulk lookups disagree about all-air terrain")
	}
	publishSubChunk(c, dim, 0, 4, 0, protocol.SubChunkResultIndexOutOfBounds, nil)
	if _, ok := c.SubChunkIDs(dim, 0, 4, 0); ok {
		t.Fatal("out-of-bounds response returned old inline terrain")
	}
	c.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{500, 64, 0}, NewBlockRuntimeID: diamond})
	if _, ok := c.SubChunkIDs(dim, 500>>4, 4, 0); ok {
		t.Fatal("a single block update made an unloaded sub-chunk known")
	}
	if id, ok := c.BlockAt(500, 64, 0); !ok || id != diamond {
		t.Fatal("standalone edit is unavailable to the per-cell fallback")
	}
}

func TestSubChunkIDsTracksRawEvictionAndPruning(t *testing.T) {
	const dim = packet.DimensionOverworld
	c := NewChunkCache(1)
	raw := join([]byte{9, 1, 0}, buildPalettedLayer(0, []uint32{stone}, nil))
	c.Put(makeLevelChunk(dim, 0, 0, raw, 1))
	if _, ok := c.SubChunkIDs(dim, 0, 0, 0); !ok {
		t.Fatal("initial inline data absent")
	}
	c.Put(makeLevelChunk(dim, 1, 0, raw, 1))
	if _, ok := c.SubChunkIDs(dim, 0, 0, 0); ok {
		t.Fatal("decoded data survived eviction of its inline column")
	}
	for x := int32(0); x < 25; x++ {
		publishSubChunk(c, dim, x, 0, 1, protocol.SubChunkResultSuccess, raw)
		if _, ok := c.SubChunkIDs(dim, x, 0, 1); !ok {
			t.Fatalf("failed loading sub-chunk %d", x)
		}
	}
	if _, ok := c.SubChunkIDs(dim, 0, 0, 1); ok {
		t.Fatal("decoded data survived eviction of its request-mode payload")
	}
	c.PrunePublisher(&packet.NetworkChunkPublisherUpdate{Position: protocol.BlockPos{16, 0, 0}})
	if _, ok := c.SubChunkIDs(dim, 24, 0, 1); ok {
		t.Fatal("decoded sub-chunk survived publisher pruning")
	}
	if _, ok := c.SubChunkIDs(dim, 1, 0, 0); !ok {
		t.Fatal("pruning removed the nearby inline sub-chunk")
	}
	c.Observe(&packet.ChangeDimension{Dimension: packet.DimensionNether})
	if _, ok := c.SubChunkIDs(dim, 1, 0, 0); ok {
		t.Fatal("decoded data survived a dimension change")
	}
}

func TestSubChunkIDsNewInlinePayloadSupersedesRequestData(t *testing.T) {
	const dim = packet.DimensionOverworld
	c := NewChunkCache(8)
	raw := join([]byte{9, 1, 4}, buildPalettedLayer(0, []uint32{stone}, nil))
	replaced := join([]byte{9, 1, 4}, buildPalettedLayer(0, []uint32{diamond}, nil))
	for _, oldResult := range []byte{protocol.SubChunkResultSuccess, protocol.SubChunkResultSuccessAllAir, protocol.SubChunkResultIndexOutOfBounds} {
		t.Run(string(rune('0'+oldResult)), func(t *testing.T) {
			publishSubChunk(c, dim, 0, 4, 0, oldResult, raw)
			c.SubChunkIDs(dim, 0, 4, 0) // Warm the old source when it is available.
			c.Put(makeLevelChunk(dim, 0, 0, replaced, 1))
			got, ok := c.SubChunkIDs(dim, 0, 4, 0)
			if !ok || got[0] != diamond {
				t.Fatalf("fresh inline payload hidden by older request result %d", oldResult)
			}
			if id, ok := c.BlockAt(0, 64, 0); !ok || id != diamond {
				t.Fatalf("per-cell fallback returned %x, %v after new inline terrain", id, ok)
			}
		})
	}
}

func TestSubChunkIDsDoesNotRevealOldInlineDataAfterRequestEviction(t *testing.T) {
	const dim = packet.DimensionOverworld
	c := NewChunkCache(1)
	raw := join([]byte{9, 1, 0}, buildPalettedLayer(0, []uint32{stone}, nil))
	newer := join([]byte{9, 1, 0}, buildPalettedLayer(0, []uint32{diamond}, nil))
	c.Put(makeLevelChunk(dim, 0, 0, raw, 1))
	publishSubChunk(c, dim, 0, 0, 0, protocol.SubChunkResultSuccess, newer)
	if ids, ok := c.SubChunkIDs(dim, 0, 0, 0); !ok || ids[0] != diamond {
		t.Fatal("newer request payload did not supersede inline terrain")
	}
	for sx := int32(1); sx <= 24; sx++ {
		publishSubChunk(c, dim, sx, 0, 0, protocol.SubChunkResultSuccess, raw)
	}
	if _, ok := c.SubChunkIDs(dim, 0, 0, 0); ok {
		t.Fatal("request eviction revealed older inline terrain")
	}
	if _, ok := c.BlockAt(0, 0, 0); ok {
		t.Fatal("per-cell fallback revealed older inline terrain")
	}
}

func TestSubChunkIDsNeverExposeDiscardedEditsAsRawTerrain(t *testing.T) {
	const dim = packet.DimensionOverworld
	c := NewChunkCache(8)
	c.maxEdits = 50_000
	raw := join([]byte{9, 1, 0}, buildPalettedLayer(0, []uint32{stone}, nil))
	pk := &packet.UpdateSubChunkBlocks{}
	for sx := int32(0); sx < 13; sx++ {
		publishSubChunk(c, dim, sx, 0, 0, protocol.SubChunkResultSuccess, raw)
		c.SubChunkIDs(dim, sx, 0, 0)
		for x := int32(0); x < 16; x++ {
			for y := int32(0); y < 16; y++ {
				for z := int32(0); z < 16; z++ {
					pk.Blocks = append(pk.Blocks, protocol.BlockChangeEntry{
						BlockPos: protocol.BlockPos{sx<<4 | x, y, z}, BlockRuntimeID: diamond,
					})
				}
			}
		}
	}
	c.Observe(pk)
	for sx := int32(0); sx < 13; sx++ {
		if ids, ok := c.SubChunkIDs(dim, sx, 0, 0); ok {
			for i, id := range ids {
				if id != diamond {
					t.Fatalf("sub-chunk %d cell %d reported stale terrain after edit eviction", sx, i)
				}
			}
		}
		if id, ok := c.BlockAt(sx<<4, 0, 0); ok && id != diamond {
			t.Fatalf("per-cell fallback reported stale terrain after edit eviction at %d", sx)
		}
	}
	// What is given up is far from the blocks that change now: a build goes on with the ground it stands on.
	for sx, want := range map[int32]bool{0: false, 11: true, 12: true} {
		if _, ok := c.BlockAt(sx<<4, 0, 0); ok != want {
			t.Errorf("sub-chunk %d known: %v, want %v", sx, ok, want)
		}
	}
}

func TestSubChunkIDsDecodedLRURecency(t *testing.T) {
	const dim = packet.DimensionOverworld
	c := NewChunkCache(32)
	raw := join([]byte{9, 1, 0}, buildPalettedLayer(0, []uint32{stone}, nil))
	snapshots := make([]*[4096]uint32, 513)
	for x := range len(snapshots) {
		publishSubChunk(c, dim, int32(x), 0, 0, protocol.SubChunkResultSuccess, raw)
		if x == 512 {
			if got, ok := c.SubChunkIDs(dim, 0, 0, 0); !ok || got != snapshots[0] {
				t.Fatal("first decoded chunk was evicted before the LRU filled")
			}
		}
		got, ok := c.SubChunkIDs(dim, int32(x), 0, 0)
		if !ok {
			t.Fatalf("bulk lookup of %d failed", x)
		}
		snapshots[x] = got
	}
	if got, ok := c.SubChunkIDs(dim, 0, 0, 0); !ok || got != snapshots[0] {
		t.Fatal("LRU discarded a recently used snapshot")
	}
	if got, ok := c.SubChunkIDs(dim, 1, 0, 0); !ok || got == snapshots[1] || got[0] != stone {
		t.Fatal("oldest snapshot was not evicted and re-decoded from the retained raw payload")
	}
}

func TestSubChunkIDsConcurrentReadsAndEdits(t *testing.T) {
	const dim = packet.DimensionOverworld
	c := NewChunkCache(8)
	raw := join([]byte{9, 1, 0}, buildPalettedLayer(0, []uint32{stone}, nil))
	publishSubChunk(c, dim, 0, 0, 0, protocol.SubChunkResultSuccess, raw)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 128 {
				ids, ok := c.SubChunkIDs(dim, 0, 0, 0)
				if !ok || ids[0] != ids[1] {
					t.Errorf("reader saw a partial batched edit: %v", ok)
					return
				}
			}
		})
	}
	for i := range 64 {
		id := stone
		if i%2 == 0 {
			id = diamond
		}
		c.Observe(&packet.UpdateSubChunkBlocks{Blocks: []protocol.BlockChangeEntry{
			{BlockPos: protocol.BlockPos{0, 0, 0}, BlockRuntimeID: id},
			{BlockPos: protocol.BlockPos{0, 1, 0}, BlockRuntimeID: id},
		}})
	}
	wg.Wait()
}

func TestSubChunkIDsRejectsBrokenPalettes(t *testing.T) {
	const dim = packet.DimensionOverworld
	c := NewChunkCache(8)
	broken := join([]byte{9, 1, 0}, buildPalettedLayer(2, []uint32{stone}, map[[3]int]int{{15, 15, 15}: 2}))
	publishSubChunk(c, dim, 0, 0, 0, protocol.SubChunkResultSuccess, broken)
	if _, ok := c.SubChunkIDs(dim, 0, 0, 0); ok {
		t.Fatal("decoded an out-of-range palette index")
	}
	if id, ok := c.BlockAt(0, 0, 0); !ok || id != stone {
		t.Fatal("valid individual cells should remain accessible through the fallback")
	}
}
