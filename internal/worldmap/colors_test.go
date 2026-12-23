package worldmap

import "testing"

func TestBlockColorFollowsTheMaterial(t *testing.T) {
	same := map[string]string{
		"minecraft:stone_brick_stairs":      "minecraft:stone_bricks",
		"minecraft:cobblestone_wall":        "minecraft:cobblestone",
		"minecraft:sandstone_double_slab":   "minecraft:sandstone",
		"minecraft:oak_stairs":              "minecraft:oak_planks",
		"minecraft:stripped_spruce_log":     "minecraft:spruce_planks",
		"minecraft:dark_oak_slab":           "minecraft:dark_oak_planks",
		"minecraft:light_blue_concrete":     "minecraft:light_blue_wool",
		"minecraft:polished_blackstone":     "minecraft:blackstone",
		"minecraft:birch_leaves":            "minecraft:oak_leaves",
		"minecraft:some_block_nobody_knows": "",
	}
	for a, b := range same {
		want := DefaultBlockColor
		if b != "" {
			want = BlockColor(b)
		}
		if got := BlockColor(a); got != want {
			t.Errorf("%s = %v, want %v as %s", a, got, want, b)
		}
	}
	for _, pair := range [][2]string{
		{"minecraft:oak_planks", "minecraft:dark_oak_planks"},
		{"minecraft:oak_planks", "minecraft:pale_oak_planks"},
		{"minecraft:blue_wool", "minecraft:light_blue_wool"},
		{"minecraft:gray_wool", "minecraft:light_gray_wool"},
		{"minecraft:brick_block", "minecraft:stone_bricks"},
		{"minecraft:red_wool", "minecraft:redstone_ore"},
		{"minecraft:oak_leaves", "minecraft:oak_log"},
	} {
		if BlockColor(pair[0]) == BlockColor(pair[1]) {
			t.Errorf("%s and %s have the same colour %v", pair[0], pair[1], BlockColor(pair[0]))
		}
	}
	if BlockColor("minecraft:oak_stairs") == DefaultBlockColor {
		t.Error("oak stairs are still grey")
	}
}
