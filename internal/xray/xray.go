// Package xray hides common filler blocks and unselected ores client-side by rewriting chunk palettes.
//
// Hidden blocks become glass: see-through, but still solid (so the client doesn't
// fall through the floor and fight the server) and transparent to skylight, so ores are lit.
// It needs block network ID hashes (StartGame.UseBlockNetworkIDHashes; BDS default).
package xray

import (
	"bytes"
	"encoding/binary"
	"errors"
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
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	// PresetAll leaves all cataloged Overworld and Nether ores visible.
	PresetAll = "all"
	// PresetOverworld leaves Overworld ores visible and hides Nether ores as glass.
	PresetOverworld = "overworld"
	// PresetNether leaves Nether ores visible and hides Overworld ores as glass.
	PresetNether = "nether"
	// PresetCustom uses only SelectedOres to determine which cataloged ores remain visible.
	PresetCustom = "custom"

	// MiningLimitationNote documents the client-side glass replacement caveat for UI controls.
	MiningLimitationNote = "Hidden blocks render as glass client-side; server-side collision and mining speed still match the real block."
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
//
// When ThroughWalls is true, the filter runs in allowlist mode: every block except
// air, glass, selected ores, chests/containers/spawners/portals/key utility blocks,
// and liquids is replaced with glass so ores and chests are visible through walls.
// When ThroughWalls is false, only terrain filler blocks and unselected cataloged ores
// are replaced with glass.
type Config struct {
	Preset       string
	SelectedOres map[string]bool
	ThroughWalls bool
	SearchBlock  string
}

// Filter rewrites block network IDs and sub-chunk palettes according to a Config.
type Filter struct {
	cfg          Config
	selected     map[string]bool
	throughWalls bool
	hide         map[uint32]bool
	keep         map[uint32]bool
	searchBlock  string
	searchHashes map[uint32]bool
	searchMeta   TargetMeta
}

type blockState struct {
	name   string
	states map[string]any
}

// fillerBlocks lists common terrain filler block states that map to glass in terrain-only mode.
var fillerBlocks = []blockState{
	{"minecraft:stone", nil}, {"minecraft:granite", nil}, {"minecraft:diorite", nil}, {"minecraft:andesite", nil},
	{"minecraft:tuff", nil}, {"minecraft:calcite", nil}, {"minecraft:dripstone_block", nil}, {"minecraft:smooth_basalt", nil},
	{"minecraft:cobblestone", nil}, {"minecraft:cobbled_deepslate", nil},
	{"minecraft:bedrock", nil},
	{"minecraft:bedrock", map[string]any{"infiniburn_bit": false}},
	{"minecraft:bedrock", map[string]any{"infiniburn_bit": true}},
	{"minecraft:dirt", nil}, {"minecraft:coarse_dirt", nil}, {"minecraft:dirt_with_roots", nil},
	{"minecraft:grass_block", nil}, {"minecraft:podzol", nil}, {"minecraft:mycelium", nil},
	{"minecraft:mud", nil}, {"minecraft:packed_mud", nil}, {"minecraft:clay", nil}, {"minecraft:moss_block", nil},
	{"minecraft:gravel", nil}, {"minecraft:sand", nil}, {"minecraft:red_sand", nil},
	{"minecraft:sandstone", nil}, {"minecraft:red_sandstone", nil}, {"minecraft:terracotta", nil},
	{"minecraft:snow", nil}, {"minecraft:ice", nil}, {"minecraft:packed_ice", nil}, {"minecraft:blue_ice", nil},
	{"minecraft:netherrack", nil}, {"minecraft:blackstone", nil}, {"minecraft:soul_sand", nil}, {"minecraft:soul_soil", nil},
	{"minecraft:crimson_nylium", nil}, {"minecraft:warped_nylium", nil}, {"minecraft:end_stone", nil},
	{"minecraft:infested_stone", nil}, {"minecraft:infested_deepslate", nil},
	{"minecraft:deepslate", map[string]any{"pillar_axis": "x"}},
	{"minecraft:deepslate", map[string]any{"pillar_axis": "y"}},
	{"minecraft:deepslate", map[string]any{"pillar_axis": "z"}},
	{"minecraft:basalt", map[string]any{"pillar_axis": "x"}},
	{"minecraft:basalt", map[string]any{"pillar_axis": "y"}},
	{"minecraft:basalt", map[string]any{"pillar_axis": "z"}},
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
	for _, entry := range states {
		if id, err := blockstate.NetworkHash(entry.State); err == nil {
			index[id] = entry.State
		}
	}
	return index
})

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
	glass      = regHash("minecraft:glass", nil)
	fillerHide = func() map[uint32]bool {
		m := make(map[uint32]bool, len(fillerBlocks))
		for _, b := range fillerBlocks {
			m[regHash(b.name, b.states)] = true
		}
		return m
	}()
	baseThroughWallsKeep = buildBaseThroughWallsKeep()
	_                    = registerExtraBlockNames()
	defaultFilter        = mustNewFilter(Config{Preset: PresetAll})
)

func registerExtraBlockNames() struct{} {
	axes := []string{"x", "y", "z"}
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
	} {
		regHash(name, nil)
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
	return struct{}{}
}

func buildBaseThroughWallsKeep() map[uint32]bool {
	m := make(map[uint32]bool, 512)
	add := func(name string, states map[string]any) {
		m[regHash(name, states)] = true
	}

	// Air and glass itself must always pass through untouched.
	for _, name := range []string{
		"minecraft:air", "minecraft:cave_air", "minecraft:void_air", "minecraft:glass",
	} {
		add(name, nil)
	}

	// Liquids (all depths 0..15) so lava/water hazards stay visible.
	for _, name := range []string{
		"minecraft:water", "minecraft:flowing_water",
		"minecraft:lava", "minecraft:flowing_lava",
	} {
		for depth := int32(0); depth <= 15; depth++ {
			add(name, map[string]any{"liquid_depth": depth})
		}
	}

	// Chests, furnaces, and cardinal-facing containers (Bedrock 1.20.40–1.26.x + legacy facing).
	cardinalDirs := []string{"north", "south", "east", "west"}
	cardinalBlocks := []string{
		"minecraft:chest", "minecraft:trapped_chest", "minecraft:ender_chest",
		"minecraft:copper_chest", "minecraft:exposed_copper_chest", "minecraft:weathered_copper_chest", "minecraft:oxidized_copper_chest",
		"minecraft:waxed_copper_chest", "minecraft:waxed_exposed_copper_chest", "minecraft:waxed_weathered_copper_chest", "minecraft:waxed_oxidized_copper_chest",
		"minecraft:furnace", "minecraft:lit_furnace",
		"minecraft:blast_furnace", "minecraft:lit_blast_furnace",
		"minecraft:smoker", "minecraft:lit_smoker",
	}
	for _, name := range cardinalBlocks {
		add(name, nil)
		for _, dir := range cardinalDirs {
			add(name, map[string]any{"minecraft:cardinal_direction": dir})
		}
		for dir := int32(0); dir <= 5; dir++ {
			add(name, map[string]any{"facing_direction": dir})
		}
	}

	// Barrels (facing_direction 0..5 x open_bit bool).
	for dir := int32(0); dir <= 5; dir++ {
		add("minecraft:barrel", map[string]any{"facing_direction": dir, "open_bit": false})
		add("minecraft:barrel", map[string]any{"facing_direction": dir, "open_bit": true})
	}

	// Shulker boxes (undyed, legacy, and all 16 colors).
	shulkerColors := []string{
		"white", "orange", "magenta", "light_blue", "yellow", "lime", "pink", "gray",
		"light_gray", "cyan", "purple", "blue", "brown", "green", "red", "black",
	}
	add("minecraft:undyed_shulker_box", nil)
	add("minecraft:shulker_box", nil)
	for _, c := range shulkerColors {
		add("minecraft:"+c+"_shulker_box", nil)
	}

	// Spawners, vaults, portals, and valuable utility / dungeon blocks.
	for _, name := range []string{
		"minecraft:mob_spawner", "minecraft:crafting_table", "minecraft:enchanting_table",
		"minecraft:beacon", "minecraft:lodestone", "minecraft:bookshelf",
		"minecraft:obsidian", "minecraft:crying_obsidian",
		"minecraft:end_portal", "minecraft:budding_amethyst", "minecraft:amethyst_block",
		"minecraft:diamond_block", "minecraft:emerald_block", "minecraft:gold_block",
		"minecraft:iron_block", "minecraft:netherite_block", "minecraft:lapis_block", "minecraft:redstone_block",
		"minecraft:glowstone", "minecraft:sea_lantern", "minecraft:shroomlight",
		"minecraft:smithing_table", "minecraft:cartography_table",
	} {
		add(name, nil)
	}
	for state := int32(0); state <= 5; state++ {
		add("minecraft:trial_spawner", map[string]any{"trial_spawner_state": state, "ominous": false})
		add("minecraft:trial_spawner", map[string]any{"trial_spawner_state": state, "ominous": true})
	}
	for _, dir := range cardinalDirs {
		for _, vs := range []string{"inactive", "active", "unlocking", "ejecting"} {
			add("minecraft:vault", map[string]any{"minecraft:cardinal_direction": dir, "vault_state": vs, "ominous": false})
			add("minecraft:vault", map[string]any{"minecraft:cardinal_direction": dir, "vault_state": vs, "ominous": true})
		}
	}
	for dir := int32(0); dir <= 3; dir++ {
		add("minecraft:end_portal_frame", map[string]any{"direction": dir, "end_portal_eye_bit": false})
		add("minecraft:end_portal_frame", map[string]any{"direction": dir, "end_portal_eye_bit": true})
		add("minecraft:decorated_pot", map[string]any{"direction": dir})
	}
	for _, axis := range []string{"unknown", "x", "z"} {
		add("minecraft:portal", map[string]any{"portal_axis": axis})
	}
	for charge := int32(0); charge <= 4; charge++ {
		add("minecraft:respawn_anchor", map[string]any{"respawn_anchor_charge": charge})
	}
	add("minecraft:tnt", map[string]any{"explode_bit": false})
	add("minecraft:tnt", map[string]any{"explode_bit": true})
	for _, s0 := range []bool{false, true} {
		for _, s1 := range []bool{false, true} {
			for _, s2 := range []bool{false, true} {
				add("minecraft:brewing_stand", map[string]any{
					"brewing_stand_slot_a_bit": s0,
					"brewing_stand_slot_b_bit": s1,
					"brewing_stand_slot_c_bit": s2,
				})
			}
		}
	}
	for _, dir := range []string{"unknown", "west", "east", "north", "south", "top"} {
		add("minecraft:torch", map[string]any{"torch_facing_direction": dir})
		add("minecraft:soul_torch", map[string]any{"torch_facing_direction": dir})
	}
	for _, hanging := range []bool{false, true} {
		add("minecraft:lantern", map[string]any{"hanging": hanging})
		add("minecraft:soul_lantern", map[string]any{"hanging": hanging})
	}
	return m
}

func mustNewFilter(cfg Config) *Filter {
	f, err := NewFilter(cfg)
	if err != nil {
		panic(err)
	}
	return f
}

// GlassID returns the network block ID hash of minecraft:glass.
func GlassID() uint32 { return glass }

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

	var hide map[uint32]bool
	var keep map[uint32]bool
	if cfg.ThroughWalls {
		keep = make(map[uint32]bool, len(baseThroughWallsKeep)+len(oreCatalog)*4)
		maps.Copy(keep, baseThroughWallsKeep)
		for _, g := range oreCatalog {
			if selected[g.ID] {
				for _, h := range g.Hashes {
					keep[h] = true
				}
			}
		}
	} else {
		hide = make(map[uint32]bool, len(fillerHide)+len(oreCatalog)*3)
		maps.Copy(hide, fillerHide)
		for _, g := range oreCatalog {
			if !selected[g.ID] {
				for _, h := range g.Hashes {
					hide[h] = true
				}
			}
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
		ThroughWalls: cfg.ThroughWalls,
		SearchBlock:  searchBlock,
	}
	return &Filter{
		cfg:          normCfg,
		selected:     selected,
		throughWalls: cfg.ThroughWalls,
		hide:         hide,
		keep:         keep,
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
		ThroughWalls: f.throughWalls,
		SearchBlock:  f.searchBlock,
	}
}

// SearchBlock returns the normalized block search query when in search mode, or "".
func (f *Filter) SearchBlock() string { return f.searchBlock }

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
// "spawner", "debris", "diamond_ore", "obsidian") to all known network block ID hashes.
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
	if len(hashes) == 0 {
		hashes[Hash("minecraft:"+q, nil)] = true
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

// Block maps one block network ID:
//   - In ThroughWalls (allowlist) mode, any block not in the keep-list (air, glass, selected ores,
//     chests/containers/spawners/portals/key utilities, liquids) becomes glass.
//   - In terrain-only mode, filler blocks and unselected cataloged ores become glass while
//     selected ores, liquids, chests, doors, air, and custom/unrecognized block IDs pass through untouched.
func (f *Filter) Block(id uint32) uint32 {
	if f.throughWalls {
		if f.keep[id] {
			return id
		}
		return glass
	}
	if f.hide[id] {
		return glass
	}
	return id
}

// SubChunks rewrites the block palettes of the first count network-encoded sub-chunks
// in payload and copies the rest (biomes, block entities) unchanged. payload is not modified.
func (f *Filter) SubChunks(payload []byte, count int) ([]byte, error) {
	if count < 0 {
		return nil, fmt.Errorf("invalid sub-chunk count %d", count)
	}
	r := bytes.NewBuffer(payload)
	w := bytes.NewBuffer(make([]byte, 0, len(payload)+64))
	for i := 0; i < count; i++ {
		if _, err := f.subChunkInto(r, w, i); err != nil {
			return nil, err
		}
	}
	w.Write(r.Bytes())
	return w.Bytes(), nil
}

// subChunkInto copies one sub-chunk from r to w, mapping palettes through f.Block.
func (f *Filter) subChunkInto(r, w *bytes.Buffer, i int) (int, error) {
	ver, err := r.ReadByte()
	if err != nil {
		return 0, fmt.Errorf("sub-chunk %d: %w", i, err)
	}
	w.WriteByte(ver)
	layers := byte(1)
	switch ver {
	case 1:
	case 8, 9:
		n := 1
		if ver == 9 {
			n = 2 // layer count + y index
		}
		hdr := r.Next(n)
		if len(hdr) != n {
			return 0, fmt.Errorf("sub-chunk %d: truncated header", i)
		}
		w.Write(hdr)
		layers = hdr[0]
	default:
		return 0, fmt.Errorf("sub-chunk %d: unknown version %d", i, ver)
	}
	for l := byte(0); l < layers; l++ {
		if err := f.storage(r, w); err != nil {
			return 0, fmt.Errorf("sub-chunk %d layer %d: %w", i, l, err)
		}
	}
	return int(layers), nil
}

// FilterPacket returns a copy of pk with hidden blocks replaced by glass, never mutating pk.
// Supports *packet.LevelChunk, *packet.SubChunk, *packet.UpdateBlock, and *packet.UpdateSubChunkBlocks.
// When a chunk or sub-chunk payload cannot be parsed, that payload passes through unchanged and an error is returned.
func (f *Filter) FilterPacket(pk packet.Packet) (packet.Packet, error) {
	switch p := pk.(type) {
	case *packet.LevelChunk:
		if p.CacheEnabled {
			return p, nil
		}
		if p.SubChunkCount == 0 {
			cp := *p
			cp.RawPayload = bytes.Clone(p.RawPayload)
			return &cp, nil
		}
		payload, err := f.SubChunks(p.RawPayload, int(p.SubChunkCount))
		if err != nil {
			return p, err
		}
		cp := *p
		cp.RawPayload = payload
		return &cp, nil
	case *packet.SubChunk:
		if p.CacheEnabled {
			return p, nil
		}
		cp := *p
		cp.SubChunkEntries = append([]protocol.SubChunkEntry(nil), p.SubChunkEntries...)
		var firstErr error
		for i, e := range cp.SubChunkEntries {
			raw, ok := e.RawPayload.Value()
			if !ok || e.Result != protocol.SubChunkResultSuccess {
				continue
			}
			payload, err := f.SubChunks(raw, 1)
			if err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("sub-chunk entry %d: %w", i, err)
				}
				cp.SubChunkEntries[i].RawPayload = protocol.Option(bytes.Clone(raw))
				continue
			}
			cp.SubChunkEntries[i].RawPayload = protocol.Option(payload)
		}
		return &cp, firstErr
	case *packet.UpdateBlock:
		cp := *p
		cp.NewBlockRuntimeID = f.Block(p.NewBlockRuntimeID)
		return &cp, nil
	case *packet.UpdateSubChunkBlocks:
		cp := *p
		cp.Blocks = f.mapBlockChanges(p.Blocks)
		cp.Extra = f.mapBlockChanges(p.Extra)
		return &cp, nil
	default:
		return pk, nil
	}
}

func (f *Filter) mapBlockChanges(in []protocol.BlockChangeEntry) []protocol.BlockChangeEntry {
	if len(in) == 0 {
		return nil
	}
	out := append([]protocol.BlockChangeEntry(nil), in...)
	for i := range out {
		out[i].BlockRuntimeID = f.Block(out[i].BlockRuntimeID)
	}
	return out
}

// storage copies one paletted block storage, mapping its palette through f.Block.
func (f *Filter) storage(r, w *bytes.Buffer) error {
	head, err := r.ReadByte()
	if err != nil {
		return err
	}
	if head&1 == 0 {
		return errors.New("palette is NBT, not network IDs")
	}
	bits := int(head >> 1)
	words := 0
	switch bits {
	case 0:
	case 1, 2, 3, 4, 5, 6, 8, 16:
		perWord := 32 / bits
		words = (4096 + perWord - 1) / perWord
	default:
		return fmt.Errorf("invalid bits per block %d", bits)
	}
	data := r.Next(words * 4)
	if len(data) != words*4 {
		return errors.New("truncated block data")
	}
	w.WriteByte(head)
	w.Write(data)

	n := int32(1) // a 0-bit storage has one implicit palette entry
	if bits != 0 {
		if err := protocol.Varint32(r, &n); err != nil {
			return fmt.Errorf("palette size: %w", err)
		}
		if n <= 0 || n > 4096 {
			return fmt.Errorf("invalid palette size %d", n)
		}
		_ = protocol.WriteVarint32(w, n)
	}
	for range n {
		var id int32
		if err := protocol.Varint32(r, &id); err != nil {
			return fmt.Errorf("palette entry: %w", err)
		}
		_ = protocol.WriteVarint32(w, int32(f.Block(uint32(id))))
	}
	return nil
}

// Hash returns the network block ID hash of a block state: FNV-1a 32 of its
// little-endian NBT {name, states} with state keys sorted. Only string/int32/bool states are needed here.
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
		case int32:
			b = append(b, 3)
			str(k)
			b = binary.LittleEndian.AppendUint32(b, uint32(v))
		case bool:
			b = append(b, 1)
			str(k)
			if v {
				b = append(b, 1)
			} else {
				b = append(b, 0)
			}
		default:
			panic(fmt.Sprintf("xray: unsupported state type %T", v))
		}
	}
	b = append(b, 0, 0) // end states, end root
	h := fnv.New32a()
	h.Write(b)
	return h.Sum32()
}

// Block maps one block network ID using the default "all" preset filter.
func Block(id uint32) uint32 {
	return defaultFilter.Block(id)
}

// SubChunks rewrites the block palettes of the first count network-encoded sub-chunks
// using the default "all" preset filter. payload is not modified.
func SubChunks(payload []byte, count int) ([]byte, error) {
	return defaultFilter.SubChunks(payload, count)
}
