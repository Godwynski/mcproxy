package hack

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// elytraKit handles the chest slot: the elytra goes on for a flight (and the chestplate back on
// after, when the player asked for that), and a spare elytra replaces one about to break.
type elytraKit struct {
	busy          int  // ticks left waiting for the server's answer to a swap
	wornForFlight bool // the kit put the elytra on, so the chestplate goes back after landing
	grounded      int  // ticks on the ground since then
}

const (
	elytraSwapWait    = 40 // ticks a swap may take before another is tried
	elytraSpareBelow  = 10 // durability left at which a spare goes on
	elytraBackOnAfter = 20 // ticks on the ground before the chestplate goes back on
)

func elytraWorn(w *World) bool {
	return len(w.Armour) > 1 && strings.Contains(w.ItemName(w.Armour[1]), "elytra")
}

func wornElytraDurability(w *World) (left, maxDur int, ok bool) {
	if !elytraWorn(w) {
		return 0, 0, false
	}
	return itemDurabilityLeft(w, w.Armour[1])
}

// findItem is the first inventory slot in [from, to) holding an item whose name contains sub.
func findItem(w *World, sub string, from, to int) int {
	for i := from; i < to && i < len(w.Inventory); i++ {
		if strings.Contains(w.ItemName(w.Inventory[i]), sub) {
			return i
		}
	}
	return -1
}

// bestElytra is the inventory elytra with the most durability, more than better, or -1.
func bestElytra(w *World, better int) int {
	best, bestLeft := -1, better
	for i, it := range w.Inventory {
		if !strings.Contains(w.ItemName(it), "elytra") {
			continue
		}
		left, _, ok := itemDurabilityLeft(w, it)
		if !ok {
			left = 1 // unknown damage: still usable
		}
		if left > bestLeft {
			best, bestLeft = i, left
		}
	}
	return best
}

// bestChestplate is the inventory chestplate with the most protection, or -1.
func bestChestplate(w *World) int {
	best, bestScore := -1, 0
	for i, it := range w.Inventory {
		if s := autoarmorScore(w.ItemName(it), 1); s > bestScore {
			best, bestScore = i, s
		}
	}
	return best
}

// wearElytra puts the best elytra from the inventory into the chest slot.
// It reports whether a swap was sent.
func (k *elytraKit) wearElytra(ctx Ctx, w *World) bool {
	if k.busy > 0 || elytraWorn(w) {
		return false
	}
	if slot := bestElytra(w, 0); slot >= 0 && k.swapChest(ctx, w, slot) == nil {
		k.wornForFlight = true
		return true
	}
	return false
}

func (k *elytraKit) tick(m *Elytra, ctx Ctx, w *World) {
	if k.busy > 0 {
		k.busy--
		return
	}
	if m.spare.Value {
		if left, _, ok := wornElytraDurability(w); ok && left < elytraSpareBelow {
			if slot := bestElytra(w, left); slot >= 0 && k.swapChest(ctx, w, slot) == nil {
				_ = ctx.Say(fmt.Sprintf("Elytra: put on a fresh elytra (the old one had %d uses left).", left))
				return
			}
		}
	}
	if !k.wornForFlight || m.pilot != nil || !w.Self.OnGround || w.Self.Gliding {
		k.grounded = 0
		return
	}
	if k.grounded++; k.grounded < elytraBackOnAfter {
		return
	}
	k.wornForFlight, k.grounded = false, 0
	if !m.swapChest.Value || !elytraWorn(w) {
		return
	}
	if slot := bestChestplate(w); slot >= 0 {
		_ = k.swapChest(ctx, w, slot)
	}
}

// swapChest swaps inventory slot invSlot with the chest armour slot, showing it at once and
// undoing it if the server refuses.
func (k *elytraKit) swapChest(ctx Ctx, w *World, invSlot int) error {
	for len(w.Armour) < 4 {
		w.Armour = append(w.Armour, protocol.ItemInstance{})
	}
	piece, old := w.Inventory[invSlot], w.Armour[1]
	srcContainer := byte(protocol.ContainerInventory)
	if invSlot < 9 {
		srcContainer = protocol.ContainerHotBar
	}
	src := protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: srcContainer}, Slot: byte(invSlot), StackNetworkID: piece.StackNetworkID}
	dst := protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerArmor}, Slot: 1, StackNetworkID: old.StackNetworkID}
	var act protocol.StackRequestAction
	if old.Stack.Count > 0 && old.Stack.NetworkID != 0 {
		act = &protocol.SwapStackRequestAction{Source: src, Destination: dst}
	} else {
		a := &protocol.PlaceStackRequestAction{}
		a.Count, a.Source, a.Destination = 1, src, dst
		act = a
	}
	show := func(inv, arm protocol.ItemInstance) {
		w.Inventory[invSlot], w.Armour[1] = inv, arm
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(invSlot), NewItem: inv})
		_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDArmour, Slot: 1, NewItem: arm})
	}
	undo := func() {
		show(piece, old)
		k.busy = 0
		_ = ctx.Say("Elytra: the server refused the " + itemLabelOf(w, piece) + " swap.")
	}
	reqID := w.Inv.NextRequestID()
	done := func(r protocol.ItemStackResponse) {
		slog.Debug("elytra: chest swap answered", "status", r.Status)
		if r.Status != protocol.ItemStackResponseStatusOK {
			undo()
			return
		}
		k.busy = 0
		w.applyStackSlots(ctx, r)
	}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: reqID, Actions: []protocol.StackRequestAction{act}}, undo, done); err != nil {
		return err
	}
	k.busy = elytraSwapWait
	show(old, piece)
	return nil
}

// fire uses a firework rocket on this input. Rockets in the main inventory are moved to the
// hotbar first and fired a few inputs later. The hand switches to the rocket slot for the use;
// returnSlot switches back.
func (m *Elytra) fire(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if m.sinceFire < elytraRocketGap || w.Self.SlotBorrowedByOther(slotBorrowElytra) || p.InputData.Load(packet.InputFlagPerformItemInteraction) {
		return false
	}
	if _, busy := p.ItemInteractionData.Value(); busy {
		return false
	}
	slot := -1
	if strings.Contains(w.ItemName(w.Inventory[w.Self.HeldSlot]), "firework_rocket") {
		slot = w.Self.HeldSlot
	} else {
		slot = findItem(w, "firework_rocket", 0, 9)
	}
	if slot < 0 {
		if src := findItem(w, "firework_rocket", 9, len(w.Inventory)); src >= 0 {
			if _, err := w.moveToHotbar(ctx, src, "Elytra"); err == nil {
				m.sinceFire = elytraRocketGap - 10 // fire once the move has gone through
			}
		}
		return false
	}
	if w.Self.HeldSlot != slot {
		if m.backSlot < 0 {
			m.backSlot = w.Self.HeldSlot
		}
		w.Self.setSlotBorrow(slotBorrowElytra, true)
		equipHotbarSlot(ctx, w, slot)
	}
	p.InputData.Set(packet.InputFlagPerformItemInteraction)
	p.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{
		ActionType:       protocol.UseItemActionClickAir,
		TriggerType:      protocol.TriggerTypePlayerInput,
		HotBarSlot:       int32(slot),
		Hand:             protocol.HandSlotMainHand,
		HeldItem:         w.Inventory[slot],
		Position:         w.Self.Pos,
		BlockFace:        -1,
		ClientPrediction: protocol.ClientPredictionSuccess,
	})
	m.sinceFire = 0
	return true
}
