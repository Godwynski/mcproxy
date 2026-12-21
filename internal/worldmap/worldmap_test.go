package worldmap

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// encodeV9SubChunk builds a Bedrock v9 single-layer sub-chunk where blockAt(x,y,z) chooses the runtime ID.
func encodeV9SubChunk(subY int8, blockAt func(x, y, z int) uint32) []byte {
	palette := make([]uint32, 0, 8)
	pIdx := make(map[uint32]int, 8)
	indices := make([]int, 4096)
	for x := 0; x < 16; x++ {
		for z := 0; z < 16; z++ {
			for y := 0; y < 16; y++ {
				id := blockAt(x, y, z)
				idx, ok := pIdx[id]
				if !ok {
					idx = len(palette)
					pIdx[id] = idx
					palette = append(palette, id)
				}
				indices[(x<<8)|(z<<4)|y] = idx
			}
		}
	}

	var buf bytes.Buffer
	buf.WriteByte(9) // version 9
	buf.WriteByte(1) // 1 layer
	buf.WriteByte(byte(subY))

	if len(palette) == 1 {
		buf.WriteByte(1) // bits=0, network palette bit=1
		var tmp [8]byte
		n := binary.PutVarint(tmp[:], int64(int32(palette[0])))
		buf.Write(tmp[:n])
		return buf.Bytes()
	}

	bits := 4
	if len(palette) > 16 {
		bits = 8
	}
	perWord := 32 / bits
	words := (4096 + perWord - 1) / perWord
	buf.WriteByte(byte((bits << 1) | 1))

	for w := 0; w < words; w++ {
		var word uint32
		for j := 0; j < perWord; j++ {
			idx := w*perWord + j
			if idx >= 4096 {
				break
			}
			word |= uint32(indices[idx]) << uint(j*bits)
		}
		var raw [4]byte
		binary.LittleEndian.PutUint32(raw[:], word)
		buf.Write(raw[:])
	}

	var tmp [8]byte
	n := binary.PutVarint(tmp[:], int64(len(palette)))
	buf.Write(tmp[:n])
	for _, id := range palette {
		n = binary.PutVarint(tmp[:], int64(int32(id)))
		buf.Write(tmp[:n])
	}
	return buf.Bytes()
}

func TestWorldMap_DecodeColoursAndPNGDimensions(t *testing.T) {
	air := xray.Hash("minecraft:air", nil)
	grass := xray.Hash("minecraft:grass_block", nil)
	water := xray.Hash("minecraft:water", map[string]any{"liquid_depth": int32(0)})
	stone := xray.Hash("minecraft:stone", nil)
	unknown := uint32(0xdeadbeef)

	wm := New(Config{DataDir: t.TempDir(), TargetID: "realm:42", MaxTiles: 4})
	defer wm.Close()

	// Build chunk (0, 0) at subY=4 (y=64..79):
	// x<8: grass at y=70 (air above); x>=8: water at y=68 (stone below, air above);
	// (0, z=0): unknown block at y=75.
	raw := encodeV9SubChunk(4, func(x, y, z int) uint32 {
		if x == 0 && z == 0 && y == 11 {
			return unknown
		}
		if x < 8 {
			if y <= 6 {
				return grass
			}
			return air
		}
		if y <= 3 {
			return stone
		}
		if y == 4 {
			return water
		}
		return air
	})

	wm.Observe(&packet.StartGame{Dimension: packet.DimensionOverworld})
	wm.Observe(&packet.SubChunk{
		Dimension: packet.DimensionOverworld,
		Position:  protocol.SubChunkPos{0, 4, 0},
		SubChunkEntries: []protocol.SubChunkEntry{{
			Offset:     protocol.SubChunkOffset{0, 0, 0},
			Result:     protocol.SubChunkResultSuccess,
			RawPayload: protocol.Option(raw),
		}},
	})
	// Negative chunk (-1, -1) filled with stone via LevelChunk.
	negRaw := encodeV9SubChunk(0, func(_, y, _ int) uint32 {
		if y == 0 {
			return stone
		}
		return air
	})
	wm.Observe(&packet.LevelChunk{
		Dimension:     packet.DimensionOverworld,
		Position:      protocol.ChunkPos{-1, -1},
		SubChunkCount: 1,
		RawPayload:    negRaw,
	})
	// Live block edit higher than grass at (2, 80, 2) -> lava.
	lava := xray.Hash("minecraft:lava", map[string]any{"liquid_depth": int32(0)})
	wm.Observe(&packet.UpdateBlock{
		Position:          protocol.BlockPos{2, 80, 2},
		NewBlockRuntimeID: lava,
		Layer:             0,
	})
	// Lower edit at (3, 10, 3) must NOT overwrite grass at y=70.
	wm.Observe(&packet.UpdateBlock{
		Position:          protocol.BlockPos{3, 10, 3},
		NewBlockRuntimeID: lava,
		Layer:             0,
	})
	wm.Flush()

	data, err := wm.RenderPNG(packet.DimensionOverworld, 0, 0, 64, 48, 1.0)
	if err != nil {
		t.Fatalf("RenderPNG failed: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("png.Decode failed: %v", err)
	}
	if img.Bounds().Dx() != 64 || img.Bounds().Dy() != 48 {
		t.Fatalf("PNG dims = %dx%d, want 64x48", img.Bounds().Dx(), img.Bounds().Dy())
	}

	// At scale=1, center=(0,0), halfW=32, halfH=24 -> world (wx, wz) is at pixel (32+wx, 24+wz).
	checkPixel := func(wx, wz int, wantName string, want color.NRGBA) {
		t.Helper()
		got := color.NRGBAModel.Convert(img.At(32+wx, 24+wz)).(color.NRGBA)
		if got != want {
			t.Errorf("pixel at world (%d,%d) [%s] = %v, want %v", wx, wz, wantName, got, want)
		}
	}
	checkPixel(0, 0, "unknown", DefaultBlockColor)
	checkPixel(3, 3, "grass", BlockColor("minecraft:grass_block"))
	checkPixel(2, 2, "lava_edit", BlockColor("minecraft:lava"))
	checkPixel(10, 4, "water", BlockColor("minecraft:water"))
	checkPixel(-5, -5, "neg_stone", BlockColor("minecraft:stone"))
	checkPixel(25, 20, "unexplored", BackgroundColor)
}

func TestWorldMap_LRUEvictionAndReloadFromDisk(t *testing.T) {
	dir := t.TempDir()
	grass := xray.Hash("minecraft:grass_block", nil)
	sand := xray.Hash("minecraft:sand", nil)
	stone := xray.Hash("minecraft:stone", nil)
	water := xray.Hash("minecraft:water", map[string]any{"liquid_depth": int32(0)})

	wm := New(Config{DataDir: dir, TargetID: "realm:lru", MaxTiles: 2})
	defer wm.Close()

	tileBlocks := []uint32{grass, sand, stone, water}
	for i, bid := range tileBlocks {
		// Each tile spans 16 chunks (256 blocks), so chunkX = i*16 puts each in a distinct tile.
		raw := encodeV9SubChunk(4, func(_, y, _ int) uint32 {
			if y == 0 {
				return bid
			}
			return xray.Hash("minecraft:air", nil)
		})
		wm.Observe(&packet.LevelChunk{
			Dimension:     packet.DimensionOverworld,
			Position:      protocol.ChunkPos{int32(i * TileChunks), 0},
			SubChunkCount: 1,
			RawPayload:    raw,
		})
	}
	wm.Flush()

	st := wm.Stats()
	if st.InMemoryTiles != 2 {
		t.Fatalf("InMemoryTiles = %d, want 2 (hard cap)", st.InMemoryTiles)
	}
	if st.Evictions < 2 || st.DiskSaves < 2 {
		t.Fatalf("expected >=2 evictions and disk saves, got %+v", st)
	}

	// Evicted tile 0 (grass at world 0,0) must reload cleanly from disk PNG.
	data, err := wm.RenderPNG(packet.DimensionOverworld, 0, 0, 32, 32, 1.0)
	if err != nil {
		t.Fatalf("RenderPNG evicted tile failed: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if got := color.NRGBAModel.Convert(img.At(16, 16)).(color.NRGBA); got != BlockColor("minecraft:grass_block") {
		t.Fatalf("reloaded tile 0 pixel = %v, want grass %v", got, BlockColor("minecraft:grass_block"))
	}
	st2 := wm.Stats()
	if st2.InMemoryTiles > 2 || st2.DiskLoads < 1 {
		t.Fatalf("expected cap<=2 and disk load >=1, got %+v", st2)
	}
	wm.Close()

	// Fresh WorldMap instance on the same DataDir reloads persisted tiles from disk.
	wm2 := New(Config{DataDir: dir, TargetID: "realm:lru", MaxTiles: 2})
	defer wm2.Close()
	data2, err := wm2.RenderPNG(packet.DimensionOverworld, 256, 0, 32, 32, 1.0)
	if err != nil {
		t.Fatal(err)
	}
	img2, err := png.Decode(bytes.NewReader(data2))
	if err != nil {
		t.Fatal(err)
	}
	if got := color.NRGBAModel.Convert(img2.At(16, 16)).(color.NRGBA); got != BlockColor("minecraft:sand") {
		t.Fatalf("fresh instance tile 1 pixel = %v, want sand %v", got, BlockColor("minecraft:sand"))
	}

	// Ensure no leftover .tmp files in tile directory.
	tileDir := filepath.Join(dir, "map", "realm_lru", "dim_0")
	entries, err := os.ReadDir(tileDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp tile file: %s", e.Name())
		}
	}
}

func TestWorldMap_DisabledAndQueueDrop(t *testing.T) {
	// Disabled map ignores packets.
	wm := New(Config{MaxTiles: 2})
	defer wm.Close()
	wm.SetEnabled(false)
	wm.Observe(&packet.UpdateBlock{
		Position:          protocol.BlockPos{0, 64, 0},
		NewBlockRuntimeID: xray.Hash("minecraft:grass_block", nil),
		Layer:             0,
	})
	wm.Flush()
	data, err := wm.RenderPNG(0, 0, 0, 16, 16, 1.0)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if got := color.NRGBAModel.Convert(img.At(8, 8)).(color.NRGBA); got != BackgroundColor {
		t.Fatalf("disabled map painted pixel %v, want background %v", got, BackgroundColor)
	}

	// Queue-full drop test: hold worker lock by flooding a tiny queue; Observe must never block.
	wmDrop := New(Config{MaxTiles: 2, QueueSize: 1})
	defer wmDrop.Close()
	raw := encodeV9SubChunk(0, func(_, _, _ int) uint32 { return xray.Hash("minecraft:stone", nil) })
	for i := 0; i < 200; i++ {
		wmDrop.Observe(&packet.LevelChunk{
			Dimension:     0,
			Position:      protocol.ChunkPos{int32(i), 0},
			SubChunkCount: 1,
			RawPayload:    raw,
		})
	}
	wmDrop.Flush()
	if st := wmDrop.Stats(); st.ProcessedJobs == 0 {
		t.Fatalf("expected worker to process jobs, got %+v", st)
	}
}

// An unexplored area has no tile files; one render must look for each missing tile once,
// not once per pixel row.
func TestWorldMap_RenderChecksMissingTilesOnce(t *testing.T) {
	wm := New(Config{DataDir: t.TempDir(), TargetID: "realm:empty"})
	defer wm.Close()
	// 640 px at 0.5 px/block spans 1280 blocks: at most 6x6 tiles of 256 blocks.
	if _, err := wm.RenderPNG(0, 0, 0, 640, 640, 0.5); err != nil {
		t.Fatal(err)
	}
	if got := wm.Stats().DiskMisses; got == 0 || got > 36 {
		t.Fatalf("DiskMisses = %d, want 1..36", got)
	}
}

func TestWorldMap_SubChunkBlocksChangeDimRequestModeAndAirEdits(t *testing.T) {
	air := xray.Hash("minecraft:air", nil)
	grass := xray.Hash("minecraft:grass_block", nil)
	stone := xray.Hash("minecraft:stone", nil)
	lava := xray.Hash("minecraft:lava", map[string]any{"liquid_depth": int32(0)})
	sand := xray.Hash("minecraft:sand", nil)

	dir := t.TempDir()
	wm := New(Config{DataDir: dir, TargetID: "realm:ops", MaxTiles: 4})
	defer wm.Close()

	// Request-mode LevelChunk packets (SubChunkLimit set, or legacy >64 sentinel) must be ignored.
	wm.Observe(&packet.LevelChunk{
		Dimension:     packet.DimensionOverworld,
		Position:      protocol.ChunkPos{0, 0},
		SubChunkCount: 4,
		SubChunkLimit: protocol.Option(int32(24)),
		RawPayload:    []byte{9, 1, 0, 1, 0},
	})
	wm.Observe(&packet.LevelChunk{
		Dimension:     packet.DimensionOverworld,
		Position:      protocol.ChunkPos{1, 0},
		SubChunkCount: 4,
		SubChunkLimit: protocol.Option(int32(-1)),
		RawPayload:    []byte{9, 1, 0, 1, 0},
	})
	wm.Observe(&packet.LevelChunk{
		Dimension:     packet.DimensionOverworld,
		Position:      protocol.ChunkPos{2, 0},
		SubChunkCount: math.MaxUint32,
		RawPayload:    []byte{9, 1, 0, 1, 0},
	})
	wm.Flush()
	if st := wm.Stats(); st.ProcessedJobs != 0 || st.InMemoryTiles != 0 {
		t.Fatalf("request-mode LevelChunks should be no-ops, got %+v", st)
	}

	// Air edit on missing tile must NOT create a tile.
	wm.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{5, 64, 5}, NewBlockRuntimeID: air, Layer: 0})
	wm.Flush()
	if st := wm.Stats(); st.InMemoryTiles != 0 {
		t.Fatalf("air edit on missing tile created tile: %+v", st)
	}

	// UpdateSubChunkBlocks in Overworld places grass at (4, 70, 4) and stone at (6, 70, 6).
	wm.Observe(&packet.StartGame{Dimension: packet.DimensionOverworld})
	wm.Observe(&packet.UpdateSubChunkBlocks{
		Blocks: []protocol.BlockChangeEntry{
			{BlockPos: protocol.BlockPos{4, 70, 4}, BlockRuntimeID: grass},
			{BlockPos: protocol.BlockPos{6, 70, 6}, BlockRuntimeID: stone},
		},
	})
	// Lower edit at (4, 50, 4) must NOT overwrite grass at y=70.
	wm.Observe(&packet.UpdateSubChunkBlocks{
		Blocks: []protocol.BlockChangeEntry{
			{BlockPos: protocol.BlockPos{4, 50, 4}, BlockRuntimeID: lava},
		},
	})
	// Air edit below surface (6, 69, 6) and above surface (6, 71, 6) must NOT clear stone at y=70.
	wm.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{6, 69, 6}, NewBlockRuntimeID: air, Layer: 0})
	wm.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{6, 71, 6}, NewBlockRuntimeID: air, Layer: 0})
	// Air edit AT current surface (4, 70, 4) clears stale grass so subsequent lower edit populates sand.
	wm.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{4, 70, 4}, NewBlockRuntimeID: air, Layer: 0})
	// Also test pure surface clear without replacement at (8, 70, 8).
	wm.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{8, 70, 8}, NewBlockRuntimeID: grass, Layer: 0})
	wm.Observe(&packet.UpdateSubChunkBlocks{
		Blocks: []protocol.BlockChangeEntry{
			{BlockPos: protocol.BlockPos{8, 70, 8}, BlockRuntimeID: air},
			{BlockPos: protocol.BlockPos{4, 65, 4}, BlockRuntimeID: sand},
		},
	})

	// ChangeDimension to Nether routes subsequent edits to DimensionNether.
	wm.Observe(&packet.ChangeDimension{Dimension: packet.DimensionNether})
	wm.Observe(&packet.UpdateBlock{Position: protocol.BlockPos{4, 70, 4}, NewBlockRuntimeID: lava, Layer: 0})
	wm.Flush()

	pixelAt := func(dim int32, wx, wz int) color.NRGBA {
		t.Helper()
		data, err := wm.RenderPNG(dim, 0, 0, 32, 32, 1.0)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return color.NRGBAModel.Convert(img.At(16+wx, 16+wz)).(color.NRGBA)
	}

	if got := pixelAt(packet.DimensionOverworld, 6, 6); got != BlockColor("minecraft:stone") {
		t.Fatalf("overworld (6,6) = %v, want stone", got)
	}
	if got := pixelAt(packet.DimensionOverworld, 4, 4); got != BlockColor("minecraft:sand") {
		t.Fatalf("overworld (4,4) after surface air clear + lower sand = %v, want sand", got)
	}
	if got := pixelAt(packet.DimensionOverworld, 8, 8); got != BackgroundColor {
		t.Fatalf("overworld (8,8) after surface air clear = %v, want background", got)
	}
	if got := pixelAt(packet.DimensionNether, 4, 4); got != BlockColor("minecraft:lava") {
		t.Fatalf("nether (4,4) after ChangeDimension = %v, want lava", got)
	}
}

func TestWorldMap_ReloadPreservesTopYAndLegacyPNG(t *testing.T) {
	air := xray.Hash("minecraft:air", nil)
	grass := xray.Hash("minecraft:grass_block", nil)
	stone := xray.Hash("minecraft:stone", nil)
	lava := xray.Hash("minecraft:lava", map[string]any{"liquid_depth": int32(0)})
	sand := xray.Hash("minecraft:sand", nil)

	surfaceSubChunk := encodeV9SubChunk(4, func(_, y, _ int) uint32 {
		if y <= 6 {
			return grass // top at y = 64 + 6 = 70
		}
		return air
	})
	undergroundSubChunk := encodeV9SubChunk(1, func(_, y, _ int) uint32 {
		if y == 0 {
			return stone // top at y = 16
		}
		return air
	})

	pixelAt := func(t *testing.T, wm *WorldMap, wx, wz int) color.NRGBA {
		t.Helper()
		data, err := wm.RenderPNG(packet.DimensionOverworld, 0, 0, 32, 32, 1.0)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return color.NRGBAModel.Convert(img.At(16+wx, 16+wz)).(color.NRGBA)
	}

	t.Run("sidecar_persists_topY", func(t *testing.T) {
		dir := t.TempDir()
		wm := New(Config{DataDir: dir, TargetID: "realm:topy", MaxTiles: 1})
		defer wm.Close()

		wm.Observe(&packet.StartGame{Dimension: packet.DimensionOverworld})
		wm.Observe(&packet.SubChunk{
			Dimension: packet.DimensionOverworld,
			Position:  protocol.SubChunkPos{0, 4, 0},
			SubChunkEntries: []protocol.SubChunkEntry{{
				Offset:     protocol.SubChunkOffset{0, 0, 0},
				Result:     protocol.SubChunkResultSuccess,
				RawPayload: protocol.Option(surfaceSubChunk),
			}},
		})
		// Force eviction of tile (0,0) to disk (along with its .top sidecar).
		wm.Observe(&packet.UpdateBlock{
			Position:          protocol.BlockPos{TileSize * 2, 70, 0},
			NewBlockRuntimeID: stone,
			Layer:             0,
		})
		wm.Flush()

		topFile := filepath.Join(dir, "map", "realm_topy", "dim_0", "t_0_0.top")
		if _, err := os.Stat(topFile); err != nil {
			t.Fatalf("expected .top sidecar at %s: %v", topFile, err)
		}

		// Reload evicted tile (0,0) via underground SubChunk and UpdateBlock.
		wm.Observe(&packet.SubChunk{
			Dimension: packet.DimensionOverworld,
			Position:  protocol.SubChunkPos{0, 1, 0},
			SubChunkEntries: []protocol.SubChunkEntry{{
				Offset:     protocol.SubChunkOffset{0, 0, 0},
				Result:     protocol.SubChunkResultSuccess,
				RawPayload: protocol.Option(undergroundSubChunk),
			}},
		})
		wm.Observe(&packet.UpdateBlock{
			Position:          protocol.BlockPos{3, 20, 3},
			NewBlockRuntimeID: lava,
			Layer:             0,
		})
		// Above-surface update at (5, 80, 5) must still overwrite because exact topY (70) was restored.
		wm.Observe(&packet.UpdateBlock{
			Position:          protocol.BlockPos{5, 80, 5},
			NewBlockRuntimeID: sand,
			Layer:             0,
		})
		wm.Flush()

		if got := pixelAt(t, wm, 2, 2); got != BlockColor("minecraft:grass_block") {
			t.Fatalf("underground SubChunk overwrote surface: got %v, want grass", got)
		}
		if got := pixelAt(t, wm, 3, 3); got != BlockColor("minecraft:grass_block") {
			t.Fatalf("underground UpdateBlock overwrote surface: got %v, want grass", got)
		}
		if got := pixelAt(t, wm, 5, 5); got != BlockColor("minecraft:sand") {
			t.Fatalf("above-surface UpdateBlock did not update: got %v, want sand", got)
		}
	})

	t.Run("legacy_png_without_sidecar", func(t *testing.T) {
		dir := t.TempDir()
		wm := New(Config{DataDir: dir, TargetID: "realm:legacy", MaxTiles: 1})
		defer wm.Close()

		wm.Observe(&packet.StartGame{Dimension: packet.DimensionOverworld})
		wm.Observe(&packet.SubChunk{
			Dimension: packet.DimensionOverworld,
			Position:  protocol.SubChunkPos{0, 4, 0},
			SubChunkEntries: []protocol.SubChunkEntry{{
				Offset:     protocol.SubChunkOffset{0, 0, 0},
				Result:     protocol.SubChunkResultSuccess,
				RawPayload: protocol.Option(surfaceSubChunk),
			}},
		})
		// Force eviction of tile (0,0) to disk.
		wm.Observe(&packet.UpdateBlock{
			Position:          protocol.BlockPos{TileSize * 2, 70, 0},
			NewBlockRuntimeID: stone,
			Layer:             0,
		})
		wm.Flush()

		// Delete the .top sidecar to simulate a legacy PNG tile.
		topFile := filepath.Join(dir, "map", "realm_legacy", "dim_0", "t_0_0.top")
		if err := os.Remove(topFile); err != nil {
			t.Fatalf("remove sidecar: %v", err)
		}

		// Underground SubChunk and UpdateBlock must NOT overwrite opaque legacy pixels.
		wm.Observe(&packet.SubChunk{
			Dimension: packet.DimensionOverworld,
			Position:  protocol.SubChunkPos{0, 1, 0},
			SubChunkEntries: []protocol.SubChunkEntry{{
				Offset:     protocol.SubChunkOffset{0, 0, 0},
				Result:     protocol.SubChunkResultSuccess,
				RawPayload: protocol.Option(undergroundSubChunk),
			}},
		})
		wm.Observe(&packet.UpdateBlock{
			Position:          protocol.BlockPos{3, 20, 3},
			NewBlockRuntimeID: lava,
			Layer:             0,
		})
		wm.Flush()

		if got := pixelAt(t, wm, 2, 2); got != BlockColor("minecraft:grass_block") {
			t.Fatalf("underground SubChunk overwrote legacy surface: got %v, want grass", got)
		}
		if got := pixelAt(t, wm, 3, 3); got != BlockColor("minecraft:grass_block") {
			t.Fatalf("underground UpdateBlock overwrote legacy surface: got %v, want grass", got)
		}
	})
}

func TestWorldMap_RenderZoomedOutLoadsEachTileOnceAndSkipsEvictingDirtyTiles(t *testing.T) {
	dir := t.TempDir()
	grass := xray.Hash("minecraft:grass_block", nil)
	lava := xray.Hash("minecraft:lava", map[string]any{"liquid_depth": int32(0)})

	// Create 5x5 = 25 distinct tiles covering tx in [-2..2], tz in [-2..2] (all within 1024x1024 @ 0.25).
	wmInit := New(Config{DataDir: dir, TargetID: "realm:zoom", MaxTiles: 16})
	for tz := int32(-2); tz <= 2; tz++ {
		for tx := int32(-2); tx <= 2; tx++ {
			wmInit.Observe(&packet.UpdateBlock{
				Position:          protocol.BlockPos{tx*TileSize + 10, 64, tz*TileSize + 10},
				NewBlockRuntimeID: grass,
				Layer:             0,
			})
		}
	}
	wmInit.Flush()
	wmInit.Close()

	// Fresh instance with default 16-tile cap: all 25 tiles start on disk.
	wm := New(Config{DataDir: dir, TargetID: "realm:zoom", MaxTiles: 16})
	defer wm.Close()

	data, err := wm.RenderPNG(packet.DimensionOverworld, 0, 0, 1024, 1024, 0.25)
	if err != nil {
		t.Fatalf("RenderPNG failed: %v", err)
	}
	if img, err := png.Decode(bytes.NewReader(data)); err != nil || img.Bounds().Dx() != 1024 || img.Bounds().Dy() != 1024 {
		t.Fatalf("unexpected PNG result: bounds=%v err=%v", img.Bounds(), err)
	}
	st := wm.Stats()
	if st.DiskLoads != 25 {
		t.Fatalf("DiskLoads = %d, want exactly 25 (one per intersecting tile)", st.DiskLoads)
	}
	if st.InMemoryTiles > 16 || st.Evictions != 0 {
		t.Fatalf("expected InMemoryTiles<=16 and 0 evictions during read-only render, got %+v", st)
	}

	// Fill all 16 LRU slots with dirty tiles far from the rendered viewport, then render the 25 disk tiles.
	// Read-only RenderPNG must not evict dirty tiles or inflate Evictions.
	wmDirty := New(Config{DataDir: dir, TargetID: "realm:zoom", MaxTiles: 16})
	defer wmDirty.Close()
	for i := int32(0); i < 16; i++ {
		wmDirty.Observe(&packet.UpdateBlock{
			Position:          protocol.BlockPos{(100 + i) * TileSize, 64, 0},
			NewBlockRuntimeID: lava,
			Layer:             0,
		})
	}
	// Wait for worker without flushing so all 16 in-memory tiles stay dirty.
	done := make(chan struct{})
	wmDirty.ch <- mapJob{kind: jobFlush, flush: done}
	<-done

	before := wmDirty.Stats()
	if before.InMemoryTiles != 16 || before.Evictions != 0 {
		t.Fatalf("setup expected 16 dirty in-memory tiles with 0 evictions, got %+v", before)
	}
	if _, err := wmDirty.RenderPNG(packet.DimensionOverworld, 0, 0, 1024, 1024, 0.25); err != nil {
		t.Fatalf("RenderPNG with full dirty cache failed: %v", err)
	}
	after := wmDirty.Stats()
	if after.Evictions != 0 || after.DiskSaves != 0 {
		t.Fatalf("RenderPNG evicted/saved dirty tiles: %+v", after)
	}
	if after.DiskLoads != 25 {
		t.Fatalf("DiskLoads = %d, want 25", after.DiskLoads)
	}
	if after.InMemoryTiles != 16 {
		t.Fatalf("InMemoryTiles = %d, want 16", after.InMemoryTiles)
	}
}
