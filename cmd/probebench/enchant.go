package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Slots of the enchanting screen inside an item stack request.
const (
	enchantInputSlot = 14
	enchantLapisSlot = 15
)

func reqSlot(container, slot byte, id int32) protocol.StackRequestSlotInfo {
	return protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: container}, Slot: slot, StackNetworkID: id}
}

// invSlot is an inventory slot the way the enchanting screen names it: hotbar and the rest apart.
func invSlot(i int, id int32) protocol.StackRequestSlotInfo {
	if i < 9 {
		return reqSlot(protocol.ContainerHotBar, byte(i), id)
	}
	return reqSlot(protocol.ContainerInventory, byte(i), id)
}

// offerString is one line for the three offers: "cost[type:level ...]".
func offerString(opts []protocol.EnchantmentOption) string {
	var out []string
	for _, o := range opts {
		var es []string
		for _, group := range o.Enchantments.Enchantments {
			for _, e := range group {
				es = append(es, fmt.Sprintf("%d:%d", e.Type, e.Level))
			}
		}
		out = append(out, fmt.Sprintf("%d[%s]", o.Cost, strings.Join(es, " ")))
	}
	return strings.Join(out, " | ")
}

// shelfSpots are 18 bookshelf places around a table at p, leaving the west side open.
func shelfSpots(p protocol.BlockPos) (out []protocol.BlockPos) {
	for y := int32(0); y < 2; y++ {
		for d := int32(-1); d <= 1; d++ {
			out = append(out, protocol.BlockPos{p[0] + 2, p[1] + y, p[2] + d},
				protocol.BlockPos{p[0] + d, p[1] + y, p[2] - 2}, protocol.BlockPos{p[0] + d, p[1] + y, p[2] + 2})
		}
	}
	return out
}

// move takes count items from one request slot to another and returns the stack id at the destination.
func (b *bench) move(src, dst protocol.StackRequestSlotInfo, count byte) (int32, string) {
	place := &protocol.PlaceStackRequestAction{}
	place.Count, place.Source, place.Destination = count, src, dst
	return b.requestID(dst, place)
}

// requestID runs a request and returns the stack id the server put at dst (0 when it refused).
func (b *bench) requestID(dst protocol.StackRequestSlotInfo, actions ...protocol.StackRequestAction) (int32, string) {
	b.mu.Lock()
	id := b.nextReq
	b.mu.Unlock()
	ok, why := b.request(actions...)
	if !ok {
		return 0, why
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.responses[id].ContainerInfo {
		for _, s := range c.SlotInfo {
			if c.Container.ContainerID == dst.Container.ContainerID && s.Slot == dst.Slot {
				return s.StackNetworkID, why
			}
		}
	}
	return 0, why + ", slot missing from the answer"
}

// offers puts inventory slot inv on the table and returns what the server offers and the stack id there.
func (b *bench) offers(inv int) ([]protocol.EnchantmentOption, int32) {
	b.mu.Lock()
	b.enchant = nil
	b.mu.Unlock()
	id, why := b.move(invSlot(inv, b.slot(inv).StackNetworkID),
		reqSlot(protocol.ContainerEnchantingInput, enchantInputSlot, 0), 1)
	if id == 0 {
		fmt.Printf("  slot %d refused on the table: %s\n", inv, why)
	}
	for i := 0; i < 10; i++ {
		b.mu.Lock()
		o := b.enchant
		b.mu.Unlock()
		if len(o) > 0 {
			return o, id
		}
		b.idle(1)
	}
	return nil, id
}

func (b *bench) unoffer(inv int, id int32) {
	if _, why := b.move(reqSlot(protocol.ContainerEnchantingInput, enchantInputSlot, id),
		invSlot(inv, 0), 1); why != "status 0" {
		fmt.Println("  take back:", why)
	}
}

// enchantWith asks for offer recipe on the item on the table (stack id on), paying lapis from stack lapisID.
func (b *bench) enchantWith(recipe uint32, item string, on, lapisID int32, lapis byte) (int32, string) {
	b.mu.Lock()
	req := b.nextReq
	b.mu.Unlock()
	dst := reqSlot(protocol.ContainerEnchantingInput, enchantInputSlot, on)
	consume := func(slot protocol.StackRequestSlotInfo, n byte) *protocol.ConsumeStackRequestAction {
		return &protocol.ConsumeStackRequestAction{DestroyStackRequestAction: protocol.DestroyStackRequestAction{Count: n, Source: slot}}
	}
	place := &protocol.PlaceStackRequestAction{}
	place.Count = 1
	place.Source = reqSlot(protocol.ContainerCreatedOutput, 50, req)
	place.Destination = reqSlot(protocol.ContainerEnchantingInput, enchantInputSlot, 0)
	return b.requestID(dst,
		&protocol.CraftRecipeStackRequestAction{RecipeNetworkID: recipe, NumberOfCrafts: 1},
		&protocol.CraftResultsDeprecatedStackRequestAction{TimesCrafted: 1, ResultItems: []protocol.StackRequestItem{{Identifier: item, Count: 1}}},
		consume(dst, 1),
		consume(reqSlot(protocol.ContainerEnchantingMaterial, enchantLapisSlot, lapisID), lapis),
		place,
	)
}

var enchantKit = []string{"diamond_pickaxe", "golden_pickaxe", "iron_pickaxe", "stone_pickaxe", "diamond_sword", "golden_sword", "diamond_chestplate", "diamond_boots", "book", "bow"}

// enchanting measures who controls the enchanting table: what rerolls the offers, whether the client may
// set the seed, and whether an offer made for one item can be spent on another.
func (b *bench) enchanting() {
	if kit := os.Getenv("ENCHKIT"); kit != "" {
		enchantKit = strings.Split(kit, ",")
	}
	table := protocol.BlockPos{4, 150, 0}
	kit := func() {
		var setup []string
		for _, it := range enchantKit {
			setup = append(setup, fmt.Sprintf("give %q %s 1", b.name, it))
		}
		setup = append(setup, fmt.Sprintf("give %q lapis_lazuli 64", b.name), fmt.Sprintf("xp 200L %q", b.name), "setblock 4 150 0 enchanting_table")
		b.arena(setup...)
		for i := 0; i < 60 && b.slot(len(enchantKit)).Stack.Count != 64; i++ {
			b.idle(1) // the console runs one command per tick
		}
		b.idle(4)
	}
	have := 0
	shelves := func(n int) {
		var cmds []string
		for i, p := range shelfSpots(table) {
			if (i < n) == (i < have) {
				continue
			}
			block := "air"
			if i < n {
				block = "bookshelf"
			}
			cmds = append(cmds, fmt.Sprintf("setblock %d %d %d %s", p[0], p[1], p[2], block))
		}
		have = n
		if len(cmds) > 0 {
			b.console(cmds...)
			time.Sleep(time.Duration(len(cmds)+4) * 50 * time.Millisecond)
		}
	}
	open := func() (int, int32) {
		w := b.clickChest(table)
		id, why := b.move(invSlot(len(enchantKit), b.slot(len(enchantKit)).StackNetworkID),
			reqSlot(protocol.ContainerEnchantingMaterial, enchantLapisSlot, 0), byte(b.slot(len(enchantKit)).Stack.Count))
		if id == 0 {
			fmt.Println("  lapis:", why)
		}
		return w, id
	}
	leave := func(w int) {
		_ = b.conn.WritePacket(&packet.ContainerClose{WindowID: byte(w), ContainerType: protocol.ContainerTypeEnchantment})
		b.idle(6)
	}
	show := func(what string, inv int) string {
		o, id := b.offers(inv)
		s := offerString(o)
		fmt.Printf("  %-44s %s\n", what, s)
		if id != 0 {
			b.unoffer(inv, id)
		}
		return s
	}
	fmt.Println("  seed at login:", b.enchantSeed)
	b.idle(20)
	fmt.Printf("  carried over from the last visit: %d x %s, level %.0f, %v\n", b.slot(0).Stack.Count, b.itemNames[b.slot(0).Stack.NetworkID], b.attr("minecraft:player.level"), b.slot(0).Stack.NBTData)
	kit()
	shelves(15)
	w, lapis := open()
	fmt.Println("  window", w, "lapis stack", lapis)
	// ENCHTAKE="shelves item offer": take one offer that was worked out from the seed beforehand.
	if take := os.Getenv("ENCHTAKE"); take != "" {
		var n, item, offer int
		if _, err := fmt.Sscan(take, &n, &item, &offer); err != nil {
			fmt.Println("  ENCHTAKE:", err)
			return
		}
		shelves(n)
		o, on := b.offers(item)
		if offer < 0 || offer >= len(o) {
			fmt.Println("  no such offer")
			return
		}
		fmt.Printf("  %d shelves, %s: %s\n", n, enchantKit[item], offerString(o))
		got, why := b.enchantWith(o[offer].RecipeNetworkID, "minecraft:"+enchantKit[item], on, lapis, byte(offer+1))
		fmt.Printf("  took offer %d: stack %d (%s)\n", offer+1, got, why)
		b.unoffer(item, got)
		leave(w)
		return
	}
	if os.Getenv("ENCHTABLE") != "" {
		for _, n := range []int{0, 5, 10, 15} {
			shelves(n)
			for i, it := range enchantKit {
				o, id := b.offers(i)
				fmt.Printf("DATA %d %d %s %s\n", b.enchantSeed, n, it, offerString(o))
				for i, x := range o {
					fmt.Printf("NAME %d %d %s %d %s\n", b.enchantSeed, n, it, i, x.Name)
				}
				if id != 0 {
					b.unoffer(i, id)
				}
			}
		}
		leave(w)
		return
	}
	first := show("diamond pickaxe, 15 shelves", 0)
	fmt.Println("  same again when put back:", show("diamond pickaxe again", 0) == first)

	for _, seed := range []int32{1, 1, 12345} {
		_ = b.conn.WritePacket(&packet.PlayerAction{EntityRuntimeID: b.rid, ActionType: protocol.PlayerActionSetEnchantmentSeed, BlockFace: seed})
		b.idle(4)
		show(fmt.Sprintf("after SetEnchantmentSeed %d", seed), 0)
	}

	shelves(15)

	// An offer made for the golden pickaxe, spent on the diamond one.
	gold, id := b.offers(1)
	b.unoffer(1, id)
	dia, on := b.offers(0)
	if len(gold) < 3 || len(dia) < 3 {
		fmt.Println("  no offers, stop")
		return
	}
	fmt.Println("  gold offers:   ", offerString(gold), "ids", gold[0].RecipeNetworkID, gold[2].RecipeNetworkID)
	fmt.Println("  diamond offers:", offerString(dia), "ids", dia[0].RecipeNetworkID, dia[2].RecipeNetworkID)
	got, why := b.enchantWith(gold[2].RecipeNetworkID, "minecraft:diamond_pickaxe", on, lapis, 3)
	fmt.Printf("  golden offer on the diamond pickaxe: stack %d (%s)\n", got, why)

	if got == 0 { // refused: the honest way, which also shows the reroll
		got, why = b.enchantWith(dia[0].RecipeNetworkID, "minecraft:diamond_pickaxe", on, lapis, 1)
		fmt.Printf("  its own cheapest offer: stack %d (%s)\n", got, why)
	}
	b.idle(5)
	if got != 0 {
		b.unoffer(0, got)
	}
	show("golden pickaxe after one enchant", 1)
	leave(w)
}
