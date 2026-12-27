package mcstructure

import (
	"strconv"
	"strings"
)

// Java Edition block states to Bedrock ones. The state names and values were checked against the
// bundled Bedrock version and the placement measurements in facing_test.go; no other project's
// mapping tables are copied. Connections between fences, panes and walls are left to the game.

var (
	// Java facing to the Bedrock face number (facing_direction).
	javaFace = map[string]int{"down": 0, "up": 1, "north": 2, "south": 3, "west": 4, "east": 5}
	// Java facing to the old 0..3 "direction" number.
	javaDirection = map[string]int{"south": 0, "west": 1, "north": 2, "east": 3}
	// Java facing to weirdo_direction (stairs) and the trapdoor direction.
	javaWeirdo   = map[string]int{"east": 0, "west": 1, "south": 2, "north": 3}
	javaOpposite = map[string]string{"north": "south", "south": "north", "east": "west", "west": "east", "up": "down", "down": "up"}
	javaRight    = map[string]string{"north": "east", "east": "south", "south": "west", "west": "north"}
	javaRail     = map[string]int{"north_south": 0, "east_west": 1, "ascending_east": 2, "ascending_west": 3,
		"ascending_north": 4, "ascending_south": 5, "south_east": 6, "south_west": 7, "north_west": 8, "north_east": 9}
)

// javaRenames are Java names that javaNames does not cover.
var javaRenames = map[string]string{
	"grass": "short_grass", "frogspawn": "frog_spawn", "spawner": "mob_spawner", "shulker_box": "undyed_shulker_box",
	"nether_portal": "portal", "cave_vines_plant": "cave_vines", "big_dripleaf_stem": "big_dripleaf",
	"attached_melon_stem": "melon_stem", "attached_pumpkin_stem": "pumpkin_stem", "piston_head": "piston_arm_collision",
	"tall_seagrass": "seagrass", "snow_block": "snow",
	// Bedrock's stone_stairs are cobblestone stairs.
	"stone_stairs": "normal_stone_stairs", "end_stone_brick_stairs": "end_brick_stairs",
}

// javaBlock translates one Java block state. It returns the Bedrock name and states, and whether
// the block stands in water. A block this version does not know keeps its name.
func javaBlock(name string, props map[string]string) (string, map[string]any, bool) {
	name = normalizeBlockName(name)
	base, vanilla := strings.CutPrefix(name, "minecraft:")
	if !vanilla {
		return name, nil, false
	}
	wet := props["waterlogged"] == "true"
	s := map[string]any{}
	flag := func(key string) bool { return props[key] == "true" }
	num := func(key string) int {
		n, _ := strconv.Atoi(props[key])
		return max(0, min(n, 25))
	}
	facing := props["facing"]
	set := func(key string, table map[string]int, value string) {
		if v, ok := table[value]; ok {
			s[key] = int32(v)
		}
	}
	upper := props["half"] == "upper"
	bed := strings.HasSuffix(base, "_bed") && base != "straw_bed" || base == "bed"

	// What holds for any block with the property, before the block's own rules.
	if a := props["axis"]; a != "" {
		s["pillar_axis"] = a
	}
	if facing != "" {
		s["minecraft:cardinal_direction"] = facing
		s["minecraft:block_face"] = facing
		s["minecraft:facing_direction"] = facing
		set("facing_direction", javaFace, facing)
		set("direction", javaDirection, facing)
	}
	if _, ok := props["rotation"]; ok {
		s["ground_sign_direction"] = int32(num("rotation"))
	}
	if _, ok := props["half"]; ok {
		s["upper_block_bit"] = upper
	}
	if _, ok := props["open"]; ok {
		s["open_bit"] = flag("open")
	}
	if _, ok := props["lit"]; ok {
		s["lit"] = flag("lit")
	}
	if _, ok := props["age"]; ok {
		s["age"], s["growth"] = int32(num("age")), int32(num("age"))
		s["age_bit"] = num("age") > 0
	}
	if _, ok := props["hanging"]; ok {
		s["hanging"] = flag("hanging")
	}
	if _, ok := props["powered"]; ok {
		s["powered_bit"] = flag("powered")
	}
	if _, ok := props["triggered"]; ok {
		s["triggered_bit"] = flag("triggered")
	}
	if _, ok := props["level"]; ok {
		s["composter_fill_level"] = int32(num("level"))
	}

	if _, ok := props["power"]; ok {
		s["redstone_signal"] = int32(num("power"))
	}
	if eggs := num("eggs"); eggs > 0 {
		s["turtle_egg_count"] = []string{"one_egg", "two_egg", "three_egg", "four_egg"}[min(eggs, 4)-1]
	}
	if t := props["thickness"]; t != "" {
		if t == "tip_merge" {
			t = "merge"
		}
		s["dripstone_thickness"], s["hanging"] = t, props["vertical_direction"] == "down"
	}

	switch {
	case base == "water" || base == "lava":
		s = map[string]any{"liquid_depth": int32(num("level"))}
		if num("level") != 0 {
			base = "flowing_" + base
		}
		wet = false
	case base == "snow": // Java's snow is the layer, snow_block the full block
		base, s = "snow_layer", map[string]any{"height": int32(max(num("layers"), 1) - 1)}
	case strings.HasSuffix(base, "_slab"):
		half := props["type"]
		if half == "double" {
			base = doubleSlab(base)
			half = "bottom"
		}
		if half == "top" || half == "bottom" {
			s["minecraft:vertical_half"] = half
		}
	case strings.HasSuffix(base, "_stairs"):
		set("weirdo_direction", javaWeirdo, facing)
		s["upside_down_bit"] = props["half"] == "top"
		delete(s, "upper_block_bit")
		if shape := props["shape"]; shape != "" {
			if shape == "straight" {
				shape = "none"
			}
			s["minecraft:corner"] = shape
		}
	case strings.HasSuffix(base, "trapdoor"):
		set("direction", javaWeirdo, facing)
		s["upside_down_bit"] = props["half"] == "top"
		delete(s, "upper_block_bit")
	case strings.HasSuffix(base, "_door"):
		if to, ok := javaRight[facing]; ok {
			s["minecraft:cardinal_direction"] = to
		}
		s["door_hinge_bit"] = props["hinge"] == "right"
		delete(s, "direction") // the old numbers would overrule the line above
		delete(s, "facing_direction")
	case strings.HasSuffix(base, "_fence_gate") || strings.HasSuffix(base, "anvil"):
		s["minecraft:cardinal_direction"] = javaOpposite[facing]
		s["in_wall_bit"] = flag("in_wall")
		delete(s, "direction") // the old numbers would overrule the line above
		delete(s, "facing_direction")
	case bed:
		if base != "bed" {
			base = "bed" // Bedrock keeps the colour outside the block state
		}
		s["head_piece_bit"] = props["part"] == "head"
		s["occupied_bit"] = false
	case strings.HasSuffix(base, "_wall_hanging_sign"):
		s["hanging"] = false
		base = strings.TrimSuffix(base, "_wall_hanging_sign") + "_hanging_sign"
	case strings.HasSuffix(base, "_hanging_sign"):
		s["hanging"], s["attached_bit"] = true, flag("attached")
	case strings.HasSuffix(base, "_banner"):
		// Bedrock has one standing and one wall banner; the colour is not part of the block.
		if strings.HasSuffix(base, "_wall_banner") {
			base = "wall_banner"
		} else {
			base = "standing_banner"
		}
	case strings.HasSuffix(base, "_wall_sign"):
	case strings.HasSuffix(base, "_sign"):
		base = strings.TrimSuffix(base, "_sign") + "_standing_sign"
		switch base {
		case "oak_standing_sign":
			base = "standing_sign"
		case "dark_oak_standing_sign":
			base = "darkoak_standing_sign"
		}
	case strings.HasSuffix(base, "torch"):
		to := "top"
		if rest, ok := strings.CutSuffix(base, "wall_torch"); ok {
			base, to = rest+"torch", javaOpposite[facing]
		}
		s = map[string]any{"torch_facing_direction": to}
		if base == "redstone_torch" && props["lit"] == "false" {
			base = "unlit_redstone_torch"
		}
	case strings.HasSuffix(base, "_button"):
		face := 1
		switch props["face"] {
		case "ceiling":
			face = 0
		case "wall":
			face = javaFace[facing]
		}
		s = map[string]any{"facing_direction": int32(face), "button_pressed_bit": flag("powered")}
	case base == "lever":
		along := "north_south"
		if facing == "east" || facing == "west" {
			along = "east_west"
		}
		dir := facing
		switch props["face"] {
		case "floor":
			dir = "up_" + along
		case "ceiling":
			dir = "down_" + along
		}
		s = map[string]any{"lever_direction": dir, "open_bit": flag("powered")}
	case base == "rail" || strings.HasSuffix(base, "_rail"):
		set("rail_direction", javaRail, props["shape"])
		s["rail_data_bit"] = flag("powered")
	case base == "repeater" || base == "comparator":
		prefix := "unpowered_"
		if flag("powered") {
			prefix = "powered_"
		}
		if base == "repeater" {
			s["repeater_delay"] = int32(max(num("delay"), 1) - 1)
		} else {
			s["output_subtract_bit"], s["output_lit_bit"] = props["mode"] == "subtract", flag("powered")
		}
		base = prefix + base
	case base == "piston" || base == "sticky_piston" || base == "end_rod":
		// Sideways, Bedrock numbers these the other way round.
		if f := javaFace[facing]; f >= 2 {
			s["facing_direction"] = int32(f ^ 1)
		}
	case base == "hopper":
		s["toggle_bit"] = props["enabled"] == "false"
	case base == "observer":
		s["powered_bit"] = flag("powered")
	case base == "barrel":
		s["open_bit"] = flag("open")
	case base == "farmland":
		s["moisturized_amount"] = int32(num("moisture"))
	case base == "candle" || strings.HasSuffix(base, "_candle"):
		s["candles"] = int32(max(num("candles"), 1) - 1)
	case base == "sea_pickle":
		s["cluster_count"], s["dead_bit"] = int32(max(num("pickles"), 1)-1), !wet
	case base == "cake":
		s["bite_counter"] = int32(num("bites"))
	case base == "lantern" || strings.HasSuffix(base, "_lantern"):
		s["hanging"] = flag("hanging")
	case strings.HasSuffix(base, "campfire"):
		s["extinguished"] = props["lit"] == "false"
	case base == "furnace" || base == "blast_furnace" || base == "smoker" || base == "redstone_lamp" || strings.HasSuffix(base, "redstone_ore"):
		if flag("lit") {
			base = "lit_" + base
		}
	case strings.HasSuffix(base, "_wall") && !strings.HasSuffix(base, "_coral_wall"):
		s = map[string]any{"wall_post_bit": props["up"] != "false"}
	case strings.HasSuffix(base, "_coral_wall_fan"):
		if d, ok := map[string]int{"west": 0, "east": 1, "north": 2, "south": 3}[facing]; ok {
			s = map[string]any{"coral_direction": int32(d)}
		}
	case strings.HasSuffix(base, "_wall_skull") || strings.HasSuffix(base, "_wall_head"):
		base = strings.Replace(base, "_wall_", "_", 1)
		s = map[string]any{"facing_direction": int32(javaFace[facing])}
	case strings.HasSuffix(base, "_skull") || strings.HasSuffix(base, "_head") && base != "piston_head":
		s = map[string]any{"facing_direction": int32(1)}
	case base == "vine":
		s = map[string]any{"vine_direction_bits": javaSides(flag, "south", "west", "north", "east")}
	case base == "glow_lichen" || base == "sculk_vein" || base == "resin_clump":
		s = map[string]any{"multi_face_direction_bits": javaSides(flag, "down", "up", "south", "west", "north", "east")}
	case base == "cauldron" || strings.HasSuffix(base, "_cauldron"):
		liquid, level := "water", 0
		switch base {
		case "water_cauldron":
			level = 2 * max(num("level"), 1)
		case "lava_cauldron":
			liquid, level = "lava", 6
		case "powder_snow_cauldron":
			liquid, level = "powder_snow", 2*max(num("level"), 1)
		}
		base, s = "cauldron", map[string]any{"cauldron_liquid": liquid, "fill_level": int32(min(level, 6))}
	case base == "light":
		base = "light_block_" + strconv.Itoa(min(num("level"), 15))
	case strings.HasPrefix(base, "potted_"):
		base, s = "flower_pot", map[string]any{} // the plant is not part of the Bedrock block
	}
	if to := javaRenames[base]; to != "" {
		base = to
	}
	if base == "note_block" {
		base = "noteblock"
	}
	name = "minecraft:" + base
	// javaNames' left side is Java only; a name this version has stays.
	if _, known := vanillaByName()[name]; !known && javaNames[name] != "" {
		name = javaNames[name]
	}
	if _, known := vanillaByName()[name]; !known {
		return name, nil, wet
	}
	name, s = UpgradeBlockState(name, s)
	return name, s, wet
}

// doubleSlab is the block two stacked slabs of one kind make.
func doubleSlab(base string) string {
	if strings.HasSuffix(base, "cut_copper_slab") {
		return strings.TrimSuffix(base, "cut_copper_slab") + "double_cut_copper_slab"
	}
	if base == "stone_slab" {
		return "normal_stone_double_slab"
	}
	return strings.TrimSuffix(base, "_slab") + "_double_slab"
}

// javaSides sets bit i for the i-th face that is on.
func javaSides(on func(string) bool, faces ...string) int32 {
	var bits int32
	for i, face := range faces {
		if on(face) {
			bits |= 1 << i
		}
	}
	return bits
}
