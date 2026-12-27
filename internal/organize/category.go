package organize

import (
	"slices"
	"strings"
)

// CategoryInfo is one plain group a player would label a chest with.
type CategoryInfo struct{ ID, Name string }

var categories = []CategoryInfo{
	{"building", "Building stone"},
	{"wood", "Wood"},
	{"colour", "Glass and colour"},
	{"natural", "Natural blocks"},
	{"ores", "Ores and metals"},
	{"redstone", "Redstone"},
	{"tools", "Tools"},
	{"combat", "Weapons and armour"},
	{"food", "Food"},
	{"farming", "Farming"},
	{"drops", "Mob drops"},
	{"brewing", "Potions and brewing"},
	{"books", "Books and enchanting"},
	{"decoration", "Decoration"},
	{"nether", "Nether"},
	{"end", "End"},
	{"music", "Music and records"},
	{"other", "Other"},
}

// Categories lists the groups in the order they are stored.
func Categories() []CategoryInfo { return slices.Clone(categories) }

func categoryIndex(id string) int {
	return slices.IndexFunc(categories, func(c CategoryInfo) bool { return c.ID == id })
}

// exceptions are the names the word rules below would put in the wrong group.
var exceptions = func() map[string]string {
	m := map[string]string{}
	for id, names := range map[string]string{
		"building":   "bone_block brick brick_block quartz_bricks mud_bricks packed_mud resin_brick obsidian dripstone_block pointed_dripstone smooth_basalt",
		"wood":       "stick chest barrel crafting_table ladder lectern wooden_button wooden_door trapdoor fence_gate wooden_pressure_plate bowl",
		"colour":     "ink_sac glow_ink_sac hardened_clay",
		"natural":    "waterlily pitcher_plant creaking_heart clay clay_ball flint snow snow_layer snowball sponge wet_sponge web sea_lantern glow_lichen dried_ghast sniffer_egg turtle_egg frog_spawn",
		"ores":       "diamond emerald coal charcoal lapis_lazuli amethyst_shard quartz ancient_debris netherite_scrap netherite_ingot netherite_block iron_block gold_block diamond_block emerald_block lapis_block coal_block raw_iron_block raw_gold_block raw_copper_block copper_block nether_star heavy_core",
		"redstone":   "redstone_torch slime honey_block piston sticky_piston observer dispenser dropper hopper lever target tnt trapped_chest tripwire_hook crafter daylight_detector calibrated_sculk_sensor sculk_sensor iron_door iron_trapdoor heavy_weighted_pressure_plate light_weighted_pressure_plate",
		"tools":      "shears fishing_rod flint_and_steel brush spyglass compass recovery_compass lodestone_compass clock lead name_tag saddle carrot_on_a_stick warped_fungus_on_a_stick firework_rocket bucket bundle empty_map filled_map minecart chest_minecart",
		"combat":     "bow crossbow arrow shield trident mace totem_of_undying elytra wolf_armor wind_charge fire_charge firework_star end_crystal turtle_scute armadillo_scute",
		"food":       "apple golden_apple enchanted_golden_apple bread beef porkchop chicken mutton rabbit cod salmon tropical_fish pufferfish cookie cake pumpkin_pie melon_slice sweet_berries glow_berries carrot golden_carrot potato baked_potato poisonous_potato beetroot mushroom_stew rabbit_stew beetroot_soup suspicious_stew honey_bottle dried_kelp milk_bucket",
		"farming":    "wheat hay_block bone_meal sugar_cane cactus cocoa_beans pumpkin carved_pumpkin melon_block brown_mushroom red_mushroom bamboo kelp dried_kelp_block beehive bee_nest honeycomb honeycomb_block composter farmland",
		"drops":      "rotten_flesh bone string spider_eye gunpowder slime_ball leather rabbit_hide feather egg blue_egg brown_egg blaze_rod breeze_rod ender_pearl phantom_membrane prismarine_shard prismarine_crystals nautilus_shell heart_of_the_sea echo_shard shulker_shell",
		"brewing":    "potion splash_potion lingering_potion glass_bottle brewing_stand cauldron dragon_breath blaze_powder nether_wart fermented_spider_eye ghast_tear magma_cream glistering_melon_slice rabbit_foot sugar ominous_bottle",
		"books":      "book enchanted_book writable_book written_book bookshelf chiseled_bookshelf enchanting_table experience_bottle paper anvil chipped_anvil damaged_anvil grindstone",
		"decoration": "lit_pumpkin torch soul_torch lantern soul_lantern iron_chain iron_bars painting frame glow_frame flower_pot decorated_pot armor_stand bell campfire soul_campfire furnace blast_furnace smoker loom cartography_table stonecutter_block fletching_table smithing_table scaffolding ender_chest beacon conduit lodestone banner",
		"nether":     "glowstone glowstone_dust magma respawn_anchor shroomlight crying_obsidian gilded_blackstone weeping_vines twisting_vines netherbrick",
		"end":        "ender_eye dragon_egg end_rod popped_chorus_fruit chorus_fruit chorus_flower chorus_plant",
		"music":      "jukebox noteblock goat_horn disc_fragment_5",
		"other":      "allow deny barrier bedrock border_block jigsaw structure_block structure_void command_block chain_command_block repeating_command_block command_block_minecart trial_spawner mob_spawner vault trial_key ominous_trial_key end_portal_frame reinforced_deepslate budding_amethyst",
	} {
		for _, name := range strings.Fields(names) {
			m[name] = id
		}
	}
	return m
}()

var woodTypes = []string{"oak", "spruce", "birch", "jungle", "acacia", "dark_oak", "mangrove", "cherry", "pale_oak", "bamboo", "crimson", "warped", "poplar"}

// nameRules run in order: the first that has a matching pattern wins. A pattern "_x" matches the end
// of a name, "x_" the start, "*x" any part, and anything else the whole name.
var nameRules = []struct{ id, patterns string }{
	{"other", "_spawn_egg _shulker_box"},
	{"music", "music_disc_"},
	{"combat", "_smithing_template _sword _helmet _chestplate _leggings _boots _spear _horse_armor _nautilus_armor _arrow"},
	{"tools", "_pickaxe _shovel _axe _hoe _bucket _boat _raft _minecart _harness _bundle"},
	{"decoration", "_banner_pattern _pottery_sherd _head _skull _lantern _torch _chain _bars _golem_statue _chest"},
	{"colour", "*glass *wool *carpet *concrete *terracotta _dye _candle candle _cushion _bed bed _banner"},
	{"redstone", "*redstone *rail repeater comparator *lightning_rod _button _pressure_plate *_bulb"},
	{"ores", "_ore _ingot _nugget raw_"},
	{"farming", "_seeds _sapling _propagule pitcher_pod torchflower"},
	{"food", "cooked_"},
	{"natural", "*coral _leaves _leaves_flowered"},
	{"end", "end_ *purpur ender_ dragon_"},
	{"nether", "*nether *soul_ *blackstone *basalt *quartz *_nylium *_fungus *_roots_nether crimson_roots warped_roots warped_wart_block"},
	{"building", "*copper *prismarine"},
}

var naturalWords = "dirt grass sand gravel ice moss mud mycelium podzol flower tulip orchid allium bluet daisy cornflower dandelion poppy rose lilac peony bush fern vine lily leaf azalea dripleaf mushroom froglight sculk amethyst seagrass pickle petals blossom roots shrub eyeblossom wildflowers sunflower"
var buildingWords = "stone cobblestone deepslate granite diorite andesite tuff calcite brick bricks sandstone slab stairs wall cinnabar sulfur resin tiles"

func matches(name, pattern string) bool {
	switch {
	case pattern[0] == '*':
		return strings.Contains(name, pattern[1:])
	case pattern[0] == '_':
		return strings.HasSuffix(name, pattern)
	case pattern[len(pattern)-1] == '_':
		return strings.HasPrefix(name, pattern)
	}
	return name == pattern
}

// isWood says whether name is a log, a plank or something made of them.
func isWood(name string) bool {
	name = strings.TrimPrefix(name, "stripped_")
	for _, w := range woodTypes {
		rest, ok := strings.CutPrefix(name, w+"_")
		if !ok {
			continue
		}
		switch rest {
		case "log", "wood", "planks", "stem", "hyphae", "slab", "stairs", "fence", "fence_gate", "door", "trapdoor",
			"button", "pressure_plate", "sign", "hanging_sign", "shelf", "block", "mosaic", "mosaic_slab", "mosaic_stairs":
			return true
		}
	}
	return false
}

// CategoryOf returns the category id of an item name, "other" when nothing else fits.
func CategoryOf(itemName string) string {
	name := strings.TrimPrefix(strings.ToLower(itemName), "minecraft:")
	if id, ok := exceptions[name]; ok {
		return id
	}
	if isWood(name) {
		return "wood"
	}
	for _, r := range nameRules {
		for _, p := range strings.Fields(r.patterns) {
			if matches(name, p) {
				return r.id
			}
		}
	}
	// Building words first: "mossy_cobblestone" and "mud_brick_slab" are stone work, not plants.
	words := strings.Split(name, "_")
	has := func(list string) bool {
		known := strings.Fields(list)
		return slices.ContainsFunc(words, func(w string) bool { return slices.Contains(known, w) })
	}
	switch {
	case has(buildingWords):
		return "building"
	case has(naturalWords) || strings.HasSuffix(name, "bush"):
		return "natural"
	}
	return "other"
}
