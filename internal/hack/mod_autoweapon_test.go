package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func attackTx(slot int32) (*packet.InventoryTransaction, *protocol.UseItemOnEntityTransactionData) {
	d := &protocol.UseItemOnEntityTransactionData{ActionType: protocol.UseItemOnEntityActionAttack, HotBarSlot: slot}
	return &packet.InventoryTransaction{TransactionData: d}, d
}

func weaponWorld() *World {
	w := testWorld()
	w.ItemNames[20] = "minecraft:wooden_sword"
	w.ItemNames[21] = "minecraft:iron_axe"
	w.Inventory[0] = item(13, 1) // cobblestone, held
	w.Inventory[3] = item(20, 1)
	w.Inventory[5] = item(11, 1) // diamond sword
	w.Inventory[7] = item(21, 1)
	return w
}

func TestAutoWeaponSwitchesAndRewrites(t *testing.T) {
	w := weaponWorld()
	m := NewAutoWeapon()
	ctx := &fakeCtx{}
	pk, d := attackTx(0)
	if out, drop := m.OnClientPacket(ctx, w, pk); drop || out != pk {
		t.Fatal("packet dropped")
	}
	if d.HotBarSlot != 5 || d.HeldItem.Stack.NetworkID != 11 || w.Self.HeldSlot != 5 {
		t.Fatalf("slot=%d item=%d held=%d", d.HotBarSlot, d.HeldItem.Stack.NetworkID, w.Self.HeldSlot)
	}
	for name, pks := range map[string][]packet.Packet{"server": ctx.toServer, "client": ctx.toClient} {
		me := sentTo[*packet.MobEquipment](pks)
		if len(me) != 1 || me[0].HotBarSlot != 5 {
			t.Fatalf("%s equipment = %+v", name, me)
		}
	}
	pk, _ = attackTx(5)
	m.OnClientPacket(ctx, w, pk)
	if len(ctx.toServer) != 1 {
		t.Fatal("re-sent equipment")
	}
}

func TestAutoWeaponIgnoresOtherPackets(t *testing.T) {
	w := weaponWorld()
	m := NewAutoWeapon()
	ctx := &fakeCtx{}
	d := &protocol.UseItemOnEntityTransactionData{ActionType: protocol.UseItemOnEntityActionInteract}
	m.OnClientPacket(ctx, w, &packet.InventoryTransaction{TransactionData: d})
	m.OnClientPacket(ctx, w, &packet.Animate{})
	w.Self.Dead = true
	pk, _ := attackTx(0)
	m.OnClientPacket(ctx, w, pk)
	if len(ctx.toServer)+len(ctx.toClient) != 0 || w.Self.HeldSlot != 0 {
		t.Fatal("unexpected switch")
	}
}

func TestAutoWeaponNoWeaponAndTies(t *testing.T) {
	w := testWorld()
	m := NewAutoWeapon()
	ctx := &fakeCtx{}
	if _, _, ch := m.prepare(ctx, w); ch {
		t.Fatal("switched with no weapon")
	}
	w.ItemNames[20] = "minecraft:wooden_sword"
	w.ItemNames[22] = "minecraft:golden_sword"
	w.Inventory[2], w.Inventory[4] = item(20, 1), item(22, 1) // equal rank
	w.Self.HeldSlot = 4
	if _, _, ch := m.prepare(ctx, w); ch {
		t.Fatal("switched between equal weapons")
	}
	w.Inventory[4] = protocol.ItemInstance{}
	w.Self.HeldSlot = 0
	if s, _, ch := m.prepare(ctx, w); !ch || s != 2 {
		t.Fatalf("slot=%d changed=%v", s, ch)
	}
}

func TestAutoWeaponSwitchback(t *testing.T) {
	for _, on := range []bool{false, true} {
		w := weaponWorld()
		m := NewAutoWeapon()
		m.switchback.Value = on
		ctx := &fakeCtx{}
		m.prepare(ctx, w)
		ctx.toServer = nil
		_ = m.OnTick(ctx, w)
		if on && (w.Self.HeldSlot != 0 || len(sentTo[*packet.MobEquipment](ctx.toServer)) != 1) {
			t.Fatalf("did not switch back, held=%d", w.Self.HeldSlot)
		}
		if !on && (w.Self.HeldSlot != 5 || len(ctx.toServer) != 0) {
			t.Fatal("switched back while disabled")
		}
	}
}

func TestPrepareWeaponHelper(t *testing.T) {
	w := weaponWorld()
	ctx := &fakeCtx{}
	if _, _, ch := prepareWeapon(ctx, w); ch {
		t.Fatal("switched with module inactive")
	}
	m := NewAutoWeapon()
	_ = m.OnEnable(ctx, w)
	s, it, ch := prepareWeapon(ctx, w)
	if !ch || s != 5 || it.Stack.NetworkID != 11 {
		t.Fatalf("got %d %v", s, ch)
	}
	_ = m.OnDisable(ctx, w)
	w.Self.HeldSlot = 0
	if _, _, ch := prepareWeapon(ctx, w); ch {
		t.Fatal("switched after disable")
	}
}

func TestKillAuraAttacksUseAutoWeapon(t *testing.T) {
	w, ctx := weaponWorld(), &fakeCtx{}
	spawnMob(w, 3, "minecraft:zombie", w.Self.Pos)
	zombie := w.Entities[3]

	// AutoWeapon off: the attack uses whatever is held, no swap.
	if err := attackEntity(ctx, w, zombie, false); err != nil {
		t.Fatal(err)
	}
	tx := sentTo[*packet.InventoryTransaction](ctx.toServer)
	if d := tx[0].TransactionData.(*protocol.UseItemOnEntityTransactionData); d.HotBarSlot != 0 || len(sentTo[*packet.MobEquipment](ctx.toServer)) != 0 {
		t.Fatalf("AutoWeapon off: slot %d, equipment %d", d.HotBarSlot, len(sentTo[*packet.MobEquipment](ctx.toServer)))
	}

	// AutoWeapon on: the swap reaches the server before the attack, which names the sword.
	m := NewAutoWeapon()
	_ = m.OnEnable(ctx, w)
	t.Cleanup(func() { _ = m.OnDisable(ctx, w) })
	ctx.toServer = nil
	if err := attackEntity(ctx, w, zombie, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := ctx.toServer[0].(*packet.MobEquipment); !ok {
		t.Fatalf("first packet = %T, want the weapon swap before the attack", ctx.toServer[0])
	}
	d := sentTo[*packet.InventoryTransaction](ctx.toServer)[0].TransactionData.(*protocol.UseItemOnEntityTransactionData)
	if d.HotBarSlot != 5 || d.HeldItem.Stack.NetworkID != 11 {
		t.Fatalf("attack slot %d item %d, want diamond sword in slot 5", d.HotBarSlot, d.HeldItem.Stack.NetworkID)
	}

	// Disabled again: no more swaps.
	_ = m.OnDisable(ctx, w)
	w.Self.HeldSlot = 0
	ctx.toServer = nil
	_ = attackEntity(ctx, w, zombie, false)
	if len(sentTo[*packet.MobEquipment](ctx.toServer)) != 0 {
		t.Fatal("swapped weapons after AutoWeapon was disabled")
	}
}

func TestAutoWeaponCountsSharpness(t *testing.T) {
	w := weaponWorld()
	w.ItemNames[22] = "minecraft:copper_sword"
	w.Inventory[2] = enchantedItem(22, 0, [2]int16{enchantSharpness, 2}) // 6 + 2.5 beats the diamond sword's 8
	if got := NewAutoWeapon().best(w); got != 2 {
		t.Fatalf("best = %d, want the Sharpness II copper sword", got)
	}
	w.Inventory[2] = enchantedItem(22, 0, [2]int16{enchantSharpness, 1}) // 7.25 does not
	if got := NewAutoWeapon().best(w); got != 5 {
		t.Fatalf("best = %d, want the diamond sword", got)
	}
}
