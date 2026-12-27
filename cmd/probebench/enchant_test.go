package main

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestOfferStringListsEveryEnchantFromAllGroups(t *testing.T) {
	var o protocol.EnchantmentOption
	o.Cost = 30
	o.Enchantments.Enchantments[1] = []protocol.EnchantmentInstance{{Type: 17, Level: 3}, {Type: 18, Level: 3}}
	o.Enchantments.Enchantments[2] = []protocol.EnchantmentInstance{{Type: 15, Level: 4}}
	if got, want := offerString([]protocol.EnchantmentOption{{Cost: 1}, o}), "1[] | 30[17:3 18:3 15:4]"; got != want {
		t.Fatalf("offerString = %q, want %q", got, want)
	}
	if got := offerString(nil); got != "" {
		t.Fatalf("no offers = %q, want empty", got)
	}
}

// A shelf only counts two blocks out, level with the table or one above, and 15 are needed for level 30.
func TestShelfSpotsAreDistinctAndCount(t *testing.T) {
	table := protocol.BlockPos{4, 150, 0}
	seen := map[protocol.BlockPos]bool{}
	for _, p := range shelfSpots(table) {
		dx, dy, dz := max(p[0]-table[0], table[0]-p[0]), p[1]-table[1], max(p[2]-table[2], table[2]-p[2])
		if max(dx, dz) != 2 || min(dx, dz) > 1 || dy < 0 || dy > 1 {
			t.Errorf("%v is not a shelf place", p)
		}
		if p[0] < table[0]-1 {
			t.Errorf("%v stands between the player and the table", p)
		}
		seen[p] = true
	}
	if len(seen) < 15 {
		t.Fatalf("%d different places, want at least 15", len(seen))
	}
}

func TestInvSlotSplitsHotbarFromInventory(t *testing.T) {
	for i, want := range map[int]byte{0: protocol.ContainerHotBar, 8: protocol.ContainerHotBar, 9: protocol.ContainerInventory, 35: protocol.ContainerInventory} {
		if got := invSlot(i, 7); got.Container.ContainerID != want || got.Slot != byte(i) || got.StackNetworkID != 7 {
			t.Errorf("invSlot(%d) = %+v, want container %d", i, got, want)
		}
	}
}
