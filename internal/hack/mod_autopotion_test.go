package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func potionItem(id int32, meta uint32) protocol.ItemInstance {
	it := item(id, 1)
	it.Stack.MetadataValue = meta
	return it
}

func TestAutoPotion_SplashHealingPreferred(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	w.ItemNames[40] = "minecraft:potion"
	w.ItemNames[41] = "minecraft:splash_potion"

	w.Inventory[0] = item(11, 1)        // diamond_sword
	w.Inventory[2] = potionItem(40, 21) // drinkable healing I
	w.Inventory[4] = potionItem(41, 22) // splash healing II (should be preferred)
	w.Self.HeldSlot = 0
	w.Self.Health = 6

	mod := NewAutoPotion()
	m := NewManager(ctx, w, "", []Module{mod})
	_ = m.SetEnabled("autopotion", true)

	// Tick 1: swaps to splash healing in slot 4.
	_ = mod.OnTick(ctx, w)
	srvMob := sentTo[*packet.MobEquipment](ctx.toServer)
	if len(srvMob) != 1 || srvMob[0].HotBarSlot != 4 {
		t.Fatalf("expected swap to splash healing slot 4, got %+v", srvMob)
	}

	// The next PlayerAuthInput only looks down: the server throws along the look of the tick before.
	aim, _ := m.HandleClient(authInput(w.Self.Pos, 1))
	if p := aim.(*packet.PlayerAuthInput); p.Pitch != 90 || p.InputData.Load(packet.InputFlagPerformItemInteraction) {
		t.Fatalf("want a look down without a throw, got pitch=%v throw=%v", p.Pitch, p.InputData.Load(packet.InputFlagPerformItemInteraction))
	}

	// The one after throws the splash potion, still looking straight down (Pitch=90, InteractPitch=90).
	in, drop := m.HandleClient(authInput(w.Self.Pos, 2))
	if drop {
		t.Fatalf("PlayerAuthInput should not be dropped")
	}
	pai := in.(*packet.PlayerAuthInput)
	if pai.Pitch != 90 || pai.InteractPitch != 90 {
		t.Fatalf("expected Pitch=90 and InteractPitch=90 for splash throw, got pitch=%v interact=%v", pai.Pitch, pai.InteractPitch)
	}
	if !pai.InputData.Load(packet.InputFlagPerformItemInteraction) {
		t.Fatalf("expected InputFlagPerformItemInteraction set")
	}
	if pai.InputData.Load(packet.InputFlagStartUsingItem) {
		t.Fatalf("did not expect StartUsingItem for instant splash throw")
	}
	iid, ok := pai.ItemInteractionData.Value()
	if !ok || iid.ActionType != protocol.UseItemActionClickAir || iid.HotBarSlot != 4 {
		t.Fatalf("unexpected ItemInteractionData: ok=%v data=%+v", ok, iid)
	}

	// Tick 2: swaps back to original slot 0 and starts cooldown.
	_ = mod.OnTick(ctx, w)
	srvMob = sentTo[*packet.MobEquipment](ctx.toServer)
	if len(srvMob) != 2 || srvMob[1].HotBarSlot != 0 {
		t.Fatalf("expected swap back to slot 0, got %+v", srvMob)
	}

	// During cooldown (default 40 ticks), does not throw again even with low health.
	for range 39 {
		_ = mod.OnTick(ctx, w)
	}
	if len(sentTo[*packet.MobEquipment](ctx.toServer)) != 2 {
		t.Fatalf("expected cooldown to block re-use")
	}
}

func TestAutoPotion_DrinkNormalPotion(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	w.ItemNames[40] = "minecraft:potion"

	w.Inventory[0] = item(11, 1)
	w.Inventory[3] = potionItem(40, 28) // drinkable regen I
	w.Self.HeldSlot = 0
	w.Self.Health = 8 // boundary: health == threshold triggers

	mod := NewAutoPotion()
	m := NewManager(ctx, w, "", []Module{mod})
	_ = m.SetEnabled("autopotion", true)

	// Tick 1: swaps to slot 3.
	_ = mod.OnTick(ctx, w)
	if srvMob := sentTo[*packet.MobEquipment](ctx.toServer); len(srvMob) != 1 || srvMob[0].HotBarSlot != 3 {
		t.Fatalf("expected swap to regen potion slot 3, got %+v", srvMob)
	}

	// Next PlayerAuthInput starts drinking (does not spoof pitch).
	in, _ := m.HandleClient(authInput(w.Self.Pos, 1))
	pai := in.(*packet.PlayerAuthInput)
	if !pai.InputData.Load(packet.InputFlagPerformItemInteraction) || !pai.InputData.Load(packet.InputFlagStartUsingItem) {
		t.Fatalf("expected PerformItemInteraction and StartUsingItem for drinking")
	}
	if pai.Pitch != 0 {
		t.Fatalf("did not expect pitch override when drinking normal potion, got %v", pai.Pitch)
	}

	// Wait 31 ticks: not consumed yet.
	for range 31 {
		_ = mod.OnTick(ctx, w)
	}
	if len(sentTo[*packet.InventoryTransaction](ctx.toServer)) != 0 {
		t.Fatalf("consumed too early")
	}

	// Tick 32: consumes and swaps back to slot 0.
	_ = mod.OnTick(ctx, w)
	txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
	if len(txs) != 1 {
		t.Fatalf("expected 1 InventoryTransaction, got %d", len(txs))
	}
	rel, ok := txs[0].TransactionData.(*protocol.ReleaseItemTransactionData)
	if !ok || rel.ActionType != protocol.ReleaseItemActionConsume || rel.HotBarSlot != 3 {
		t.Fatalf("unexpected ReleaseItemTransactionData: %+v", txs[0].TransactionData)
	}
	if srvMob := sentTo[*packet.MobEquipment](ctx.toServer); len(srvMob) != 2 || srvMob[1].HotBarSlot != 0 {
		t.Fatalf("expected swap back to slot 0, got %+v", srvMob)
	}
}

func TestAutoPotion_EdgeCasesAndDisabled(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	w.ItemNames[40] = "minecraft:potion"
	w.Inventory[0] = potionItem(40, 0)   // water bottle (non-healing)
	w.Inventory[10] = potionItem(40, 21) // healing outside hotbar
	w.Self.Health = 4

	mod := NewAutoPotion()
	m := NewManager(ctx, w, "", []Module{mod})

	// Disabled module does nothing.
	w.Inventory[1] = potionItem(40, 31) // strength I in hotbar
	if mod.Enabled() {
		t.Fatalf("expected disabled by default")
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("disabled module should not send packets")
	}

	// Enable, remove hotbar strength potion: water bottle and non-hotbar potion are ignored.
	w.Inventory[1] = protocol.ItemInstance{}
	_ = m.SetEnabled("autopotion", true)
	_ = mod.OnTick(ctx, w)
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected water bottle and non-hotbar potion to be ignored")
	}

	// Health above threshold does not trigger.
	w.Inventory[1] = potionItem(40, 31) // strength I
	w.Self.Health = 9
	_ = mod.OnTick(ctx, w)
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected no potion when health > threshold")
	}

	// Dead player does not trigger.
	w.Self.Health = 2
	w.Self.Dead = true
	_ = mod.OnTick(ctx, w)
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected no potion while dead")
	}

	// Disabling mid-drink sends ReleaseItemActionRelease and restores slot.
	w.Self.Dead = false
	w.Self.HeldSlot = 0
	_ = mod.OnTick(ctx, w)
	_ = m.SetEnabled("autopotion", false)
	txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
	if len(txs) != 1 {
		t.Fatalf("expected release transaction on disable, got %d", len(txs))
	}
	rel := txs[0].TransactionData.(*protocol.ReleaseItemTransactionData)
	if rel.ActionType != protocol.ReleaseItemActionRelease {
		t.Fatalf("expected ReleaseItemActionRelease, got %d", rel.ActionType)
	}
	if srvMob := sentTo[*packet.MobEquipment](ctx.toServer); len(srvMob) != 2 || srvMob[1].HotBarSlot != 0 {
		t.Fatalf("expected restore to slot 0 on disable, got %+v", srvMob)
	}
}
