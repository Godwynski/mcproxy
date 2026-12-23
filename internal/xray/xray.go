// Package xray indexes ores, containers, and searched blocks from chunk payloads and emits
// 3D PrimitiveShapes outlines and through-wall labels. It needs block network ID hashes
// (StartGame.UseBlockNetworkIDHashes; BDS default).
package xray

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"image/color"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/helix-bedrock/helix-data/blockstate"
	"github.com/helix-bedrock/helix-data/data"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	// PresetAll highlights all cataloged Overworld and Nether ores.
	PresetAll = "all"
	// PresetOverworld highlights Overworld ores only.
	PresetOverworld = "overworld"
	// PresetNether highlights Nether ores only.
	PresetNether = "nether"
	// PresetCustom uses only SelectedOres to determine which cataloged ores are highlighted.
	PresetCustom = "custom"
)

// PresetInfo describes a starter ore preset for UI menus.
type PresetInfo struct {
	ID    string
	Label string
}

// OreGroup describes one toggleable vanilla ore family in the X-ray catalog.
type OreGroup struct {
	ID        string
	Label     string
	Dimension int32
	Presets   []string
	Hashes    []uint32
}

// Config configures an X-ray Filter.
//
// If Preset is empty and SelectedOres is nil, it defaults to PresetAll.
// If Preset is empty and SelectedOres is non-nil, it behaves like PresetCustom.
// If Preset is PresetAll, PresetOverworld, or PresetNether and SelectedOres is non-empty,
// SelectedOres entries override individual ore groups on top of that preset.
type Config struct {
	Preset       string
	SelectedOres map[string]bool
	SearchBlock  string
}

// Filter selects which ores (or searched block) 3D X-ray outlines highlight.
type Filter struct {
	cfg          Config
	selected     map[string]bool
	searchBlock  string
	searchHashes map[uint32]bool
	searchMeta   TargetMeta
}

var starterPresets = []PresetInfo{
	{ID: PresetAll, Label: "All ores"},
	{ID: PresetOverworld, Label: "Overworld ores"},
	{ID: PresetNether, Label: "Nether ores"},
}

// blockNames maps known network block ID hashes back to their "minecraft:..." name.
// blockStates maps hashed IDs that carry state properties back to their state map.
// Populated strictly during package init so runtime reads are lock-free and goroutine-safe.
var (
	blockNames  = make(map[uint32]string, 512)
	blockStates = make(map[uint32]map[string]any, 256)
)

func regHash(name string, states map[string]any) uint32 {
	h := Hash(name, states)
	blockNames[h] = name
	if len(states) > 0 {
		blockStates[h] = states
	}
	return h
}

var vanillaBlockStates = sync.OnceValue(func() map[uint32]blockstate.State {
	states, err := data.BlockStates()
	if err != nil {
		return nil
	}
	index := make(map[uint32]blockstate.State, len(states))
	add := func(state blockstate.State) {
		if id, err := blockstate.NetworkHash(state); err == nil {
			index[id] = state
		}
	}
	for _, entry := range states {
		add(entry.State)
		if bit := newStateBits[entry.State.Name]; bit != "" {
			for v := range uint8(2) {
				properties := maps.Clone(entry.State.Properties)
				properties[bit] = v
				add(blockstate.State{Name: entry.State.Name, Properties: properties})
			}
		}
	}
	return index
})

// newStateBits are states that 1.26.70 servers send and the bundled catalog lacks: found by placing all
// 1080 placeable blocks on a local server (2026-12-22). Without them the block counts as not loaded.
var newStateBits = map[string]string{
	"minecraft:unpowered_repeater": "locked",
	"minecraft:powered_repeater":   "locked",
	"minecraft:scaffolding":        "bottom",
}

// VanillaBlockStates returns the bundled vanilla Bedrock block-state catalog keyed by
// network block ID hash. Callers must treat the returned map and property maps as read-only.
func VanillaBlockStates() map[uint32]blockstate.State {
	return vanillaBlockStates()
}

// BlockName returns the "minecraft:..." block name for a known network block ID hash.
// Falls back to the full bundled Bedrock vanilla state table (e.g. stateful blocks like
// minecraft:bedrock[infiniburn_bit] or pointed_dripstone) so world lookups never treat
// real vanilla blocks as unloaded/unknown.
func BlockName(id uint32) (string, bool) {
	if name, ok := blockNames[id]; ok {
		return name, true
	}
	if st, ok := vanillaBlockStates()[id]; ok {
		return st.Name, true
	}
	return "", false
}

// BlockState returns the block name and state properties for a known network block ID hash.
func BlockState(id uint32) (string, map[string]any, bool) {
	if name, ok := blockNames[id]; ok {
		return name, blockStates[id], true
	}
	if st, ok := vanillaBlockStates()[id]; ok {
		return st.Name, st.Properties, true
	}
	return "", nil, false
}

var oreCatalog = []OreGroup{
	{
		ID:        "coal",
		Label:     "Coal Ore",
		Dimension: packet.DimensionOverworld,
		Presets:   []string{PresetAll, PresetOverworld},
		Hashes: []uint32{
			regHash("minecraft:coal_ore", nil),
			regHash("minecraft:deepslate_coal_ore", nil),
		},
	},
	{
		ID:        "copper",
		Label:     "Copper Ore",
		Dimension: packet.DimensionOverworld,
		Presets:   []string{PresetAll, PresetOverworld},
		Hashes: []uint32{
			regHash("minecraft:copper_ore", nil),
			regHash("minecraft:deepslate_copper_ore", nil),
			regHash("minecraft:raw_copper_block", nil),
		},
	},
	{
		ID:        "iron",
		Label:     "Iron Ore",
		Dimension: packet.DimensionOverworld,
		Presets:   []string{PresetAll, PresetOverworld},
		Hashes: []uint32{
			regHash("minecraft:iron_ore", nil),
			regHash("minecraft:deepslate_iron_ore", nil),
			regHash("minecraft:raw_iron_block", nil),
		},
	},
	{
		ID:        "gold",
		Label:     "Gold Ore",
		Dimension: packet.DimensionOverworld,
		Presets:   []string{PresetAll, PresetOverworld},
		Hashes: []uint32{
			regHash("minecraft:gold_ore", nil),
			regHash("minecraft:deepslate_gold_ore", nil),
			regHash("minecraft:raw_gold_block", nil),
		},
	},
	{
		ID:        "redstone",
		Label:     "Redstone Ore",
		Dimension: packet.DimensionOverworld,
		Presets:   []string{PresetAll, PresetOverworld},
		Hashes: []uint32{
			regHash("minecraft:redstone_ore", nil),
			regHash("minecraft:lit_redstone_ore", nil),
			regHash("minecraft:deepslate_redstone_ore", nil),
			regHash("minecraft:lit_deepslate_redstone_ore", nil),
		},
	},
	{
		ID:        "lapis",
		Label:     "Lapis Lazuli Ore",
		Dimension: packet.DimensionOverworld,
		Presets:   []string{PresetAll, PresetOverworld},
		Hashes: []uint32{
			regHash("minecraft:lapis_ore", nil),
			regHash("minecraft:deepslate_lapis_ore", nil),
		},
	},
	{
		ID:        "diamond",
		Label:     "Diamond Ore",
		Dimension: packet.DimensionOverworld,
		Presets:   []string{PresetAll, PresetOverworld},
		Hashes: []uint32{
			regHash("minecraft:diamond_ore", nil),
			regHash("minecraft:deepslate_diamond_ore", nil),
		},
	},
	{
		ID:        "emerald",
		Label:     "Emerald Ore",
		Dimension: packet.DimensionOverworld,
		Presets:   []string{PresetAll, PresetOverworld},
		Hashes: []uint32{
			regHash("minecraft:emerald_ore", nil),
			regHash("minecraft:deepslate_emerald_ore", nil),
		},
	},
	{
		ID:        "nether_quartz",
		Label:     "Nether Quartz Ore",
		Dimension: packet.DimensionNether,
		Presets:   []string{PresetAll, PresetNether},
		Hashes: []uint32{
			regHash("minecraft:quartz_ore", nil),
			regHash("minecraft:nether_quartz_ore", nil),
		},
	},
	{
		ID:        "nether_gold",
		Label:     "Nether Gold Ore",
		Dimension: packet.DimensionNether,
		Presets:   []string{PresetAll, PresetNether},
		Hashes: []uint32{
			regHash("minecraft:nether_gold_ore", nil),
		},
	},
	{
		ID:        "ancient_debris",
		Label:     "Ancient Debris",
		Dimension: packet.DimensionNether,
		Presets:   []string{PresetAll, PresetNether},
		Hashes: []uint32{
			regHash("minecraft:ancient_debris", nil),
		},
	},
}

var (
	_             = registerExtraBlockNames()
	defaultFilter = mustNewFilter(Config{Preset: PresetAll})
)

func registerExtraBlockNames() struct{} {
	axes := []string{"x", "y", "z"}
	cardinalDirs := []string{"north", "south", "east", "west"}
	woods := []string{
		"oak", "spruce", "birch", "jungle", "acacia", "dark_oak",
		"mangrove", "cherry", "pale_oak",
	}
	for _, w := range woods {
		for _, name := range []string{"minecraft:" + w + "_log", "minecraft:stripped_" + w + "_log", "minecraft:" + w + "_wood", "minecraft:stripped_" + w + "_wood"} {
			regHash(name, nil)
			for _, a := range axes {
				regHash(name, map[string]any{"pillar_axis": a})
			}
		}
		regHash("minecraft:"+w+"_planks", nil)
		leaves := "minecraft:" + w + "_leaves"
		regHash(leaves, nil)
		for _, p := range []bool{false, true} {
			for _, u := range []bool{false, true} {
				regHash(leaves, map[string]any{"persistent_bit": p, "update_bit": u})
			}
		}
	}
	for _, stem := range []string{"crimson", "warped"} {
		for _, name := range []string{"minecraft:" + stem + "_stem", "minecraft:stripped_" + stem + "_stem", "minecraft:" + stem + "_hyphae", "minecraft:stripped_" + stem + "_hyphae"} {
			regHash(name, nil)
			for _, a := range axes {
				regHash(name, map[string]any{"pillar_axis": a})
			}
		}
		regHash("minecraft:"+stem+"_planks", nil)
	}
	regHash("minecraft:bamboo_planks", nil)
	regHash("minecraft:planks", nil)
	for _, leaves := range []string{"minecraft:azalea_leaves", "minecraft:azalea_leaves_flowered", "minecraft:flowering_azalea_leaves"} {
		regHash(leaves, nil)
		for _, p := range []bool{false, true} {
			for _, u := range []bool{false, true} {
				regHash(leaves, map[string]any{"persistent_bit": p, "update_bit": u})
			}
		}
	}
	colors := []string{
		"white", "orange", "magenta", "light_blue", "yellow", "lime", "pink", "gray",
		"light_gray", "cyan", "purple", "blue", "brown", "green", "red", "black",
	}
	regHash("minecraft:wool", nil)
	for _, c := range colors {
		regHash("minecraft:"+c+"_wool", nil)
	}
	regHash("minecraft:hay_block", nil)
	for _, a := range axes {
		regHash("minecraft:hay_block", map[string]any{"pillar_axis": a, "deprecated": int32(0)})
		regHash("minecraft:hay_block", map[string]any{"pillar_axis": a})
	}
	for _, name := range []string{
		"minecraft:air", "minecraft:cave_air", "minecraft:void_air", "minecraft:glass",
		"minecraft:stone", "minecraft:granite", "minecraft:diorite", "minecraft:andesite",
		"minecraft:tuff", "minecraft:calcite", "minecraft:dripstone_block", "minecraft:smooth_basalt",
		"minecraft:cobblestone", "minecraft:cobbled_deepslate", "minecraft:bedrock",
		"minecraft:dirt", "minecraft:coarse_dirt", "minecraft:dirt_with_roots",
		"minecraft:grass_block", "minecraft:podzol", "minecraft:mycelium",
		"minecraft:mud", "minecraft:packed_mud", "minecraft:clay", "minecraft:moss_block",
		"minecraft:gravel", "minecraft:sand", "minecraft:red_sand",
		"minecraft:sandstone", "minecraft:red_sandstone", "minecraft:terracotta",
		"minecraft:snow", "minecraft:ice", "minecraft:packed_ice", "minecraft:blue_ice",
		"minecraft:netherrack", "minecraft:blackstone", "minecraft:soul_sand", "minecraft:soul_soil",
		"minecraft:crimson_nylium", "minecraft:warped_nylium", "minecraft:end_stone",
		"minecraft:infested_stone", "minecraft:infested_deepslate",
		"minecraft:web", "minecraft:cobweb",
		"minecraft:grass_path", "minecraft:farmland", "minecraft:snow_layer", "minecraft:concrete_powder",
		"minecraft:rooted_dirt", "minecraft:mangrove_roots", "minecraft:muddy_mangrove_roots",
		"minecraft:nether_wart_block", "minecraft:warped_wart_block", "minecraft:sponge", "minecraft:sculk", "minecraft:target",
		"minecraft:stone_bricks", "minecraft:deepslate_bricks", "minecraft:nether_brick", "minecraft:brick_block",
		"minecraft:prismarine", "minecraft:quartz_block", "minecraft:anvil", "minecraft:hopper",
		"minecraft:dispenser", "minecraft:dropper", "minecraft:coal_block", "minecraft:copper_block",
		"minecraft:magma", "minecraft:gilded_blackstone", "minecraft:dragon_egg", "minecraft:conduit",
		"minecraft:sculk_catalyst", "minecraft:sculk_sensor", "minecraft:calibrated_sculk_sensor",
		"minecraft:end_gateway", "minecraft:suspicious_sand", "minecraft:suspicious_gravel",
		"minecraft:beehive", "minecraft:bee_nest", "minecraft:lectern", "minecraft:bell", "minecraft:crafter",
		"minecraft:crafting_table", "minecraft:enchanting_table", "minecraft:beacon", "minecraft:lodestone", "minecraft:bookshelf",
		"minecraft:obsidian", "minecraft:crying_obsidian", "minecraft:end_portal",
		"minecraft:budding_amethyst", "minecraft:amethyst_block",
		"minecraft:diamond_block", "minecraft:emerald_block", "minecraft:gold_block",
		"minecraft:iron_block", "minecraft:netherite_block", "minecraft:lapis_block", "minecraft:redstone_block",
		"minecraft:glowstone", "minecraft:sea_lantern", "minecraft:shroomlight",
		"minecraft:smithing_table", "minecraft:cartography_table",
	} {
		regHash(name, nil)
	}
	for _, b := range []bool{false, true} {
		regHash("minecraft:bedrock", map[string]any{"infiniburn_bit": b})
	}
	for _, a := range axes {
		regHash("minecraft:deepslate", map[string]any{"pillar_axis": a})
		regHash("minecraft:basalt", map[string]any{"pillar_axis": a})
	}
	for _, name := range []string{"minecraft:water", "minecraft:flowing_water"} {
		for depth := int32(0); depth <= 15; depth++ {
			regHash(name, map[string]any{"liquid_depth": depth})
		}
	}
	for _, name := range []string{
		"minecraft:furnace", "minecraft:lit_furnace",
		"minecraft:blast_furnace", "minecraft:lit_blast_furnace",
		"minecraft:smoker", "minecraft:lit_smoker",
	} {
		regHash(name, nil)
		for _, dir := range cardinalDirs {
			regHash(name, map[string]any{"minecraft:cardinal_direction": dir})
		}
		for dir := int32(0); dir <= 5; dir++ {
			regHash(name, map[string]any{"facing_direction": dir})
		}
	}
	for dir := int32(0); dir <= 5; dir++ {
		for _, toggle := range []bool{false, true} {
			regHash("minecraft:hopper", map[string]any{"facing_direction": dir, "toggle_bit": toggle})
		}
		for _, trig := range []bool{false, true} {
			regHash("minecraft:dispenser", map[string]any{"facing_direction": dir, "triggered_bit": trig})
			regHash("minecraft:dropper", map[string]any{"facing_direction": dir, "triggered_bit": trig})
		}
	}
	for _, active := range []bool{false, true} {
		for _, canSummon := range []bool{false, true} {
			regHash("minecraft:sculk_shrieker", map[string]any{"active": active, "can_summon": canSummon})
		}
	}
	for _, crop := range []string{"minecraft:wheat", "minecraft:carrots", "minecraft:potatoes", "minecraft:beetroot"} {
		for g := int32(0); g <= 7; g++ {
			regHash(crop, map[string]any{"growth": g})
		}
	}
	for age := int32(0); age <= 3; age++ {
		regHash("minecraft:nether_wart", map[string]any{"age": age})
	}
	for m := int32(0); m <= 7; m++ {
		regHash("minecraft:farmland", map[string]any{"moisturized_amount": m})
	}
	for dir := int32(0); dir <= 3; dir++ {
		regHash("minecraft:end_portal_frame", map[string]any{"direction": dir, "end_portal_eye_bit": false})
		regHash("minecraft:end_portal_frame", map[string]any{"direction": dir, "end_portal_eye_bit": true})
		regHash("minecraft:decorated_pot", map[string]any{"direction": dir})
	}
	for _, axis := range []string{"unknown", "x", "z"} {
		regHash("minecraft:portal", map[string]any{"portal_axis": axis})
	}
	for charge := int32(0); charge <= 4; charge++ {
		regHash("minecraft:respawn_anchor", map[string]any{"respawn_anchor_charge": charge})
	}
	regHash("minecraft:tnt", map[string]any{"explode_bit": false})
	regHash("minecraft:tnt", map[string]any{"explode_bit": true})
	for _, s0 := range []bool{false, true} {
		for _, s1 := range []bool{false, true} {
			for _, s2 := range []bool{false, true} {
				regHash("minecraft:brewing_stand", map[string]any{
					"brewing_stand_slot_a_bit": s0,
					"brewing_stand_slot_b_bit": s1,
					"brewing_stand_slot_c_bit": s2,
				})
			}
		}
	}
	for _, dir := range []string{"unknown", "west", "east", "north", "south", "top"} {
		regHash("minecraft:torch", map[string]any{"torch_facing_direction": dir})
		regHash("minecraft:soul_torch", map[string]any{"torch_facing_direction": dir})
	}
	for _, hanging := range []bool{false, true} {
		regHash("minecraft:lantern", map[string]any{"hanging": hanging})
		regHash("minecraft:soul_lantern", map[string]any{"hanging": hanging})
	}
	return struct{}{}
}

func mustNewFilter(cfg Config) *Filter {
	f, err := NewFilter(cfg)
	if err != nil {
		panic(err)
	}
	return f
}

// Presets returns a copy of the starter preset metadata list.
func Presets() []PresetInfo {
	return slices.Clone(starterPresets)
}

// Catalog returns a defensive copy of the ore group catalog.
func Catalog() []OreGroup {
	out := make([]OreGroup, len(oreCatalog))
	for i, g := range oreCatalog {
		out[i] = OreGroup{
			ID:        g.ID,
			Label:     g.Label,
			Dimension: g.Dimension,
			Presets:   slices.Clone(g.Presets),
			Hashes:    slices.Clone(g.Hashes),
		}
	}
	return out
}

// DefaultFilter returns a Filter configured with the "all" starter preset.
func DefaultFilter() *Filter {
	return defaultFilter
}

// NewFilter constructs a Filter for cfg. Returns an error if cfg.Preset is unknown.
func NewFilter(cfg Config) (*Filter, error) {
	preset := cfg.Preset
	if preset == "" {
		if cfg.SelectedOres == nil {
			preset = PresetAll
		} else {
			preset = PresetCustom
		}
	}
	switch preset {
	case PresetAll, PresetOverworld, PresetNether, PresetCustom:
	default:
		return nil, fmt.Errorf("xray: unknown preset %q", preset)
	}

	selected := make(map[string]bool, len(oreCatalog))
	for _, g := range oreCatalog {
		if preset != PresetCustom && slices.Contains(g.Presets, preset) {
			selected[g.ID] = true
		} else {
			selected[g.ID] = false
		}
	}
	for id, on := range cfg.SelectedOres {
		if _, known := selected[id]; known {
			selected[id] = on
		}
	}

	searchBlock := normalizeSearchQuery(cfg.SearchBlock)
	var searchHashes map[uint32]bool
	var searchMeta TargetMeta
	if searchBlock != "" {
		searchHashes, searchMeta = buildSearchSpec(searchBlock)
	}

	normCfg := Config{
		Preset:       preset,
		SelectedOres: maps.Clone(cfg.SelectedOres),
		SearchBlock:  searchBlock,
	}
	return &Filter{
		cfg:          normCfg,
		selected:     selected,
		searchBlock:  searchBlock,
		searchHashes: searchHashes,
		searchMeta:   searchMeta,
	}, nil
}

// Config returns a copy of the normalized configuration used to build this filter.
func (f *Filter) Config() Config {
	return Config{
		Preset:       f.cfg.Preset,
		SelectedOres: maps.Clone(f.cfg.SelectedOres),
		SearchBlock:  f.searchBlock,
	}
}

// SearchBlock returns the normalized block search query when in search mode, or "".
func (f *Filter) SearchBlock() string { return f.searchBlock }

// SearchKnown reports whether the searched name is a block of this game version.
func (f *Filter) SearchKnown() bool { return len(f.searchHashes) > 0 }

// MatchesSearch reports whether block runtime ID hash id matches this filter's search block.
func (f *Filter) MatchesSearch(id uint32) bool { return f.searchHashes[id] }

func normalizeSearchQuery(q string) string {
	q = strings.ToLower(strings.TrimSpace(q))
	return strings.TrimPrefix(q, "minecraft:")
}

// IsLavaName reports whether a block name refers to still or flowing lava.
func IsLavaName(name string) bool {
	short := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "minecraft:")
	return short == "lava" || short == "flowing_lava"
}

// IsLavaID reports whether a block runtime ID hash corresponds to still or flowing lava.
func IsLavaID(id uint32) bool {
	return lavaHashes[id]
}

// LavaHashes returns a copy of all registered lava and flowing_lava block runtime ID hashes.
func LavaHashes() map[uint32]bool {
	return maps.Clone(lavaHashes)
}

var lavaHashes = func() map[uint32]bool {
	m := make(map[uint32]bool, 34)
	for _, name := range []string{"minecraft:lava", "minecraft:flowing_lava"} {
		m[regHash(name, nil)] = true
		for depth := int32(0); depth <= 15; depth++ {
			m[regHash(name, map[string]any{"liquid_depth": depth})] = true
		}
	}
	return m
}()

// ResolveBlockHashes resolves a user block query or family alias (e.g. "lava", "chest", "shulker",
// "spawner", "debris", "diamond_ore", "obsidian") to all known network block ID hashes. A name that
// is no block of this game version gives an empty set.
func ResolveBlockHashes(query string) map[uint32]bool {
	q := normalizeSearchQuery(query)
	if q == "" {
		return nil
	}
	q = strings.ReplaceAll(q, " ", "_")
	hashes := make(map[uint32]bool)
	wantNames := map[string]bool{"minecraft:" + q: true}

	switch q {
	case "lava", "flowing_lava":
		maps.Copy(hashes, lavaHashes)
		return hashes
	case "water", "flowing_water":
		wantNames["minecraft:water"] = true
		wantNames["minecraft:flowing_water"] = true
	case "spawner", "spawners":
		wantNames["minecraft:mob_spawner"] = true
		wantNames["minecraft:trial_spawner"] = true
		wantNames["minecraft:vault"] = true
	case "chest", "chests":
		wantNames["minecraft:chest"] = true
		wantNames["minecraft:trapped_chest"] = true
		wantNames["minecraft:copper_chest"] = true
		wantNames["minecraft:exposed_copper_chest"] = true
		wantNames["minecraft:weathered_copper_chest"] = true
		wantNames["minecraft:oxidized_copper_chest"] = true
		wantNames["minecraft:waxed_copper_chest"] = true
		wantNames["minecraft:waxed_exposed_copper_chest"] = true
		wantNames["minecraft:waxed_weathered_copper_chest"] = true
		wantNames["minecraft:waxed_oxidized_copper_chest"] = true
	case "storage":
		for h, k := range blockHashToTarget {
			if k == TargetChest || k == TargetEnderChest {
				hashes[h] = true
			}
		}
		wantNames["minecraft:hopper"] = true
	case "shulker", "shulkers", "shulker_box":
		for h, name := range blockNames {
			if name == "minecraft:shulker_box" || name == "minecraft:undyed_shulker_box" || strings.HasSuffix(name, "_shulker_box") {
				hashes[h] = true
			}
		}
	case "furnace", "furnaces":
		wantNames["minecraft:furnace"] = true
		wantNames["minecraft:lit_furnace"] = true
		wantNames["minecraft:blast_furnace"] = true
		wantNames["minecraft:lit_blast_furnace"] = true
		wantNames["minecraft:smoker"] = true
		wantNames["minecraft:lit_smoker"] = true
	case "portal", "nether_portal":
		wantNames["minecraft:portal"] = true
		wantNames["minecraft:end_portal"] = true
		wantNames["minecraft:end_portal_frame"] = true
		wantNames["minecraft:end_gateway"] = true
	case "debris":
		q = "ancient_debris"
		wantNames["minecraft:ancient_debris"] = true
	case "amethyst":
		wantNames["minecraft:budding_amethyst"] = true
		wantNames["minecraft:amethyst_block"] = true
	case "ores":
		for _, g := range oreCatalog {
			for _, h := range g.Hashes {
				hashes[h] = true
			}
		}
	}

	if strings.HasSuffix(q, "_ore") && !strings.HasPrefix(q, "deepslate_") && !strings.HasPrefix(q, "nether_") {
		wantNames["minecraft:deepslate_"+q] = true
		wantNames["minecraft:lit_"+q] = true
		wantNames["minecraft:lit_deepslate_"+q] = true
	}
	for _, g := range oreCatalog {
		if g.ID == q {
			for _, h := range g.Hashes {
				hashes[h] = true
			}
		}
	}
	for h, name := range blockNames {
		if wantNames[name] {
			hashes[h] = true
		}
	}
	for h, st := range vanillaBlockStates() {
		if wantNames[st.Name] {
			hashes[h] = true
		}
	}
	return hashes
}

func buildSearchSpec(q string) (map[uint32]bool, TargetMeta) {
	hashes := ResolveBlockHashes(q)
	meta := TargetMeta{
		Kind:     TargetSearch,
		Label:    q,
		Color:    color.RGBA{R: 255, G: 255, B: 85, A: 255},
		Priority: 1,
	}
	if q == "lava" || q == "flowing_lava" {
		meta.Color = color.RGBA{R: 255, G: 70, B: 15, A: 255}
		meta.Label = "Lava"
		return hashes, meta
	}
	for h := range hashes {
		if k := ClassifyBlock(h); k != TargetNone {
			if m, ok := TargetMetaFor(k); ok {
				meta.Color = m.Color
				meta.Label = m.Label
				break
			}
		}
	}
	return hashes, meta
}

// SelectedOres returns a copy of the effective ore selection map keyed by OreGroup.ID.
func (f *Filter) SelectedOres() map[string]bool {
	return maps.Clone(f.selected)
}

// Hash returns the Bedrock FNV-1a 32 network block ID hash of {name, states} with sorted
// state keys. Supports string, bool, and integer/byte NBT state types.
func Hash(name string, states map[string]any) uint32 {
	var b []byte
	str := func(s string) {
		b = binary.LittleEndian.AppendUint16(b, uint16(len(s)))
		b = append(b, s...)
	}
	b = append(b, 10, 0, 0) // root compound, empty name
	b = append(b, 8)
	str("name")
	str(name)
	b = append(b, 10)
	str("states")
	keys := make([]string, 0, len(states))
	for k := range states {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch v := states[k].(type) {
		case string:
			b = append(b, 8)
			str(k)
			str(v)
		case bool:
			b = append(b, 1)
			str(k)
			if v {
				b = append(b, 1)
			} else {
				b = append(b, 0)
			}
		case uint8:
			b = append(b, 1)
			str(k)
			if v != 0 {
				b = append(b, 1)
			} else {
				b = append(b, 0)
			}
		case int8:
			b = append(b, 1)
			str(k)
			if v != 0 {
				b = append(b, 1)
			} else {
				b = append(b, 0)
			}
		case int32:
			b = append(b, 3)
			str(k)
			b = binary.LittleEndian.AppendUint32(b, uint32(v))
		case int16:
			b = append(b, 3)
			str(k)
			b = binary.LittleEndian.AppendUint32(b, uint32(int32(v)))
		case int64:
			b = append(b, 3)
			str(k)
			b = binary.LittleEndian.AppendUint32(b, uint32(int32(v)))
		case int:
			b = append(b, 3)
			str(k)
			b = binary.LittleEndian.AppendUint32(b, uint32(int32(v)))
		case uint16:
			b = append(b, 3)
			str(k)
			b = binary.LittleEndian.AppendUint32(b, uint32(int32(v)))
		case uint32:
			b = append(b, 3)
			str(k)
			b = binary.LittleEndian.AppendUint32(b, v)
		}
	}
	b = append(b, 0, 0) // end states, end root
	h := fnv.New32a()
	h.Write(b)
	return h.Sum32()
}
