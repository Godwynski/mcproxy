package hack

import (
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func damagedItem(id int32, dmg int32) protocol.ItemInstance {
	it := item(id, 1)
	it.Stack.NBTData = nbt.Compound{"Damage": dmg}
	return it
}

func TestDurabilityHeldWarnAndSwap(t *testing.T) {
	w := testWorld()
	// Register diamond_chestplate and mace for testing.
	w.ItemNames[20] = "minecraft:diamond_chestplate"
	w.ItemNames[21] = "minecraft:mace"

	ctx := &fakeCtx{}
	m := NewDurability()
	_ = m.OnEnable(ctx, w)

	// Mace max durability = 500. 10% = 50 remaining (damage 450) -> NOT below 10%.
	w.Self.HeldSlot = 0
	w.Inventory[0] = damagedItem(21, 450)
	_ = m.OnTick(ctx, w)
	if len(ctx.said) != 0 || len(ctx.toServer) != 0 {
		t.Fatalf("at exact 10%% threshold should not trigger: said=%v server=%d", ctx.said, len(ctx.toServer))
	}

	// Damage 451 -> 49/500 < 10% -> warns and swaps to empty slot 1.
	w.Inventory[0] = damagedItem(21, 451)
	_ = m.OnTick(ctx, w)
	if len(ctx.said) != 1 || !strings.Contains(ctx.said[0], "mace") {
		t.Fatalf("said = %v, want 1 mace warning", ctx.said)
	}
	srvEq := sentTo[*packet.MobEquipment](ctx.toServer)
	cliEq := sentTo[*packet.MobEquipment](ctx.toClient)
	if len(srvEq) != 1 || len(cliEq) != 1 {
		t.Fatalf("MobEquipment server=%d client=%d, want 1+1", len(srvEq), len(cliEq))
	}
	if srvEq[0].HotBarSlot != 1 || cliEq[0].HotBarSlot != 1 || w.Self.HeldSlot != 1 {
		t.Fatalf("swapped to server=%d client=%d held=%d, want 1", srvEq[0].HotBarSlot, cliEq[0].HotBarSlot, w.Self.HeldSlot)
	}

	// Next tick on safe slot -> no extra warnings or swaps.
	ctx.said, ctx.toServer, ctx.toClient = nil, nil, nil
	_ = m.OnTick(ctx, w)
	if len(ctx.said) != 0 || len(ctx.toServer) != 0 {
		t.Fatalf("safe slot should not trigger")
	}
}

func TestDurabilityNoSwapNoSpamAndFallbackSlot(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewDurability()
	m.swap.Value = false
	_ = m.OnEnable(ctx, w)

	// Diamond sword (1562 max) with 1500 damage (~3% left).
	w.Self.HeldSlot = 0
	w.Inventory[0] = damagedItem(11, 1500)
	_ = m.OnTick(ctx, w)
	if len(ctx.said) != 1 {
		t.Fatalf("got %d warnings, want 1", len(ctx.said))
	}
	if len(ctx.toServer) != 0 || w.Self.HeldSlot != 0 {
		t.Fatalf("swap=false must not send MobEquipment or change slot")
	}

	// Subsequent ticks while still holding the same sword -> no spam.
	_ = m.OnTick(ctx, w)
	_ = m.OnTick(ctx, w)
	if len(ctx.said) != 1 {
		t.Fatalf("spammed %d warnings, want 1", len(ctx.said))
	}

	// Fill hotbar with swords except slot 4 which has cobblestone (non-damageable).
	for i := 1; i < 9; i++ {
		w.Inventory[i] = damagedItem(11, 10)
	}
	w.Inventory[4] = item(13, 32) // cobblestone
	m.swap.Value = true
	_ = m.OnTick(ctx, w)
	if w.Self.HeldSlot != 4 {
		t.Fatalf("expected fallback swap to non-damageable slot 4, got %d", w.Self.HeldSlot)
	}
}

func TestDurabilityArmourAndUnknownItems(t *testing.T) {
	w := testWorld()
	w.ItemNames[20] = "minecraft:diamond_helmet"
	w.ItemNames[21] = "minecraft:elytra"
	ctx := &fakeCtx{}
	m := NewDurability()
	_ = m.OnEnable(ctx, w)

	// Unknown/non-damageable item with Damage NBT in held slot is ignored.
	w.Self.HeldSlot = 0
	w.Inventory[0] = damagedItem(13, 999) // cobblestone
	// Low diamond helmet (max 363, dmg 350 -> 13 left < 10%) and low elytra (max 432, dmg 400 -> 32 left < 10%).
	w.Armour[0] = damagedItem(20, 350)
	w.Armour[1] = damagedItem(21, 400)
	_ = m.OnTick(ctx, w)

	if len(ctx.said) != 2 {
		t.Fatalf("said = %v, want 2 armour warnings", ctx.said)
	}
	if len(ctx.toServer) != 0 || len(ctx.toClient) != 0 {
		t.Fatalf("armour low must warn without swapping")
	}

	// No spam on next tick.
	ctx.said = nil
	_ = m.OnTick(ctx, w)
	if len(ctx.said) != 0 {
		t.Fatalf("armour spammed: %v", ctx.said)
	}

	// Repaired helmet resets warning; dropping low again warns again.
	w.Armour[0] = damagedItem(20, 0)
	_ = m.OnTick(ctx, w)
	w.Armour[0] = damagedItem(20, 350)
	_ = m.OnTick(ctx, w)
	if len(ctx.said) != 1 || !strings.Contains(ctx.said[0], "diamond_helmet") {
		t.Fatalf("expected re-warn after repair, got %v", ctx.said)
	}
}

func TestDurabilityDisabledSendsNothing(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewDurability()
	mgr := NewManager(ctx, w, "", []Module{m})
	if m.Enabled() {
		t.Fatalf("expected module disabled by default")
	}
	w.Self.HeldSlot = 0
	mgr.HandleServer(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: 0, NewItem: damagedItem(11, 1550)})
	if len(ctx.said) != 0 || len(ctx.toServer) != 0 || len(ctx.toClient) != 0 {
		t.Fatalf("disabled durability acted: said=%v server=%d client=%d", ctx.said, len(ctx.toServer), len(ctx.toClient))
	}
}

func TestDurabilitySavesFishingRodsAndShears(t *testing.T) {
	for name, max := range map[string]int32{"fishing_rod": 384, "shears": 238, "flint_and_steel": 64} {
		w := testWorld()
		w.ItemNames[21] = "minecraft:" + name
		w.Self.HeldSlot = 0
		w.Inventory[0] = damagedItem(21, max-1)
		ctx := &fakeCtx{}
		m := NewDurability()
		_ = m.OnEnable(ctx, w)
		_ = m.OnTick(ctx, w)
		if len(ctx.said) != 1 || w.Self.HeldSlot == 0 {
			t.Errorf("%s with one use left: said %v, still held %v", name, ctx.said, w.Self.HeldSlot == 0)
		}
	}
}
