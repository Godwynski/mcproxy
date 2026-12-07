package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestAutoEat_HappyPath(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	w.Inventory[0] = item(11, 1)  // diamond_sword
	w.Inventory[3] = item(12, 16) // cooked_beef
	w.Self.HeldSlot = 0
	w.Self.Hunger = 12

	mod := NewAutoEat()
	m := NewManager(ctx, w, "", []Module{mod})
	_ = m.SetEnabled("autoeat", true)

	// Tick 1: starts eating, switches to slot 3 on both server and client.
	_ = mod.OnTick(ctx, w)
	srvMob := sentTo[*packet.MobEquipment](ctx.toServer)
	cliMob := sentTo[*packet.MobEquipment](ctx.toClient)
	if len(srvMob) != 1 || srvMob[0].HotBarSlot != 3 {
		t.Fatalf("expected server MobEquipment slot 3, got %+v", srvMob)
	}
	if len(cliMob) != 1 || cliMob[0].HotBarSlot != 3 {
		t.Fatalf("expected client MobEquipment slot 3, got %+v", cliMob)
	}

	// Next PlayerAuthInput carries ItemInteractionData + PerformItemInteraction + StartUsingItem.
	in, drop := m.HandleClient(authInput(w.Self.Pos, 1))
	if drop {
		t.Fatal("PlayerAuthInput should not be dropped")
	}
	pai := in.(*packet.PlayerAuthInput)
	if !pai.InputData.Load(packet.InputFlagPerformItemInteraction) || !pai.InputData.Load(packet.InputFlagStartUsingItem) {
		t.Fatalf("expected item interaction and start using flags on PlayerAuthInput")
	}
	iid, ok := pai.ItemInteractionData.Value()
	if !ok || iid.ActionType != protocol.UseItemActionClickAir || iid.HotBarSlot != 3 {
		t.Fatalf("unexpected ItemInteractionData: ok=%v data=%+v", ok, iid)
	}

	// Second PlayerAuthInput does not re-attach start interaction.
	in2, _ := m.HandleClient(authInput(w.Self.Pos, 2))
	if _, ok := in2.(*packet.PlayerAuthInput).ItemInteractionData.Value(); ok {
		t.Fatalf("did not expect ItemInteractionData on second input")
	}

	// Wait 31 ticks: should still be eating, not consumed yet.
	for range 31 {
		_ = mod.OnTick(ctx, w)
	}
	if len(sentTo[*packet.InventoryTransaction](ctx.toServer)) != 0 {
		t.Fatalf("consumed too early")
	}

	// Tick 32: consumes and switches back to slot 0.
	_ = mod.OnTick(ctx, w)
	txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
	if len(txs) != 1 {
		t.Fatalf("expected 1 InventoryTransaction, got %d", len(txs))
	}
	rel, ok := txs[0].TransactionData.(*protocol.ReleaseItemTransactionData)
	if !ok || rel.ActionType != protocol.ReleaseItemActionConsume || rel.HotBarSlot != 3 {
		t.Fatalf("unexpected ReleaseItemTransactionData: %+v", txs[0].TransactionData)
	}
	srvMob = sentTo[*packet.MobEquipment](ctx.toServer)
	cliMob = sentTo[*packet.MobEquipment](ctx.toClient)
	if len(srvMob) != 2 || srvMob[1].HotBarSlot != 0 || len(cliMob) != 2 || cliMob[1].HotBarSlot != 0 {
		t.Fatalf("expected switch back to slot 0 on server and client: srv=%+v cli=%+v", srvMob, cliMob)
	}
}

func TestAutoEat_EdgeCases(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	w.Inventory[0] = item(13, 64) // cobblestone
	w.Inventory[10] = item(12, 8) // cooked_beef outside hotbar
	w.Self.Hunger = 10

	mod := NewAutoEat()
	m := NewManager(ctx, w, "", []Module{mod})
	_ = m.SetEnabled("autoeat", true)

	// Food outside hotbar is ignored.
	_ = mod.OnTick(ctx, w)
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected no eat when food is not in hotbar, got %d", len(ctx.toServer))
	}

	// Food in hotbar, but hunger above threshold.
	w.Inventory[2] = item(12, 8)
	w.Self.Hunger = 15
	_ = mod.OnTick(ctx, w)
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected no eat when hunger > threshold")
	}

	// Dead player skips eating.
	w.Self.Hunger = 5
	w.Self.Dead = true
	_ = mod.OnTick(ctx, w)
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected no eat while dead")
	}

	// Disable mid-eat releases and restores original slot.
	w.Self.Dead = false
	w.Self.HeldSlot = 1
	_ = mod.OnTick(ctx, w)
	_ = m.SetEnabled("autoeat", false)
	txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
	if len(txs) != 1 {
		t.Fatalf("expected release transaction on disable, got %d", len(txs))
	}
	rel := txs[0].TransactionData.(*protocol.ReleaseItemTransactionData)
	if rel.ActionType != protocol.ReleaseItemActionRelease {
		t.Fatalf("expected ReleaseItemActionRelease on disable, got %d", rel.ActionType)
	}
	srvMob := sentTo[*packet.MobEquipment](ctx.toServer)
	if len(srvMob) != 2 || srvMob[1].HotBarSlot != 1 {
		t.Fatalf("expected slot restored to 1 on disable, got %+v", srvMob)
	}
}

// lastSlotTo returns the hotbar slot most recently selected by packets in pks: PlayerHotbar
// (what the client obeys) or MobEquipment, whichever came last.
func lastSlotTo(pks []packet.Packet) int {
	slot := -1
	for _, pk := range pks {
		switch p := pk.(type) {
		case *packet.PlayerHotBar:
			slot = int(p.SelectedHotBarSlot)
		case *packet.MobEquipment:
			slot = int(p.HotBarSlot)
		}
	}
	return slot
}

// Eating several times in a row (still hungry after one bite) must still put the original item
// back at the end, not leave the food selected.
func TestAutoEatRestoresOriginalSlotAfterRepeatedEating(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	w.Inventory[0] = item(11, 1)  // diamond_sword
	w.Inventory[3] = item(12, 16) // cooked_beef
	w.Self.HeldSlot = 0
	w.Self.Hunger = 4

	mod := NewAutoEat()
	m := NewManager(ctx, w, "", []Module{mod})
	_ = m.SetEnabled("autoeat", true)

	eatOnce := func() {
		for range 33 + 10 { // start + 32-tick eat + cooldown
			_ = mod.OnTick(ctx, w)
		}
	}
	eatOnce()
	if got := lastSlotTo(ctx.toClient); got != 0 {
		t.Fatalf("after first bite client slot = %d, want 0", got)
	}
	w.Self.Hunger = 9 // still hungry: eats again
	eatOnce()
	if n := len(sentTo[*packet.InventoryTransaction](ctx.toServer)); n != 2 {
		t.Fatalf("expected 2 bites, got %d", n)
	}
	if got := lastSlotTo(ctx.toClient); got != 0 {
		t.Fatalf("after second bite client slot = %d, want 0 (sword)", got)
	}
	if got := lastSlotTo(ctx.toServer); got != 0 {
		t.Fatalf("after second bite server slot = %d, want 0", got)
	}
	if w.Self.HeldSlot != 0 {
		t.Fatalf("tracked held slot = %d, want 0", w.Self.HeldSlot)
	}
	if ph := sentTo[*packet.PlayerHotBar](ctx.toClient); len(ph) == 0 || !ph[len(ph)-1].SelectHotBarSlot {
		t.Fatalf("client must get a PlayerHotbar select so it actually switches: %+v", ph)
	}
}

// If the player picks another slot while eating, don't yank them back to the old one.
func TestAutoEatRespectsManualSlotChangeWhileEating(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	w.Inventory[0] = item(11, 1)
	w.Inventory[3] = item(12, 16)
	w.Self.HeldSlot = 0
	w.Self.Hunger = 4

	mod := NewAutoEat()
	m := NewManager(ctx, w, "", []Module{mod})
	_ = m.SetEnabled("autoeat", true)
	_ = mod.OnTick(ctx, w) // start eating, slot 3
	m.HandleClient(&packet.MobEquipment{EntityRuntimeID: w.Self.RuntimeID, HotBarSlot: 5, InventorySlot: 5, WindowID: protocol.WindowIDInventory})
	before := len(ctx.toClient)
	for range 40 {
		_ = mod.OnTick(ctx, w)
	}
	for _, pk := range ctx.toClient[before:] {
		if p, ok := pk.(*packet.PlayerHotBar); ok {
			t.Fatalf("switched slot after manual change: %+v", p)
		}
		if p, ok := pk.(*packet.MobEquipment); ok {
			t.Fatalf("switched slot after manual change: %+v", p)
		}
	}
}

// While DiamondMiner runs it eats by itself (standing still, skipping risky foods); AutoEat waits.
func TestAutoEatLeavesEatingToTheMiner(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	w.Inventory[3] = item(12, 16) // cooked_beef
	w.Self.Hunger = 6
	mod := NewAutoEat()
	m := NewManager(ctx, w, "", []Module{mod})
	_ = m.SetEnabled("autoeat", true)
	w.Self.setToolJob(toolJobMiner, true)
	for range 20 {
		_ = mod.OnTick(ctx, w)
	}
	if n := len(sentTo[*packet.MobEquipment](ctx.toServer)); n != 0 || mod.state != autoeatIdle {
		t.Fatalf("AutoEat started eating (%d slot switches) while the miner runs", n)
	}
	w.Self.setToolJob(toolJobMiner, false)
	_ = mod.OnTick(ctx, w)
	if eq := sentTo[*packet.MobEquipment](ctx.toServer); len(eq) != 1 || eq[0].HotBarSlot != 3 {
		t.Fatalf("after the miner stopped: %+v, want a switch to the food in slot 3", eq)
	}
}
