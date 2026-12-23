package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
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

// AFK at a mob farm: AutoShield swaps a shield in and out while AutoEat eats, and the real client
// echoes every slot switch a tick late. AutoEat must still end back on the sword.
func TestAutoEatSwitchesBackToSwordDespiteLateClientEchoes(t *testing.T) {
	w := shieldTestWorld()
	w.ItemNames[9] = "minecraft:cooked_beef"
	w.Offhand = item(2, 1)      // totem stays in the offhand
	w.Inventory[0] = item(3, 1) // sword
	w.Inventory[3] = item(9, 16)
	w.Inventory[4] = item(1, 1) // shield
	w.Self.HeldSlot = 0
	w.Self.Hunger = 20
	ctx := &fakeCtx{}
	as, ae := NewAutoShield(), NewAutoEat()
	m := NewManager(ctx, w, "", []Module{as, ae})
	defer m.Stop()
	_ = m.SetEnabled("autoshield", true)
	_ = m.SetEnabled("autoeat", true)
	eye := mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}
	arrow := func() {
		m.HandleServer(&packet.AddActor{EntityRuntimeID: 50, EntityUniqueID: 50, EntityType: "minecraft:arrow",
			Position: mgl32.Vec3{0.5, 65.0, -4.5}, Velocity: mgl32.Vec3{0, 0, 1.0}})
	}

	type echo struct {
		slot byte
		due  uint64
	}
	var pending []echo
	seen := 0
	ate := false
	for tick := uint64(1); tick < 100; tick++ {
		switch tick {
		case 5, 30: // an arrow flies in: shield up
			arrow()
		case 10:
			w.Self.Hunger = 10
		case 20, 32:
			m.HandleServer(&packet.RemoveActor{EntityUniqueID: 50})
		}
		m.tickOnce()
		// The client answers each PlayerHotBar with its own MobEquipment one tick later.
		for ; seen < len(ctx.toClient); seen++ {
			if hb, ok := ctx.toClient[seen].(*packet.PlayerHotBar); ok {
				pending = append(pending, echo{byte(hb.SelectedHotBarSlot), tick + 1})
			}
		}
		for len(pending) > 0 && pending[0].due <= tick {
			e := pending[0]
			pending = pending[1:]
			if _, drop := m.HandleClient(&packet.MobEquipment{EntityRuntimeID: 1, HotBarSlot: e.slot, InventorySlot: e.slot, WindowID: protocol.WindowIDInventory}); !drop {
				t.Fatalf("tick %d: echo of our own switch to slot %d reached the server", tick, e.slot)
			}
		}
		m.HandleClient(authInput(eye, tick))
		if ae.state == autoeatEating {
			ate = true
			if !w.Self.Eating || w.Self.HeldSlot != 3 {
				t.Fatalf("tick %d: lost the food slot mid-meal (eating=%v held=%d)", tick, w.Self.Eating, w.Self.HeldSlot)
			}
		}
		if ate && ae.state == autoeatIdle {
			w.Self.Hunger = 20 // fed
		}
	}
	if !ate {
		t.Fatal("never ate")
	}
	if w.Self.HeldSlot != 0 || w.Self.SlotBorrowed() {
		t.Fatalf("ended on slot %d (borrowed=%v), want the sword in slot 0", w.Self.HeldSlot, w.Self.SlotBorrowed())
	}
}

func TestClientSlotPickAfterOurSwitchStillCounts(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	w.Inventory[0] = item(11, 1)
	w.Inventory[3] = item(12, 16)
	m := NewManager(ctx, w, "", nil)
	defer m.Stop()

	equipHotbarSlot(ctx, w, 3)
	// The player presses slot 5 before the echo: that is a real pick and goes through.
	if _, drop := m.HandleClient(&packet.MobEquipment{EntityRuntimeID: 1, HotBarSlot: 5, WindowID: protocol.WindowIDInventory}); drop || w.Self.HeldSlot != 5 {
		t.Fatalf("player's own pick dropped=%v held=%d, want forwarded and held=5", drop, w.Self.HeldSlot)
	}
	// The late echo of our switch to 3 is swallowed and does not undo the player's pick.
	if _, drop := m.HandleClient(&packet.MobEquipment{EntityRuntimeID: 1, HotBarSlot: 3, WindowID: protocol.WindowIDInventory}); !drop || w.Self.HeldSlot != 5 {
		t.Fatalf("stale echo dropped=%v held=%d, want dropped and held=5", drop, w.Self.HeldSlot)
	}
	// With nothing pending, picking slot 3 is the player's again.
	if _, drop := m.HandleClient(&packet.MobEquipment{EntityRuntimeID: 1, HotBarSlot: 3, WindowID: protocol.WindowIDInventory}); drop || w.Self.HeldSlot != 3 {
		t.Fatalf("second pick of slot 3 dropped=%v held=%d, want forwarded", drop, w.Self.HeldSlot)
	}
	// An echo that never came expires: a later pick of that slot is the player's.
	equipHotbarSlot(ctx, w, 7)
	w.Self.equipEchoes[0].at = w.Self.equipEchoes[0].at.Add(-2 * equipEchoTTL)
	if _, drop := m.HandleClient(&packet.MobEquipment{EntityRuntimeID: 1, HotBarSlot: 7, WindowID: protocol.WindowIDInventory}); drop {
		t.Fatal("pick of slot 7 swallowed by an expired echo")
	}
}

func TestAutoEatKeepsPreciousFoodForLast(t *testing.T) {
	w := testWorld()
	w.ItemNames[40], w.ItemNames[41] = "minecraft:enchanted_golden_apple", "minecraft:bread"
	w.Inventory[0], w.Inventory[5] = item(40, 1), item(41, 3)
	if slot, _, ok := autoeatFindAllowedFood(w, nil); !ok || slot != 5 {
		t.Fatalf("slot %d ok=%v, want the bread in slot 5", slot, ok)
	}
	if slot, _, ok := autoeatFindAllowedFood(w, map[string]bool{"minecraft:enchanted_golden_apple": true}); !ok || slot != 0 {
		t.Fatalf("slot %d ok=%v, want the one allowed food", slot, ok)
	}
	w.Inventory[5] = item(13, 1) // cobblestone
	w.Self.Hunger = 7
	if _, _, ok := autoeatFindAllowedFood(w, nil); ok {
		t.Fatal("spent the apple while there is still hunger to sprint")
	}
	w.Self.Hunger = 6
	if slot, _, ok := autoeatFindAllowedFood(w, nil); !ok || slot != 0 {
		t.Fatalf("slot %d ok=%v, want the apple when nothing else is left", slot, ok)
	}
	if _, _, ok := autoeatFindAllowedFood(w, map[string]bool{"minecraft:bread": true}); ok {
		t.Fatal("ate a food that is not allowed")
	}
}
