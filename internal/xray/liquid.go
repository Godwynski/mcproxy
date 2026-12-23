package xray

import (
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/helix-bedrock/helix-data/data"
)

type liquidRules struct{ holds, stopsWater, stopsLava map[string]bool }

var liquids = sync.OnceValue(func() (r liquidRules) {
	facts, err := data.Liquids()
	if err != nil {
		slog.Error("bundled liquid rules unreadable: no pool can be filled", "err", err)
		return r
	}
	set := func(names []string) map[string]bool {
		out := make(map[string]bool, len(names))
		for _, name := range names {
			out[name] = true
		}
		return out
	}
	holds := set(facts.CanContain)
	delete(holds, "minecraft:air") // the table has it, but water there is just water
	return liquidRules{holds, set(facts.Reaction["blocking"]), set(slices.DeleteFunc(facts.LavaBlocking, func(name string) bool {
		return !slices.Contains(facts.Reaction["blocking"], name)
	}))}
})

func fullName(name string) string {
	if strings.HasPrefix(name, "minecraft:") {
		return name
	}
	return "minecraft:" + name
}

// HoldsWater reports whether a block can be waterlogged.
func HoldsWater(name string) bool { return liquids().holds[fullName(name)] }

// StopsFluid reports whether "water" or "lava" beside or above a block stays out of it.
func StopsFluid(name, fluid string) bool {
	if fluid == "lava" {
		return liquids().stopsLava[fullName(name)]
	}
	return liquids().stopsWater[fullName(name)]
}

// isWaterSource reports whether id is still water that feeds its neighbours.
func isWaterSource(id uint32) bool {
	name, states, _ := BlockState(id)
	depth, _ := states["liquid_depth"].(int32)
	return depth == 0 && (name == "minecraft:water" || name == "minecraft:flowing_water")
}

// WaterloggedAt reports whether the block at x, y, z stands in a water source of its own.
func (c *ChunkCache) WaterloggedAt(x, y, z int32) bool {
	c.mu.Lock()
	dim := c.curDim
	key, at := SubChunkKey{Dimension: dim, X: x >> 4, Y: y >> 4, Z: z >> 4}, BlockCoord{X: x, Y: y, Z: z}
	wet, edited := c.wet[key][at]
	c.mu.Unlock()
	if edited {
		return wet
	}
	if _, ok := c.SubChunkIDs(dim, key.X, key.Y, key.Z); !ok {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem := c.decoded[key]
	return elem != nil && elem.Value.(*decodedSubChunk).wet[blockStorageIndex(x, y, z)]
}

// noteWaterLocked keeps the second block layer up to date for the block that goes in at x, y, z. The server
// says nothing when a block is placed into still water: one that can hold water keeps it.
func (c *ChunkCache) noteWaterLocked(sk SubChunkKey, at BlockCoord, id uint32) {
	was, known := c.blockAtLocked(at.X, at.Y, at.Z)
	name, _ := BlockName(id)
	if !HoldsWater(name) {
		if _, noted := c.wet[sk][at]; noted {
			c.setWetLocked(sk, at, false)
		}
		return
	}
	if known && isWaterSource(was) {
		c.setWetLocked(sk, at, true)
	} else if old, _ := BlockName(was); known && !HoldsWater(old) {
		c.setWetLocked(sk, at, false)
	}
}

func (c *ChunkCache) setWetLocked(sk SubChunkKey, at BlockCoord, wet bool) {
	if c.wet[sk] == nil {
		c.wet[sk] = make(map[BlockCoord]bool, 4)
	}
	c.wet[sk][at] = wet
}

// updateExtraLocked takes in a change of the second block layer, where the water of waterlogged blocks is.
// The first layer is noted as changed with it, so that cached chunk data no longer answers for the cell.
func (c *ChunkCache) updateExtraLocked(dim, x, y, z int32, id uint32) {
	if dim == c.curDim {
		first, ok := c.blockAtLocked(x, y, z)
		if name, _ := BlockName(first); ok && HoldsWater(name) {
			c.updateBlockLocked(dim, x, y, z, first)
			c.setWetLocked(SubChunkKey{Dimension: dim, X: x >> 4, Y: y >> 4, Z: z >> 4}, BlockCoord{X: x, Y: y, Z: z}, isWaterSource(id))
		}
	}
}

// dropBlockEditsLocked forgets the block changes noted for one sub-chunk.
func (c *ChunkCache) dropBlockEditsLocked(sk SubChunkKey) {
	c.editCount -= len(c.edits[sk])
	delete(c.edits, sk)
	delete(c.wet, sk)
}
