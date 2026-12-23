package mcstructure

import "strings"

// Fluid is "water" or "lava" for these blocks, still or flowing, and "" for any other.
func Fluid(name string) string {
	switch base := strings.TrimPrefix(strings.TrimPrefix(name, "minecraft:"), "flowing_"); base {
	case "water", "lava":
		return base
	}
	return ""
}

// FluidSource is Fluid for a source block and "" for one that water or lava only flows through.
func FluidSource(rid uint32) string {
	name, states, _ := VanillaState(rid)
	if depth, _ := stateInt(states["liquid_depth"]); depth != 0 {
		return ""
	}
	return Fluid(name)
}

// Why water of a file stays out, as keys of SkippedByName.
const (
	skipWaterlogged = "waterlogged"         // FillFluids takes these
	skipWetDoor     = "waterlogged door"    // shortcut: doors and beds stand dry, their two cells would need their water at the same moment
	skipNetherWater = "water in the Nether" // it dries up there
	skipFlowing     = "flowing liquid"      // comes by itself from the source
)

func (s *Structure) unskip(name string) {
	if s.SkippedByName[name]--; s.SkippedByName[name] == 0 {
		delete(s.SkippedByName, name)
	}
}

// FillFluids moves the still water and lava of the structure to the blocks that get placed, from buckets, and
// has the waterlogged blocks stand in water. Water dries up in the Nether, so there it stays out.
func (s *Structure) FillFluids(nether bool) {
	for _, b := range s.Fluids {
		s.unskip(b.Name)
		if nether && Fluid(b.Name) == "water" {
			s.SkippedByName[skipNetherWater]++
			continue
		}
		s.Skipped--
		s.Blocks = append(s.Blocks, b)
	}
	for _, i := range s.waterlogged {
		s.unskip(skipWaterlogged)
		if nether {
			s.SkippedByName[skipNetherWater]++
			continue
		}
		s.Blocks[i].Waterlogged = true
	}
	s.Fluids, s.waterlogged = nil, nil
}

// Water is the source that a waterlogged block is placed into.
func (b PlacedBlock) Water() PlacedBlock {
	water := map[string]any{"liquid_depth": int32(0)}
	return PlacedBlock{Pos: b.Pos, Local: b.Local, Layer: b.Layer, Name: "minecraft:water", States: water, ExactHash: HashBlockState("minecraft:water", water),
		DefaultHash: HashBlockState("minecraft:water", nil), ItemName: "minecraft:water_bucket", NonSolid: true}
}

// EndlessWater is how many buckets a pool of any size takes: of three sources in a row the middle one
// refills itself, so the empty buckets can be filled there again.
const EndlessWater = 3

// WaterBuckets is how many buckets it takes to fill cells with water.
func WaterBuckets(cells []Pos) int {
	open := make(map[Pos]bool, len(cells))
	for _, c := range cells {
		open[c] = true
	}
	for _, c := range cells {
		n := 0
		for _, side := range Sides {
			if open[Pos{c.X + side.X, c.Y, c.Z + side.Z}] {
				n++
			}
		}
		if n >= EndlessWater-1 {
			return EndlessWater
		}
	}
	return len(cells)
}

// Sides are the four horizontal directions.
var Sides = [...]Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}}
