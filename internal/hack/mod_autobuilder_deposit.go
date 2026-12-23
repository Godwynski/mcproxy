package hack

import (
	"slices"

	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type builderStorageLoan struct {
	Storage mcstructure.Pos `json:"storage"`
	Item    string          `json:"item"`
	StackID int32           `json:"stack_id"`
	Count   int             `json:"count"`
}

func (b *AutoBuilder) recordStorageLoan(w *World, pos mcstructure.Pos, slot, count int) {
	if b.job == nil || !b.job.Config.ReturnUnused {
		return
	}
	stack := w.Inventory[slot]
	name := w.ItemName(stack)
	if name == "" || stack.StackNetworkID <= 0 {
		return
	}
	b.job.Loans = append(b.job.Loans, builderStorageLoan{Storage: pos, Item: name,
		StackID: stack.StackNetworkID, Count: min(count, int(stack.Stack.Count))})
	if err := b.checkpoint(); err != nil {
		b.addJobEvent("Could not save the confirmed withdrawal: " + err.Error())
	}
}

func (b *AutoBuilder) updateLoanStack(old, next protocol.ItemInstance) {
	if b.lent != nil && old.StackNetworkID == b.lent.id && next.StackNetworkID > 0 {
		b.lent.id = next.StackNetworkID
	}
	if b.job == nil || len(b.job.Loans) == 0 || old.StackNetworkID <= 0 || next.StackNetworkID <= 0 ||
		old.StackNetworkID == next.StackNetworkID || !builderSameStack(old, next) {
		return
	}
	for i, loan := range b.job.Loans {
		if loan.StackID == old.StackNetworkID {
			b.job.Loans[i].StackID = next.StackNetworkID
		}
	}
}

type builderDeposit struct {
	position  mcstructure.Pos
	index     int
	count     int
	loanIndex int
}

func (b *AutoBuilder) depositCandidates(w *World, finishing bool) []builderDeposit {
	if b.job == nil || !b.job.Config.usesStorage() || len(b.job.Config.Storage) == 0 {
		return nil
	}
	var choices []builderDeposit
	if finishing && b.job.Config.ReturnUnused {
		for i, loan := range b.job.Loans {
			for index, item := range w.Inventory[:min(36, len(w.Inventory))] {
				if item.StackNetworkID == loan.StackID && w.ItemName(item) == loan.Item && item.Stack.Count > 0 {
					choices = append(choices, builderDeposit{loan.Storage, index, min(loan.Count, int(item.Stack.Count)), i})
					break
				}
			}
		}
	}
	if len(b.job.Config.Deposit) == 0 {
		return choices
	}
	reserve := make(map[string]int)
	for _, needed := range b.computeMaterialSummaries(w) {
		reserve[needed.ItemName] = needed.Needed
	}
	if b.job.Config.Scaffold != "" {
		reserve[b.job.Config.Scaffold] += b.job.Config.MaxScaffold
	}
	for i, item := range w.Inventory[:min(36, len(w.Inventory))] {
		name := w.ItemName(item)
		if name == "" || !slices.Contains(b.job.Config.Deposit, name) || isProtectedHotbarItem(name) ||
			item.StackNetworkID <= 0 || len(item.Stack.NBTData) != 0 {
			continue
		}
		surplus := builderItemCount(w, name) - reserve[name]
		if surplus > 0 {
			choices = append(choices, builderDeposit{b.job.Config.Storage[0], i, min(int(item.Stack.Count), surplus), -1})
		}
	}
	return choices
}

func (b *AutoBuilder) depositIntoStorage(ctx Ctx, w *World) bool {
	c := w.Container
	if c == nil || b.pendingInv != nil || !b.storage.owned || !b.designatedStorage(b.storage.pos) {
		return false
	}
	for _, candidate := range b.depositCandidates(w, b.returning) {
		if candidate.position != b.storage.pos {
			continue
		}
		stack := w.Inventory[candidate.index]
		dst, count := -1, 0
		stackLimit := mcstructure.VanillaStackSize(w.ItemName(stack))
		for slot, item := range c.Content[:min(128, len(c.Content))] {
			if item.Stack.Count == 0 {
				dst, count = slot, candidate.count
				break
			}
			if stackLimit > int(item.Stack.Count) && item.StackNetworkID > 0 && builderSameStack(stack, item) {
				dst, count = slot, min(candidate.count, stackLimit-int(item.Stack.Count))
				break
			}
		}
		if dst < 0 || count <= 0 || count > 255 {
			continue
		}
		action := &protocol.PlaceStackRequestAction{}
		action.Count = byte(count)
		action.Source = builderCombinedSlot(candidate.index, stack)
		action.Destination = protocol.StackRequestSlotInfo{Container: c.StackContainer(), Slot: byte(dst), StackNetworkID: c.Content[dst].StackNetworkID}
		move := &builderInventoryMove{id: w.Inv.NextRequestID(), deadline: b.tick + 80, window: c.WindowID,
			inventory: map[byte]protocol.ItemInstance{byte(candidate.index): stack},
			container: map[byte]protocol.ItemInstance{byte(dst): stack},
			finished: func(ok bool) {
				if !ok {
					b.storageFailed(candidate.position, "The server refused the surplus transfer")
					b.closeBuilderStorage(ctx, w)
					return
				}
				if candidate.loanIndex >= 0 && candidate.loanIndex < len(b.job.Loans) {
					loan := &b.job.Loans[candidate.loanIndex]
					loan.Count -= count
					if loan.Count <= 0 {
						b.job.Loans = slices.Delete(b.job.Loans, candidate.loanIndex, candidate.loanIndex+1)
					}
				}
				b.job.Returned += count
				_ = b.checkpoint()
			},
		}
		if b.sendBuilderTransfer(ctx, w, move, action) {
			b.activity = "Returning approved surplus to storage"
			return true
		}
	}
	return false
}

func (b *AutoBuilder) startSurplusReturn(w *World, p *packet.PlayerAuthInput) bool {
	choices := b.depositCandidates(w, true)
	if len(choices) == 0 {
		b.returning = false
		return false
	}
	var targets []mcstructure.Pos
	for _, choice := range choices {
		pos := choice.position
		if !b.designatedStorage(pos) || b.tick < b.storage.failed[pos] {
			continue
		}
		loaded, _, name := b.blockInfoAt(w, pos)
		if !loaded || !builderStorageBlock(name) {
			continue
		}
		plan, reachable := b.interactionFace(w, p.Position, pos)
		if !reachable {
			targets = append(targets, pos)
			continue
		}
		if b.requestSupplyWindow(w, p, plan, protocol.ContainerTypeContainer) {
			b.activity = "Opening the storage used by the build"
			return true
		}
	}
	if len(targets) > 0 && b.planMovement(w, p.Position, targets, walkTouch) {
		return true
	}
	b.activity = "Move near designated storage or make space to finish returning surplus"
	return false
}
