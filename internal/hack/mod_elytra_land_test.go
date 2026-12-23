package hack

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"testing"

	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func blockID(t testing.TB, name string) uint32 {
	t.Helper()
	for id := range xray.ResolveBlockHashes(name) {
		return id
	}
	t.Fatalf("no runtime ID for %s", name)
	return 0
}

// landStore is a real chunk store of stone up to height 64 with air above it, chunks -4 to 3 both ways.
func landStore(t testing.TB) (*xray.ChunkCache, *World) {
	t.Helper()
	c := xray.NewChunkCache(256)
	put := func(sx, sy, sz int32, result byte, raw []byte) {
		e := protocol.SubChunkEntry{Result: result}
		if raw != nil {
			e.RawPayload = protocol.Option(raw)
		}
		c.PutSubChunk(&packet.SubChunk{Dimension: 0, Position: protocol.SubChunkPos{sx, sy, sz}, SubChunkEntries: []protocol.SubChunkEntry{e}})
	}
	stone := binary.AppendVarint([]byte{9, 1, 0, 1}, int64(int32(blockID(t, "stone")))) // one layer of one block
	for x := int32(-4); x < 4; x++ {
		for z := int32(-4); z < 4; z++ {
			for y := int32(-4); y < 20; y++ {
				if y < 4 {
					put(x, y, z, protocol.SubChunkResultSuccess, stone)
				} else {
					put(x, y, z, protocol.SubChunkResultSuccessAllAir, nil)
				}
			}
		}
	}
	w := &World{BlockAt: func(x, y, z int32) (string, bool) {
		id, ok := c.BlockAt(x, y, z)
		if !ok {
			return "", false
		}
		return xray.BlockName(id)
	}, BlockIDsSub: c.SubChunkIDs}
	return c, w
}

func pilotOver(w *World) *elytraPilot {
	pl := &elytraPilot{pup: &puppet{}}
	pl.pup.body.feet = mgl32.Vec3{0.5, 100, 0.5}
	return pl
}

// The quick look-up of the land must see what one look-up per block sees.
func TestElytraLandFromRealChunks(t *testing.T) {
	c, w := landStore(t)
	edit := func(x, y, z int32, name string) {
		c.ObserveUpdateBlock(&packet.UpdateBlock{Position: protocol.BlockPos{x, y, z}, NewBlockRuntimeID: blockID(t, name)})
	}
	edit(3, 90, 3, "stone")        // floats in the air
	edit(-5, 79, -7, "oak_leaves") // last block of a sub-chunk
	edit(-6, 80, -7, "stone")      // first block of the next
	edit(9, 64, 9, "water")
	edit(10, 64, 9, "short_grass") // no land
	edit(11, 64, 9, "lava")
	for x := int32(20); x < 24; x++ { // a hole down to height 10
		for y := int32(10); y < 64; y++ {
			edit(x, y, 20, "air")
		}
	}
	for at, want := range map[[2]int32]flightColumn{
		{0, 0}:   {top: 64, known: true},
		{3, 3}:   {top: 91, known: true},
		{-5, -7}: {top: 80, known: true},
		{-6, -7}: {top: 81, known: true},
		{9, 9}:   {top: 65, known: true, bad: true},
		{10, 9}:  {top: 64, known: true},
		{11, 9}:  {top: 65, known: true, bad: true, deadly: true},
		{21, 20}: {top: 10, known: true},
		{200, 0}: {}, // not loaded
	} {
		got := pilotOver(w).column(w, at[0], at[1])
		slow := &World{BlockAt: w.BlockAt}
		if one := pilotOver(w).column(slow, at[0], at[1]); one != got {
			t.Errorf("column %v: %+v, block by block %+v", at, got, one)
		}
		got.until = 0
		if got != want {
			t.Errorf("column %v = %+v, want %+v", at, got, want)
		}
	}
}

// Land that loads later is found then, and a chunk that is still missing is never taken for the void.
func TestElytraLandLoadsLater(t *testing.T) {
	c, w := landStore(t)
	loaded := false
	at, ids := w.BlockAt, w.BlockIDsSub
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if !loaded {
			return "", false
		}
		return at(x, y, z)
	}
	w.BlockIDsSub = func(dim, x, y, z int32) (*[4096]uint32, bool) {
		if !loaded {
			return nil, false
		}
		return ids(dim, x, y, z)
	}
	pl := pilotOver(w)
	if got := pl.column(w, 5, 5); got.known || got.deadly {
		t.Fatalf("a chunk that is not loaded gives %+v", got)
	}
	loaded = true
	pl.total += 21
	if got := pl.column(w, 5, 5); !got.known || got.top != 64 {
		t.Fatalf("after it loaded: %+v", got)
	}
	// Air from top to bottom is the void.
	for y := int32(-64); y < 64; y++ {
		c.ObserveUpdateBlock(&packet.UpdateBlock{Position: protocol.BlockPos{40, y, 40}, NewBlockRuntimeID: blockID(t, "air")})
	}
	if got := pilotOver(w).column(w, 40, 40); !got.deadly || got.top != pilotOverVoid {
		t.Fatalf("the void gives %+v", got)
	}
}

// BenchmarkElytraLand looks at all the land that choosing a place to land can need, 119 blocks square.
func BenchmarkElytraLand(b *testing.B) {
	_, w := landStore(b)
	for b.Loop() {
		pl := pilotOver(w)
		for x := int32(-60); x < 60; x++ {
			for z := int32(-60); z < 60; z++ {
				pl.column(w, x, z)
			}
		}
	}
}

// roughLands are the kinds of land that flights went wrong on.
var roughLands = map[string]func(x, z int32) int32{
	"mountains": func(x, z int32) int32 {
		return 80 + int32(20*math.Sin(float64(x)/40)+14*math.Cos(float64(z)/31))
	},
	"peaks": func(x, z int32) int32 {
		return 110 + int32(34*math.Sin(float64(x)/55)*math.Cos(float64(z)/48)+12*math.Sin(float64(x+z)/21))
	},
	"cliffs": func(x, z int32) int32 { // plateaus of 70 by 90 blocks, 40 high
		if (x/70+z/90)%2 == 0 {
			return 70
		}
		return 110
	},
}

// Each start and direction here once ended in a wall, in a hard landing or a long way short: a pull-up
// without speed, a landing at the foot or the edge of a cliff, a climb on rockets into the cliff next to the
// start, turning back into the own tower.
func TestEflyCrossesRoughLand(t *testing.T) {
	for _, c := range []struct {
		land    string
		rockets uint16
		flights []int
	}{
		{"mountains", 0, []int{2, 10, 28, 33, 38, 39}},
		{"peaks", 0, []int{4, 13, 22, 36, 41, 70}},
		{"cliffs", 0, []int{9, 10, 19, 30, 33}},
		{"mountains", 16, []int{76}},
		{"peaks", 16, []int{46, 71, 73}},
		{"cliffs", 16, []int{5, 10, 29, 51, 70, 72, 87, 90}},
	} {
		for _, k := range c.flights {
			t.Run(fmt.Sprintf("%s %d rockets %d", c.land, c.rockets, k), func(t *testing.T) {
				t.Parallel()
				land := roughLands[c.land]
				x, z := float32(k*37)+0.5, float32(k*53)+0.5
				s := newFlightSim(t, mgl32.Vec3{x, float32(land(int32(x), int32(z))), z}, land).noRockets(640)
				if c.rockets > 0 {
					s.w.Inventory[3] = item(idElRocket, c.rockets)
				}
				dir := float64(k) * 7.5 * math.Pi / 180
				tx, tz := x+float32(1500*math.Cos(dir)), z+float32(1500*math.Sin(dir))
				s.cmd(strconv.Itoa(int(tx)), strconv.Itoa(int(tz)))
				for range 20 * 60 * 5 {
					if s.m.pilot == nil {
						break
					}
					s.run(1)
				}
				if s.m.pilot != nil {
					t.Fatalf("still flying after five minutes at %v", s.body.feet)
				}
				s.run(20)
				if d := s.from(tx, tz); d > 30 || len(s.hurt) > 0 {
					t.Fatalf("landed %.0f blocks off at %v, hurt by %v; said %q", d, s.body.feet, s.hurt, s.ctx.saidCopy())
				}
			})
		}
	}
}
