// Package sim benchmarks mining strategies in seeded, synthetic block worlds.
package sim

import (
	"math/rand/v2"
	"slices"

	"mcproxy/internal/miner"
)

const (
	bottomY      = -64
	topY         = 16
	chunkWidth   = 16
	renderRadius = 64
)

type chunkPos struct{ x, z int32 }

type chunk struct {
	blocks      [chunkWidth * chunkWidth * (topY - bottomY + 1)]miner.Class
	ores        []miner.Pos
	veinsPlaced bool
}

func chunkAt(p miner.Pos) chunkPos { return chunkPos{p.X >> 4, p.Z >> 4} }

func blockIndex(x, y, z int32) int32 {
	return ((y-bottomY)*chunkWidth+z)*chunkWidth + x
}

type world struct {
	seed          int64
	tool          Tool
	fortune       int
	chunks        map[chunkPos]*chunk
	originalEdges map[miner.Pos]miner.Class
}

func newWorld(seed int64) *world {
	config := DefaultConfig()
	return &world{
		seed: seed, tool: config.Tool, fortune: config.Fortune,
		chunks: make(map[chunkPos]*chunk), originalEdges: make(map[miner.Pos]miner.Class),
	}
}

func mix(x uint64) uint64 {
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

func (w *world) chunkRNG(pos chunkPos, stream uint64) *rand.Rand {
	key := uint64(uint32(pos.x))<<32 | uint64(uint32(pos.z))
	return rand.New(rand.NewPCG(uint64(w.seed), mix(key)^stream))
}

func (w *world) terrain(pos chunkPos) *chunk {
	if c := w.chunks[pos]; c != nil {
		return c
	}
	rng := w.chunkRNG(pos, 1)
	c := &chunk{}
	for i := range c.blocks {
		c.blocks[i] = miner.Solid
	}
	for x := pos.x - 1; x <= pos.x+1; x++ {
		for z := pos.z - 1; z <= pos.z+1; z++ {
			w.carve(c, pos, chunkPos{x, z})
		}
	}
	for range 1 + rng.IntN(3) {
		center := miner.Pos{X: rng.Int32N(chunkWidth), Y: bottomY + rng.Int32N(topY-bottomY), Z: rng.Int32N(chunkWidth)}
		c.blob(center, miner.Pos{X: 1 + rng.Int32N(3), Y: 1 + rng.Int32N(3), Z: 1 + rng.Int32N(3)}, miner.Falling)
	}
	for y := int32(bottomY); y <= -60; y++ {
		for z := int32(0); z < chunkWidth; z++ {
			for x := int32(0); x < chunkWidth; x++ {
				if rng.IntN(5) >= int(y-bottomY) {
					c.blocks[blockIndex(x, y, z)] = miner.Unbreakable
				}
			}
		}
	}
	w.chunks[pos] = c
	return c
}

func (w *world) carve(c *chunk, at, source chunkPos) {
	rng := w.chunkRNG(source, 2)
	center := func() miner.Pos {
		y := bottomY + rng.Int32N(topY-bottomY+1)
		if rng.IntN(3) == 0 {
			y = -63 + rng.Int32N(16)
		}
		return miner.Pos{X: (source.x-at.x)*chunkWidth + rng.Int32N(chunkWidth), Y: y,
			Z: (source.z-at.z)*chunkWidth + rng.Int32N(chunkWidth)}
	}
	for range 4 + rng.IntN(2) {
		c.blob(center(), miner.Pos{X: 5 + rng.Int32N(6), Y: 3 + rng.Int32N(6), Z: 5 + rng.Int32N(6)}, miner.Air)
	}
	for range 2 + rng.IntN(2) {
		radii := miner.Pos{X: 7 + rng.Int32N(7), Y: 1 + rng.Int32N(3), Z: 1 + rng.Int32N(3)}
		if rng.IntN(2) == 0 {
			radii.X, radii.Z = radii.Z, radii.X
		}
		c.blob(center(), radii, miner.Air)
	}
}

func (c *chunk) blob(center, radii miner.Pos, class miner.Class) {
	x2, y2, z2 := radii.X*radii.X, radii.Y*radii.Y, radii.Z*radii.Z
	for y := max(bottomY, center.Y-radii.Y); y <= min(topY, center.Y+radii.Y); y++ {
		for z := max(0, center.Z-radii.Z); z <= min(chunkWidth-1, center.Z+radii.Z); z++ {
			for x := max(0, center.X-radii.X); x <= min(chunkWidth-1, center.X+radii.X); x++ {
				dx, dy, dz := x-center.X, y-center.Y, z-center.Z
				if dx*dx*y2*z2+dy*dy*x2*z2+dz*dz*x2*y2 > x2*y2*z2 {
					continue
				}
				index := blockIndex(x, y, z)
				switch {
				case class == miner.Air && y < -55:
					c.blocks[index] = miner.Lava
				case class == miner.Air || c.blocks[index] == miner.Solid:
					c.blocks[index] = class
				}
			}
		}
	}
}

func (w *world) chunk(pos chunkPos) *chunk {
	c := w.terrain(pos)
	if c.veinsPlaced {
		return c
	}
	rng := w.chunkRNG(pos, 3)
	attempt := func(size int, buried bool) {
		// Convolving two uniform heights peaks at -64. Attempts below
		// the playable range are discarded without resampling.
		y := -144 + rng.Int32N(81) + rng.Int32N(81)
		if y >= bottomY {
			center := miner.Pos{X: rng.Int32N(chunkWidth), Y: y, Z: rng.Int32N(chunkWidth)}
			w.growVein(pos, c, center, size, buried, rng)
		}
	}
	for range 7 {
		attempt(1+rng.IntN(4), false)
	}
	if w.largeVeinChunk(pos) {
		attempt(4+rng.IntN(9), false)
	}
	for range 4 {
		attempt(1+rng.IntN(8), true)
	}
	c.veinsPlaced = true
	return c
}

func (w *world) largeVeinChunk(pos chunkPos) bool {
	dx, dz := (pos.x%3+3)%3, (pos.z%3+3)%3
	region := chunkPos{(pos.x - dx) / 3, (pos.z - dz) / 3}
	return w.chunkRNG(region, 5).Int32N(9) == dx+3*dz
}

func (w *world) growVein(at chunkPos, c *chunk, center miner.Pos, size int, buried bool, rng *rand.Rand) {
	grown := [12]miner.Pos{center}
	n := 1
	for n < size {
		p := add(grown[rng.IntN(n)], neighbors[rng.IntN(len(neighbors))])
		if !slices.Contains(grown[:n], p) {
			grown[n] = p
			n++
		}
	}
	origin := miner.Pos{X: at.x * chunkWidth, Z: at.z * chunkWidth}
	for _, p := range grown[:n] {
		if p.X < 0 || p.X >= chunkWidth || p.Z < 0 || p.Z >= chunkWidth || p.Y < bottomY || p.Y > topY {
			continue
		}
		i := blockIndex(p.X, p.Y, p.Z)
		if c.blocks[i] != miner.Solid {
			continue
		}
		cell := add(origin, p)
		if w.airExposed(cell) && (buried || rng.IntN(2) == 0) {
			continue
		}
		c.blocks[i] = miner.Ore
		c.ores = append(c.ores, cell)
	}
}

func (w *world) airExposed(p miner.Pos) bool {
	for _, dir := range neighbors {
		q := add(p, dir)
		if q.Y > topY {
			return true
		}
		if q.Y < bottomY {
			continue
		}
		class, edited := w.originalEdges[q]
		if !edited {
			class = w.terrain(chunkAt(q)).blocks[blockIndex(q.X&15, q.Y, q.Z&15)]
		}
		if class == miner.Air || class == miner.Lava {
			return true
		}
	}
	return false
}

func (w *world) Class(p miner.Pos) miner.Class {
	switch {
	case p.Y < bottomY:
		return miner.Unbreakable
	case p.Y > topY:
		return miner.Air
	}
	return w.chunk(chunkAt(p)).blocks[blockIndex(p.X&15, p.Y, p.Z&15)]
}

func (w *world) set(p miner.Pos, class miner.Class) {
	if p.Y >= bottomY && p.Y <= topY {
		x, z := p.X&15, p.Z&15
		c := w.chunk(chunkAt(p))
		i := blockIndex(x, p.Y, z)
		if x == 0 || x == chunkWidth-1 || z == 0 || z == chunkWidth-1 {
			// Unloaded neighbors use the original geology for ore exposure.
			if _, saved := w.originalEdges[p]; !saved {
				w.originalEdges[p] = c.blocks[i]
			}
		}
		c.blocks[i] = class
	}
}

func (w *world) BreakTicks(p miner.Pos) int {
	var hardness2 int
	switch w.Class(p) {
	case miner.Solid:
		hardness2 = 3
		if p.Y < 0 {
			hardness2 = 6
		}
	case miner.Ore:
		hardness2 = 6
		if p.Y < 0 {
			hardness2 = 9
		}
	case miner.Falling:
		return 4 + 1
	default:
		return 0
	}
	speed := 8
	if w.tool == Eff5 {
		speed += 26
	}
	return (hardness2*15+speed-1)/speed + 1
}

func (w *world) diamondYield(p miner.Pos) int {
	if w.fortune == 0 {
		return 1
	}
	// Fortune III drops 1, 1, 2, 3, or 4 diamonds with equal probability.
	key := uint64(w.seed) ^ mix(uint64(int64(p.X))) ^
		mix(uint64(int64(p.Y))+0x9e3779b97f4a7c15) ^ mix(uint64(int64(p.Z))+0xd1b54a32d192ed03)
	return max(1, int(mix(key)%uint64(w.fortune+2)))
}

type loadedGrid struct {
	*world
	center miner.Pos
}

func (g loadedGrid) visible(p miner.Pos) bool {
	dx, dy, dz := p.X-g.center.X, p.Y-g.center.Y, p.Z-g.center.Z
	return dx*dx+dy*dy+dz*dz <= renderRadius*renderRadius
}

func (g loadedGrid) Class(p miner.Pos) miner.Class {
	if !g.visible(p) {
		return miner.Unknown
	}
	return g.world.Class(p)
}

func (g loadedGrid) oreIndex() miner.OreIndex {
	var index miner.OreIndex
	for x := (g.center.X - renderRadius) >> 4; x <= (g.center.X+renderRadius)>>4; x++ {
		for z := (g.center.Z - renderRadius) >> 4; z <= (g.center.Z+renderRadius)>>4; z++ {
			c := g.chunk(chunkPos{x, z})
			for _, p := range c.ores {
				if g.visible(p) && c.blocks[blockIndex(p.X&15, p.Y, p.Z&15)] == miner.Ore {
					index.Add(p)
				}
			}
		}
	}
	return index
}
