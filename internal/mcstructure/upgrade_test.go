package mcstructure

import (
	"testing"
)

// A structure exported from an older Bedrock version must produce block states the current
// version knows, or the client draws nothing and placed blocks never count as done.
func TestUpgradeBlockStateMapsLegacyStatesToKnownOnes(t *testing.T) {
	for _, tt := range []struct {
		desc   string
		name   string
		states map[string]any
		want   string
		props  map[string]string // expected values, compared via stateValueKey
	}{
		{"renamed block", "minecraft:end_stone_bricks", nil, "minecraft:end_bricks", nil},
		{"new pillar axis defaults to y", "minecraft:deepslate", nil, "minecraft:deepslate", map[string]string{"pillar_axis": "s:y"}},
		{"smooth quartz gained an axis", "minecraft:smooth_quartz", nil, "minecraft:smooth_quartz", map[string]string{"pillar_axis": "s:y"}},
		{"chain renamed, axis kept", "minecraft:chain", map[string]any{"pillar_axis": "x"}, "minecraft:iron_chain", map[string]string{"pillar_axis": "s:x"}},
		{"stairs gained corner, keep facing and half", "minecraft:birch_stairs",
			map[string]any{"upside_down_bit": true, "weirdo_direction": int32(2)}, "minecraft:birch_stairs",
			map[string]string{"upside_down_bit": "1", "weirdo_direction": "2", "minecraft:corner": "s:none"}},
		{"door direction counts from east", "minecraft:cherry_door",
			map[string]any{"direction": int32(0), "door_hinge_bit": true, "open_bit": false, "upper_block_bit": true}, "minecraft:cherry_door",
			map[string]string{"minecraft:cardinal_direction": "s:east", "door_hinge_bit": "1", "upper_block_bit": "1", "open_bit": "0"}},
		{"lectern direction counts from south", "minecraft:lectern", map[string]any{"direction": int32(2), "powered_bit": false},
			"minecraft:lectern", map[string]string{"minecraft:cardinal_direction": "s:north"}},
		{"facing_direction becomes cardinal", "minecraft:stonecutter_block", map[string]any{"facing_direction": int32(5)},
			"minecraft:stonecutter_block", map[string]string{"minecraft:cardinal_direction": "s:east"}},
		{"anvil damage became separate blocks", "minecraft:anvil",
			map[string]any{"damage": "slightly_damaged", "minecraft:cardinal_direction": "west"}, "minecraft:chipped_anvil",
			map[string]string{"minecraft:cardinal_direction": "s:west"}},
		{"pre-flattening planks", "minecraft:planks", map[string]any{"wood_type": "spruce"}, "minecraft:spruce_planks", nil},
		{"slab top_slot_bit becomes vertical_half", "minecraft:oak_slab", map[string]any{"top_slot_bit": true},
			"minecraft:oak_slab", map[string]string{"minecraft:vertical_half": "s:top"}},
	} {
		name, states := UpgradeBlockState(tt.name, tt.states)
		if name != tt.want {
			t.Errorf("%s: name = %q, want %q", tt.desc, name, tt.want)
			continue
		}
		if _, _, ok := VanillaState(HashBlockState(name, states)); !ok {
			t.Errorf("%s: %s %v is still not a known block state", tt.desc, name, states)
		}
		for k, v := range tt.props {
			if got := stateValueKey(states[k]); got != v {
				t.Errorf("%s: %s = %s, want %s (states %v)", tt.desc, k, got, v, states)
			}
		}
	}
}

func TestUpgradeBlockStateLeavesKnownAndUnknownBlocksAlone(t *testing.T) {
	known := map[string]any{"pillar_axis": "x"}
	if name, states := UpgradeBlockState("minecraft:deepslate", known); name != "minecraft:deepslate" || states["pillar_axis"] != "x" || len(states) != 1 {
		t.Fatalf("a current state was changed: %s %v", name, states)
	}
	custom := map[string]any{"glow": true}
	if name, states := UpgradeBlockState("addon:lamp", custom); name != "addon:lamp" || states["glow"] != true {
		t.Fatalf("an add-on block was changed: %s %v", name, states)
	}
}

// Parse runs palettes through the upgrader, so the build gets current blocks and items.
func TestParseUpgradesLegacyPalette(t *testing.T) {
	raw := encodeTestMCStructure(t, 2, 1, 1, []testPaletteEntry{
		{Name: "minecraft:end_stone_bricks"},
		{Name: "minecraft:deepslate"},
	}, map[[3]int32]int32{{0, 0, 0}: 0, {1, 0, 0}: 1}, false)
	st, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Blocks) != 2 {
		t.Fatalf("imported %d blocks, want 2", len(st.Blocks))
	}
	bp := st.Transform("t", Pos{}, 90, "x")
	for _, b := range bp.Blocks {
		if _, _, ok := VanillaState(b.ExactHash); !ok {
			t.Errorf("%s %v has no known runtime hash after rotation", b.Name, b.States)
		}
	}
	if b := st.Blocks[0]; b.Name != "minecraft:end_bricks" || b.ItemName != "minecraft:end_bricks" {
		t.Fatalf("end stone bricks imported as %s (item %s)", b.Name, b.ItemName)
	}
}

func TestSameWhenPlaced(t *testing.T) {
	plan := map[string]any{"minecraft:corner": "none", "upside_down_bit": false, "weirdo_direction": int32(2)}
	inner := HashBlockState("minecraft:birch_stairs", map[string]any{"minecraft:corner": "inner_left", "upside_down_bit": false, "weirdo_direction": int32(2)})
	if !SameWhenPlaced(inner, "minecraft:birch_stairs", plan) {
		t.Fatal("a stair the game turned into an inner corner must still count as placed")
	}
	turned := HashBlockState("minecraft:birch_stairs", map[string]any{"minecraft:corner": "none", "upside_down_bit": false, "weirdo_direction": int32(1)})
	if SameWhenPlaced(turned, "minecraft:birch_stairs", plan) {
		t.Fatal("a stair facing the wrong way must not count as placed")
	}
	if SameWhenPlaced(inner, "minecraft:oak_stairs", plan) {
		t.Fatal("a different block must not count as placed")
	}
	_, pane := UpgradeBlockState("minecraft:black_stained_glass_pane", nil)
	joined := HashBlockState("minecraft:black_stained_glass_pane", map[string]any{
		"minecraft:connection_east": uint8(1), "minecraft:connection_north": uint8(0),
		"minecraft:connection_south": uint8(0), "minecraft:connection_west": uint8(1)})
	if !SameWhenPlaced(joined, "minecraft:black_stained_glass_pane", pane) {
		t.Fatal("a pane connected to its neighbours must count as placed")
	}
	if SameWhenPlaced(0xdeadbeef, "minecraft:birch_stairs", plan) {
		t.Fatal("an unknown runtime ID must not count as placed")
	}
	repeater := map[string]any{"minecraft:cardinal_direction": "north", "repeater_delay": int32(0)}
	locked := map[string]any{"locked": uint8(1), "minecraft:cardinal_direction": "north", "repeater_delay": int32(0)}
	if !SameWhenPlaced(HashBlockState("minecraft:unpowered_repeater", locked), "minecraft:unpowered_repeater", repeater) {
		t.Fatal("a repeater from an older file must count as placed, locked by its neighbour or not")
	}
}

func TestRustedCopperStillCountsAsPlaced(t *testing.T) {
	for _, tc := range []struct {
		world, plan string
		want        bool
	}{
		{"exposed_copper", "copper_block", true}, {"oxidized_cut_copper", "cut_copper", true}, {"weathered_cut_copper", "exposed_cut_copper", true},
		{"cut_copper", "exposed_cut_copper", false}, {"exposed_cut_copper", "copper_block", false}, {"waxed_exposed_copper", "copper_block", false},
	} {
		if got := SameWhenPlaced(HashBlockState("minecraft:"+tc.world, nil), "minecraft:"+tc.plan, nil); got != tc.want {
			t.Errorf("%s where the plan says %s: %v, want %v", tc.world, tc.plan, got, tc.want)
		}
	}
}
