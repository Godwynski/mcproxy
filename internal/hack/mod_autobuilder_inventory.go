package hack

import (
	"slices"

	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func builderSameStack(a, b protocol.ItemInstance) bool {
	return a.Stack.ItemType == b.Stack.ItemType && a.Stack.BlockRuntimeID == b.Stack.BlockRuntimeID &&
		len(a.Stack.NBTData) == 0 && len(b.Stack.NBTData) == 0 &&
		slices.Equal(a.Stack.CanBePlacedOn, b.Stack.CanBePlacedOn) && slices.Equal(a.Stack.CanBreak, b.Stack.CanBreak)
}

func builderInventoryDestination(w *World, incoming protocol.ItemInstance, count int) (int, int) {
	limit := mcstructure.VanillaStackSize(w.ItemName(incoming))
	if limit > 1 {
		for i, stack := range w.Inventory[:min(36, len(w.Inventory))] {
			if stack.Stack.Count != 0 && stack.StackNetworkID > 0 && builderSameStack(stack, incoming) && int(stack.Stack.Count) < limit {
				return i, min(count, limit-int(stack.Stack.Count))
			}
		}
	}
	return builderFreeSlot(w), count
}

type builderInventoryMove struct {
	id        int32
	inventory map[byte]protocol.ItemInstance
	container map[byte]protocol.ItemInstance
	window    byte
	deadline  uint64
	finished  func(bool)
}

// finishMove settles the server's answer to move's request. The answer arrives even after a pause or
// emergency stop; InvScreen keeps it from the client either way.
func (m *AutoBuilder) finishMove(ctx Ctx, w *World, move *builderInventoryMove, r protocol.ItemStackResponse) {
	if m.pendingInv != move {
		return
	}
	m.pendingInv = nil
	ok := r.Status == protocol.ItemStackResponseStatusOK
	if ok {
		move.apply(ctx, w, r)
	} else {
		m.storage.refused++
	}
	if move.finished != nil {
		move.finished(ok)
	}
}

func (b *AutoBuilder) sendBuilderTransfer(ctx Ctx, w *World, move *builderInventoryMove, action protocol.StackRequestAction) bool {
	if b.pendingInv != nil || ctx == nil {
		return false
	}
	req := protocol.ItemStackRequest{RequestID: move.id, Actions: []protocol.StackRequestAction{action}}
	if err := ctx.SendToServer(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{req}}); err != nil {
		return false
	}
	b.pendingInv = move
	w.Inv.Expect(move.id, func(r protocol.ItemStackResponse) { b.finishMove(ctx, w, move, r) })
	return true
}

func (move *builderInventoryMove) apply(ctx Ctx, w *World, response protocol.ItemStackResponse) {
	for _, container := range response.ContainerInfo {
		window, slots, expected := byte(protocol.WindowIDInventory), w.Inventory, move.inventory
		switch container.Container.ContainerID {
		case protocol.ContainerCombinedHotBarAndInventory, protocol.ContainerHotBar, protocol.ContainerInventory:
		default:
			if w.Container == nil || w.Container.WindowID != move.window {
				continue
			}
			if container.Container.ContainerID != w.Container.StackContainer().ContainerID &&
				(w.Container.Type != protocol.ContainerTypeFurnace || builderFurnaceSlot(container.Container.ContainerID) < 0) {
				continue
			}
			window, slots, expected = move.window, w.Container.Content, move.container
		}
		for _, slot := range container.SlotInfo {
			index := slot.Slot
			if furnaceSlot := builderFurnaceSlot(container.Container.ContainerID); window != protocol.WindowIDInventory && furnaceSlot >= 0 {
				index = byte(furnaceSlot)
			}
			item, expected := expected[index]
			if !expected || int(index) >= len(slots) {
				continue
			}
			if slot.Count == 0 {
				item = protocol.ItemInstance{}
			} else {
				item.Stack.Count, item.StackNetworkID = uint16(slot.Count), slot.StackNetworkID
			}
			slots[index] = item
			if ctx != nil {
				_ = ctx.SendToClient(&packet.InventorySlot{WindowID: uint32(window), Slot: uint32(index), NewItem: item})
			}
		}
	}
}
