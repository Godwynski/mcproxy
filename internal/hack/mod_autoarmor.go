package hack

import (
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var autoarmorSuffixes = [4]string{"_helmet", "_chestplate", "_leggings", "_boots"}

// autoarmorMaterials holds the armor points of a helmet, chestplate, leggings and boots, then the
// order of the materials (toughness, durability) that decides between equal points.
var autoarmorMaterials = map[string][5]int{
	"leather": {1, 3, 2, 1, 1}, "golden": {2, 5, 3, 1, 2}, "copper": {2, 4, 3, 1, 3}, "chainmail": {2, 5, 4, 1, 4},
	"iron": {2, 6, 5, 2, 5}, "diamond": {3, 8, 6, 3, 6}, "netherite": {3, 8, 6, 3, 7},
}

// autoarmorScore rates name for the armor slot (0 = helmet..3 = boots), or 0 when the item does
// not fit that slot. A turtle helmet counts as iron.
func autoarmorScore(name string, slot int) int {
	name = strings.TrimPrefix(name, "minecraft:")
	if slot == 0 && name == "turtle_helmet" {
		name = "iron_helmet"
	}
	mat, ok := strings.CutSuffix(name, autoarmorSuffixes[slot])
	if !ok {
		return 0
	}
	stats := autoarmorMaterials[mat]
	return stats[slot]*10 + stats[4]
}

// autoarmorPieceScore adds Protection, one level of which blocks as much damage as one armor point.
func autoarmorPieceScore(w *World, it protocol.ItemInstance, slot int) int {
	score := autoarmorScore(w.ItemName(it), slot)
	if score > 0 {
		score += int(itemEnchants(it)[enchantProtection]) * 10
	}
	return score
}

type autoarmorSwap struct {
	slot, invSlot  int
	oldInv, oldArm protocol.ItemInstance
}

// AutoArmor swaps better armor pieces from the inventory onto the player.
type AutoArmor struct {
	*Base
	delay      *IntSetting
	keepElytra *BoolSetting
	ticks      int
	pending    map[int32]autoarmorSwap
}

func init() { Register(func() Module { return NewAutoArmor() }) }

// NewAutoArmor returns a disabled AutoArmor module.
func NewAutoArmor() *AutoArmor {
	b := NewBase("autoarmor", "AutoArmor", CatPlayer, "Automatically equips the best armor from the inventory.")
	return &AutoArmor{
		Base:       b,
		delay:      b.Int("delay", "Delay (ticks)", 10, 2, 40),
		keepElytra: b.Bool("keepelytra", "Keep elytra", true),
		pending:    map[int32]autoarmorSwap{},
	}
}

func (m *AutoArmor) OnDisable(Ctx, *World) error {
	m.ticks = 0
	return nil
}

func (m *AutoArmor) rollback(ctx Ctx, w *World, sw autoarmorSwap) {
	if sw.invSlot < len(w.Inventory) {
		w.Inventory[sw.invSlot] = sw.oldInv
	}
	w.Armour[sw.slot] = sw.oldArm
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(sw.invSlot), NewItem: sw.oldInv})
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDArmour, Slot: uint32(sw.slot), NewItem: sw.oldArm})
}

func (m *AutoArmor) OnTick(ctx Ctx, w *World) error {
	if w.Self.Dead || len(m.pending) > 0 {
		return nil
	}
	if m.ticks > 0 {
		m.ticks--
		return nil
	}
	m.ticks = m.delay.Value - 1
	for len(w.Armour) < 4 {
		w.Armour = append(w.Armour, protocol.ItemInstance{})
	}

	for slot := range 4 {
		curName := w.ItemName(w.Armour[slot])
		// Never take the elytra off mid-glide, whatever the setting says.
		if slot == 1 && (m.keepElytra.Value || w.Self.Gliding) && strings.TrimPrefix(curName, "minecraft:") == "elytra" {
			continue
		}
		if itemEnchants(w.Armour[slot])[enchantBinding] > 0 {
			continue // cursed: the server never lets it come off
		}
		best, bestScore := -1, autoarmorPieceScore(w, w.Armour[slot], slot)
		for i, it := range w.Inventory {
			if i >= 36 {
				break
			}
			if itemEnchants(it)[enchantBinding] > 0 {
				continue
			}
			if s := autoarmorPieceScore(w, it, slot); s > bestScore {
				best, bestScore = i, s
			}
		}
		if best >= 0 {
			return m.swap(ctx, w, slot, best)
		}
	}
	return nil
}

func (m *AutoArmor) swap(ctx Ctx, w *World, slot, invSlot int) error {
	piece, old := w.Inventory[invSlot], w.Armour[slot]
	srcContainer := byte(protocol.ContainerInventory)
	if invSlot < 9 {
		srcContainer = protocol.ContainerHotBar
	}
	src := protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: srcContainer},
		Slot:           byte(invSlot),
		StackNetworkID: piece.StackNetworkID,
	}
	dst := protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: protocol.ContainerArmor},
		Slot:           byte(slot),
		StackNetworkID: old.StackNetworkID,
	}
	var act protocol.StackRequestAction
	if old.Stack.Count > 0 && old.Stack.NetworkID != 0 {
		act = &protocol.SwapStackRequestAction{Source: src, Destination: dst}
	} else {
		a := &protocol.PlaceStackRequestAction{}
		a.Count, a.Source, a.Destination = 1, src, dst
		act = a
	}

	reqID := w.Inv.NextRequestID()
	finish := func(ok bool, r protocol.ItemStackResponse) {
		sw, mine := m.pending[reqID]
		if !mine {
			return
		}
		delete(m.pending, reqID)
		if ok {
			w.applyStackSlots(ctx, r)
		} else {
			m.ticks = refusedRetryTicks
			m.rollback(ctx, w, sw)
		}
	}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: reqID, Actions: []protocol.StackRequestAction{act}},
		func() { finish(false, protocol.ItemStackResponse{}) },
		func(r protocol.ItemStackResponse) { finish(r.Status == protocol.ItemStackResponseStatusOK, r) }); err != nil {
		return err
	}
	if m.pending == nil {
		m.pending = map[int32]autoarmorSwap{}
	}
	m.pending[reqID] = autoarmorSwap{slot: slot, invSlot: invSlot, oldInv: piece, oldArm: old}
	w.Inventory[invSlot], w.Armour[slot] = old, piece

	if err := ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(invSlot), NewItem: old}); err != nil {
		return err
	}
	return ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDArmour, Slot: uint32(slot), NewItem: piece})
}
