package mcstructure

import (
	"maps"
	"slices"
	"testing"
)

func TestStillWaterAndLavaCanBeFilled(t *testing.T) {
	depth := func(d int32) map[string]any { return map[string]any{"liquid_depth": d} }
	raw := encodeImport(t, map[string]any{
		"format_version": int32(1), "size": []int32{5, 1, 1},
		"structure": map[string]any{
			"block_indices": [][]int32{{0, 1, 2, 3, 4}},
			"palette": map[string]any{"default": map[string]any{"block_palette": []testPaletteEntry{
				{Name: "minecraft:stone"}, {Name: "minecraft:water", States: depth(0)}, {Name: "minecraft:flowing_lava", States: depth(0)},
				{Name: "minecraft:flowing_water", States: depth(3)}, {Name: "minecraft:barrier"},
			}}},
		},
	})
	for _, tc := range []struct {
		name         string
		fill, nether bool
		items        map[string]int
		left         map[string]int
		skipped      int
	}{
		{"not asked for", false, false, map[string]int{"minecraft:stone": 1},
			map[string]int{"minecraft:water": 1, "minecraft:lava": 1, "flowing liquid": 1, "minecraft:barrier": 1}, 4},
		{"overworld", true, false, map[string]int{"minecraft:stone": 1, "minecraft:water_bucket": 1, "minecraft:lava_bucket": 1},
			map[string]int{"flowing liquid": 1, "minecraft:barrier": 1}, 2},
		{"nether", true, true, map[string]int{"minecraft:stone": 1, "minecraft:lava_bucket": 1},
			map[string]int{"water in the Nether": 1, "flowing liquid": 1, "minecraft:barrier": 1}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, err := Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			if tc.fill {
				st.FillFluids(tc.nether)
			}
			items := map[string]int{}
			for _, b := range st.Transform("t", Pos{}, 0, "none").Blocks {
				items[b.ItemName]++
				if Fluid(b.Name) != "" && FluidSource(b.ExactHash) != Fluid(b.Name) {
					t.Errorf("%s %v is no source", b.Name, b.States)
				}
			}
			if !maps.Equal(items, tc.items) || !maps.Equal(st.SkippedByName, tc.left) || st.Skipped != tc.skipped {
				t.Fatalf("places %v, leaves %v (%d), want %v, %v (%d)", items, st.SkippedByName, st.Skipped, tc.items, tc.left, tc.skipped)
			}
		})
	}
}

func TestWaterBuckets(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cells []Pos
		want  int
	}{
		{"none", nil, 0},
		{"well", []Pos{{}}, 1},
		{"two apart, one pair", []Pos{{}, {X: 5}, {X: 6}}, 3},
		{"a column does not refill itself", []Pos{{}, {Y: 1}, {Y: 2}, {Y: 3}}, 4},
		{"canal", []Pos{{}, {X: 1}, {X: 2}, {X: 3}, {X: 4}}, 3},
		{"corner", []Pos{{}, {X: 1}, {Z: 1}, {X: 9}}, 3},
	} {
		if got := WaterBuckets(tc.cells); got != tc.want {
			t.Errorf("%s: %d buckets, want %d", tc.name, got, tc.want)
		}
	}
}

func TestWaterloggedBlocksAndRunningWater(t *testing.T) {
	depth := func(d int32) map[string]any { return map[string]any{"liquid_depth": d} }
	// x: stairs in water, a dry fence, a door in water (2 cells), running water beside a fence with water running through it.
	raw := encodeImport(t, map[string]any{
		"format_version": int32(1), "size": []int32{5, 2, 1},
		"structure": map[string]any{
			"block_indices": [][]int32{{1, 0, 2, 0, 3, 4, 6, 0, 2, 0}, {5, -1, -1, -1, 5, 5, -1, -1, 6, -1}},
			"palette": map[string]any{"default": map[string]any{"block_palette": []testPaletteEntry{
				{Name: "minecraft:air"}, {Name: "minecraft:oak_stairs", States: map[string]any{"weirdo_direction": int32(1), "upside_down_bit": uint8(0)}},
				{Name: "minecraft:oak_fence"}, {Name: "minecraft:wooden_door", States: map[string]any{"upper_block_bit": uint8(0), "direction": int32(0)}},
				{Name: "minecraft:wooden_door", States: map[string]any{"upper_block_bit": uint8(1), "direction": int32(0)}},
				{Name: "minecraft:water", States: depth(0)}, {Name: "minecraft:flowing_water", States: depth(2)},
			}}},
		},
	})
	parse := func() *Structure {
		st, err := Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st := parse()
	if want := map[string]int{"waterlogged": 1, "waterlogged door": 1, "flowing liquid": 2}; !maps.Equal(st.SkippedByName, want) {
		t.Fatalf("leaves %v, want %v", st.SkippedByName, want)
	}
	for _, b := range st.Transform("t", Pos{}, 0, "none").Blocks {
		if b.Waterlogged {
			t.Fatalf("%s at %v is to be waterlogged, but nobody asked for water", b.Name, b.Pos)
		}
	}
	st.FillFluids(false)
	bp := st.Transform("t", Pos{X: 10, Y: 60, Z: 20}, 90, "none")
	var wet []PlacedBlock
	for _, b := range bp.Blocks {
		if b.Waterlogged {
			wet = append(wet, b)
		}
	}
	if len(wet) != 1 || wet[0].Name != "minecraft:oak_stairs" || st.SkippedByName["waterlogged"] != 0 || st.SkippedByName["waterlogged door"] != 1 {
		t.Fatalf("waterlogged %+v, leaves %v", wet, st.SkippedByName)
	}
	if water := wet[0].Water(); water.Pos != wet[0].Pos || FluidSource(water.ExactHash) != "water" || water.ItemName != "minecraft:water_bucket" {
		t.Fatalf("its water is %+v", water)
	}
	var flows []Pos
	for _, at := range st.Flows {
		local := st.TransformLocal(at, 90, "none")
		flows = append(flows, Pos{10 + local.X, 60 + local.Y, 20 + local.Z})
	}
	if len(flows) != 2 || len(bp.Flows) != 2 || !bp.Flows[flows[0]] || !bp.Flows[flows[1]] {
		t.Fatalf("water runs through %v, want %v", bp.Flows, flows)
	}
	nether := parse()
	nether.FillFluids(true)
	if nether.SkippedByName["water in the Nether"] != 1 || slices.ContainsFunc(nether.Blocks, func(b Block) bool { return b.Waterlogged }) {
		t.Fatalf("in the Nether it leaves %v", nether.SkippedByName)
	}
}
