package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const autototemItemName = "minecraft:totem_of_undying"

// AutoTotem moves a totem of undying from the inventory into an empty offhand.
type AutoTotem struct {
	*Base
	cooldown int
	pending  map[int32]func()
}

func init() { Register(func() Module { return NewAutoTotem() }) }

// NewAutoTotem returns a disabled AutoTotem module.
func NewAutoTotem() *AutoTotem {
	return &AutoTotem{
		Base:    NewBase("autototem", "AutoTotem", CatCombat, "Automatically moves a totem of undying into an empty offhand."),
		pending: map[int32]func(){},
	}
}

func (m *AutoTotem) OnDisable(Ctx, *World) error {
	m.cooldown = 0
	return nil
}

func (m *AutoTotem) OnTick(ctx Ctx, w *World) error {
	if w.Self.Dead {
		return nil
	}
	if m.cooldown > 0 {
		m.cooldown--
		return nil
	}
	if w.Offhand.Stack.Count > 0 && w.Offhand.Stack.NetworkID != 0 {
		return nil
	}

	slot := -1
	var totem protocol.ItemInstance
	for i, it := range w.Inventory {
		if i >= 36 {
			break
		}
		if w.ItemName(it) == autototemItemName {
			slot = i
			totem = it
			break
		}
	}
	if slot < 0 {
		return nil
	}

	srcContainer := byte(protocol.ContainerInventory)
	if slot < 9 {
		srcContainer = protocol.ContainerHotBar
	}
	reqID := w.Inv.NextRequestID()
	if m.pending == nil {
		m.pending = map[int32]func(){}
	}
	m.cooldown = 9

	act := &protocol.PlaceStackRequestAction{}
	act.Count = byte(totem.Stack.Count)
	act.Source = protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: srcContainer},
		Slot:           byte(slot),
		StackNetworkID: totem.StackNetworkID,
	}
	act.Destination = protocol.StackRequestSlotInfo{
		Container: protocol.FullContainerName{ContainerID: protocol.ContainerOffhand},
		Slot:      1,
	}

	undo := func() {
		delete(m.pending, reqID)
		w.Inventory[slot], w.Offhand = totem, protocol.ItemInstance{}
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(slot), NewItem: totem})
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDOffHand, Slot: 0})
	}
	m.pending[reqID] = undo
	done := func(r protocol.ItemStackResponse) {
		if _, mine := m.pending[reqID]; !mine {
			return
		}
		if r.Status != protocol.ItemStackResponseStatusOK {
			undo()
			return
		}
		delete(m.pending, reqID)
		w.applyStackSlots(ctx, r)
	}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: reqID, Actions: []protocol.StackRequestAction{act}}, undo, done); err != nil {
		delete(m.pending, reqID)
		return err
	}

	w.Inventory[slot] = protocol.ItemInstance{}
	w.Offhand = totem

	if err := ctx.SendToClient(&packet.InventorySlot{
		WindowID: protocol.WindowIDInventory,
		Slot:     uint32(slot),
		NewItem:  protocol.ItemInstance{},
	}); err != nil {
		return err
	}
	return ctx.SendToClient(&packet.InventorySlot{
		WindowID: protocol.WindowIDOffHand,
		Slot:     0,
		NewItem:  totem,
	})
}
