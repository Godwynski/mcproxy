package hack

import (
	"slices"
	"testing"

	"mcproxy/internal/miner"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// Break times come from the server's own rules, so the client side can't be early and get corrected.
func TestBreakTimesFollowTheServerRules(t *testing.T) {
	for _, c := range []struct {
		block, tool string
		want        int
	}{
		{"stone", "netherite_pickaxe", 5},
		{"stone", "", 150}, // needs a pickaxe
		{"obsidian", "diamond_pickaxe", 132},
		{"oak_stairs", "iron_axe", 10},
		{"oak_stairs", "", 60}, // wood drops by hand
		{"poplar_planks", "iron_axe", 10},
		{"cinnabar", "iron_pickaxe", 8},
		{"mossy_cobblestone", "iron_pickaxe", 10},
		{"smooth_stone", "wooden_pickaxe", 30},
		{"furnace", "", 350},
		{"ender_chest", "", 675},                // a pickaxe is faster, but the hand is not punished
		{"copper_block", "wooden_pickaxe", 150}, // too weak: slow and no drop
		{"copper_block", "stone_pickaxe", 23},
		{"white_wool", "shears", 5},
		{"white_wool_slab", "shears", 5},
		{"oak_leaves", "shears", 1},
		{"torch", "", 1},
	} {
		got, ok := vanillaBreakTicks("minecraft:"+c.block, "minecraft:"+c.tool)
		if !ok || got != c.want {
			t.Errorf("%s with %q: %d ticks (known %v), want %d", c.block, c.tool, got, ok, c.want)
		}
	}
	for _, b := range []string{"bedrock", "barrier", "end_portal_frame", "command_block", "no_such_block", ""} {
		if ticks, ok := vanillaBreakTicks("minecraft:"+b, "minecraft:netherite_pickaxe"); ok || blockBreakable("minecraft:"+b) {
			t.Errorf("%q must not be breakable, got %d ticks", b, ticks)
		}
	}
}

// A village inside the box used to stop Area Mine for good: roof stairs had no known break time,
// so the first one stayed at the head of the queue.
func TestAreaMineTakesHouseBlocksAndLeavesWhatNobodyCanBreak(t *testing.T) {
	for _, b := range []string{"oak_stairs", "cobblestone_wall", "oak_slab", "stripped_oak_log", "hay_block", "mossy_cobblestone", "smooth_stone", "poplar_stairs", "white_terracotta"} {
		if !minerAreaBreakable("minecraft:" + b) {
			t.Errorf("Area Mine leaves %s standing", b)
		}
		if _, ok := breakTicksFor(nil, "minecraft:"+b, protocol.ItemInstance{}); !ok {
			t.Errorf("no break time for %s", b)
		}
	}
	for _, b := range []string{"command_block", "end_portal", "structure_block", "chest", "white_bed", "bedrock"} {
		if minerAreaBreakable("minecraft:" + b) {
			t.Errorf("Area Mine would try %s", b)
		}
	}
	// Whatever Area Mine takes on must have a break time, or it can get stuck again.
	for b := range blockRules() {
		if _, ok := vanillaBreakTicks(b, ""); minerAreaBreakable(b) && !ok {
			t.Errorf("%s is taken on without a break time", b)
		}
	}
}

func TestTunnelToolSkipsContainersAndDigsCaveBlocks(t *testing.T) {
	w := NewWorld(minecraft.GameData{})
	w.ItemNames[1] = "minecraft:iron_pickaxe"
	w.Inventory[0] = protocol.ItemInstance{Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 1}, Count: 1}}
	for _, b := range []string{"amethyst_block", "stone_bricks", "cinnabar", "moss_block"} {
		if _, why := tunnelToolFor(w, "minecraft:"+b, 0); why != "" {
			t.Errorf("%s: %s", b, why)
		}
	}
	if _, why := tunnelToolFor(w, "minecraft:end_portal", 0); why != "end_portal can't be broken" {
		t.Errorf("end portal: %q", why)
	}
	for _, b := range []string{"chest", "barrel", "white_shulker_box", "white_bed"} {
		if tunnelBreakable(miner.Classify("minecraft:" + b)) {
			t.Errorf("AutoTunnel would dig through %s", b)
		}
	}
}

func TestVeinMinerLeavesStorageAlone(t *testing.T) {
	for _, b := range []string{"chest", "ender_chest", "barrel", "white_shulker_box", "undyed_shulker_box", "mob_spawner", "bedrock"} {
		if !isForbiddenMineBlock("minecraft:" + b) {
			t.Errorf("VeinMiner may take %s", b)
		}
	}
	if isForbiddenMineBlock("minecraft:oak_log") {
		t.Error("VeinMiner refuses logs")
	}
}

func TestPreferredToolComesFromTheServer(t *testing.T) {
	for b, want := range map[string][]string{
		"oak_leaves": {"shears", "hoe"}, "white_wool_stairs": {"shears"}, "poplar_door": {"axe"}, "sulfur": {"pickaxe"},
		"suspicious_sand": {"shovel"}, "pale_moss_block": {"hoe"}, "sea_lantern": nil, "glowstone": nil, "no_such_block": nil,
	} {
		if got := preferredTools("minecraft:" + b); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", b, got, want)
		}
	}
	if minPickaxeTier("minecraft:diamond_block") != toolMaterialRank["iron"] || minPickaxeTier("no_such_block") != toolMaterialRank["wooden"] {
		t.Error("wrong pickaxe tier")
	}
}
