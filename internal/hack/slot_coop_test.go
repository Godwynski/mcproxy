package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func coopTestWorld(blocks map[protocol.BlockPos]testBlock) *World {
	w := NewWorld(minecraft.GameData{
		EntityRuntimeID: 1,
		EntityUniqueID:  1,
		PlayerPosition:  mgl32.Vec3{0.5, 64 + EyeHeight, 0.5},
		Items: []protocol.ItemEntry{
			{Name: "minecraft:diamond_axe", RuntimeID: 1},
			{Name: "minecraft:torch", RuntimeID: 2},
			{Name: "minecraft:wheat_seeds", RuntimeID: 3},
			{Name: "minecraft:cooked_beef", RuntimeID: 4},
			{Name: "minecraft:diamond_pickaxe", RuntimeID: 5},
			{Name: "minecraft:diamond_sword", RuntimeID: 6},
			{Name: "minecraft:splash_potion", RuntimeID: 7},
			{Name: "minecraft:potion", RuntimeID: 8},
			{Name: "minecraft:fishing_rod", RuntimeID: 9},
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
	return w
}

func TestAutoTorchCooperatesWithTreeChopAuraAndMidBreak(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	for x := int32(-4); x <= 6; x++ {
		for z := int32(-4); z <= 4; z++ {
			blocks[protocol.BlockPos{x, 63, z}] = testBlock{name: "minecraft:stone"}
			blocks[protocol.BlockPos{x, 64, z}] = testBlock{name: "minecraft:air"}
		}
	}
	addOakTree(blocks, 2, 64, 0, 3) // logs at (2,64..66,0)

	w := coopTestWorld(blocks)
	w.Inventory[0] = item(1, 1)  // diamond_axe (8 ticks/log)
	w.Inventory[4] = item(2, 64) // torch
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	torch := NewAutoTorch()
	tc := NewTreeChop()
	tc.aura.Value = true
	tc.axe.Value = false // proves TreeChop doesn't rely on re-equipping to survive torch swap
	m := NewManager(ctx, w, "", []Module{torch, tc})
	_ = m.SetEnabled("autotorch", true)
	_ = m.Set("autotorch", "spacing", "2")
	_ = m.SetEnabled("treechop", true)

	// Tick 1: player at (0.5, 65.62, 0.5), TreeChop Aura starts breaking (2,64,0).
	pos := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}
	out := stepAuth(m, pos, 0, 1)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("tick 1: expected StartBreak on (2,64,0), got %+v", out.BlockActions)
	}
	if !w.Self.Breaking() {
		t.Fatal("expected w.Self.Breaking() == true mid-break")
	}

	// Ticks 2..8: player walks 2 blocks sideways while log 1 is mid-break.
	// AutoTorch MUST defer until log 1 finishes (no mid-break slot swap or AbortBreak).
	walkedPos := mgl32.Vec3{0.5, 64 + EyeHeight, 2.5}
	for tick := uint64(2); tick <= 8; tick++ {
		p := pos
		if tick == 3 {
			p = walkedPos // 2.0 blocks walked -> exceeds spacing=2
		} else if tick > 3 {
			p = walkedPos
		}
		out = stepAuth(m, p, 0, tick)
		if hasAction(out, protocol.PlayerActionAbortBreak, protocol.BlockPos{2, 64, 0}) {
			t.Fatalf("tick %d: AutoTorch interrupted mid-break log with AbortBreak", tick)
		}
		if tick < 8 {
			if _, placed := out.ItemInteractionData.Value(); placed {
				t.Fatalf("tick %d: AutoTorch placed torch while TreeChop was mid-break", tick)
			}
			if w.Self.HeldSlot != 0 {
				t.Fatalf("tick %d: hotbar slot changed to %d mid-break", tick, w.Self.HeldSlot)
			}
		} else {
			if !hasAction(out, protocol.PlayerActionPredictDestroyBlock, protocol.BlockPos{2, 64, 0}) {
				t.Fatalf("tick 8: expected (2,64,0) to finish breaking, got %+v", out.BlockActions)
			}
			blocks[protocol.BlockPos{2, 64, 0}] = testBlock{name: "minecraft:air"}
		}
	}

	// Tick 9 (between logs): AutoTorch places its deferred torch (borrowing slot 4),
	// and TreeChop pauses cleanly WITHOUT cancelling its auraJob!
	out = stepAuth(m, walkedPos, 0, 9)
	inter, placed := out.ItemInteractionData.Value()
	if !placed || inter.HotBarSlot != 4 {
		t.Fatalf("tick 9: expected deferred torch placement from slot 4, got placed=%v inter=%+v", placed, inter)
	}
	if !w.Self.SlotBorrowed() || w.Self.HeldSlot != 4 {
		t.Fatalf("tick 9: expected SlotBorrowed on slot 4, got borrowed=%v slot=%d", w.Self.SlotBorrowed(), w.Self.HeldSlot)
	}
	if !tc.active || !tc.auraJob {
		t.Fatalf("tick 9: TreeChop cancelled aura job during AutoTorch borrow: active=%v auraJob=%v", tc.active, tc.auraJob)
	}
	if acts, ok := out.BlockActions.Value(); ok && len(acts) > 0 {
		t.Fatalf("tick 9: TreeChop sent block actions while torch was borrowed: %+v", acts)
	}

	// Tick 10: AutoTorch restores slot 0 (axe), and TreeChop immediately starts log 2!
	out = stepAuth(m, walkedPos, 0, 10)
	if w.Self.HeldSlot != 0 || w.Self.SlotBorrowed() {
		t.Fatalf("tick 10: expected axe restored to slot 0, got slot=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
	}
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 65, 0}) {
		t.Fatalf("tick 10: expected TreeChop to resume immediately on (2,65,0), got %+v", out.BlockActions)
	}

	// Finish remaining logs.
	destroyed, _ := driveChopUntilIdle(m, blocks, walkedPos, 11, 60)
	got := destroyedSet(destroyed)
	if !got[protocol.BlockPos{2, 65, 0}] || !got[protocol.BlockPos{2, 66, 0}] {
		t.Fatalf("failed to finish remaining logs after AutoTorch pause: %v", destroyed)
	}
}

func TestAutoFarmCooperatesWithTreeChopAuraAndMidBreak(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{
		{-1, 63, 0}: {name: "minecraft:farmland", states: map[string]any{"moisturized_amount": int32(7)}},
		{-1, 64, 0}: {name: "minecraft:wheat", states: map[string]any{"growth": int32(7)}},
	}
	addOakTree(blocks, 2, 64, 0, 3)

	w := coopTestWorld(blocks)
	w.Inventory[0] = item(1, 1)  // diamond_axe
	w.Inventory[2] = item(3, 16) // wheat_seeds
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	farm := NewAutoFarm()
	tc := NewTreeChop()
	tc.aura.Value = true
	tc.axe.Value = false
	m := NewManager(ctx, w, "", []Module{farm, tc})
	_ = m.SetEnabled("autofarm", true)
	_ = m.Set("autofarm", "delay", "1")
	_ = m.SetEnabled("treechop", true)

	// Tick 1: AutoFarm runs before TreeChop, harvests mature wheat (no TreeChop break active yet).
	out := stepAuth(m, w.Self.Pos, 0, 1)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{-1, 64, 0}) {
		t.Fatalf("tick 1: expected wheat harvest, got %+v", out.BlockActions)
	}
	blocks[protocol.BlockPos{-1, 64, 0}] = testBlock{name: "minecraft:air"}

	// Tick 2: AutoFarm replants wheat_seeds (1-tick borrow of slot 2).
	// TreeChop must pause without cancelling or starting a break with seeds held.
	out = stepAuth(m, w.Self.Pos, 0, 2)
	if inter, ok := out.ItemInteractionData.Value(); !ok || inter.HotBarSlot != 2 {
		t.Fatalf("tick 2: expected AutoFarm seed replant from slot 2, got ok=%v inter=%+v", ok, inter)
	}
	if !w.Self.SlotBorrowed() || w.Self.HeldSlot != 2 {
		t.Fatalf("tick 2: expected SlotBorrowed on slot 2, got borrowed=%v slot=%d", w.Self.SlotBorrowed(), w.Self.HeldSlot)
	}
	if acts, ok := out.BlockActions.Value(); ok && len(acts) > 0 {
		t.Fatalf("tick 2: TreeChop acted while AutoFarm borrowed seed slot: %+v", acts)
	}
	blocks[protocol.BlockPos{-1, 64, 0}] = testBlock{name: "minecraft:wheat", states: map[string]any{"growth": int32(0)}}

	// Tick 3: AutoFarm restores axe (slot 0), TreeChop immediately starts log 1.
	out = stepAuth(m, w.Self.Pos, 0, 3)
	if w.Self.HeldSlot != 0 || w.Self.SlotBorrowed() {
		t.Fatalf("tick 3: expected axe restored to slot 0, got slot=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
	}
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("tick 3: expected TreeChop StartBreak on (2,64,0), got %+v", out.BlockActions)
	}

	// While log 1 is mid-break (tick 4), another mature crop appears -> AutoFarm MUST defer harvest
	// so it doesn't corrupt TreeChop's in-progress CrackBreak on the server!
	blocks[protocol.BlockPos{-1, 64, 0}] = testBlock{name: "minecraft:wheat", states: map[string]any{"growth": int32(7)}}
	out = stepAuth(m, w.Self.Pos, 0, 4)
	if hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{-1, 64, 0}) {
		t.Fatalf("tick 4: AutoFarm injected crop harvest StartBreak while TreeChop was mid-break: %+v", out.BlockActions)
	}
	if !hasAction(out, protocol.PlayerActionCrackBreak, protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("tick 4: expected TreeChop CrackBreak on (2,64,0), got %+v", out.BlockActions)
	}

	// Finish log 1 on tick 10 (ticks 5..10).
	for tick := uint64(5); tick <= 10; tick++ {
		out = stepAuth(m, w.Self.Pos, 0, tick)
		if tick == 10 {
			if !hasAction(out, protocol.PlayerActionPredictDestroyBlock, protocol.BlockPos{2, 64, 0}) {
				t.Fatalf("tick 10: expected (2,64,0) destroyed, got %+v", out.BlockActions)
			}
			blocks[protocol.BlockPos{2, 64, 0}] = testBlock{name: "minecraft:air"}
		}
	}

	// Tick 11 (between logs): AutoFarm now harvests the mature crop, and TreeChop still keeps its job!
	out = stepAuth(m, w.Self.Pos, 0, 11)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{-1, 64, 0}) {
		t.Fatalf("tick 11: expected deferred wheat harvest between logs, got %+v", out.BlockActions)
	}
	blocks[protocol.BlockPos{-1, 64, 0}] = testBlock{name: "minecraft:air"}

	// Tick 12: AutoFarm replants (borrows slot 2); TreeChop pauses without cancelling auraJob!
	out = stepAuth(m, w.Self.Pos, 0, 12)
	if _, ok := out.ItemInteractionData.Value(); !ok {
		t.Fatal("tick 12: expected seed replant")
	}
	if !tc.active || !tc.auraJob {
		t.Fatalf("tick 12: TreeChop cancelled auraJob during AutoFarm replant: active=%v auraJob=%v", tc.active, tc.auraJob)
	}
	blocks[protocol.BlockPos{-1, 64, 0}] = testBlock{name: "minecraft:wheat", states: map[string]any{"growth": int32(0)}}

	// Tick 13+: AutoFarm restores slot 0 and TreeChop finishes the rest of the tree.
	destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, 13, 60)
	got := destroyedSet(destroyed)
	if !got[protocol.BlockPos{2, 65, 0}] || !got[protocol.BlockPos{2, 66, 0}] {
		t.Fatalf("failed to finish tree after AutoFarm replant pause: %v", destroyed)
	}
}

func TestAutoTorchAndAutoFarmRespectAutoEatAndManualSwitch(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{}
	for x := int32(-2); x <= 6; x++ {
		for z := int32(-2); z <= 2; z++ {
			blocks[protocol.BlockPos{x, 63, z}] = testBlock{name: "minecraft:stone"}
			blocks[protocol.BlockPos{x, 64, z}] = testBlock{name: "minecraft:air"}
		}
	}
	w := coopTestWorld(blocks)
	w.Inventory[0] = item(1, 1)  // diamond_axe
	w.Inventory[2] = item(5, 1)  // diamond_pickaxe
	w.Inventory[3] = item(4, 16) // cooked_beef
	w.Inventory[4] = item(2, 64) // torch
	w.Self.HeldSlot = 0
	w.Self.Hunger = 8

	ctx := &fakeCtx{}
	ae := NewAutoEat()
	torch := NewAutoTorch()
	m := NewManager(ctx, w, "", []Module{ae, torch})
	_ = m.SetEnabled("autoeat", true)
	_ = m.SetEnabled("autotorch", true)
	_ = m.Set("autotorch", "spacing", "2")

	// AutoEat borrows slot 3.
	_ = ae.OnTick(ctx, w)
	if w.Self.HeldSlot != 3 || !w.Self.SlotBorrowed() {
		t.Fatalf("expected AutoEat on slot 3, got slot=%d", w.Self.HeldSlot)
	}
	// Walk 3 blocks while eating -> AutoTorch MUST defer and NOT steal slot 3!
	stepAuth(m, mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}, 0, 1)
	out := stepAuth(m, mgl32.Vec3{3.5, 64 + EyeHeight, 0.5}, 0, 2)
	if w.Self.HeldSlot != 3 {
		t.Fatalf("AutoTorch stole slot from AutoEat: HeldSlot = %d, want 3", w.Self.HeldSlot)
	}
	if inter, ok := out.ItemInteractionData.Value(); ok && inter.ActionType == protocol.UseItemActionClickBlock {
		t.Fatalf("AutoTorch placed torch while AutoEat was eating")
	}

	// Finish eating -> slot 0 restored -> next tick AutoTorch places torch (slot 4).
	w.Self.Hunger = 20
	for range 32 {
		_ = ae.OnTick(ctx, w)
	}
	if w.Self.HeldSlot != 0 || w.Self.SlotBorrowed() {
		t.Fatalf("after eat expected slot 0 unborrowed, got slot=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
	}
	out = stepAuth(m, mgl32.Vec3{3.5, 64 + EyeHeight, 0.5}, 0, 3)
	if inter, ok := out.ItemInteractionData.Value(); !ok || inter.HotBarSlot != 4 {
		t.Fatalf("expected deferred torch placement after eat, got ok=%v inter=%+v", ok, inter)
	}

	// Player manually switches to slot 2 before AutoTorch's restore tick -> AutoTorch must NOT
	// overwrite slot 2 back to slot 0!
	m.HandleClient(&packet.MobEquipment{
		EntityRuntimeID: w.Self.RuntimeID,
		HotBarSlot:      2,
		InventorySlot:   2,
		WindowID:        protocol.WindowIDInventory,
	})
	if w.Self.SlotBorrowed() {
		t.Fatal("manual slot switch should clear AutoTorch borrow immediately")
	}
	stepAuth(m, mgl32.Vec3{3.5, 64 + EyeHeight, 0.5}, 0, 4)
	if w.Self.HeldSlot != 2 {
		t.Fatalf("AutoTorch clobbered manual slot change: HeldSlot = %d, want 2", w.Self.HeldSlot)
	}
}

func TestVeinMinerCooperatesWithAutoEatAndTreeChop(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{
		{1, 64, 0}: {name: "minecraft:coal_ore"},
		{2, 64, 0}: {name: "minecraft:coal_ore"},
	}
	w := coopTestWorld(blocks)
	w.Inventory[0] = item(5, 1)  // diamond_pickaxe (12 ticks for coal_ore)
	w.Inventory[3] = item(4, 16) // cooked_beef
	w.Self.HeldSlot = 0
	w.Self.Hunger = 20

	ctx := &fakeCtx{}
	ae := NewAutoEat()
	vm := NewVeinMiner()
	m := NewManager(ctx, w, "", []Module{ae, vm})
	_ = m.SetEnabled("autoeat", true)
	_ = m.SetEnabled("veinminer", true)

	// Start .vein on (1,64,0).
	start := startBreakAuthInput(protocol.BlockPos{1, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)
	if _, err := m.Command(".vein"); err != nil {
		t.Fatal(err)
	}

	// Tick 2: starts breaking (1,64,0).
	out := stepAuth(m, w.Self.Pos, 0, 2)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{1, 64, 0}) {
		t.Fatalf("expected StartBreak on (1,64,0), got %+v", out.BlockActions)
	}

	// Hunger drops mid-break -> AutoEat borrows slot 3.
	w.Self.Hunger = 10
	_ = ae.OnTick(ctx, w)
	if !w.Self.SlotBorrowed() || w.Self.HeldSlot != 3 {
		t.Fatalf("expected AutoEat slot 3, got slot=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
	}
	// VeinMiner must emit AbortBreak and re-queue (1,64,0), then stay quiet while eating.
	out = stepAuth(m, w.Self.Pos, 0, 3)
	if !hasAction(out, protocol.PlayerActionAbortBreak, protocol.BlockPos{1, 64, 0}) {
		t.Fatalf("expected VeinMiner AbortBreak when AutoEat borrows slot, got %+v", out.BlockActions)
	}
	tick := uint64(4)
	for range 32 {
		_ = ae.OnTick(ctx, w)
		if w.Self.SlotBorrowed() {
			o := stepAuth(m, w.Self.Pos, 0, tick)
			tick++
			if acts, ok := o.BlockActions.Value(); ok && len(acts) > 0 {
				t.Fatalf("VeinMiner sent block actions while AutoEat held food: %+v", acts)
			}
		}
	}
	w.Self.Hunger = 20
	if w.Self.HeldSlot != 0 || w.Self.SlotBorrowed() {
		t.Fatalf("expected pickaxe restored to slot 0, got slot=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
	}

	// VeinMiner must resume and mine BOTH coal_ore blocks (the aborted (1,64,0) was NOT dropped!).
	destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, tick, 60)
	got := destroyedSet(destroyed)
	if !got[protocol.BlockPos{1, 64, 0}] || !got[protocol.BlockPos{2, 64, 0}] {
		t.Fatalf("VeinMiner lost ore after AutoEat pause: destroyed=%v", destroyed)
	}
}

func TestTreeChopAndVeinMinerDoNotOverlapBreaks(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{
		{-1, 64, 0}: {name: "minecraft:coal_ore"},
	}
	addOakTree(blocks, 2, 64, 0, 2)

	w := coopTestWorld(blocks)
	w.Inventory[0] = item(1, 1) // diamond_axe
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	tc := NewTreeChop()
	tc.aura.Value = true
	vm := NewVeinMiner()
	m := NewManager(ctx, w, "", []Module{tc, vm})
	_ = m.SetEnabled("treechop", true)
	_ = m.SetEnabled("veinminer", true)

	// Queue a vein job on (-1,64,0) while TreeChop aura is also enabled.
	start := startBreakAuthInput(protocol.BlockPos{-1, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)
	if _, err := m.Command(".vein"); err != nil {
		t.Fatal(err)
	}

	// Tick 2: TreeChop runs before VeinMiner and starts breaking (2,64,0).
	// VeinMiner MUST see BreakingByOther and NOT inject a competing StartBreak on (-1,64,0)!
	out := stepAuth(m, w.Self.Pos, 0, 2)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("expected TreeChop StartBreak on (2,64,0), got %+v", out.BlockActions)
	}
	if hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{-1, 64, 0}) {
		t.Fatalf("VeinMiner injected competing StartBreak while TreeChop was breaking: %+v", out.BlockActions)
	}
}

func TestAutoWeaponAutoPotionAndAutoFishCooperateWithSlotBorrows(t *testing.T) {
	// Subtest 1: AutoWeapon (switchback=true) sends PlayerHotBar, pauses TreeChop cleanly,
	// and never steals the slot while AutoEat is eating.
	t.Run("autoweapon_with_treechop_and_autoeat", func(t *testing.T) {
		blocks := map[protocol.BlockPos]testBlock{}
		addOakTree(blocks, 2, 64, 0, 2)
		w := coopTestWorld(blocks)
		w.Inventory[0] = item(1, 1)  // diamond_axe
		w.Inventory[3] = item(4, 16) // cooked_beef
		w.Inventory[5] = item(6, 1)  // diamond_sword
		w.Self.HeldSlot = 0
		w.Self.Hunger = 20
		spawnMob(w, 99, "minecraft:zombie", mgl32.Vec3{1.5, 64, 0.5})

		ctx := &fakeCtx{}
		aw := NewAutoWeapon()
		ae := NewAutoEat()
		tc := NewTreeChop()
		tc.aura.Value = true
		tc.axe.Value = false
		m := NewManager(ctx, w, "", []Module{aw, ae, tc})
		_ = m.SetEnabled("autoweapon", true)
		_ = m.Set("autoweapon", "switchback", "true")
		_ = m.SetEnabled("autoeat", true)
		_ = m.SetEnabled("treechop", true)
		t.Cleanup(func() { _ = m.SetEnabled("autoweapon", false) })

		// Start chopping log 1.
		out := stepAuth(m, w.Self.Pos, 0, 1)
		if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 64, 0}) {
			t.Fatalf("expected StartBreak, got %+v", out.BlockActions)
		}

		// KillAura/attackEntity swings sword via AutoWeapon -> sends PlayerHotBar and marks SlotBorrowed.
		ctx.toClient = nil
		if err := attackEntity(ctx, w, w.Entities[99], false); err != nil {
			t.Fatal(err)
		}
		if w.Self.HeldSlot != 5 || !w.Self.SlotBorrowed() {
			t.Fatalf("expected AutoWeapon on slot 5 with SlotBorrowed, got slot=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
		}
		if hb := sentTo[*packet.PlayerHotBar](ctx.toClient); len(hb) != 1 || hb[0].SelectedHotBarSlot != 5 || !hb[0].SelectHotBarSlot {
			t.Fatalf("AutoWeapon equip missing PlayerHotBar: %+v", hb)
		}

		// Input tick while sword is borrowed: TreeChop aborts & re-queues WITHOUT cancelling auraJob!
		out = stepAuth(m, w.Self.Pos, 0, 2)
		if !hasAction(out, protocol.PlayerActionAbortBreak, protocol.BlockPos{2, 64, 0}) {
			t.Fatalf("expected TreeChop AbortBreak during sword borrow, got %+v", out.BlockActions)
		}
		if !tc.active || !tc.auraJob {
			t.Fatalf("TreeChop cancelled auraJob during AutoWeapon switchback borrow")
		}

		// AutoWeapon OnTick restores slot 0 (with PlayerHotBar), TreeChop finishes both logs.
		ctx.toClient = nil
		_ = aw.OnTick(ctx, w)
		if w.Self.HeldSlot != 0 || w.Self.SlotBorrowed() {
			t.Fatalf("expected AutoWeapon switchback to slot 0, got slot=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
		}
		if hb := sentTo[*packet.PlayerHotBar](ctx.toClient); len(hb) != 1 || hb[0].SelectedHotBarSlot != 0 || !hb[0].SelectHotBarSlot {
			t.Fatalf("AutoWeapon switchback missing PlayerHotBar: %+v", hb)
		}
		destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, 3, 50)
		got := destroyedSet(destroyed)
		if !got[protocol.BlockPos{2, 64, 0}] || !got[protocol.BlockPos{2, 65, 0}] {
			t.Fatalf("TreeChop failed to finish logs after AutoWeapon switchback: %v", destroyed)
		}

		// While AutoEat is eating, AutoWeapon must NOT steal slot 3 from food.
		w.Self.Hunger = 8
		_ = ae.OnTick(ctx, w)
		if w.Self.HeldSlot != 3 {
			t.Fatalf("expected AutoEat on slot 3, got %d", w.Self.HeldSlot)
		}
		if slot, _, ch := prepareWeapon(ctx, w); ch || slot != 3 || w.Self.HeldSlot != 3 {
			t.Fatalf("AutoWeapon stole slot during AutoEat: slot=%d changed=%v held=%d", slot, ch, w.Self.HeldSlot)
		}
	})

	// Subtest 2: AutoPotion updates HeldSlot, sends PlayerHotBar, and cooperates with TreeChop.
	t.Run("autopotion_with_treechop", func(t *testing.T) {
		blocks := map[protocol.BlockPos]testBlock{}
		addOakTree(blocks, 2, 64, 0, 2)
		w := coopTestWorld(blocks)
		w.Inventory[0] = item(1, 1) // diamond_axe
		pot := item(7, 1)           // splash_potion healing II
		pot.Stack.MetadataValue = 22
		w.Inventory[4] = pot
		w.Self.HeldSlot = 0
		w.Self.Health = 20

		ctx := &fakeCtx{}
		ap := NewAutoPotion()
		tc := NewTreeChop()
		tc.aura.Value = true
		tc.axe.Value = false
		m := NewManager(ctx, w, "", []Module{ap, tc})
		_ = m.SetEnabled("autopotion", true)
		_ = m.SetEnabled("treechop", true)

		out := stepAuth(m, w.Self.Pos, 0, 1)
		if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{2, 64, 0}) {
			t.Fatalf("expected StartBreak, got %+v", out.BlockActions)
		}

		// Health drops -> AutoPotion equips slot 4 with PlayerHotBar and updates HeldSlot.
		ctx.toClient = nil
		w.Self.Health = 6
		_ = ap.OnTick(ctx, w)
		if w.Self.HeldSlot != 4 || !w.Self.SlotBorrowed() {
			t.Fatalf("AutoPotion did not update HeldSlot/SlotBorrowed: slot=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
		}
		if hb := sentTo[*packet.PlayerHotBar](ctx.toClient); len(hb) != 1 || hb[0].SelectedHotBarSlot != 4 || !hb[0].SelectHotBarSlot {
			t.Fatalf("AutoPotion missing PlayerHotBar: %+v", hb)
		}

		// The next two PlayerAuthInputs look down, then throw; TreeChop aborts & pauses without cancelling auraJob.
		stepAuth(m, w.Self.Pos, 0, 2)
		out = stepAuth(m, w.Self.Pos, 0, 2)
		if out.Pitch != 90 {
			t.Fatalf("expected splash throw Pitch=90, got %v", out.Pitch)
		}
		if !tc.active || !tc.auraJob {
			t.Fatalf("TreeChop cancelled auraJob during AutoPotion")
		}

		// AutoPotion OnTick restores axe to slot 0; TreeChop finishes both logs.
		w.Self.Health = 20
		_ = ap.OnTick(ctx, w)
		if w.Self.HeldSlot != 0 || w.Self.SlotBorrowed() {
			t.Fatalf("expected AutoPotion restore to slot 0, got slot=%d borrowed=%v", w.Self.HeldSlot, w.Self.SlotBorrowed())
		}
		destroyed, _ := driveChopUntilIdle(m, blocks, w.Self.Pos, 3, 50)
		got := destroyedSet(destroyed)
		if !got[protocol.BlockPos{2, 64, 0}] || !got[protocol.BlockPos{2, 65, 0}] {
			t.Fatalf("TreeChop failed to finish after AutoPotion: %v", destroyed)
		}
	})

	// Subtest 3: AutoFish pauses its recast timer during AutoEat instead of cancelling recast.
	t.Run("autofish_pauses_recast_during_autoeat", func(t *testing.T) {
		w := coopTestWorld(nil)
		w.Inventory[0] = item(9, 1)  // fishing_rod
		w.Inventory[3] = item(4, 16) // cooked_beef
		w.Self.HeldSlot = 0
		w.Self.Hunger = 20
		spawnMob(w, 55, "minecraft:fishing_hook", mgl32.Vec3{2, 64, 0})

		ctx := &fakeCtx{}
		ae := NewAutoEat()
		af := NewAutoFish()
		m := NewManager(ctx, w, "", []Module{ae, af})
		_ = m.SetEnabled("autoeat", true)
		_ = m.SetEnabled("autofish", true)
		_ = m.Set("autofish", "recast", "3")

		// Fish bites -> reels in and schedules recast in 3 ticks.
		m.HandleServer(&packet.ActorEvent{EntityRuntimeID: 55, EventType: packet.ActorEventFishhookHookTime})
		if len(sentTo[*packet.InventoryTransaction](ctx.toServer)) != 1 {
			t.Fatal("expected reel-in UseItem transaction")
		}

		// Hunger drops before recast -> AutoEat borrows slot 3 for 32 ticks.
		ctx.toServer = nil
		w.Self.Hunger = 8
		_ = ae.OnTick(ctx, w)
		for range 32 {
			_ = af.OnTick(ctx, w) // must pause, NOT cancel wait
			_ = ae.OnTick(ctx, w)
		}
		w.Self.Hunger = 20
		if w.Self.HeldSlot != 0 {
			t.Fatalf("expected fishing rod restored to slot 0, got %d", w.Self.HeldSlot)
		}

		// Now 3 ticks pass with rod held -> AutoFish recasts!
		ctx.toServer = nil
		for range 3 {
			_ = af.OnTick(ctx, w)
		}
		txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
		if len(txs) != 1 {
			t.Fatalf("expected AutoFish recast after AutoEat finished, got %d transactions", len(txs))
		}
	})
}

func TestAutoFarmSyntheticHarvestDoesNotClobberVeinMinerOrAutoEat(t *testing.T) {
	blocks := map[protocol.BlockPos]testBlock{
		{1, 64, 0}:  {name: "minecraft:coal_ore"},
		{-1, 63, 0}: {name: "minecraft:farmland", states: map[string]any{"moisturized_amount": int32(7)}},
		{-1, 64, 0}: {name: "minecraft:wheat", states: map[string]any{"growth": int32(7)}},
	}
	w := coopTestWorld(blocks)
	w.Inventory[0] = item(5, 1)  // diamond_pickaxe
	w.Inventory[3] = item(4, 16) // cooked_beef
	w.Self.HeldSlot = 0
	w.Self.Hunger = 20

	ctx := &fakeCtx{}
	ae := NewAutoEat()
	farm := NewAutoFarm()
	vm := NewVeinMiner()
	m := NewManager(ctx, w, "", []Module{ae, farm, vm})
	_ = m.SetEnabled("autoeat", true)
	_ = m.SetEnabled("autofarm", true)
	_ = m.SetEnabled("veinminer", true)

	// Player punches coal_ore at (1,64,0) -> VeinMiner records lastBreak.
	start := startBreakAuthInput(protocol.BlockPos{1, 64, 0}, 1)
	start.Position = w.Self.Pos
	m.HandleClient(start)

	// AutoEat starts eating -> AutoFarm must NOT harvest wheat while food is being consumed.
	w.Self.Hunger = 8
	_ = ae.OnTick(ctx, w)
	out := stepAuth(m, w.Self.Pos, 0, 2)
	if hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{-1, 64, 0}) {
		t.Fatalf("AutoFarm injected crop harvest while AutoEat was eating: %+v", out.BlockActions)
	}

	// Finish eating; next tick AutoFarm harvests wheat (synthetic break), which must NOT overwrite
	// VeinMiner's lastBreak=(1,64,0) so .vein still mines coal_ore!
	w.Self.Hunger = 20
	for range 32 {
		_ = ae.OnTick(ctx, w)
	}
	out = stepAuth(m, w.Self.Pos, 0, 3)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{-1, 64, 0}) {
		t.Fatalf("expected AutoFarm wheat harvest after AutoEat finished, got %+v", out.BlockActions)
	}
	blocks[protocol.BlockPos{-1, 64, 0}] = testBlock{name: "minecraft:air"}

	if _, err := m.Command(".vein"); err != nil {
		t.Fatal(err)
	}
	out = stepAuth(m, w.Self.Pos, 0, 4)
	if !hasAction(out, protocol.PlayerActionStartBreak, protocol.BlockPos{1, 64, 0}) {
		t.Fatalf("AutoFarm synthetic break clobbered VeinMiner lastBreak; got %+v", out.BlockActions)
	}
}

func TestDurabilitySwapSendsPlayerHotBar(t *testing.T) {
	w := testWorld()
	w.ItemNames[21] = "minecraft:mace"
	w.Self.HeldSlot = 0
	w.Inventory[0] = damagedItem(21, 451) // < 10% left

	ctx := &fakeCtx{}
	d := NewDurability()
	_ = d.OnEnable(ctx, w)
	_ = d.OnTick(ctx, w)

	hb := sentTo[*packet.PlayerHotBar](ctx.toClient)
	if len(hb) != 1 || hb[0].SelectedHotBarSlot != 1 || !hb[0].SelectHotBarSlot {
		t.Fatalf("Durability swap PlayerHotBar = %+v, want 1 select for slot 1", hb)
	}
}
