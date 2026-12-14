package worldmap

import (
	"testing"

	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// benchMap explores 32x32 chunks (512x512 blocks) around the origin.
func benchMap(tb testing.TB) *WorldMap {
	tb.Helper()
	wm := New(Config{DataDir: tb.TempDir(), TargetID: "realm:bench"})
	stone, grass := xray.Hash("minecraft:stone", nil), xray.Hash("minecraft:grass_block", nil)
	for cx := int32(-16); cx < 16; cx++ {
		for cz := int32(-16); cz < 16; cz++ {
			raw := encodeV9SubChunk(4, func(x, y, z int) uint32 {
				if y == 0 {
					if (x+z)%2 == 0 {
						return stone
					}
					return grass
				}
				return xray.Hash("minecraft:air", nil)
			})
			wm.Observe(&packet.LevelChunk{Dimension: packet.DimensionOverworld, Position: protocol.ChunkPos{cx, cz}, SubChunkCount: 1, RawPayload: raw})
		}
		wm.Flush()
	}
	return wm
}

// BenchmarkRenderPNG is the launcher map at its largest: 1024x1024 px, refreshed every 3 s.
func BenchmarkRenderPNG(b *testing.B) {
	wm := benchMap(b)
	defer wm.Close()
	b.ResetTimer()
	for b.Loop() {
		if _, err := wm.RenderPNG(packet.DimensionOverworld, 0, 0, 1024, 1024, 1.5); err != nil {
			b.Fatal(err)
		}
	}
}
