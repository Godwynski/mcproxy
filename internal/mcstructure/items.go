package mcstructure

import (
	"fmt"
	"strings"
)

// CanonicalBlockName normalizes a Bedrock block name to lowercase "minecraft:..."
// and maps powered/lit/wall variants onto their base survival block family for loose matching.
func CanonicalBlockName(name string) string {
	n := normalizeBlockName(name)
	base := strings.TrimPrefix(n, "minecraft:")
	switch base {
	case "wall_torch":
		return "minecraft:torch"
	case "soul_wall_torch":
		return "minecraft:soul_torch"
	case "unlit_redstone_torch":
		return "minecraft:redstone_torch"
	case "unpowered_repeater", "powered_repeater":
		return "minecraft:repeater"
	case "unpowered_comparator", "powered_comparator":
		return "minecraft:comparator"
	case "lit_redstone_lamp":
		return "minecraft:redstone_lamp"
	case "lit_furnace":
		return "minecraft:furnace"
	case "lit_blast_furnace":
		return "minecraft:blast_furnace"
	case "lit_smoker":
		return "minecraft:smoker"
	case "lit_redstone_ore":
		return "minecraft:redstone_ore"
	case "lit_deepslate_redstone_ore":
		return "minecraft:deepslate_redstone_ore"
	case "daylight_detector_inverted":
		return "minecraft:daylight_detector"
	case "redstone_wire":
		return "minecraft:redstone"
	case "cave_vines_body_with_berries", "cave_vines_head_with_berries":
		return "minecraft:cave_vines"
	case "brick_block":
		return "minecraft:bricks"
	case "nether_brick":
		return "minecraft:nether_bricks"
	case "golden_rail":
		return "minecraft:powered_rail"
	case "grass":
		return "minecraft:grass_block"
	case "snow":
		return "minecraft:snow_block"
	case "hardened_clay":
		return "minecraft:terracotta"
	}
	return n
}

func normalizeBlockName(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return ""
	}
	if !strings.Contains(n, ":") {
		n = "minecraft:" + n
	}
	return n
}

func normalizeColor(c string) string {
	c = strings.ToLower(strings.TrimSpace(c))
	if c == "silver" {
		return "light_gray"
	}
	if c == "" {
		return "white"
	}
	return c
}

// ResolveSurvivalItem maps a Bedrock block name and state properties to the survival inventory item(s)
// required to place it, whether it needs a two-step double-slab placement, and whether it should be
// skipped (non-survival/creative/fluid/marker blocks).
func ResolveSurvivalItem(name string, states map[string]any) (itemName string, altItems []string, doublePlace bool, skip bool) {
	n := normalizeBlockName(name)
	base := strings.TrimPrefix(n, "minecraft:")
	if base == "" {
		return "", nil, false, true
	}

	if isNonSurvivalBlock(base) {
		return "", nil, false, true
	}

	// Legacy pre-flattening Bedrock block names + states.
	switch base {
	case "planks":
		w := stateString(states, "wood_type", "oak")
		return "minecraft:" + w + "_planks", []string{"minecraft:planks"}, false, false
	case "log":
		w := stateString(states, "old_log_type", "oak")
		return "minecraft:" + w + "_log", []string{"minecraft:log"}, false, false
	case "log2":
		w := stateString(states, "new_log_type", "acacia")
		return "minecraft:" + w + "_log", []string{"minecraft:log2"}, false, false
	case "wood":
		w := stateString(states, "wood_type", "oak")
		stripped := stateBool(states, "stripped_bit")
		if stripped {
			return "minecraft:stripped_" + w + "_wood", []string{"minecraft:wood"}, false, false
		}
		return "minecraft:" + w + "_wood", []string{"minecraft:wood"}, false, false
	case "wool", "concrete", "concrete_powder", "stained_glass", "stained_glass_pane", "carpet", "shulker_box":
		c := normalizeColor(stateString(states, "color", "white"))
		return "minecraft:" + c + "_" + base, []string{"minecraft:" + base}, false, false
	case "stained_hardened_clay":
		c := normalizeColor(stateString(states, "color", "white"))
		return "minecraft:" + c + "_terracotta", []string{"minecraft:stained_hardened_clay"}, false, false
	case "hardened_clay":
		return "minecraft:terracotta", []string{"minecraft:hardened_clay"}, false, false
	case "stone":
		switch stateString(states, "stone_type", "stone") {
		case "granite":
			return "minecraft:granite", []string{"minecraft:stone"}, false, false
		case "granite_smooth":
			return "minecraft:polished_granite", []string{"minecraft:stone"}, false, false
		case "diorite":
			return "minecraft:diorite", []string{"minecraft:stone"}, false, false
		case "diorite_smooth":
			return "minecraft:polished_diorite", []string{"minecraft:stone"}, false, false
		case "andesite":
			return "minecraft:andesite", []string{"minecraft:stone"}, false, false
		case "andesite_smooth":
			return "minecraft:polished_andesite", []string{"minecraft:stone"}, false, false
		default:
			return "minecraft:stone", nil, false, false
		}
	case "stonebrick":
		switch stateString(states, "stone_brick_type", "default") {
		case "mossy":
			return "minecraft:mossy_stone_bricks", []string{"minecraft:stonebrick"}, false, false
		case "cracked":
			return "minecraft:cracked_stone_bricks", []string{"minecraft:stonebrick"}, false, false
		case "chiseled":
			return "minecraft:chiseled_stone_bricks", []string{"minecraft:stonebrick"}, false, false
		default:
			return "minecraft:stone_bricks", []string{"minecraft:stonebrick"}, false, false
		}
	case "wooden_slab":
		w := stateString(states, "wood_type", "oak")
		return "minecraft:" + w + "_slab", []string{"minecraft:wooden_slab"}, false, false
	case "double_wooden_slab":
		w := stateString(states, "wood_type", "oak")
		return "minecraft:" + w + "_slab", []string{"minecraft:wooden_slab", "minecraft:double_wooden_slab"}, true, false
	case "stone_block_slab":
		t := resolveLegacyStoneSlab(stateString(states, "stone_slab_type", "smooth_stone"))
		return t, []string{"minecraft:stone_block_slab"}, false, false
	case "double_stone_block_slab":
		t := resolveLegacyStoneSlab(stateString(states, "stone_slab_type", "smooth_stone"))
		return t, []string{"minecraft:stone_block_slab", "minecraft:double_stone_block_slab"}, true, false
	case "stone_block_slab2":
		t := resolveLegacyStoneSlab2(stateString(states, "stone_slab_type_2", "red_sandstone"))
		return t, []string{"minecraft:stone_block_slab2"}, false, false
	case "double_stone_block_slab2":
		t := resolveLegacyStoneSlab2(stateString(states, "stone_slab_type_2", "red_sandstone"))
		return t, []string{"minecraft:stone_block_slab2", "minecraft:double_stone_block_slab2"}, true, false
	case "stone_block_slab3":
		t := resolveLegacyStoneSlab3(stateString(states, "stone_slab_type_3", "end_stone_brick"))
		return t, []string{"minecraft:stone_block_slab3"}, false, false
	case "double_stone_block_slab3":
		t := resolveLegacyStoneSlab3(stateString(states, "stone_slab_type_3", "end_stone_brick"))
		return t, []string{"minecraft:stone_block_slab3", "minecraft:double_stone_block_slab3"}, true, false
	case "stone_block_slab4":
		t := resolveLegacyStoneSlab4(stateString(states, "stone_slab_type_4", "mossy_stone_brick"))
		return t, []string{"minecraft:stone_block_slab4"}, false, false
	case "double_stone_block_slab4":
		t := resolveLegacyStoneSlab4(stateString(states, "stone_slab_type_4", "mossy_stone_brick"))
		return t, []string{"minecraft:stone_block_slab4", "minecraft:double_stone_block_slab4"}, true, false
	case "leaves":
		w := stateString(states, "old_leaf_type", "oak")
		return "minecraft:" + w + "_leaves", []string{"minecraft:leaves"}, false, false
	case "leaves2":
		w := stateString(states, "new_leaf_type", "acacia")
		return "minecraft:" + w + "_leaves", []string{"minecraft:leaves2"}, false, false
	case "fence":
		w := stateString(states, "wood_type", "oak")
		return "minecraft:" + w + "_fence", []string{"minecraft:fence"}, false, false
	case "cobblestone_wall":
		wt := stateString(states, "wall_block_type", "cobblestone")
		return resolveLegacyWall(wt), []string{"minecraft:cobblestone_wall"}, false, false
	case "sand":
		if stateString(states, "sand_type", "normal") == "red" {
			return "minecraft:red_sand", []string{"minecraft:sand"}, false, false
		}
		return "minecraft:sand", nil, false, false
	case "dirt":
		if stateString(states, "dirt_type", "normal") == "coarse" {
			return "minecraft:coarse_dirt", []string{"minecraft:dirt"}, false, false
		}
		return "minecraft:dirt", nil, false, false
	}

	// Modern block-to-item mappings.
	switch base {
	case "wall_torch":
		return "minecraft:torch", nil, false, false
	case "soul_wall_torch":
		return "minecraft:soul_torch", nil, false, false
	case "unlit_redstone_torch":
		return "minecraft:redstone_torch", nil, false, false
	case "redstone_wire":
		return "minecraft:redstone", nil, false, false
	case "unpowered_repeater", "powered_repeater":
		return "minecraft:repeater", nil, false, false
	case "unpowered_comparator", "powered_comparator":
		return "minecraft:comparator", nil, false, false
	case "lit_redstone_lamp":
		return "minecraft:redstone_lamp", nil, false, false
	case "lit_furnace":
		return "minecraft:furnace", nil, false, false
	case "lit_blast_furnace":
		return "minecraft:blast_furnace", nil, false, false
	case "lit_smoker":
		return "minecraft:smoker", nil, false, false
	case "daylight_detector_inverted":
		return "minecraft:daylight_detector", nil, false, false
	case "standing_sign", "wall_sign":
		return "minecraft:oak_sign", []string{"minecraft:sign"}, false, false
	case "standing_banner", "wall_banner":
		return "minecraft:banner", nil, false, false
	case "reeds":
		return "minecraft:sugar_cane", []string{"minecraft:reeds"}, false, false
	case "trip_wire", "tripwire":
		return "minecraft:string", nil, false, false
	case "wheat":
		return "minecraft:wheat_seeds", nil, false, false
	case "carrots":
		return "minecraft:carrot", nil, false, false
	case "potatoes":
		return "minecraft:potato", nil, false, false
	case "beetroot":
		return "minecraft:beetroot_seeds", nil, false, false
	case "melon_stem":
		return "minecraft:melon_seeds", nil, false, false
	case "pumpkin_stem":
		return "minecraft:pumpkin_seeds", nil, false, false
	case "torchflower_crop":
		return "minecraft:torchflower_seeds", nil, false, false
	case "pitcher_crop":
		return "minecraft:pitcher_pod", nil, false, false
	case "cocoa":
		return "minecraft:cocoa_beans", nil, false, false
	case "sweet_berry_bush":
		return "minecraft:sweet_berries", nil, false, false
	case "cave_vines", "cave_vines_body_with_berries", "cave_vines_head_with_berries":
		return "minecraft:glow_berries", nil, false, false
	case "bamboo_sapling":
		return "minecraft:bamboo", nil, false, false
	case "farmland", "grass_path": // made from it with a Tool
		return "minecraft:dirt", []string{"minecraft:grass_block"}, false, false
	case "powder_snow":
		return "minecraft:powder_snow_bucket", nil, false, false
	case "lit_redstone_ore":
		return "minecraft:redstone_ore", nil, false, false
	case "lit_deepslate_redstone_ore":
		return "minecraft:deepslate_redstone_ore", nil, false, false
	case "darkoak_standing_sign", "darkoak_wall_sign":
		return "minecraft:dark_oak_sign", nil, false, false
	case "brick_block":
		return "minecraft:brick_block", []string{"minecraft:bricks"}, false, false
	case "nether_brick":
		return "minecraft:nether_brick", []string{"minecraft:nether_bricks"}, false, false
	case "wooden_door":
		return "minecraft:wooden_door", []string{"minecraft:oak_door"}, false, false
	case "grass":
		return "minecraft:grass_block", []string{"minecraft:grass"}, false, false
	case "snow":
		return "minecraft:snow", []string{"minecraft:snow_block"}, false, false
	case "golden_rail":
		return "minecraft:golden_rail", []string{"minecraft:powered_rail"}, false, false
	}

	if strings.HasSuffix(base, "candle_cake") { // a cake with a Topping
		return "minecraft:cake", nil, false, false
	}
	if strings.HasSuffix(base, "_standing_sign") {
		wood := strings.TrimSuffix(base, "_standing_sign")
		return "minecraft:" + wood + "_sign", nil, false, false
	}
	if strings.HasSuffix(base, "_wall_sign") {
		wood := strings.TrimSuffix(base, "_wall_sign")
		return "minecraft:" + wood + "_sign", nil, false, false
	}
	if strings.HasSuffix(base, "_double_slab") {
		prefix := strings.TrimSuffix(base, "_double_slab")
		return "minecraft:" + prefix + "_slab", []string{n}, true, false
	}

	return n, nil, false, false
}

func resolveLegacyStoneSlab(t string) string {
	switch t {
	case "sandstone":
		return "minecraft:sandstone_slab"
	case "wood":
		return "minecraft:petrified_oak_slab"
	case "cobblestone":
		return "minecraft:cobblestone_slab"
	case "brick":
		return "minecraft:brick_slab"
	case "stone_brick":
		return "minecraft:stone_brick_slab"
	case "quartz":
		return "minecraft:quartz_slab"
	case "nether_brick":
		return "minecraft:nether_brick_slab"
	default:
		return "minecraft:smooth_stone_slab"
	}
}

func resolveLegacyStoneSlab2(t string) string {
	switch t {
	case "purpur":
		return "minecraft:purpur_slab"
	case "prismarine_rough":
		return "minecraft:prismarine_slab"
	case "prismarine_dark":
		return "minecraft:dark_prismarine_slab"
	case "prismarine_brick":
		return "minecraft:prismarine_brick_slab"
	case "mossy_cobblestone":
		return "minecraft:mossy_cobblestone_slab"
	case "smooth_sandstone":
		return "minecraft:smooth_sandstone_slab"
	case "red_nether_brick":
		return "minecraft:red_nether_brick_slab"
	default:
		return "minecraft:red_sandstone_slab"
	}
}

func resolveLegacyStoneSlab3(t string) string {
	switch t {
	case "smooth_red_sandstone":
		return "minecraft:smooth_red_sandstone_slab"
	case "polished_andesite":
		return "minecraft:polished_andesite_slab"
	case "andesite":
		return "minecraft:andesite_slab"
	case "diorite":
		return "minecraft:diorite_slab"
	case "polished_diorite":
		return "minecraft:polished_diorite_slab"
	case "granite":
		return "minecraft:granite_slab"
	case "polished_granite":
		return "minecraft:polished_granite_slab"
	default:
		return "minecraft:end_stone_brick_slab"
	}
}

func resolveLegacyStoneSlab4(t string) string {
	switch t {
	case "smooth_quartz":
		return "minecraft:smooth_quartz_slab"
	case "stone":
		return "minecraft:normal_stone_slab"
	case "cut_sandstone":
		return "minecraft:cut_sandstone_slab"
	case "cut_red_sandstone":
		return "minecraft:cut_red_sandstone_slab"
	default:
		return "minecraft:mossy_stone_brick_slab"
	}
}

func resolveLegacyWall(wt string) string {
	switch wt {
	case "mossy_cobblestone":
		return "minecraft:mossy_cobblestone_wall"
	case "granite":
		return "minecraft:granite_wall"
	case "diorite":
		return "minecraft:diorite_wall"
	case "andesite":
		return "minecraft:andesite_wall"
	case "sandstone":
		return "minecraft:sandstone_wall"
	case "brick":
		return "minecraft:brick_wall"
	case "stone_brick":
		return "minecraft:stone_brick_wall"
	case "mossy_stone_brick":
		return "minecraft:mossy_stone_brick_wall"
	case "nether_brick":
		return "minecraft:nether_brick_wall"
	case "end_brick":
		return "minecraft:end_stone_brick_wall"
	case "prismarine":
		return "minecraft:prismarine_wall"
	case "red_sandstone":
		return "minecraft:red_sandstone_wall"
	case "red_nether_brick":
		return "minecraft:red_nether_brick_wall"
	default:
		return "minecraft:cobblestone_wall"
	}
}

func isNonSurvivalBlock(base string) bool {
	switch base {
	case "structure_void", "structure_block", "jigsaw", "barrier", "light_block",
		"command_block", "repeating_command_block", "chain_command_block",
		"bedrock", "end_portal", "end_portal_frame", "portal",
		"mob_spawner", "trial_spawner", "vault",
		"water", "flowing_water", "lava", "flowing_lava",
		"fire", "soul_fire", "bubble_column",
		"deny", "allow", "border_block",
		"end_gateway", "invisible_bedrock", "budding_amethyst", "reinforced_deepslate", "chorus_plant",
		"frosted_ice", "moving_block", "piston_arm_collision", "sticky_piston_arm_collision",
		"netherreactor", "glowingobsidian", "info_update", "info_update2", "reserved6", "chemical_heat", "camera":
		return true
	}
	return strings.HasPrefix(base, "light_block_")
}

func isAirName(base string) bool {
	switch base {
	case "air", "cave_air", "void_air":
		return true
	default:
		return false
	}
}

// IsNonSolidBlock reports whether placing name at a player's position cannot suffocate or collide
// with the player like a full solid block.
func IsNonSolidBlock(name string) bool {
	base := strings.TrimPrefix(normalizeBlockName(name), "minecraft:")
	switch base {
	case "torch", "wall_torch", "soul_torch", "soul_wall_torch",
		"redstone_torch", "unlit_redstone_torch",
		"rail", "golden_rail", "powered_rail", "detector_rail", "activator_rail",
		"redstone_wire", "repeater", "unpowered_repeater", "powered_repeater",
		"comparator", "unpowered_comparator", "powered_comparator",
		"lever", "snow_layer", "ladder", "vine", "web", "cobweb",
		"trip_wire", "tripwire", "tripwire_hook", "string",
		"wheat", "carrots", "potatoes", "beetroot", "nether_wart", "sugar_cane", "reeds",
		"dandelion", "poppy", "blue_orchid", "allium", "azure_bluet", "red_tulip",
		"orange_tulip", "white_tulip", "pink_tulip", "oxeye_daisy", "cornflower",
		"lily_of_the_valley", "wither_rose", "sunflower", "lilac", "rose_bush", "peony",
		"tallgrass", "short_grass", "fern", "deadbush", "seagrass", "flower_pot",
		"standing_sign", "wall_sign", "standing_banner", "wall_banner", "banner":
		return true
	}
	if noCollision()[base] {
		return true
	}
	for _, suf := range []string{"_carpet", "_button", "_pressure_plate", "_sapling", "_sign", "_hanging_sign", "_banner"} {
		if strings.HasSuffix(base, suf) {
			return true
		}
	}
	return false
}

// IsInteractiveBlock reports whether clicking a placed block of this type opens a GUI or toggles
// state instead of placing a block unless the player sneaks.
func IsInteractiveBlock(name string) bool {
	base := strings.TrimPrefix(normalizeBlockName(name), "minecraft:")
	switch base {
	case "chest", "trapped_chest", "ender_chest", "barrel",
		"shulker_box", "undyed_shulker_box",
		"furnace", "lit_furnace", "blast_furnace", "lit_blast_furnace", "smoker", "lit_smoker",
		"crafting_table", "smithing_table", "cartography_table", "fletching_table", "enchanting_table",
		"loom", "stonecutter", "stonecutter_block", "grindstone", "anvil", "chipped_anvil", "damaged_anvil",
		"brewing_stand", "hopper", "dispenser", "dropper", "crafter", "beacon", "lectern",
		"jukebox", "noteblock", "note_block", "bed", "lever",
		"repeater", "unpowered_repeater", "powered_repeater",
		"comparator", "unpowered_comparator", "powered_comparator",
		"daylight_detector", "daylight_detector_inverted",
		"bell", "campfire", "soul_campfire", "respawn_anchor", "lodestone",
		"composter", "cauldron", "flower_pot", "dragon_egg", "cake",
		"wooden_door", "iron_door", "trapdoor", "iron_trapdoor", "fence_gate",
		"standing_sign", "wall_sign":
		return true
	}
	for _, suf := range []string{
		"_chest", "_shulker_box", "_bed", "_door", "_trapdoor", "_fence_gate",
		"_button", "_sign", "_hanging_sign", "_anvil",
	} {
		if strings.HasSuffix(base, suf) {
			return true
		}
	}
	return false
}

// IsReplaceableBlock reports whether name can be overwritten in place by survival block placement.
func IsReplaceableBlock(name string) bool {
	base := strings.TrimPrefix(normalizeBlockName(name), "minecraft:")
	switch base {
	case "air", "cave_air", "void_air",
		"water", "flowing_water", "lava", "flowing_lava",
		"short_grass", "tallgrass", "fern", "deadbush",
		"snow_layer", "vine", "seagrass", "fire", "soul_fire", "structure_void":
		return true
	default:
		return false
	}
}

// ReplaceableHashes returns the set of Bedrock network block ID hashes that survival block placement
// can overwrite in place (air, fluids, grass, ferns, snow layers, fire, vines, structure void).
func ReplaceableHashes() map[uint32]bool {
	m := make(map[uint32]bool, 64)
	for _, name := range []string{
		"minecraft:air", "minecraft:cave_air", "minecraft:void_air",
		"minecraft:short_grass", "minecraft:tallgrass", "minecraft:fern", "minecraft:deadbush",
		"minecraft:seagrass", "minecraft:fire", "minecraft:soul_fire", "minecraft:structure_void",
	} {
		m[HashBlockState(name, nil)] = true
	}
	for _, liq := range []string{"minecraft:water", "minecraft:flowing_water", "minecraft:lava", "minecraft:flowing_lava"} {
		m[HashBlockState(liq, nil)] = true
		for depth := int32(0); depth <= 15; depth++ {
			m[HashBlockState(liq, map[string]any{"liquid_depth": depth})] = true
		}
	}
	m[HashBlockState("minecraft:snow_layer", nil)] = true
	for h := int32(0); h <= 7; h++ {
		m[HashBlockState("minecraft:snow_layer", map[string]any{"height": h})] = true
		m[HashBlockState("minecraft:snow_layer", map[string]any{"height": h, "covered_bit": false})] = true
		m[HashBlockState("minecraft:snow_layer", map[string]any{"height": h, "covered_bit": true})] = true
	}
	m[HashBlockState("minecraft:vine", nil)] = true
	for dir := int32(0); dir <= 15; dir++ {
		m[HashBlockState("minecraft:vine", map[string]any{"vine_direction_bits": dir})] = true
	}
	return m
}

// MaterialSummary summarizes required vs. available survival items for one item type.
type MaterialSummary struct {
	ItemName string `json:"item_name"`
	Needed   int    `json:"needed"`
	Have     int    `json:"have"`
	Missing  int    `json:"missing"`
	Boxed    int    `json:"boxed,omitempty"` // of the missing ones, how many lie in carried shulker boxes
	// StackSize is the vanilla max stack (64, 16 or 1) so the UI can show stacks; 64 when unknown.
	StackSize int `json:"stack_size"`
}

// StackSizeOr64 returns the vanilla stack limit for name, falling back to 64 for unknown items.
func StackSizeOr64(name string) int {
	if n := VanillaStackSize(name); n > 0 {
		return n
	}
	return 64
}

// FormatStackCount formats an item count as stacks+remainder (e.g. "148 (2x64+20)") when >= 64.
func FormatStackCount(n int) string {
	if n < 64 {
		return fmt.Sprintf("%d", n)
	}
	stacks := n / 64
	rem := n % 64
	if rem == 0 {
		return fmt.Sprintf("%d (%dx64)", n, stacks)
	}
	return fmt.Sprintf("%d (%dx64+%d)", n, stacks, rem)
}
