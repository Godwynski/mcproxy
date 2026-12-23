// Package miner plans routes and digging actions through a block grid.
package miner

import "strings"

type Pos struct{ X, Y, Z int32 }

// key packs p into 60 bits (X,Z: 25 bits each, ±16.7M; Y: 10 bits, -512..511) for fast map hashing.
func (p Pos) key() uint64 {
	const m25, m10 = 1<<25 - 1, 1<<10 - 1
	return uint64(uint32(p.X)&m25)<<35 | uint64(uint32(p.Z)&m25)<<10 | uint64(uint32(p.Y)&m10)
}

func (p Pos) add(q Pos) Pos { return Pos{p.X + q.X, p.Y + q.Y, p.Z + q.Z} }
func (p Pos) above(y int32) Pos {
	p.Y += y
	return p
}

var cardinal = [...]Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}}
var adjacent = [...]Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}}

type Class uint8

const (
	Unknown Class = iota
	Air
	Passable
	Solid
	Ore
	Lava
	Water
	Falling
	Avoid
	Unbreakable
)

func Classify(blockName string) Class {
	name := strings.TrimPrefix(blockName, "minecraft:")
	switch name {
	case "", "unknown":
		return Unknown
	case "air", "cave_air", "void_air":
		return Air
	case "torch", "wall_torch", "short_grass", "tallgrass", "tall_grass", "fern", "large_fern", "deadbush",
		"dead_bush", "double_plant", "dandelion", "poppy", "red_flower", "yellow_flower", "vine", "glow_lichen",
		"seagrass", "tall_seagrass", "hanging_roots", "brown_mushroom", "red_mushroom", "spore_blossom",
		"crimson_roots", "warped_roots", "nether_sprouts", "weeping_vines", "twisting_vines",
		"crimson_fungus", "warped_fungus",
		"leaf_litter", "wildflowers", "pink_petals", "bush", "firefly_bush", "red_shrub", "short_dry_grass", "tall_dry_grass",
		"allium", "azure_bluet", "blue_orchid", "cornflower", "lily_of_the_valley", "oxeye_daisy", "golden_dandelion",
		"torchflower", "pitcher_plant", "cactus_flower", "lilac", "peony", "rose_bush", "sunflower",
		"reeds", "mangrove_propagule", "resin_clump", "pale_hanging_moss",
		"cave_vines", "cave_vines_body_with_berries", "cave_vines_head_with_berries",
		"rail", "golden_rail", "detector_rail", "activator_rail", "redstone_wire", "lever", "frame", "glow_frame", "structure_void":
		return Passable
	case "diamond_ore", "deepslate_diamond_ore":
		return Ore
	case "lava", "flowing_lava":
		return Lava
	case "water", "flowing_water", "bubble_column", "kelp", "kelp_plant":
		return Water
	case "gravel", "sand", "red_sand", "concrete_powder", "anvil", "chipped_anvil", "damaged_anvil",
		"suspicious_gravel", "suspicious_sand", "dragon_egg":
		return Falling
	case "magma", "magma_block", "pointed_dripstone", "cobweb", "web", "powder_snow", "fire", "soul_fire", "monster_egg":
		return Avoid
	case "bedrock", "obsidian", "barrier", "end_portal_frame", "reinforced_deepslate", "crying_obsidian":
		return Unbreakable
	case "mob_spawner", "trial_spawner", "vault", "tnt":
		return Avoid
	}
	if isPlayerBlock(name) {
		// Never tunnel through someone's base or loot: treat builds and containers as walls.
		return Unbreakable
	}
	switch {
	case strings.HasPrefix(name, "infested_"), strings.HasPrefix(name, "sculk"):
		return Avoid
	case strings.HasSuffix(name, "_concrete_powder"):
		return Falling
	case strings.HasSuffix(name, "_torch"), strings.HasSuffix(name, "carpet"), // feet on a carpet are in its own cell
		strings.HasSuffix(name, "_sapling"), strings.HasSuffix(name, "_tulip"), strings.HasSuffix(name, "_eyeblossom"),
		strings.HasSuffix(name, "_button"), strings.HasPrefix(name, "colored_torch_"), strings.HasPrefix(name, "light_block"):
		return Passable
	default:
		return Solid
	}
}

// isPlayerBlock reports containers, utility blocks and common build materials that do not
// generate naturally at mining depth (mineshaft planks/rails excepted by being Solid/Passable).
func isPlayerBlock(name string) bool {
	switch name {
	case "chest", "trapped_chest", "barrel", "ender_chest", "furnace", "lit_furnace", "blast_furnace",
		"lit_blast_furnace", "smoker", "lit_smoker", "crafting_table", "hopper", "dropper", "dispenser",
		"brewing_stand", "enchanting_table", "beacon", "lectern", "jukebox", "bookshelf",
		"glass", "glass_pane", "bed", "respawn_anchor", "lodestone", "decorated_pot", "crafter":
		return true
	}
	for _, suffix := range []string{"shulker_box", "_bed", "_door", "_trapdoor", "_stained_glass", "_stained_glass_pane", "_sign", "_hanging_sign", "_banner", "_wool"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

func (c Class) clear() bool     { return c == Air || c == Passable }
func (c Class) breakable() bool { return c == Solid || c == Ore || c == Falling }
func (c Class) supports() bool  { return c == Solid || c == Ore || c == Unbreakable }

type Grid interface {
	Class(p Pos) Class
	BreakTicks(p Pos) int
}

type cachedBlock struct {
	name  string
	class Class
}

// CachedGrid caches cell lookups and shares break timings by block name.
// Invalidate a changed cell and Reset when the world or tool timings change.
type CachedGrid struct {
	lookup func(x, y, z int32) (string, bool)
	timing func(name string) int
	blocks map[uint64]cachedBlock
	ticks  map[string]int
}

func NewCachedGrid(lookup func(x, y, z int32) (string, bool), timing func(name string) int) *CachedGrid {
	return &CachedGrid{lookup: lookup, timing: timing}
}

func (g *CachedGrid) block(p Pos) cachedBlock {
	if b, ok := g.blocks[p.key()]; ok {
		return b
	}
	var b cachedBlock
	if g.lookup != nil {
		if name, ok := g.lookup(p.X, p.Y, p.Z); ok {
			b = cachedBlock{name, Classify(name)}
		}
	}
	if g.blocks == nil {
		g.blocks = make(map[uint64]cachedBlock)
	}
	g.blocks[p.key()] = b
	return b
}

func (g *CachedGrid) Class(p Pos) Class { return g.block(p).class }

func (g *CachedGrid) BreakTicks(p Pos) int {
	b := g.block(p)
	if !b.class.breakable() || g.timing == nil {
		return 0
	}
	if ticks, ok := g.ticks[b.name]; ok {
		return ticks
	}
	ticks := g.timing(b.name)
	if g.ticks == nil {
		g.ticks = make(map[string]int)
	}
	g.ticks[b.name] = ticks
	return ticks
}

func (g *CachedGrid) Invalidate(p Pos) { delete(g.blocks, p.key()) }
func (g *CachedGrid) Reset()           { clear(g.blocks); clear(g.ticks) }

// unknownNeighbor reports an unloaded cell next to p. Breaking p would open it toward terrain we
// cannot see (possibly lava or water), so such blocks are never dug.
func unknownNeighbor(g Grid, p Pos) bool {
	for _, d := range adjacent {
		if g.Class(p.add(d)) == Unknown {
			return true
		}
	}
	return false
}

func neighboringFluids(g Grid, p Pos) (lava, water bool) {
	for _, d := range adjacent {
		switch g.Class(p.add(d)) {
		case Lava:
			lava = true
		case Water:
			water = true
		}
	}
	return lava, water
}

// SafeToDig checks whether a block can be broken without releasing fluid or
// dropping an overhead falling block.
func SafeToDig(g Grid, p Pos) bool {
	return SafeToDigWith(g, p, false)
}

// SafeToDigWith reports whether p can be broken. When unsafe is true, fluid neighbors,
// overhead falling blocks, and unknown neighbors are permitted (unbreakables are still refused).
func SafeToDigWith(g Grid, p Pos, unsafe bool) bool {
	if !g.Class(p).breakable() {
		return false
	}
	if unsafe {
		return true
	}
	if g.Class(p.above(1)) == Falling || unknownNeighbor(g, p) {
		return false
	}
	lava, water := neighboringFluids(g, p)
	return !lava && !water
}

// supportsAt reports whether p can support a standing player. Grounded falling blocks
// (gravel/sand resting on solid terrain) are standable; in unsafe mode any falling block counts.
func supportsAt(g Grid, p Pos, unsafe bool) bool {
	c := g.Class(p)
	if c.supports() {
		return true
	}
	if c == Falling {
		if unsafe {
			return true
		}
		below := g.Class(p.above(-1))
		return below.supports() || below == Falling
	}
	return false
}

// Standable requires a clear body, stable support, and no neighboring lava.
func Standable(g Grid, feet Pos) bool {
	head := feet.above(1)
	if !g.Class(feet).clear() || !g.Class(head).clear() || !g.Class(feet.above(-1)).supports() {
		return false
	}
	feetLava, _ := neighboringFluids(g, feet)
	headLava, _ := neighboringFluids(g, head)
	return !feetLava && !headLava
}

// StandableWith relaxes lava-neighbor and falling-floor restrictions when unsafe is true,
// and allows grounded gravel/sand support in both modes.
func StandableWith(g Grid, feet Pos, unsafe bool) bool {
	head := feet.above(1)
	if !g.Class(feet).clear() || !g.Class(head).clear() || !supportsAt(g, feet.above(-1), unsafe) {
		return false
	}
	if unsafe {
		return true
	}
	feetLava, _ := neighboringFluids(g, feet)
	headLava, _ := neighboringFluids(g, head)
	return !feetLava && !headLava
}

// ShellOres returns the four side walls at body height and the ceiling.
func ShellOres(g Grid, feet Pos) []Pos {
	var ores []Pos
	for y := int32(0); y <= 1; y++ {
		for _, d := range cardinal {
			p := feet.above(y).add(d)
			if g.Class(p) == Ore {
				ores = append(ores, p)
			}
		}
	}
	if ceiling := feet.above(2); g.Class(ceiling) == Ore {
		ores = append(ores, ceiling)
	}
	return ores
}
