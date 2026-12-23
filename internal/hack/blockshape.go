package hack

import (
	"log/slog"
	"strings"
	"sync"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/helix-bedrock/helix-data/data"
	"mcproxy/internal/miner"
)

// blockShape is how tall a block's collision box is, for walking.
type blockShape struct {
	top  float32 // 0: no collision, 1: a full cube
	even bool    // a player standing on it has their feet in the cell above
}

var fullCube = blockShape{top: 1, even: true}

// blockShapes holds the vanilla blocks that are not full cubes, keyed without "minecraft:". Read-only.
var blockShapes = sync.OnceValue(func() map[string]blockShape {
	c, err := data.CollisionData()
	if err != nil {
		slog.Error("bundled block shapes unreadable: every block counts as a full cube", "err", err)
		return nil
	}
	out := map[string]blockShape{}
	for name, b := range c.Blocks {
		var top float32
		for _, box := range b.Boxes {
			top = max(top, box[4])
		}
		for _, s := range b.States {
			for _, box := range s.Boxes {
				top = max(top, box[4])
			}
		}
		if top != 1 {
			out[strings.TrimPrefix(name, "minecraft:")] = blockShape{top: min(top, 1), even: top >= 0.875 && top <= 1}
		}
	}
	for name, b := range c.Computed {
		name = strings.TrimPrefix(name, "minecraft:")
		switch b.Rule {
		case "stairs", "shulker_box", "composter", "cauldron", "hopper", "anvil": // full height where the player stands
		case "slab":
			if !strings.Contains(name, "double_") {
				out[name] = blockShape{top: 0.5}
			}
		case "carpet", "pale_moss_carpet":
			out[name] = blockShape{top: 0.0625}
		case "trapdoor":
			out[name] = blockShape{top: 0.1875}
		default: // shortcut: fences (1.5 tall), snow and small props walk like a full cube but are no footing; model them if routes need to cross them
			out[name] = blockShape{top: 1}
		}
	}
	return out
})

// shapeOf returns the shape of a block; unknown names count as full cubes.
func shapeOf(blockName string, states map[string]any) blockShape {
	s, ok := blockShapes()[strings.TrimPrefix(blockName, "minecraft:")]
	if !ok {
		return fullCube
	}
	if s.top == 0.5 && states["minecraft:vertical_half"] == "top" {
		return fullCube
	}
	if s.top == 0.1875 && (stateOn(states["open_bit"]) || stateOn(states["upside_down_bit"])) {
		return blockShape{top: 1}
	}
	return s
}

// quarterTops are the heights of a cell's four quarters: x and z low, x high, z high, both high.
type quarterTops [4]float32

func allQuarters(top float32) quarterTops { return quarterTops{top, top, top, top} }

// stairTops is the shape of stairs from above. Upside-down ones are flat on top.
func stairTops(states map[string]any) quarterTops {
	dir, ok := states["weirdo_direction"].(int32)
	if !ok || dir < 0 || dir > 3 || stateOn(states["upside_down_bit"]) {
		return allQuarters(1)
	}
	up := [4][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}}[dir] // where they lead up to
	corner, _ := states["minecraft:corner"].(string)
	tops := allQuarters(0.5)
	for i := range tops {
		x, z := int32(i&1)*2-1, int32(i>>1)*2-1
		back, left := x*up[0]+z*up[1] > 0, x*up[1]-z*up[0] > 0
		high := back
		switch corner {
		case "outer_left":
			high = back && left
		case "outer_right":
			high = back && !left
		case "inner_left":
			high = back || left
		case "inner_right":
			high = back || !left
		}
		if high {
			tops[i] = 1
		}
	}
	return tops
}

func stateOn(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case uint8:
		return b != 0
	case int32:
		return b != 0
	}
	return false
}

// maxStep is the highest edge a player gets up with a jump.
const maxStep = 1.25

// noFooting is a route rule: never stand on a cactus, or on a bed, fence or anything else whose height the route
// does not know.
// Slabs are fine for a route that also uses tooSteep.
func noFooting(w *World) func(feet miner.Pos) bool {
	return func(feet miner.Pos) bool {
		name, ok := w.Block(feet.X, feet.Y-1, feet.Z)
		return ok && !strings.HasSuffix(name, "_slab") && (!shapeOf(name, nil).even || strings.HasSuffix(name, ":cactus"))
	}
}

// tooSteep is the route rule that goes with noFooting: no step that is too high to jump, or to come back from.
func tooSteep(w *World) func(from, to miner.Pos) bool {
	return func(from, to miner.Pos) bool {
		up := floorHeight(w, to) - floorHeight(w, from)
		return up > maxStep || up < -maxStep
	}
}

// floorHeight is where the feet are when standing in pos: at its bottom, or half a block lower on a slab.
// In the middle of stairs the feet are on the high side.
func floorHeight(w *World, pos miner.Pos) float32 {
	if name, states, _ := w.BlockState(pos.X, pos.Y-1, pos.Z); strings.HasSuffix(name, "_slab") {
		return float32(pos.Y) - 1 + shapeOf(name, states).top
	}
	return float32(pos.Y)
}

// levelFloor reports whether pos is on a full block, on which another block can be put.
func levelFloor(w *World, pos miner.Pos) bool {
	name, _ := w.Block(pos.X, pos.Y-1, pos.Z)
	return !strings.HasSuffix(name, "_stairs") && floorHeight(w, pos) == float32(pos.Y)
}

// standCell is the route cell of a player with these feet: the one above the slab or stairs underfoot.
func standCell(w *World, feet mgl32.Vec3) miner.Pos {
	cell := posFromVec3(feet)
	if name, _ := w.Block(cell.X, cell.Y, cell.Z); strings.HasSuffix(name, "_slab") || strings.HasSuffix(name, "_stairs") {
		cell.Y++
	}
	return cell
}

// footCell is standCell for a player who may stand on the very edge of a block, with nothing under their
// middle: the cell above the block that holds them, where a route can start.
func footCell(w *World, feet mgl32.Vec3) miner.Pos {
	cell := standCell(w, feet)
	holds := func(c miner.Pos) bool {
		name, ok := w.Block(c.X, c.Y-1, c.Z)
		class := miner.Classify(name)
		return !ok || class != miner.Air && class != miner.Passable && class != miner.Water && class != miner.Lava
	}
	if holds(cell) {
		return cell
	}
	on, most := cell, float32(0)
	for dx := int32(-1); dx <= 1; dx++ {
		for dz := int32(-1); dz <= 1; dz++ {
			c := miner.Pos{X: cell.X + dx, Y: cell.Y, Z: cell.Z + dz}
			x := min(feet[0]+0.3, float32(c.X+1)) - max(feet[0]-0.3, float32(c.X))
			z := min(feet[2]+0.3, float32(c.Z+1)) - max(feet[2]-0.3, float32(c.Z))
			if x > 0 && z > 0 && x*z > most && holds(c) && mgl32.Abs(floorHeight(w, c)-feet[1]) < 0.15 { // mud and farmland are 0.125 low
				on, most = c, x*z
			}
		}
	}
	return on
}
