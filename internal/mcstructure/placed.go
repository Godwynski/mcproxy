package mcstructure

import (
	"log/slog"
	"strings"
	"sync"

	"github.com/helix-bedrock/helix-data/data"
)

// What a placed block may look like next to the one in the plan: some states are up to the game, some
// blocks take several items in one cell, and farmland and paths are made with a tool.

// gameStates are the states a player cannot choose when placing: the game sets them from the blocks
// around, over time, or when the block is used or powered. A plan cannot dictate them.
var gameStates = func() map[string]bool {
	set := map[string]bool{}
	for _, key := range strings.Fields(`
		minecraft:corner door_hinge_bit wall_post_bit locked stability stability_check bottom in_wall_bit
		redstone_north redstone_east redstone_south redstone_west rail_direction powered_shelf_type
		huge_mushroom_bits pale_moss_carpet_side_north pale_moss_carpet_side_east pale_moss_carpet_side_south pale_moss_carpet_side_west
		attached_bit suspended_bit disarmed_bit covered_bit big_dripleaf_head big_dripleaf_tilt dripstone_thickness
		tip bamboo_leaf_size bamboo_stalk_thickness
		age age_bit growing_plant_age kelp_age twisting_vines_age weeping_vines_age propagule_stage moisturized_amount
		honey_level cracked_state rehydration_level persistent_bit update_bit dead_bit natural creaking_heart_state
		redstone_signal powered_bit output_lit_bit button_pressed_bit rail_data_bit toggle_bit triggered_bit crafting
		occupied_bit bite_counter composter_fill_level fill_level cauldron_liquid books_stored respawn_anchor_charge
		brewing_stand_slot_a_bit brewing_stand_slot_b_bit brewing_stand_slot_c_bit item_frame_map_bit item_frame_photo_bit
		lit extinguished explode_bit active bloom can_summon sculk_sensor_phase brushed_progress potent_sulfur_state deprecated`) {
		set[key] = true
	}
	return set
}()

// chosen reports whether a player placing name decides about state key.
func chosen(name, key string) bool {
	base := strings.TrimPrefix(name, "minecraft:")
	switch {
	case gameStates[key], strings.HasPrefix(key, "minecraft:connection_"), strings.HasPrefix(key, "wall_connection_type_"):
		return false
	case key == "open_bit":
		return ClickedState(name) == key
	case key == "growth": // crops grow; petals and leaf litter are placed one by one
		return stackKey(base) == key
	case key == "facing_direction":
		return base != "melon_stem" && base != "pumpkin_stem" // they turn to their fruit
	}
	return true
}

// ClickedState is the state of name that a click on the block changes, or "".
func ClickedState(name string) string {
	base := strings.TrimPrefix(name, "minecraft:")
	switch {
	case base == "lever", strings.HasSuffix(base, "fence_gate"),
		strings.HasSuffix(base, "_door") && base != "iron_door",
		strings.HasSuffix(base, "trapdoor") && base != "iron_trapdoor":
		return "open_bit"
	case base == "powered_repeater", base == "unpowered_repeater":
		return "repeater_delay"
	case base == "powered_comparator", base == "unpowered_comparator":
		return "output_subtract_bit"
	}
	return ""
}

// stackKey is the state of base that counts how many of it share one cell, or "".
func stackKey(base string) string {
	switch base {
	case "candle":
		return "candles"
	case "sea_pickle":
		return "cluster_count"
	case "turtle_egg":
		return "turtle_egg_count"
	case "snow_layer":
		return "height"
	case "pink_petals", "wildflowers", "leaf_litter":
		return "growth"
	}
	if strings.HasSuffix(base, "_candle") {
		return "candles"
	}
	return ""
}

var eggCounts = map[string]int32{"one_egg": 1, "two_egg": 2, "three_egg": 3, "four_egg": 4}

// stackCount is how many items it takes to place the block name with states in one cell.
func stackCount(name string, states map[string]any) int {
	key := stackKey(strings.TrimPrefix(name, "minecraft:"))
	if key == "" {
		return 1
	}
	if s, ok := states[key].(string); ok {
		return int(max(1, eggCounts[s]))
	}
	n, _ := stateInt(states[key])
	return int(max(0, n)) + 1
}

// Items is how many of its item the block takes: 2 for a double slab, up to 8 for snow layers.
func (b Block) Items() int { return itemsFor(b.Name, b.States, b.DoublePlace) }

// Items is how many of its item the block takes.
func (b PlacedBlock) Items() int { return itemsFor(b.Name, b.States, b.DoublePlace) }

func itemsFor(name string, states map[string]any, double bool) int {
	if double {
		return 2
	}
	return stackCount(name, states)
}

// DoorSides returns the cells left and right of a door for the player placing it. ok is false for
// anything but the lower half of a door.
func DoorSides(door PlacedBlock) (left, right Pos, ok bool) {
	if !strings.HasSuffix(door.Name, "_door") || stateBool(door.States, "upper_block_bit") {
		return left, right, false
	}
	dx, dz, ok := cardinalVec(stateString(door.States, "minecraft:cardinal_direction", "")) // named after its right side
	at := door.Pos
	return Pos{X: at.X - dx, Y: at.Y, Z: at.Z - dz}, Pos{X: at.X + dx, Y: at.Y, Z: at.Z + dz}, ok
}

// HingeRight reports whether the game hangs a door between left and right on its right side: beside a door
// on its left, or towards the more solid side (measured 2026-12-22). It only looks while placing.
func HingeRight(left, right Pos, solid, isDoor func(Pos) bool) bool {
	if isDoor(left) && !isDoor(right) {
		return true
	}
	wall := func(p Pos) (n int) {
		for _, p := range []Pos{p, {X: p.X, Y: p.Y + 1, Z: p.Z}} {
			if solid(p) {
				n++
			}
		}
		return n
	}
	return wall(right) > wall(left)
}

// ItemsLeft is how many more items the cell takes when it holds rid, which must be a smaller stack of the
// planned block (two candles of four, one slab of a double one). It is 0 for anything else.
func (b PlacedBlock) ItemsLeft(rid uint32) int {
	name, got, ok := VanillaState(rid)
	if !ok {
		return 0
	}
	if b.DoublePlace {
		if item, _, double, skip := ResolveSurvivalItem(name, got); !skip && !double && item == b.ItemName {
			return 1
		}
		return 0
	}
	if name != b.Name || stackKey(strings.TrimPrefix(name, "minecraft:")) == "" {
		return 0
	}
	return max(0, stackCount(name, b.States)-stackCount(name, got))
}

// Tool is what turns the placed block into name: a "hoe" for farmland, a "shovel" for a path, the candle
// ("red_candle") for a candle cake.
func Tool(name string) string {
	switch strings.TrimPrefix(name, "minecraft:") {
	case "farmland":
		return "hoe"
	case "grass_path":
		return "shovel"
	}
	return strings.TrimPrefix(Topping(name), "minecraft:")
}

// Topping is the item that is used up to finish name after it is placed: the candle of a candle cake, or "".
func Topping(name string) string {
	if cake, ok := strings.CutSuffix(name, "candle_cake"); ok {
		return cake + "candle"
	}
	return ""
}

// noCollision holds the blocks nothing can stand on or be put against, without "minecraft:".
var noCollision = sync.OnceValue(func() map[string]bool {
	out := map[string]bool{}
	c, err := data.CollisionData()
	if err != nil {
		slog.Error("bundled block shapes unreadable: only the known loose blocks are handled", "err", err)
		return out
	}
	for name, block := range c.Blocks {
		empty := len(block.Boxes) == 0
		for _, state := range block.States {
			empty = empty && len(state.Boxes) == 0
		}
		if empty {
			out[strings.TrimPrefix(name, "minecraft:")] = true
		}
	}
	return out
})

// javaNames are Java Edition names, as in files converted from it, with a different one on Bedrock.
var javaNames = func() map[string]string {
	names := map[string]string{}
	fields := strings.Fields(`
		end_stone_bricks end_bricks chain iron_chain bricks brick_block nether_bricks nether_brick
		red_nether_bricks red_nether_brick snow_block snow terracotta hardened_clay powered_rail golden_rail
		repeater unpowered_repeater comparator unpowered_comparator redstone_wall_torch redstone_torch
		oak_door wooden_door oak_trapdoor trapdoor oak_button wooden_button oak_pressure_plate wooden_pressure_plate
		oak_fence_gate fence_gate oak_wall_sign wall_sign oak_sign standing_sign
		dark_oak_sign darkoak_standing_sign dark_oak_wall_sign darkoak_wall_sign
		lily_pad waterlily cobweb web dead_bush deadbush magma_block magma sugar_cane reeds
		jack_o_lantern lit_pumpkin note_block noteblock melon melon_block beetroots beetroot slime_block slime
		cobblestone_stairs stone_stairs prismarine_brick_stairs prismarine_bricks_stairs stone_slab normal_stone_slab
		dirt_path grass_path rooted_dirt dirt_with_roots nether_quartz_ore quartz_ore tripwire trip_wire
		item_frame frame light_gray_glazed_terracotta silver_glazed_terracotta small_dripleaf small_dripleaf_block
		kelp_plant kelp twisting_vines_plant twisting_vines weeping_vines_plant weeping_vines
		flowering_azalea_leaves azalea_leaves_flowered waxed_copper_block waxed_copper white_bed bed`)
	for i := 0; i+1 < len(fields); i += 2 {
		names["minecraft:"+fields[i]] = "minecraft:" + fields[i+1]
	}
	return names
}()
