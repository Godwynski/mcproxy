package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func autoToolTestWorld(blocks map[protocol.BlockPos]string) *World {
	w := NewWorld(minecraft.GameData{
		EntityRuntimeID: 1,
		EntityUniqueID:  1,
		PlayerPosition:  mgl32.Vec3{0, 64 + EyeHeight, 0},
		Items: []protocol.ItemEntry{
			{Name: "minecraft:cobblestone", RuntimeID: 1},
			{Name: "minecraft:wooden_pickaxe", RuntimeID: 2},
			{Name: "minecraft:golden_pickaxe", RuntimeID: 3},
			{Name: "minecraft:stone_pickaxe", RuntimeID: 4},
			{Name: "minecraft:iron_pickaxe", RuntimeID: 5},
			{Name: "minecraft:diamond_pickaxe", RuntimeID: 6},
			{Name: "minecraft:netherite_pickaxe", RuntimeID: 7},
			{Name: "minecraft:iron_axe", RuntimeID: 8},
			{Name: "minecraft:diamond_shovel", RuntimeID: 9},
			{Name: "minecraft:shears", RuntimeID: 10},
			{Name: "minecraft:diamond_hoe", RuntimeID: 11},
		},
	})
	w.BlockAt = func(x, y, z int32) (string, bool) {
		name, ok := blocks[protocol.BlockPos{x, y, z}]
		return name, ok
	}
	return w
}

func startBreakAuthInput(pos protocol.BlockPos, tick uint64) *packet.PlayerAuthInput {
	in := authInput(mgl32.Vec3{0, 64 + EyeHeight, 0}, tick, packet.InputFlagPerformBlockActions)
	in.BlockActions = protocol.Option([]protocol.PlayerBlockAction{
		{Action: protocol.PlayerActionStartBreak, BlockPos: pos, Face: 1},
	})
	return in
}

func TestAutoToolSelectsBestToolAndMaterial(t *testing.T) {
	blocks := map[protocol.BlockPos]string{
		{1, 64, 0}: "minecraft:diamond_ore",
		{2, 64, 0}: "minecraft:oak_log",
		{3, 64, 0}: "minecraft:dirt",
		{4, 64, 0}: "minecraft:white_wool",
		{5, 64, 0}: "minecraft:hay_block",
		{6, 64, 0}: "minecraft:oak_leaves",
		{7, 64, 0}: "minecraft:crimson_nylium",
		{8, 64, 0}: "minecraft:polished_blackstone",
		{9, 64, 0}: "minecraft:bone_block",
	}
	w := autoToolTestWorld(blocks)
	w.Inventory[0] = item(1, 64) // cobblestone
	w.Inventory[1] = item(3, 1)  // golden_pickaxe
	w.Inventory[2] = item(7, 1)  // netherite_pickaxe
	w.Inventory[3] = item(5, 1)  // iron_pickaxe
	w.Inventory[4] = item(8, 1)  // iron_axe
	w.Inventory[5] = item(9, 1)  // diamond_shovel
	w.Inventory[6] = item(10, 1) // shears
	w.Inventory[7] = item(11, 1) // diamond_hoe
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewAutoTool()})
	if err := m.SetEnabled("autotool", true); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		pos      protocol.BlockPos
		wantSlot int
	}{
		{protocol.BlockPos{1, 64, 0}, 2}, // netherite_pickaxe beats iron/gold
		{protocol.BlockPos{2, 64, 0}, 4}, // iron_axe for oak_log
		{protocol.BlockPos{7, 64, 0}, 2}, // netherite_pickaxe for crimson_nylium
		{protocol.BlockPos{3, 64, 0}, 5}, // diamond_shovel for dirt
		{protocol.BlockPos{8, 64, 0}, 2}, // netherite_pickaxe for polished_blackstone
		{protocol.BlockPos{4, 64, 0}, 6}, // shears for wool
		{protocol.BlockPos{9, 64, 0}, 2}, // netherite_pickaxe for bone_block
		{protocol.BlockPos{5, 64, 0}, 7}, // diamond_hoe for hay_block
		{protocol.BlockPos{6, 64, 0}, 6}, // shears preferred over hoe for leaves
	}
	for i, tc := range cases {
		ctx.toServer, ctx.toClient = nil, nil
		m.HandleClient(startBreakAuthInput(tc.pos, uint64(i+1)))
		if w.Self.HeldSlot != tc.wantSlot {
			t.Fatalf("pos %v: HeldSlot = %d, want %d", tc.pos, w.Self.HeldSlot, tc.wantSlot)
		}
		srvEq := sentTo[*packet.MobEquipment](ctx.toServer)
		cliEq := sentTo[*packet.MobEquipment](ctx.toClient)
		if len(srvEq) != 1 || len(cliEq) != 1 || int(srvEq[0].HotBarSlot) != tc.wantSlot || int(cliEq[0].HotBarSlot) != tc.wantSlot {
			t.Fatalf("pos %v: MobEquipment server=%d client=%d, want 1 each for slot %d", tc.pos, len(srvEq), len(cliEq), tc.wantSlot)
		}
	}

	// Leaves fall back to hoe when no shears are on the hotbar.
	w.Inventory[6] = protocol.ItemInstance{}
	w.Self.HeldSlot = 0
	ctx.toServer, ctx.toClient = nil, nil
	m.HandleClient(&packet.PlayerAction{
		EntityRuntimeID: 1,
		ActionType:      protocol.PlayerActionStartBreak,
		BlockPosition:   protocol.BlockPos{6, 64, 0},
	})
	if w.Self.HeldSlot != 7 {
		t.Fatalf("leaves without shears: HeldSlot = %d, want 7 (hoe)", w.Self.HeldSlot)
	}
}

func TestAutoToolMaterialRankingOrder(t *testing.T) {
	// Verify netherite > diamond > iron > stone > golden > wooden.
	ids := []int32{2, 3, 4, 5, 6, 7} // wooden..netherite pickaxe
	for i := 0; i < len(ids)-1; i++ {
		w := autoToolTestWorld(map[protocol.BlockPos]string{{0, 64, 0}: "minecraft:stone"})
		w.Inventory[0] = item(1, 1)
		w.Inventory[1] = item(ids[i], 1)
		w.Inventory[2] = item(ids[i+1], 1)
		w.Self.HeldSlot = 0
		m := NewManager(&fakeCtx{}, w, "", []Module{NewAutoTool()})
		_ = m.SetEnabled("autotool", true)
		m.HandleClient(startBreakAuthInput(protocol.BlockPos{0, 64, 0}, 1))
		if w.Self.HeldSlot != 2 {
			t.Fatalf("tier %d vs %d: picked slot %d, want 2", ids[i], ids[i+1], w.Self.HeldSlot)
		}
	}
}

func TestAutoToolSwitchbackAndEdgeCases(t *testing.T) {
	w := autoToolTestWorld(map[protocol.BlockPos]string{
		{1, 64, 0}: "minecraft:deepslate",
	})
	w.Inventory[0] = item(1, 64)
	w.Inventory[3] = item(6, 1) // diamond_pickaxe
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewAutoTool()})
	_ = m.SetEnabled("autotool", true)

	// Default switchback=false: stopping break leaves tool equipped.
	m.HandleClient(startBreakAuthInput(protocol.BlockPos{1, 64, 0}, 1))
	if w.Self.HeldSlot != 3 {
		t.Fatalf("HeldSlot = %d, want 3", w.Self.HeldSlot)
	}
	stopIn := authInput(w.Self.Pos, 2, packet.InputFlagPerformBlockActions)
	stopIn.BlockActions = protocol.Option([]protocol.PlayerBlockAction{
		{Action: protocol.PlayerActionStopBreak, BlockPos: protocol.BlockPos{1, 64, 0}},
	})
	m.HandleClient(stopIn)
	if w.Self.HeldSlot != 3 {
		t.Fatalf("switchback=false changed HeldSlot to %d", w.Self.HeldSlot)
	}

	// Enable switchback: breaking switches to tool, abort/stop switches back to slot 0.
	if err := m.Set("autotool", "switchback", "true"); err != nil {
		t.Fatal(err)
	}
	w.Self.HeldSlot = 0
	m.HandleClient(startBreakAuthInput(protocol.BlockPos{1, 64, 0}, 3))
	if w.Self.HeldSlot != 3 {
		t.Fatalf("HeldSlot = %d, want 3", w.Self.HeldSlot)
	}
	m.HandleClient(&packet.PlayerAction{EntityRuntimeID: 1, ActionType: protocol.PlayerActionAbortBreak})
	if w.Self.HeldSlot != 0 {
		t.Fatalf("switchback=true did not restore slot 0, got %d", w.Self.HeldSlot)
	}

	// Uncached block and nil BlockAt do nothing.
	ctx.toServer, ctx.toClient = nil, nil
	m.HandleClient(startBreakAuthInput(protocol.BlockPos{99, 64, 99}, 4))
	if w.Self.HeldSlot != 0 || len(ctx.toServer) != 0 {
		t.Fatalf("uncached block caused switch: slot=%d sent=%d", w.Self.HeldSlot, len(ctx.toServer))
	}
	w.BlockAt = nil
	m.HandleClient(startBreakAuthInput(protocol.BlockPos{1, 64, 0}, 5))
	if w.Self.HeldSlot != 0 || len(ctx.toServer) != 0 {
		t.Fatalf("nil BlockAt caused switch: slot=%d sent=%d", w.Self.HeldSlot, len(ctx.toServer))
	}
}

func TestAutoToolDisabledDoesNothing(t *testing.T) {
	w := autoToolTestWorld(map[protocol.BlockPos]string{{1, 64, 0}: "minecraft:stone"})
	w.Inventory[0] = item(1, 1)
	w.Inventory[1] = item(7, 1)
	w.Self.HeldSlot = 0
	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewAutoTool()})
	m.HandleClient(startBreakAuthInput(protocol.BlockPos{1, 64, 0}, 1))
	if w.Self.HeldSlot != 0 || len(ctx.toServer) != 0 {
		t.Fatalf("disabled AutoTool switched slot=%d sent=%d", w.Self.HeldSlot, len(ctx.toServer))
	}
}

func TestAutoToolEquipSendsPlayerHotBar(t *testing.T) {
	w := autoToolTestWorld(map[protocol.BlockPos]string{{1, 64, 0}: "minecraft:stone"})
	w.Inventory[0] = item(1, 64) // cobblestone
	w.Inventory[2] = item(7, 1)  // netherite_pickaxe
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewAutoTool()})
	_ = m.SetEnabled("autotool", true)
	_ = m.Set("autotool", "switchback", "true")

	// Start breaking stone -> switches to slot 2 and sends PlayerHotBar{SelectHotBarSlot: true}.
	m.HandleClient(startBreakAuthInput(protocol.BlockPos{1, 64, 0}, 1))
	hb := sentTo[*packet.PlayerHotBar](ctx.toClient)
	if len(hb) != 1 || hb[0].SelectedHotBarSlot != 2 || !hb[0].SelectHotBarSlot || hb[0].WindowID != protocol.WindowIDInventory {
		t.Fatalf("equip PlayerHotBar = %+v, want 1 select for slot 2", hb)
	}

	// Abort break -> switches back to slot 0 and sends PlayerHotBar{SelectHotBarSlot: true}.
	ctx.toClient = nil
	m.HandleClient(&packet.PlayerAction{EntityRuntimeID: 1, ActionType: protocol.PlayerActionAbortBreak})
	hb = sentTo[*packet.PlayerHotBar](ctx.toClient)
	if len(hb) != 1 || hb[0].SelectedHotBarSlot != 0 || !hb[0].SelectHotBarSlot {
		t.Fatalf("switchback PlayerHotBar = %+v, want 1 select for slot 0", hb)
	}
}

func TestAutoToolSwitchbackRespectsTreeChopAutoEatAndExternalSlotChange(t *testing.T) {
	// Case 1: Punching a log with cobblestone held starts TreeChop; AutoTool (switchback=true)
	// must NOT yank the player off the axe when the manual break stops while TreeChop is active.
	t.Run("does_not_fight_active_treechop", func(t *testing.T) {
		blocks := map[protocol.BlockPos]testBlock{}
		addOakTree(blocks, 2, 64, 0, 3)

		w := NewWorld(minecraft.GameData{
			EntityRuntimeID: 1,
			EntityUniqueID:  1,
			PlayerPosition:  mgl32.Vec3{0.5, 64 + EyeHeight, 0.5},
			Items: []protocol.ItemEntry{
				{Name: "minecraft:cobblestone", RuntimeID: 1},
				{Name: "minecraft:diamond_axe", RuntimeID: 2},
			},
		})
		w.BlockAt = func(x, y, z int32) (string, bool) {
			b, ok := blocks[protocol.BlockPos{x, y, z}]
			return b.name, ok
		}
		w.BlockStateAt = func(x, y, z int32) (string, map[string]any, bool) {
			b, ok := blocks[protocol.BlockPos{x, y, z}]
			return b.name, b.states, ok
		}
		w.Inventory[0] = item(1, 64) // cobblestone
		w.Inventory[1] = item(2, 1)  // diamond_axe
		w.Self.HeldSlot = 0

		ctx := &fakeCtx{}
		at := NewAutoTool()
		tc := NewTreeChop()
		tc.axe.Value = false // verify AutoTool itself doesn't switch off the axe
		m := NewManager(ctx, w, "", []Module{at, tc})
		_ = m.SetEnabled("autotool", true)
		_ = m.Set("autotool", "switchback", "true")
		_ = m.SetEnabled("treechop", true)

		// Tick 1: client starts breaking oak_log -> AutoTool equips axe (slot 1), TreeChop starts job.
		start := startBreakAuthInput(protocol.BlockPos{2, 64, 0}, 1)
		start.Position = w.Self.Pos
		m.HandleClient(start)
		if w.Self.HeldSlot != 1 {
			t.Fatalf("after StartBreak HeldSlot = %d, want 1 (axe)", w.Self.HeldSlot)
		}

		// Tick 2: player releases left-click (AbortBreak) -> AutoTool must leave axe equipped!
		abortIn := authInput(w.Self.Pos, 2, packet.InputFlagPerformBlockActions)
		abortIn.BlockActions = protocol.Option([]protocol.PlayerBlockAction{
			{Action: protocol.PlayerActionAbortBreak, BlockPos: protocol.BlockPos{2, 64, 0}, Face: 1},
		})
		m.HandleClient(abortIn)
		if w.Self.HeldSlot != 1 {
			t.Fatalf("AutoTool switchback stole axe while TreeChop active: HeldSlot = %d, want 1", w.Self.HeldSlot)
		}
	})

	// Case 2: AutoEat borrows the slot mid-break -> AutoTool neither switches for new breaks
	// nor switches back over AutoEat's food slot when breaking stops.
	t.Run("does_not_fight_slot_borrow", func(t *testing.T) {
		w := NewWorld(minecraft.GameData{
			EntityRuntimeID: 1,
			EntityUniqueID:  1,
			PlayerPosition:  mgl32.Vec3{0.5, 64 + EyeHeight, 0.5},
			Items: []protocol.ItemEntry{
				{Name: "minecraft:cobblestone", RuntimeID: 1},
				{Name: "minecraft:diamond_pickaxe", RuntimeID: 2},
				{Name: "minecraft:cooked_beef", RuntimeID: 3},
			},
		})
		w.BlockAt = func(x, y, z int32) (string, bool) {
			if (protocol.BlockPos{x, y, z}) == (protocol.BlockPos{1, 64, 0}) {
				return "minecraft:stone", true
			}
			return "", false
		}
		w.Inventory[0] = item(1, 64)
		w.Inventory[2] = item(2, 1)
		w.Inventory[3] = item(3, 16)
		w.Self.HeldSlot = 0
		w.Self.Hunger = 20

		ctx := &fakeCtx{}
		ae := NewAutoEat()
		at := NewAutoTool()
		m := NewManager(ctx, w, "", []Module{ae, at})
		_ = m.SetEnabled("autoeat", true)
		_ = m.SetEnabled("autotool", true)
		_ = m.Set("autotool", "switchback", "true")

		// Start breaking stone -> AutoTool switches 0 -> 2.
		m.HandleClient(startBreakAuthInput(protocol.BlockPos{1, 64, 0}, 1))
		if w.Self.HeldSlot != 2 {
			t.Fatalf("HeldSlot = %d, want 2", w.Self.HeldSlot)
		}
		// Hunger drops -> AutoEat borrows slot 3.
		w.Self.Hunger = 8
		_ = ae.OnTick(ctx, w)
		if w.Self.HeldSlot != 3 || !w.Self.SlotBorrowed() {
			t.Fatalf("expected AutoEat on slot 3, got slot=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
		}
		// StopBreak arrives while eating -> AutoTool must NOT switch back to 0!
		m.HandleClient(&packet.PlayerAction{EntityRuntimeID: 1, ActionType: protocol.PlayerActionStopBreak})
		if w.Self.HeldSlot != 3 {
			t.Fatalf("AutoTool switchback interrupted AutoEat: HeldSlot = %d, want 3", w.Self.HeldSlot)
		}
		// Another StartBreak while eating -> AutoTool must NOT steal slot from food!
		m.HandleClient(startBreakAuthInput(protocol.BlockPos{1, 64, 0}, 2))
		if w.Self.HeldSlot != 3 {
			t.Fatalf("AutoTool switchForBlock stole slot from AutoEat: HeldSlot = %d, want 3", w.Self.HeldSlot)
		}
	})

	// Case 3: Another source changes the held slot after AutoTool equipped -> switchback must
	// not clobber the new slot (it only restores what AutoTool itself changed).
	t.Run("restores_only_what_autotool_changed", func(t *testing.T) {
		w := autoToolTestWorld(map[protocol.BlockPos]string{{1, 64, 0}: "minecraft:stone"})
		w.Inventory[0] = item(1, 64)
		w.Inventory[2] = item(6, 1) // diamond_pickaxe
		w.Inventory[5] = item(8, 1) // iron_axe
		w.Self.HeldSlot = 0

		ctx := &fakeCtx{}
		m := NewManager(ctx, w, "", []Module{NewAutoTool()})
		_ = m.SetEnabled("autotool", true)
		_ = m.Set("autotool", "switchback", "true")

		m.HandleClient(startBreakAuthInput(protocol.BlockPos{1, 64, 0}, 1))
		if w.Self.HeldSlot != 2 {
			t.Fatalf("HeldSlot = %d, want 2", w.Self.HeldSlot)
		}
		// Server (or another module) moves the player to slot 5.
		m.HandleServer(&packet.MobEquipment{
			EntityRuntimeID: w.Self.RuntimeID,
			HotBarSlot:      5,
			InventorySlot:   5,
			WindowID:        protocol.WindowIDInventory,
		})
		if w.Self.HeldSlot != 5 {
			t.Fatalf("HeldSlot = %d, want 5", w.Self.HeldSlot)
		}
		// Stopping break must leave slot 5 alone.
		m.HandleClient(&packet.PlayerAction{EntityRuntimeID: 1, ActionType: protocol.PlayerActionAbortBreak})
		if w.Self.HeldSlot != 5 {
			t.Fatalf("AutoTool clobbered externally changed slot: HeldSlot = %d, want 5", w.Self.HeldSlot)
		}
	})
}

func TestAutoToolCrackBreakAndEfficiencyTiebreak(t *testing.T) {
	w := autoToolTestWorld(map[protocol.BlockPos]string{
		{1, 64, 0}: "minecraft:stone",
		{2, 64, 0}: "minecraft:dirt",
	})
	w.Inventory[0] = item(1, 64) // cobblestone
	w.Inventory[1] = item(6, 1)  // plain diamond_pickaxe
	effPick := item(6, 1)
	effPick.Stack.NBTData = map[string]any{"ench": []any{map[string]any{"id": int16(enchantEfficiency), "lvl": int16(5)}}}
	w.Inventory[4] = effPick    // Efficiency V diamond_pickaxe
	w.Inventory[5] = item(9, 1) // diamond_shovel
	w.Self.HeldSlot = 0

	m := NewManager(&fakeCtx{}, w, "", []Module{NewAutoTool()})
	_ = m.SetEnabled("autotool", true)

	// Start breaking stone: must pick Efficiency V diamond pickaxe (slot 4) over plain (slot 1).
	m.HandleClient(startBreakAuthInput(protocol.BlockPos{1, 64, 0}, 1))
	if w.Self.HeldSlot != 4 {
		t.Fatalf("HeldSlot = %d, want 4 (Eff V diamond pickaxe)", w.Self.HeldSlot)
	}

	// Sweeping crosshair onto dirt sends CrackBreak: must switch to diamond shovel (slot 5).
	crackIn := authInput(w.Self.Pos, 2, packet.InputFlagPerformBlockActions)
	crackIn.BlockActions = protocol.Option([]protocol.PlayerBlockAction{
		{Action: protocol.PlayerActionCrackBreak, BlockPos: protocol.BlockPos{2, 64, 0}, Face: 1},
	})
	m.HandleClient(crackIn)
	if w.Self.HeldSlot != 5 {
		t.Fatalf("after CrackBreak on dirt: HeldSlot = %d, want 5 (diamond shovel)", w.Self.HeldSlot)
	}
}

func TestPreferredToolsKnowsBuildingBlocks(t *testing.T) {
	for tool, blocks := range map[string][]string{
		"axe": {"oak_stairs", "darkoak_standing_sign", "crimson_fence_gate", "wooden_door", "warped_slab", "bamboo_trapdoor",
			"acacia_shelf", "ladder", "melon_block", "chiseled_bookshelf"},
		"pickaxe": {"red_concrete", "brick_stairs", "nether_brick_fence", "quartz_stairs", "purpur_block", "iron_bars", "lantern",
			"copper_door", "tuff_brick_wall", "packed_mud", "enchanting_table", "diorite_stairs"},
		"shovel": {"white_concrete_powder", "mud"},
		"hoe":    {"sculk_catalyst"},
	} {
		for _, b := range blocks {
			if got := preferredTools("minecraft:" + b); len(got) == 0 || got[0] != tool {
				t.Errorf("preferredTools(%s) = %v, want %s", b, got, tool)
			}
		}
	}
	for _, b := range []string{"oak_sapling", "warped_fungus", "glass", "torch", "bedrock"} {
		if got := preferredTools("minecraft:" + b); len(got) != 0 {
			t.Errorf("preferredTools(%s) = %v, want none", b, got)
		}
	}
}

func TestCopperToolsRankBetweenStoneAndIron(t *testing.T) {
	stone, copper, iron := toolRank("minecraft:stone_pickaxe", "pickaxe"), toolRank("minecraft:copper_pickaxe", "pickaxe"), toolRank("minecraft:iron_pickaxe", "pickaxe")
	if stone >= copper || copper >= iron {
		t.Fatalf("stone %d, copper %d, iron %d", stone, copper, iron)
	}
	if copper < minPickaxeTier("iron_ore") || copper >= minPickaxeTier("diamond_ore") {
		t.Fatalf("a copper pickaxe mines iron ore but not diamond ore (tier %d)", copper)
	}
	stoneTicks, _ := vanillaBreakTicks("minecraft:stone", "minecraft:stone_pickaxe")
	copperTicks, ok := vanillaBreakTicks("minecraft:stone", "minecraft:copper_pickaxe")
	if !ok || copperTicks >= stoneTicks {
		t.Fatalf("copper takes %d ticks, stone %d", copperTicks, stoneTicks)
	}
}
