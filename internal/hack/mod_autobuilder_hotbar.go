package hack

import (
	"strings"

	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// Finding the item for a block and bringing it to the hotbar.

func matchesBlueprintItem(invItemName string, b mcstructure.PlacedBlock) bool {
	if invItemName == "" {
		return false
	}
	norm := strings.ToLower(strings.TrimSpace(invItemName))
	if norm == b.ItemName {
		return true
	}
	for _, alt := range b.AltItems {
		if norm == alt {
			return true
		}
	}
	return mcstructure.CanonicalBlockName(norm) == mcstructure.CanonicalBlockName(b.ItemName)
}

func findHotbarItemForBlock(w *World, b mcstructure.PlacedBlock) int {
	if w == nil {
		return -1
	}
	limit := min(9, len(w.Inventory))
	for i := 0; i < limit; i++ {
		it := w.Inventory[i]
		if it.Stack.NetworkID == 0 || it.Stack.Count == 0 {
			continue
		}
		if builderStackMatches(w, it, b) {
			return i
		}
	}
	return -1
}

func findMainInvItemForBlock(w *World, b mcstructure.PlacedBlock) int {
	if w == nil || len(w.Inventory) <= 9 {
		return -1
	}
	limit := min(36, len(w.Inventory))
	for i := 9; i < limit; i++ {
		it := w.Inventory[i]
		if it.Stack.NetworkID == 0 || it.Stack.Count == 0 {
			continue
		}
		if builderStackMatches(w, it, b) {
			return i
		}
	}
	return -1
}

func isProtectedHotbarItem(name string) bool {
	base := strings.TrimPrefix(strings.ToLower(name), "minecraft:")
	if base == "" {
		return false
	}
	if itemMaxDurability(base) > 0 {
		return true
	}
	switch base {
	case "totem_of_undying", "water_bucket", "lava_bucket", "milk_bucket", "powder_snow_bucket",
		"ender_pearl", "firework_rocket", "potion", "splash_potion", "lingering_potion",
		"cooked_beef", "cooked_porkchop", "cooked_chicken", "cooked_mutton", "cooked_salmon",
		"cooked_cod", "bread", "golden_apple", "enchanted_golden_apple", "golden_carrot",
		"baked_potato", "apple", "melon_slice", "sweet_berries", "glow_berries", "carrot",
		"pumpkin_pie", "cookie", "dried_kelp", "chorus_fruit", "mushroom_stew", "rabbit_stew",
		"beetroot_soup", "suspicious_stew", "honey_bottle":
		return true
	}
	return false
}

func (m *AutoBuilder) pickHotbarStageDest(w *World) (int, bool) {
	if w == nil {
		return -1, false
	}
	limit := min(9, len(w.Inventory))
	// Prefer empty slot first.
	for i := 0; i < limit; i++ {
		it := w.Inventory[i]
		if it.Stack.NetworkID == 0 || it.Stack.Count == 0 {
			return i, true
		}
	}
	// Otherwise pick a non-protected hotbar slot.
	for i := limit - 1; i >= 0; i-- {
		if !isProtectedHotbarItem(w.ItemName(w.Inventory[i])) {
			return i, true
		}
	}
	return -1, false
}

func (m *AutoBuilder) stageToHotbar(ctx Ctx, w *World, src int) bool {
	if w == nil || m.pendingInv != nil || w.Container != nil || src < 9 || src >= min(36, len(w.Inventory)) {
		return false
	}
	dst, ok := m.pickHotbarStageDest(w)
	if !ok {
		return false
	}
	from, to := w.Inventory[src], w.Inventory[dst]
	if from.Stack.NetworkID == 0 || from.Stack.Count == 0 {
		return false
	}

	var act protocol.StackRequestAction
	var nextFrom protocol.ItemInstance
	if to.Stack.NetworkID == 0 || to.Stack.Count == 0 {
		place := &protocol.PlaceStackRequestAction{}
		place.Count = byte(from.Stack.Count)
		place.Source, place.Destination = minerSlotInfo(src, from), minerSlotInfo(dst, to)
		act = place
	} else {
		act = &protocol.SwapStackRequestAction{
			Source:      minerSlotInfo(src, from),
			Destination: minerSlotInfo(dst, to),
		}
		nextFrom = to
	}

	move := &builderInventoryMove{id: w.Inv.NextRequestID(), deadline: m.tick + 120,
		inventory: map[byte]protocol.ItemInstance{byte(src): nextFrom, byte(dst): from}}
	move.finished = func(ok bool) {
		if ok {
			m.updateLoanStack(from, w.Inventory[dst])
			m.updateLoanStack(to, w.Inventory[src])
		}
	}
	m.pendingInv = move
	fail := func() {
		if m.pendingInv == move {
			m.pendingInv = nil
		}
	}
	if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{
		RequestID: move.id,
		Actions:   []protocol.StackRequestAction{act},
	}, fail, func(r protocol.ItemStackResponse) { m.finishMove(ctx, w, move, r) }); err != nil {
		fail()
		return false
	}
	return true
}
