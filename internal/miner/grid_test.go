package miner

import (
	"reflect"
	"testing"
)

type testGrid map[Pos]Class

// Class treats cells missing from the map as Solid rock; store Unknown explicitly to model unloaded terrain.
func (g testGrid) Class(p Pos) Class {
	if c, ok := g[p]; ok {
		return c
	}
	return Solid
}
func (g testGrid) BreakTicks(p Pos) int {
	switch g.Class(p) {
	case Solid, Ore, Falling:
		return 3
	default:
		panic("break time requested for a non-breakable cell")
	}
}

func TestClassify(t *testing.T) {
	for name, want := range map[string]Class{
		"": Unknown, "minecraft:air": Air, "cave_air": Air, "torch": Passable,
		"short_grass": Passable, "deepslate": Solid, "diamond_ore": Ore,
		"minecraft:deepslate_diamond_ore": Ore, "iron_ore": Solid,
		"flowing_lava": Lava, "water": Water, "gravel": Falling, "red_sand": Falling,
		"infested_deepslate": Avoid, "sculk_shrieker": Avoid, "magma": Avoid,
		"pointed_dripstone": Avoid, "cobweb": Avoid, "powder_snow": Avoid,
		"crimson_roots": Passable, "warped_roots": Passable, "nether_sprouts": Passable,
		"weeping_vines": Passable, "twisting_vines": Passable, "crimson_fungus": Passable, "warped_fungus": Passable,
		"soul_fire": Avoid, "bedrock": Unbreakable, "obsidian": Unbreakable,
		"barrier": Unbreakable, "end_portal_frame": Unbreakable, "reinforced_deepslate": Unbreakable,
		"kelp": Water, "mob_spawner": Avoid, "chest": Unbreakable, "barrel": Unbreakable,
		"red_shulker_box": Unbreakable, "oak_door": Unbreakable, "white_wool": Unbreakable, "crafting_table": Unbreakable,
		"leaf_litter": Passable, "minecraft:wildflowers": Passable, "oak_sapling": Passable, "red_tulip": Passable, "reeds": Passable, "rail": Passable, "stone_button": Passable, "light_block_7": Passable,
		"stone_pressure_plate": Solid, "sweet_berry_bush": Solid, "wheat": Solid,
		"moss_carpet": Passable, "red_carpet": Passable, "oak_slab": Solid,
	} {
		t.Run(name, func(t *testing.T) {
			if got := Classify(name); got != want {
				t.Fatalf("Classify(%q) = %v, want %v", name, got, want)
			}
		})
	}
}

func TestCachedGrid(t *testing.T) {
	p, q := Pos{1, 2, 3}, Pos{4, 5, 6}
	names := map[Pos]string{p: "stone"}
	lookups, timings := 0, 0
	g := NewCachedGrid(func(x, y, z int32) (string, bool) {
		lookups++
		name, ok := names[Pos{x, y, z}]
		return name, ok
	}, func(name string) int {
		timings++
		if name == "diamond_ore" {
			return 9
		}
		return 4
	})
	if g.Class(p) != Solid || g.BreakTicks(p) != 4 || g.BreakTicks(p) != 4 ||
		g.Class(q) != Unknown || g.Class(q) != Unknown || lookups != 2 || timings != 1 {
		t.Fatalf("cache did not memoize lookups and timing: %d lookups, %d timings", lookups, timings)
	}
	names[p], names[q] = "diamond_ore", "air"
	g.Invalidate(p)
	if g.Class(p) != Ore || g.BreakTicks(p) != 9 || g.Class(q) != Unknown {
		t.Fatal("invalidate did not refresh exactly one cell")
	}
	g.Reset()
	if g.Class(q) != Air || g.BreakTicks(q) != 0 || timings != 2 {
		t.Fatal("reset did not refresh cached missing cell or timed air")
	}
}

func TestSafeToDig(t *testing.T) {
	p := Pos{0, 0, 0}
	for _, tt := range []struct {
		name     string
		block    Class
		neighbor Pos
		adjacent Class
		want     bool
	}{
		{"solid", Solid, Pos{1, 0, 0}, Solid, true},
		{"lava above", Ore, Pos{0, 1, 0}, Lava, false},
		{"water below", Solid, Pos{0, -1, 0}, Water, false},
		{"falling above", Ore, Pos{0, 1, 0}, Falling, false},
		{"falling sideways", Solid, Pos{1, 0, 0}, Falling, true},
		{"diagonal lava", Ore, Pos{1, 0, 1}, Lava, true},
		{"avoid", Avoid, Pos{1, 0, 0}, Solid, false},
		{"unbreakable", Unbreakable, Pos{1, 0, 0}, Solid, false},
		{"unknown", Unknown, Pos{1, 0, 0}, Solid, false},
		{"unloaded neighbour", Solid, Pos{0, 0, 1}, Unknown, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := SafeToDig(testGrid{p: tt.block, tt.neighbor: tt.adjacent}, p); got != tt.want {
				t.Fatalf("SafeToDig = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestStandable(t *testing.T) {
	for _, tt := range []struct {
		name                string
		feet, head, support Class
		neighbor            Class
		want                bool
	}{
		{"torch over bedrock", Passable, Air, Unbreakable, Solid, true},
		{"water nearby", Air, Air, Solid, Water, true},
		{"lava nearby", Air, Air, Solid, Lava, false},
		{"air below", Air, Air, Air, Solid, false},
		{"lava below", Air, Air, Lava, Solid, false},
		{"unknown below", Air, Air, Unknown, Solid, false},
		{"obstructed head", Air, Solid, Solid, Solid, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := testGrid{{0, 0, 0}: tt.feet, {0, 1, 0}: tt.head, {0, -1, 0}: tt.support, {1, 0, 0}: tt.neighbor}
			if got := Standable(g, Pos{}); got != tt.want {
				t.Fatalf("Standable = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestShellOres(t *testing.T) {
	g := testGrid{{1, 0, 0}: Ore, {0, 1, -1}: Ore, {0, 2, 0}: Ore, {0, -1, 0}: Ore, {1, 0, 1}: Ore}
	want := map[Pos]bool{{1, 0, 0}: true, {0, 1, -1}: true, {0, 2, 0}: true}
	got := make(map[Pos]bool)
	for _, p := range ShellOres(g, Pos{}) {
		got[p] = true
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("shell = %v, want %v", got, want)
	}
}

func TestPosKeyIsInjectiveNearBounds(t *testing.T) {
	seen := map[uint64]Pos{}
	for _, x := range []int32{-16_000_000, -30, -1, 0, 1, 29_999, 16_000_000} {
		for _, y := range []int32{-64, -1, 0, 1, 319, 511, -512} {
			for _, z := range []int32{-16_000_000, -1, 0, 1, 16_000_000} {
				p := Pos{x, y, z}
				if q, dup := seen[p.key()]; dup {
					t.Fatalf("key collision: %v and %v", p, q)
				}
				seen[p.key()] = p
				for d, dir := range []Pos{{}, {X: 1}, {X: -1}, {Z: 1}, {Z: -1}} {
					if k := (state{p, dir}).key(); k&7 != uint64(d) || k>>3 != p.key() {
						t.Fatalf("state key for %v dir %v = %x", p, dir, k)
					}
				}
			}
		}
	}
}
