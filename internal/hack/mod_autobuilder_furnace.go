package hack

import (
	"fmt"

	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type builderSmeltBatch struct {
	Input     string `json:"input"`
	Output    string `json:"output"`
	Remaining int    `json:"remaining"`
	Fed       bool   `json:"fed"`
	Fueled    bool   `json:"fueled"`
}

// The connected furnace still owns the transformation and result. This list gives the planner
// known vanilla ingredient choices without treating modpack recipes as equivalent.
var builderSmeltInputs = map[string]string{
	"minecraft:glass":                    "minecraft:sand",
	"minecraft:stone":                    "minecraft:cobblestone",
	"minecraft:smooth_stone":             "minecraft:stone",
	"minecraft:terracotta":               "minecraft:clay",
	"minecraft:brick":                    "minecraft:clay_ball",
	"minecraft:netherbrick":              "minecraft:netherrack",
	"minecraft:cracked_stone_bricks":     "minecraft:stone_bricks",
	"minecraft:cracked_deepslate_bricks": "minecraft:deepslate_bricks",
	"minecraft:cracked_deepslate_tiles":  "minecraft:deepslate_tiles",
}

var builderFurnaceIDs = [...]byte{protocol.ContainerFurnaceIngredient, protocol.ContainerFurnaceFuel, protocol.ContainerFurnaceResult}

func builderFurnaceSlot(id byte) int {
	for i, candidate := range builderFurnaceIDs {
		if id == candidate {
			return i
		}
	}
	return -1
}

func builderSupplySlot(w *World, name string) int {
	for i, item := range w.Inventory[:min(36, len(w.Inventory))] {
		if w.ItemName(item) == name && item.StackNetworkID > 0 && item.Stack.MetadataValue == 0 &&
			len(item.Stack.NBTData) == 0 && !isProtectedHotbarItem(name) {
			return i
		}
	}
	return -1
}

func builderFreeSlot(w *World) int {
	for _, i := range append(builderSlots(9, min(36, len(w.Inventory))), builderSlots(0, min(9, len(w.Inventory)))...) {
		if w.Inventory[i].Stack.NetworkID == 0 || w.Inventory[i].Stack.Count == 0 {
			return i
		}
	}
	return -1
}

func builderFuel(w *World) int {
	if slot := builderSupplySlot(w, "minecraft:charcoal"); slot >= 0 {
		return slot
	}
	return builderSupplySlot(w, "minecraft:coal")
}

func (b *AutoBuilder) nextSmeltBatch(w *World) *builderSmeltBatch {
	if builderFuel(w) < 0 || builderFreeSlot(w) < 0 {
		return nil
	}
	reserves := make(map[string]int)
	materials := b.computeMaterialSummaries(w)
	for _, row := range materials {
		reserves[row.ItemName] = row.Needed
	}
	for _, material := range materials {
		ingredient, known := builderSmeltInputs[material.ItemName]
		if !known || material.Missing == 0 {
			continue
		}
		if slot := builderSupplySlot(w, ingredient); slot >= 0 {
			surplus := builderItemCount(w, ingredient) - reserves[ingredient]
			count := min(8, surplus, material.Missing, int(w.Inventory[slot].Stack.Count))
			if count > 0 {
				return &builderSmeltBatch{Input: ingredient, Output: material.ItemName, Remaining: count}
			}
		}
	}
	return nil
}

func builderItemCount(w *World, name string) int {
	count := 0
	for _, stack := range w.Inventory {
		if w.ItemName(stack) == name {
			count += int(stack.Stack.Count)
		}
	}
	return count
}

func (b *AutoBuilder) tryFurnace(w *World, p *packet.PlayerAuthInput) bool {
	if b.job == nil || !b.job.Config.usesFurnace() || b.furnaceVisit > b.tick || w.Container != nil {
		return false
	}
	pos := *b.job.Config.Furnace
	if b.tick < b.storage.failed[pos] {
		return false
	}
	loaded, _, name := b.blockInfoAt(w, pos)
	if !loaded || (name != "minecraft:furnace" && name != "minecraft:lit_furnace") {
		return false
	}
	if b.job.Smelting == nil && b.nextSmeltBatch(w) == nil {
		return false
	}
	plan, reachable := b.interactionFace(w, p.Position, pos)
	if !reachable {
		return b.planMovement(w, p.Position, []mcstructure.Pos{pos}, walkTouch)
	}
	if b.requestSupplyWindow(w, p, plan, protocol.ContainerTypeFurnace) {
		b.activity = "Opening the designated furnace"
		return true
	}
	return false
}

func (b *AutoBuilder) serviceFurnace(ctx Ctx, w *World) {
	c := w.Container
	if ctx == nil || c == nil || c.Type != protocol.ContainerTypeFurnace || len(c.Content) < 3 ||
		b.pendingInv != nil || !b.storage.owned || !b.designatedSupply(b.storage.pos, protocol.ContainerTypeFurnace) {
		return
	}
	input, fuel, result := w.ItemName(c.Content[0]), w.ItemName(c.Content[1]), w.ItemName(c.Content[2])
	batch := b.job.Smelting
	if batch == nil {
		if input != "" || fuel != "" || result != "" {
			b.refuseFurnace(ctx, w, "The designated furnace contains existing items")
			return
		}
		batch = b.nextSmeltBatch(w)
		if batch == nil {
			b.closeBuilderStorage(ctx, w)
			return
		}
		b.job.Smelting = batch
		if err := b.checkpoint(); err != nil {
			b.job.Smelting = nil
			b.refuseFurnace(ctx, w, "Could not save furnace ownership: "+err.Error())
			return
		}
	}
	if (input != "" && input != batch.Input) || (result != "" && result != batch.Output) ||
		(fuel != "" && fuel != "minecraft:coal" && fuel != "minecraft:charcoal") ||
		int(c.Content[0].Stack.Count)+int(c.Content[2].Stack.Count) > batch.Remaining {
		b.refuseFurnace(ctx, w, "The furnace contents changed outside this job")
		return
	}
	if !batch.Fed {
		if input != "" || result != "" || fuel != "" {
			b.refuseFurnace(ctx, w, "Furnace ownership needs review after an interrupted transfer")
			return
		}
		slot := builderSupplySlot(w, batch.Input)
		if slot < 0 || int(w.Inventory[slot].Stack.Count) < batch.Remaining {
			b.job.Smelting = nil
			_ = b.checkpoint()
			b.refuseFurnace(ctx, w, "The furnace ingredient is no longer available")
			return
		}
		b.furnaceTransfer(ctx, w, c, slot, 0, batch.Remaining, false, func() { batch.Fed = true })
		b.activity = "Loading " + batch.Input + " into the furnace"
		return
	}
	if result == batch.Output && c.Content[2].Stack.Count > 0 {
		count := min(batch.Remaining, int(c.Content[2].Stack.Count))
		dst, count := builderInventoryDestination(w, c.Content[2], count)
		if dst < 0 {
			b.refuseFurnace(ctx, w, "Free an inventory slot for the furnace result")
			return
		}
		b.furnaceTransfer(ctx, w, c, dst, 2, count, true, func() {
			batch.Remaining -= count
			if batch.Remaining == 0 {
				b.job.Smelting = nil
			}
		})
		b.activity = "Collecting " + batch.Output + " from the furnace"
		return
	}
	if !batch.Fueled && fuel == "" && input == batch.Input {
		slot := builderFuel(w)
		if slot < 0 {
			b.refuseFurnace(ctx, w, "Supply coal or charcoal for the active furnace batch")
			return
		}
		b.furnaceTransfer(ctx, w, c, slot, 1, 1, false, func() { batch.Fueled = true })
		b.activity = "Loading one fuel item into the furnace"
		return
	}
	if input == "" && fuel == "" && result == "" {
		b.refuseFurnace(ctx, w, "The active furnace batch no longer has its expected contents")
		return
	}
	b.furnaceVisit = b.tick + 180
	b.activity = "Waiting for " + batch.Output + " to smelt"
	b.closeBuilderStorage(ctx, w)
}

func (b *AutoBuilder) refuseFurnace(ctx Ctx, w *World, reason string) {
	b.storageFailed(b.storage.pos, reason)
	b.addJobEvent(reason)
	b.closeBuilderStorage(ctx, w)
}

func (b *AutoBuilder) furnaceTransfer(ctx Ctx, w *World, c *OpenContainer, playerSlot, furnaceSlot, count int, take bool, acknowledge func()) {
	player, furnace := w.Inventory[playerSlot], c.Content[furnaceSlot]
	if (take && furnace.StackNetworkID <= 0) || (!take && player.StackNetworkID <= 0) {
		b.refuseFurnace(ctx, w, "The server has yet to identify the furnace stack")
		return
	}
	left := minerSlotInfo(playerSlot, player)
	right := protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: builderFurnaceIDs[furnaceSlot]},
		Slot: byte(furnaceSlot), StackNetworkID: furnace.StackNetworkID}
	action := &protocol.PlaceStackRequestAction{}
	action.Count, action.Source, action.Destination = byte(count), left, right
	var requestAction protocol.StackRequestAction = action
	candidate := player
	if take {
		transfer := &protocol.TakeStackRequestAction{}
		transfer.Count, transfer.Source, transfer.Destination = byte(count), right, left
		requestAction, candidate = transfer, furnace
	}
	move := &builderInventoryMove{
		id: w.Inv.NextRequestID(), deadline: b.tick + 80, window: c.WindowID,
		inventory: map[byte]protocol.ItemInstance{byte(playerSlot): candidate},
		container: map[byte]protocol.ItemInstance{byte(furnaceSlot): candidate},
		finished: func(ok bool) {
			if !ok {
				b.refuseFurnace(ctx, w, "The server refused a furnace slot transfer")
				return
			}
			acknowledge()
			if err := b.checkpoint(); err != nil {
				b.refuseFurnace(ctx, w, fmt.Sprintf("Could not save furnace progress: %v", err))
			}
		},
	}
	if !b.sendBuilderTransfer(ctx, w, move, requestAction) {
		b.refuseFurnace(ctx, w, "Could not send a furnace slot transfer")
	}
}
