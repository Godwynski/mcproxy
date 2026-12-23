package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// BDS 1.26 reports pickups as server->client InventoryTransaction actions; the world must follow them.
func TestWorldTracksServerInventoryTransactions(t *testing.T) {
	w := testWorld()
	tx := &packet.InventoryTransaction{Actions: []protocol.InventoryAction{
		{SourceType: protocol.InventoryActionSourceContainer, WindowID: protocol.Option(int8(protocol.WindowIDInventory)), InventorySlot: 2, NewItem: item(13, 26)},
		{SourceType: protocol.InventoryActionSourceContainer, WindowID: protocol.Option(int8(protocol.WindowIDOffHand)), InventorySlot: 0, NewItem: item(10, 1)},
		// Ignored: world-interaction source, missing window, and an out-of-range slot.
		{SourceType: protocol.InventoryActionSourceWorld, WindowID: protocol.Option(int8(protocol.WindowIDInventory)), InventorySlot: 3, NewItem: item(11, 1)},
		{SourceType: protocol.InventoryActionSourceContainer, InventorySlot: 4, NewItem: item(11, 1)},
		{SourceType: protocol.InventoryActionSourceContainer, WindowID: protocol.Option(int8(protocol.WindowIDInventory)), InventorySlot: 99, NewItem: item(11, 1)},
	}}
	w.ObserveServer(tx)
	if got := w.ItemName(w.Inventory[2]); got != "minecraft:cobblestone" || w.Inventory[2].Stack.Count != 26 {
		t.Fatalf("slot 2 = %s x%d, want cobblestone x26", got, w.Inventory[2].Stack.Count)
	}
	if got := w.ItemName(w.Offhand); got != "minecraft:totem_of_undying" {
		t.Fatalf("offhand = %q", got)
	}
	for _, s := range []int{3, 4} {
		if w.Inventory[s].Stack.Count != 0 {
			t.Fatalf("slot %d changed by an ignored action: %+v", s, w.Inventory[s])
		}
	}
	if len(w.Inventory) > 36 {
		t.Fatalf("inventory grew past 36: %d", len(w.Inventory))
	}
}

func TestWorldTracksArmourWear(t *testing.T) {
	w := testWorld()
	fresh := map[string]any{"Damage": int32(2), "ench": []any{}}
	piece := item(13, 1)
	piece.Stack.NBTData = fresh
	w.Armour = []protocol.ItemInstance{{}, piece, item(13, 1), {}}
	wear := func(slot int32, damage int16) {
		w.ObserveServer(&packet.PlayerArmourDamage{List: []protocol.PlayerArmourDamageEntry{{ArmourSlot: slot, Damage: damage}}})
	}
	wear(1, 7)
	wear(2, 1)
	if got := w.Armour[1].Stack.NBTData; got["Damage"] != int32(7) || got["ench"] == nil {
		t.Errorf("chest piece %v, want 7 damage and its enchantments", got)
	}
	if got := w.Armour[2].Stack.NBTData["Damage"]; got != int32(1) {
		t.Errorf("leggings damage %v, want 1", got)
	}
	if fresh["Damage"] != int32(2) {
		t.Error("changed the map of the packet that brought the item")
	}
	wear(0, 5) // nothing worn there
	wear(4, 5) // the body slot
	wear(-1, 5)
	if w.Armour[0].Stack.NBTData != nil || len(w.Armour) != 4 {
		t.Errorf("wear on an empty or unknown slot changed the armour: %+v", w.Armour)
	}
}
