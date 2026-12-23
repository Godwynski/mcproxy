package hack

import (
	"fmt"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const maxPendingStackReqs = 64

type stackSlotKind uint8

const (
	stackSlotInventory stackSlotKind = iota + 1
	stackSlotOffhand
	stackSlotArmour
	stackSlotCursor
	stackSlotContainer
)

type stackSlotRef struct {
	kind stackSlotKind
	idx  int
}

type stackSlotUndo struct {
	ref  stackSlotRef
	prev protocol.ItemInstance
}

func (w *World) resolveStackSlot(c protocol.FullContainerName, slot byte) (stackSlotRef, *protocol.ItemInstance, bool) {
	switch c.ContainerID {
	case protocol.ContainerHotBar:
		if slot < 9 {
			w.ensureInvSlot(int(slot))
			return stackSlotRef{stackSlotInventory, int(slot)}, &w.Inventory[slot], true
		}
	case protocol.ContainerInventory, protocol.ContainerCombinedHotBarAndInventory:
		if slot < 36 {
			w.ensureInvSlot(int(slot))
			return stackSlotRef{stackSlotInventory, int(slot)}, &w.Inventory[slot], true
		}
	case protocol.ContainerOffhand:
		if slot <= 1 {
			return stackSlotRef{stackSlotOffhand, 0}, &w.Offhand, true
		}
	case protocol.ContainerArmor:
		if slot < 4 {
			for len(w.Armour) <= int(slot) {
				w.Armour = append(w.Armour, protocol.ItemInstance{})
			}
			return stackSlotRef{stackSlotArmour, int(slot)}, &w.Armour[slot], true
		}
	case protocol.ContainerCursor:
		if slot == 0 {
			return stackSlotRef{stackSlotCursor, 0}, &w.cursor, true
		}
	default:
		if w.Container != nil && (c.ContainerID == w.Container.FullContainer.ContainerID ||
			c.ContainerID == protocol.ContainerLevelEntity ||
			c.ContainerID == protocol.ContainerBarrel ||
			c.ContainerID == protocol.ContainerShulkerBox) {
			if int(slot) < len(w.Container.Content) {
				return stackSlotRef{stackSlotContainer, int(slot)}, &w.Container.Content[slot], true
			}
		}
	}
	return stackSlotRef{}, nil, false
}

func (w *World) ensureInvSlot(idx int) {
	for len(w.Inventory) <= idx {
		w.Inventory = append(w.Inventory, protocol.ItemInstance{})
	}
}

func (w *World) restoreStackSlot(u stackSlotUndo) {
	switch u.ref.kind {
	case stackSlotInventory:
		if u.ref.idx >= 0 && u.ref.idx < len(w.Inventory) {
			w.Inventory[u.ref.idx] = u.prev
		}
	case stackSlotOffhand:
		w.Offhand = u.prev
	case stackSlotArmour:
		if u.ref.idx >= 0 && u.ref.idx < len(w.Armour) {
			w.Armour[u.ref.idx] = u.prev
		}
	case stackSlotCursor:
		w.cursor = u.prev
	case stackSlotContainer:
		if w.Container != nil && u.ref.idx >= 0 && u.ref.idx < len(w.Container.Content) {
			w.Container.Content[u.ref.idx] = u.prev
		}
	}
}

func (w *World) clearPendingStackReqs() {
	w.pendingStackReqs = nil
	w.pendingStackOrder = nil
	w.cursor = protocol.ItemInstance{}
}

// observeStackRequestClient applies client-initiated inventory moves/swaps/drops optimistically
// so w.Inventory stays in sync with zero RTT lag (e.g. moving a pickaxe between hotbar slots),
// while saving undo snapshots to roll back if the server rejects the request.
func (w *World) observeStackRequestClient(p *packet.ItemStackRequest) {
	if p == nil || len(p.Requests) == 0 {
		return
	}
	for _, req := range p.Requests {
		var undo []stackSlotUndo
		seen := make(map[stackSlotRef]bool)
		record := func(ref stackSlotRef, ptr *protocol.ItemInstance) {
			if !seen[ref] {
				seen[ref] = true
				undo = append(undo, stackSlotUndo{ref: ref, prev: *ptr})
			}
		}

		transfer := func(count byte, srcInfo, dstInfo protocol.StackRequestSlotInfo) {
			if count == 0 {
				return
			}
			srcRef, srcPtr, srcOK := w.resolveStackSlot(srcInfo.Container, srcInfo.Slot)
			dstRef, dstPtr, dstOK := w.resolveStackSlot(dstInfo.Container, dstInfo.Slot)
			if !srcOK {
				return
			}
			srcItem := *srcPtr
			if srcItem.Stack.Count == 0 || srcItem.Stack.NetworkID == 0 {
				return
			}
			n := uint16(count)
			if n > srcItem.Stack.Count {
				n = srcItem.Stack.Count
			}
			record(srcRef, srcPtr)
			srcPtr.Stack.Count -= n
			if srcPtr.Stack.Count == 0 {
				*srcPtr = protocol.ItemInstance{}
			}
			if !dstOK {
				return
			}
			record(dstRef, dstPtr)
			if dstPtr.Stack.Count == 0 || dstPtr.Stack.NetworkID == 0 {
				moved := srcItem
				moved.Stack.Count = n
				*dstPtr = moved
			} else if dstPtr.Stack.NetworkID == srcItem.Stack.NetworkID && dstPtr.Stack.MetadataValue == srcItem.Stack.MetadataValue {
				dstPtr.Stack.Count += n
			} else {
				moved := srcItem
				moved.Stack.Count = n
				*dstPtr = moved
			}
		}

		for _, act := range req.Actions {
			switch a := act.(type) {
			case *protocol.TakeStackRequestAction:
				transfer(a.Count, a.Source, a.Destination)
			case *protocol.PlaceStackRequestAction:
				transfer(a.Count, a.Source, a.Destination)
			case *protocol.SwapStackRequestAction:
				srcRef, srcPtr, srcOK := w.resolveStackSlot(a.Source.Container, a.Source.Slot)
				dstRef, dstPtr, dstOK := w.resolveStackSlot(a.Destination.Container, a.Destination.Slot)
				if srcOK && dstOK {
					record(srcRef, srcPtr)
					record(dstRef, dstPtr)
					*srcPtr, *dstPtr = *dstPtr, *srcPtr
				}
			case *protocol.DropStackRequestAction:
				if a.Count == 0 {
					continue
				}
				srcRef, srcPtr, srcOK := w.resolveStackSlot(a.Source.Container, a.Source.Slot)
				if srcOK && srcPtr.Stack.Count > 0 {
					record(srcRef, srcPtr)
					if uint16(a.Count) >= srcPtr.Stack.Count {
						*srcPtr = protocol.ItemInstance{}
					} else {
						srcPtr.Stack.Count -= uint16(a.Count)
					}
				}
			case *protocol.DestroyStackRequestAction:
				if a.Count == 0 {
					continue
				}
				srcRef, srcPtr, srcOK := w.resolveStackSlot(a.Source.Container, a.Source.Slot)
				if srcOK && srcPtr.Stack.Count > 0 {
					record(srcRef, srcPtr)
					if uint16(a.Count) >= srcPtr.Stack.Count {
						*srcPtr = protocol.ItemInstance{}
					} else {
						srcPtr.Stack.Count -= uint16(a.Count)
					}
				}
			}
		}

		if len(undo) == 0 {
			continue
		}
		if w.pendingStackReqs == nil {
			w.pendingStackReqs = make(map[int32][]stackSlotUndo)
		}
		if _, exists := w.pendingStackReqs[req.RequestID]; !exists {
			w.pendingStackOrder = append(w.pendingStackOrder, req.RequestID)
		}
		w.pendingStackReqs[req.RequestID] = undo
		for len(w.pendingStackOrder) > maxPendingStackReqs {
			oldest := w.pendingStackOrder[0]
			w.pendingStackOrder = w.pendingStackOrder[1:]
			delete(w.pendingStackReqs, oldest)
		}
	}
}

// applyStackSlots copies the counts and stack IDs from an accepted response to a module's own request
// into the main inventory and shows them to the client, whose next request must use the new stack IDs.
func (w *World) applyStackSlots(ctx Ctx, r protocol.ItemStackResponse) {
	for _, c := range r.ContainerInfo {
		switch c.Container.ContainerID {
		case protocol.ContainerHotBar, protocol.ContainerInventory, protocol.ContainerCombinedHotBarAndInventory:
		default:
			continue
		}
		for _, si := range c.SlotInfo {
			i := int(si.Slot)
			if i >= len(w.Inventory) {
				continue
			}
			it := w.Inventory[i]
			if si.Count == 0 {
				it = protocol.ItemInstance{}
			} else if it.Stack.NetworkID == 0 {
				continue // the item type is unknown here; the server's InventorySlot will bring it
			} else {
				it.StackNetworkID, it.Stack.Count = si.StackNetworkID, uint16(si.Count)
			}
			w.Inventory[i] = it
			if ctx != nil {
				_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(i), NewItem: it})
			}
		}
	}
}

// observeStackResponseServer reconciles client-initiated ItemStackRequests against the server's
// response: updates StackNetworkID/Count on OK, or rolls back touched slots on rejection.
func (w *World) observeStackResponseServer(p *packet.ItemStackResponse) {
	if p == nil || len(w.pendingStackReqs) == 0 {
		return
	}
	for _, resp := range p.Responses {
		undo, tracked := w.pendingStackReqs[resp.RequestID]
		if !tracked {
			continue
		}
		delete(w.pendingStackReqs, resp.RequestID)
		if resp.Status != protocol.ItemStackResponseStatusOK {
			for i := len(undo) - 1; i >= 0; i-- {
				w.restoreStackSlot(undo[i])
			}
			continue
		}
		for _, ci := range resp.ContainerInfo {
			for _, si := range ci.SlotInfo {
				_, ptr, ok := w.resolveStackSlot(ci.Container, si.Slot)
				if !ok {
					continue
				}
				if si.Count == 0 {
					*ptr = protocol.ItemInstance{}
				} else {
					ptr.Stack.Count = uint16(si.Count)
					ptr.StackNetworkID = si.StackNetworkID
				}
			}
		}
	}
}

// hotbarMoveOpts customizes destination selection, tracking, and callbacks for moveToHotbarWith.
type hotbarMoveOpts struct {
	pickDest func(*World) (int, bool) // nil picks the first empty hotbar slot, else slot 8
	onSend   func(reqID int32)
	active   func(reqID int32) bool // optional guard to ignore late replies after caller reset
	onOK     func(reqID int32, r protocol.ItemStackResponse)
	onFail   func(reqID int32, why string)
	quiet    bool // suppress default chat notice on server refusal
}

// moveToHotbar moves the stack in main-inventory slot src into the hotbar: into an empty slot when
// there is one, else swapped with the last hotbar slot. It updates the local copy and the client
// right away and rolls both back if the server refuses; who names the module in that message.
// It returns the hotbar slot the stack goes to.
func (w *World) moveToHotbar(ctx Ctx, src int, who string) (int, error) {
	dst, _, err := w.moveToHotbarWith(ctx, src, who, hotbarMoveOpts{})
	return dst, err
}

// moveToHotbarWith moves main-inventory slot src into a hotbar slot selected by opts.pickDest
// (or the default empty/slot-8 rule), applies the change optimistically to w.Inventory and the
// client, rolls both back on refusal/cancel, and invokes opts.onOK / opts.onFail.
func (w *World) moveToHotbarWith(ctx Ctx, src int, who string, opts hotbarMoveOpts) (int, int32, error) {
	if w == nil || ctx == nil || src < 9 || src >= len(w.Inventory) {
		return -1, 0, fmt.Errorf("slot %d is not in the main inventory", src)
	}
	dst := -1
	swap := false
	if opts.pickDest != nil {
		var ok bool
		dst, ok = opts.pickDest(w)
		if !ok || dst < 0 || dst >= len(w.Inventory) {
			return -1, 0, fmt.Errorf("no free hotbar slot")
		}
		swap = w.Inventory[dst].Stack.Count > 0 && w.Inventory[dst].Stack.NetworkID != 0
	} else {
		for i := 0; i < 9 && i < len(w.Inventory); i++ {
			if w.ItemName(w.Inventory[i]) == "" {
				dst = i
				break
			}
		}
		swap = dst < 0
		if swap {
			dst = 8
		}
	}
	from, to := w.Inventory[src], w.Inventory[dst]
	if from.Stack.Count == 0 {
		return -1, 0, fmt.Errorf("slot %d is empty", src)
	}
	srcInfo := protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerInventory}, Slot: byte(src), StackNetworkID: from.StackNetworkID}
	dstInfo := protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerHotBar}, Slot: byte(dst), StackNetworkID: to.StackNetworkID}
	var act protocol.StackRequestAction
	newSrc := to
	if swap {
		act = &protocol.SwapStackRequestAction{Source: srcInfo, Destination: dstInfo}
	} else {
		place := &protocol.PlaceStackRequestAction{}
		place.Count, place.Source, place.Destination = byte(from.Stack.Count), srcInfo, dstInfo
		act = place
		newSrc = protocol.ItemInstance{}
	}
	reqID := w.Inv.NextRequestID()
	restored := false
	restore := func() {
		if restored {
			return
		}
		if opts.active != nil && !opts.active(reqID) {
			return
		}
		restored = true
		w.Inventory[src], w.Inventory[dst] = from, to
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(src), NewItem: from})
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(dst), NewItem: to})
		if opts.onFail != nil {
			opts.onFail(reqID, "refused")
		}
	}
	done := func(r protocol.ItemStackResponse) {
		if opts.active != nil && !opts.active(reqID) {
			return
		}
		if r.Status != protocol.ItemStackResponseStatusOK {
			restore()
			if !opts.quiet && who != "" {
				_ = ctx.Say(who + ": the server refused moving " + itemLabelOf(w, from) + " to the hotbar.")
			}
			return
		}
		w.applyStackSlots(ctx, r)
		if opts.onOK != nil {
			opts.onOK(reqID, r)
		}
	}
	if opts.onSend != nil {
		opts.onSend(reqID)
	}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: reqID, Actions: []protocol.StackRequestAction{act}}, restore, done); err != nil {
		if opts.onFail != nil {
			restored = true
			opts.onFail(reqID, err.Error())
		}
		return -1, 0, fmt.Errorf("could not move %s to the hotbar: %v", itemLabelOf(w, from), err)
	}
	w.Inventory[src], w.Inventory[dst] = newSrc, from
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(src), NewItem: newSrc})
	_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(dst), NewItem: from})
	return dst, reqID, nil
}

// itemLabelOf is an item's plain name for chat ("firework rocket").
func itemLabelOf(w *World, it protocol.ItemInstance) string {
	return plainName(w.ItemName(it))
}

// plainName turns minecraft:stone_bricks into "stone bricks".
func plainName(name string) string {
	return strings.ReplaceAll(strings.TrimPrefix(name, "minecraft:"), "_", " ")
}
