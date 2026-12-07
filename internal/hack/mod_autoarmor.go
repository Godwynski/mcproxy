package hack

import (
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var autoarmorSuffixes = [4]string{"_helmet", "_chestplate", "_leggings", "_boots"}

var autoarmorMaterials = map[string]int{
	"leather": 1, "golden": 2, "chainmail": 3, "iron": 4, "diamond": 5, "netherite": 6,
}

// autoarmorScore returns the material score of name for the armor slot (0 = helmet..3 = boots),
// or 0 when the item does not fit that slot. A turtle helmet counts as iron.
func autoarmorScore(name string, slot int) int {
	name = strings.TrimPrefix(name, "minecraft:")
	if slot == 0 && name == "turtle_helmet" {
		return 4
	}
	mat, ok := strings.CutSuffix(name, autoarmorSuffixes[slot])
	if !ok {
		return 0
	}
	return autoarmorMaterials[mat]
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
	nextID     int32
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
		nextID:     -2001,
		pending:    map[int32]autoarmorSwap{},
	}
}

func (m *AutoArmor) OnDisable(Ctx, *World) error {
	m.ticks = 0
	return nil
}

func (m *AutoArmor) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.ItemStackResponse)
	if !ok || len(m.pending) == 0 {
		return pk, false
	}
	var kept []protocol.ItemStackResponse
	changed := false
	for _, r := range p.Responses {
		sw, mine := m.pending[r.RequestID]
		if !mine {
			kept = append(kept, r)
			continue
		}
		delete(m.pending, r.RequestID)
		changed = true
		if r.Status != protocol.ItemStackResponseStatusOK {
			m.rollback(ctx, w, sw)
		}
	}
	if !changed {
		return pk, false
	}
	if len(kept) == 0 {
		return nil, true
	}
	p.Responses = kept
	return p, false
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
		if slot == 1 && m.keepElytra.Value && strings.TrimPrefix(curName, "minecraft:") == "elytra" {
			continue
		}
		best, bestScore := -1, autoarmorScore(curName, slot)
		for i, it := range w.Inventory {
			if i >= 36 {
				break
			}
			if s := autoarmorScore(w.ItemName(it), slot); s > bestScore {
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

	reqID := m.nextID
	m.nextID -= 2
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: reqID, Actions: []protocol.StackRequestAction{act}}, func() {
		if sw, ok := m.pending[reqID]; ok {
			delete(m.pending, reqID)
			m.rollback(ctx, w, sw)
		}
	}); err != nil {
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
