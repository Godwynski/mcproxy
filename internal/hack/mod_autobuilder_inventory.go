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

func (m *AutoBuilder) takeRequestID() int32 {
	id := m.nextReqID
	m.nextReqID -= 2
	return id
}

// A sent request outlives a pause or emergency stop. Keep reconciling that request without
// scheduling new actions so the client does not see an unsolicited server response.
func (m *AutoBuilder) handlePendingServer(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.ItemStackResponse)
	move := m.pendingInv
	if !ok || move == nil {
		return pk, false
	}
	for i, response := range p.Responses {
		if response.RequestID != move.id {
			continue
		}
		m.pendingInv = nil
		if response.Status == protocol.ItemStackResponseStatusOK {
			move.apply(ctx, w, response)
		}
		if move.finished != nil {
			move.finished(response.Status == protocol.ItemStackResponseStatusOK)
		}
		if len(p.Responses) == 1 {
			return nil, true
		}
		out := *p
		out.Responses = append(append([]protocol.ItemStackResponse(nil), p.Responses[:i]...), p.Responses[i+1:]...)
		return &out, false
	}
	return pk, false
}

func (b *AutoBuilder) sendBuilderTransfer(ctx Ctx, move *builderInventoryMove, action protocol.StackRequestAction) bool {
	if b.pendingInv != nil || ctx == nil {
		return false
	}
	req := protocol.ItemStackRequest{RequestID: move.id, Actions: []protocol.StackRequestAction{action}}
	if err := ctx.SendToServer(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{req}}); err != nil {
		return false
	}
	b.pendingInv = move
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
