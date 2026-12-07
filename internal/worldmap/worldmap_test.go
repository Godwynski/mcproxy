package worldmap

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"image/png"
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
