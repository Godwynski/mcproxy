package hack

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"sync"

	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/helix-bedrock/helix-data/blockstate"
	"github.com/helix-bedrock/helix-data/data"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Where hostile mobs can spawn, worked out from the loaded blocks: the server sends no light.
//
// The rules, for Bedrock (https://minecraft.wiki/w/Mob_spawning, https://minecraft.wiki/w/Light, and the
// brightness_filter values in the server's own spawn rules):
//   - a full, solid top surface below, air at the feet and room for the head; not on glass, leaves, bottom
//     slabs or stairs of any kind;
//   - Overworld: block light 0 (since 1.17.30) and sky light 7 or less. The sky dims at night, so a place that
//     sees the sky is dark enough only then;
//   - Nether: skeletons, wither skeletons and endermen up to light 7, zombified piglins up to 11. Piglins, magma
//     cubes and ghasts ignore light. Nothing but endermen spawns on nether wart blocks and shroomlights;
//   - End: the spawn rule of endermen there has no light limit, so light changes nothing and nothing is marked.
//
// Not checked: the biome. Mushroom fields and the deep dark never spawn hostile mobs.

const (
	darkLightReach = 14 // light 15 still gives 1 this far away
	darkSafeSky    = 7
	darkNetherAny  = 7
	darkNetherPig  = 11
)

// darkCell is one block as the light and spawn rules see it: how much light it gives (bits 0-3) and takes
// away (bits 4-7), and the flags below. darkSolid stands for anything unknown or not loaded.
type darkCell uint16

const (
	darkSolid darkCell = 0xF0
	darkFloor darkCell = 1 << (7 + iota) // mobs can stand on it
	darkAir                              // mobs can spawn in it
	darkRoom                             // it does not get in the way of a head
	darkSafe                             // nether wart block, shroomlight: next to nothing spawns on it
)

func (c darkCell) emit() uint8 { return uint8(c & 0xF) }
func (c darkCell) damp() uint8 { return uint8(c >> 4 & 0xF) }

// darkCells describes every block state of the game, by network ID, from the game's own block data.
var darkCells = sync.OnceValue(func() map[uint32]darkCell {
	props, err1 := data.AllBlockProperties()
	clear, err2 := data.BlockTranslucency()
	collision, err3 := data.CollisionData()
	states, err4 := data.BlockStates()
	raw, err5 := data.Files().ReadFile("bds/top_support.json")
	var sturdy []uint32
	err6 := json.Unmarshal(raw, &sturdy)
	for _, err := range []error{err1, err2, err3, err4, err5, err6} {
		if err != nil {
			return nil // the data is built in; without it nothing is known and nothing is marked
		}
	}
	top := make(map[uint32]bool, len(sturdy))
	for _, id := range sturdy {
		top[id] = true
	}
	cell := func(name string, state int, id uint32) darkCell {
		p, known := props[name]
		if !known {
			return darkSolid
		}
		short := strings.TrimPrefix(name, "minecraft:")
		c := darkCell(min(p.LightEmission.At(state), 15)) | darkCell(min(p.LightDampening.At(state), 15))<<4
		seeThrough := clear[name] > 0 && p.LightDampening.At(state) < 15 && !strings.HasSuffix(short, "_slab") ||
			short == "tinted_glass" || strings.HasSuffix(short, "copper_grate")
		if top[id] && !seeThrough {
			c |= darkFloor
		}
		if short == "air" {
			c |= darkAir
		}
		liquid := strings.HasSuffix(short, "water") || strings.HasSuffix(short, "lava")
		if b, ok := collision.Blocks[name]; ok && len(b.Boxes) == 0 && len(b.States) == 0 && !liquid {
			c |= darkRoom
		}
		if short == "nether_wart_block" || short == "shroomlight" {
			c |= darkSafe
		}
		return c
	}
	out := make(map[uint32]darkCell, len(states))
	nth := map[string]int{} // light values are listed per block, in the order of its states
	for _, s := range states {
		i := nth[s.Name]
		nth[s.Name]++
		if id, err := blockstate.NetworkHash(s.State); err == nil {
			out[id] = cell(s.Name, i, id)
		}
	}
	for id, s := range xray.VanillaBlockStates() { // states the data file does not list
		if _, ok := out[id]; !ok {
			out[id] = cell(s.Name, 0, id)
		}
	}
	return out
})

// darkSpot is a block mobs can spawn on. some means only part of the time or only some mobs: at night in the
// Overworld, zombified piglins in the Nether.
type darkSpot struct {
	x, y, z int32
	some    bool
}

type darkBlocks func(dim, sx, sy, sz int32) (*[4096]uint32, bool)

// darkBox is the blocks around the player, with one unloaded cell of padding on every side.
type darkBox struct {
	x0, y0, z0, n int32
	cells         []darkCell
	light         []uint8
	queue         [16][]int32
}

func (b *darkBox) at(x, y, z int32) int32 { return ((x-b.x0)*b.n+(z-b.z0))*b.n + (y - b.y0) }

// darkLookup turns network IDs into cells, remembering the last one: neighbours are mostly the same block.
func darkLookup() func(uint32) darkCell {
	table := darkCells()
	var lastID uint32
	last := darkSolid
	have := false
	return func(id uint32) darkCell {
		if !have || id != lastID {
			c, ok := table[id]
			if !ok {
				c = darkSolid
			}
			lastID, last, have = id, c, true
		}
		return last
	}
}

// findDarkSpots returns the blocks around the player that mobs can spawn on, nearest first, at most q.limit.
func findDarkSpots(blocks darkBlocks, q darkQuery) []darkSpot {
	dim, eye, radius := q.dim, q.eye, q.radius
	if dim != packet.DimensionOverworld && dim != packet.DimensionNether {
		return nil
	}
	cx, cy, cz := int32(math.Floor(float64(eye[0]))), int32(math.Floor(float64(eye[1]))), int32(math.Floor(float64(eye[2])))
	r := radius + darkLightReach + 1
	b := &darkBox{x0: cx - r, y0: cy - r, z0: cz - r, n: 2*r + 1}
	b.cells = make([]darkCell, b.n*b.n*b.n)
	for i := range b.cells {
		b.cells[i] = darkSolid
	}
	b.fill(blocks, dim)

	b.light = make([]uint8, len(b.cells))
	for i, c := range b.cells {
		if e := c.emit(); e > 0 {
			b.raise(int32(i), e)
		}
	}
	b.spread()
	block := b.light
	var sky []uint8
	if dim == packet.DimensionOverworld {
		b.light = make([]uint8, len(b.cells))
		b.seedSky(blocks, dim)
		b.spread()
		sky = b.light
	}

	type hit struct {
		darkSpot
		d float32
	}
	var hits []hit
	for x := cx - radius; x <= cx+radius; x++ {
		for z := cz - radius; z <= cz+radius; z++ {
			for y := cy - radius; y <= cy+radius; y++ {
				i := b.at(x, y, z)
				if b.cells[i]&darkFloor == 0 || b.cells[i+1]&darkAir == 0 || b.cells[i+2]&darkRoom == 0 {
					continue
				}
				d := mgl32.Vec3{float32(x) + 0.5, float32(y) + 1, float32(z) + 0.5}.Sub(eye).Len()
				if d > float32(radius) {
					continue
				}
				some := false
				if dim == packet.DimensionNether {
					if block[i+1] > darkNetherPig || b.cells[i]&darkSafe != 0 {
						continue
					}
					some = block[i+1] > darkNetherAny
				} else {
					if block[i+1] > 0 {
						continue
					}
					some = sky[i+1] > darkSafeSky
				}
				if some && !q.some {
					continue
				}
				hits = append(hits, hit{darkSpot{x, y, z, some}, d})
			}
		}
	}
	slices.SortFunc(hits, func(a, c hit) int {
		return cmp.Or(cmp.Compare(a.d, c.d), cmp.Compare(a.x, c.x), cmp.Compare(a.y, c.y), cmp.Compare(a.z, c.z))
	})
	out := make([]darkSpot, 0, min(len(hits), int(q.limit)))
	for _, h := range hits[:cap(out)] {
		out = append(out, h.darkSpot)
	}
	return out
}

// fill reads the box, except its padding, from the loaded sub-chunks.
func (b *darkBox) fill(blocks darkBlocks, dim int32) {
	look := darkLookup()
	x1, y1, z1 := b.x0+b.n-2, b.y0+b.n-2, b.z0+b.n-2 // last cells inside the padding
	for sx := (b.x0 + 1) >> 4; sx <= x1>>4; sx++ {
		for sz := (b.z0 + 1) >> 4; sz <= z1>>4; sz++ {
			for sy := (b.y0 + 1) >> 4; sy <= y1>>4; sy++ {
				ids, ok := blocks(dim, sx, sy, sz)
				if !ok {
					continue
				}
				for x := max(b.x0+1, sx<<4); x <= min(x1, sx<<4+15); x++ {
					for z := max(b.z0+1, sz<<4); z <= min(z1, sz<<4+15); z++ {
						y := max(b.y0+1, sy<<4)
						from := (x&15)<<8 | (z&15)<<4
						to := b.at(x, y, z)
						for ; y <= min(y1, sy<<4+15); y++ {
							b.cells[to] = look(ids[from|y&15])
							to++
						}
					}
				}
			}
		}
	}
}

func (b *darkBox) raise(i int32, level uint8) {
	if level > b.light[i] {
		b.light[i] = level
		b.queue[level] = append(b.queue[level], i)
	}
}

// spread lets the light in the queues flow to its neighbours, brightest first.
func (b *darkBox) spread() {
	for level := 15; level > 1; level-- {
		for _, i := range b.queue[level] {
			if b.light[i] != uint8(level) {
				continue // brighter by now, and already spread
			}
			for _, step := range [6]int32{1, -1, b.n, -b.n, b.n * b.n, -b.n * b.n} {
				// The padding lets nothing in, so a step never leaves the box.
				j := i + step
				if left := level - int(max(1, b.cells[j].damp())); left > 0 {
					b.raise(j, uint8(left))
				}
			}
		}
	}
	for i := range b.queue {
		b.queue[i] = b.queue[i][:0]
	}
}

// skyDown is the sky light below a block that gets level from above: clear blocks pass full light on whole.
func skyDown(level uint8, c darkCell) uint8 {
	if level == 15 && c.damp() == 0 {
		return 15
	}
	return level - min(level, max(1, c.damp()))
}

// seedSky follows the sky light down every column, from the top of the world into the box.
func (b *darkBox) seedSky(blocks darkBlocks, dim int32) {
	look := darkLookup()
	x1, y1, z1 := b.x0+b.n-2, b.y0+b.n-2, b.z0+b.n-2
	for sx := (b.x0 + 1) >> 4; sx <= x1>>4; sx++ {
		for sz := (b.z0 + 1) >> 4; sz <= z1>>4; sz++ {
			var level [256]uint8
			for i := range level {
				level[i] = 15
			}
			for sy, lit := int32(darkTopSubChunk), true; lit && sy<<4+15 > y1; sy-- {
				ids, ok := blocks(dim, sx, sy, sz)
				lit = false
				if !ok {
					level = [256]uint8{} // not loaded: call it covered, the careful answer
					break
				}
				for i := range level {
					for y := int32(15); y >= 0 && sy<<4+y > y1 && level[i] > 0; y-- {
						level[i] = skyDown(level[i], look(ids[int32(i)<<4|y]))
					}
					lit = lit || level[i] > 0
				}
			}
			for x := max(b.x0+1, sx<<4); x <= min(x1, sx<<4+15); x++ {
				for z := max(b.z0+1, sz<<4); z <= min(z1, sz<<4+15); z++ {
					l := level[(x&15)<<4|z&15]
					for i := b.at(x, y1, z); l > 0; i-- {
						if l = skyDown(l, b.cells[i]); l > 0 {
							b.raise(i, l)
						}
					}
				}
			}
		}
	}
}

const darkTopSubChunk = 19 // the Overworld ends at Y 319
