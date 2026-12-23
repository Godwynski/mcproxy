package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	idIronHelmet    = 20
	idDiamondHelmet = 21
	idLeatherHelmet = 22
	idElytra        = 23
	idDiamondChest  = 24
	idDiamondSword  = 25
	idTurtleHelmet  = 26
)

func armorWorld() *World {
	return NewWorld(minecraft.GameData{
		EntityRuntimeID: 1, EntityUniqueID: 1,
		Items: []protocol.ItemEntry{
			{Name: "minecraft:iron_helmet", RuntimeID: idIronHelmet},
			{Name: "minecraft:diamond_helmet", RuntimeID: idDiamondHelmet},
			{Name: "minecraft:leather_helmet", RuntimeID: idLeatherHelmet},
			{Name: "minecraft:elytra", RuntimeID: idElytra},
			{Name: "minecraft:diamond_chestplate", RuntimeID: idDiamondChest},
			{Name: "minecraft:diamond_sword", RuntimeID: idDiamondSword},
			{Name: "minecraft:turtle_helmet", RuntimeID: idTurtleHelmet},
		},
	})
}

func TestAutoArmorScore(t *testing.T) {
	// Each list goes from the worst piece to the best one.
	for slot, names := range [4][]string{
		{"leather_helmet", "golden_helmet", "copper_helmet", "chainmail_helmet", "iron_helmet", "diamond_helmet", "netherite_helmet"},
		{"leather_chestplate", "copper_chestplate", "golden_chestplate", "chainmail_chestplate", "iron_chestplate", "diamond_chestplate", "netherite_chestplate"},
		{"leather_leggings", "golden_leggings", "copper_leggings", "chainmail_leggings", "iron_leggings", "diamond_leggings", "netherite_leggings"},
		{"leather_boots", "golden_boots", "copper_boots", "chainmail_boots", "iron_boots", "diamond_boots", "netherite_boots"},
	} {
		last := 0
		for _, name := range names {
			got := autoarmorScore("minecraft:"+name, slot)
			if got <= last {
				t.Errorf("score(%q)=%d, want more than %d", name, got, last)
			}
			last = got
		}
	}
	if turtle, iron := autoarmorScore("minecraft:turtle_helmet", 0), autoarmorScore("minecraft:iron_helmet", 0); turtle != iron {
		t.Errorf("turtle helmet %d, iron helmet %d", turtle, iron)
	}
	for _, c := range []struct {
		name string
		slot int
	}{{"minecraft:turtle_helmet", 1}, {"minecraft:diamond_boots", 0}, {"minecraft:diamond_sword", 0}, {"minecraft:straw_helmet", 0}, {"", 2}} {
		if got := autoarmorScore(c.name, c.slot); got != 0 {
			t.Errorf("score(%q,%d)=%d want 0", c.name, c.slot, got)
		}
	}
}

func TestAutoArmorCountsProtectionAndLeavesCursedPieces(t *testing.T) {
	for _, tc := range []struct {
		name       string
		worn, have protocol.ItemInstance
		want       int
	}{
		{"plain diamond does not replace Protection IV iron", enchantedItem(idIronHelmet, 0, [2]int16{enchantProtection, 4}), item(idDiamondHelmet, 1), 0},
		{"Protection IV iron replaces plain diamond", item(idDiamondHelmet, 1), enchantedItem(idIronHelmet, 0, [2]int16{enchantProtection, 4}), 1},
		{"a worn cursed piece cannot come off", enchantedItem(idLeatherHelmet, 0, [2]int16{enchantBinding, 1}), item(idDiamondHelmet, 1), 0},
		{"a cursed piece is never put on", item(idLeatherHelmet, 1), enchantedItem(idDiamondHelmet, 0, [2]int16{enchantBinding, 1}), 0},
	} {
		w, ctx, m := armorWorld(), &fakeCtx{}, NewAutoArmor()
		openTestUserInventory(w)
		w.Armour[0], w.Inventory[0] = tc.worn, tc.have
		_ = m.OnTick(ctx, w)
		if got := len(sentTo[*packet.ItemStackRequest](ctx.toServer)); got != tc.want {
			t.Errorf("%s: %d requests, want %d", tc.name, got, tc.want)
		}
	}
}

func TestAutoArmorEquipsEmptySlot(t *testing.T) {
	w := armorWorld()
	openTestUserInventory(w)
	piece := item(idIronHelmet, 1)
	w.Inventory[12] = piece
	m := NewAutoArmor()
	m.setEnabled(true)
	ctx := &fakeCtx{}
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 1 {
		t.Fatalf("want 1 request, got %d", len(reqs))
	}
	act, ok := reqs[0].Requests[0].Actions[0].(*protocol.PlaceStackRequestAction)
	if !ok {
		t.Fatalf("want Place action, got %T", reqs[0].Requests[0].Actions[0])
	}
	if act.Source.Slot != 12 || act.Source.Container.ContainerID != protocol.ContainerInventory ||
		act.Source.StackNetworkID != piece.StackNetworkID ||
		act.Destination.Container.ContainerID != protocol.ContainerArmor || act.Destination.Slot != 0 {
		t.Fatalf("bad action %+v", act)
	}
	if w.Armour[0].StackNetworkID != piece.StackNetworkID || w.Inventory[12].Stack.Count != 0 {
		t.Fatalf("optimistic state not applied")
	}
	if n := len(sentTo[*packet.InventorySlot](ctx.toClient)); n != 2 {
		t.Fatalf("want 2 client slot updates, got %d", n)
	}
}

func TestAutoArmorUpgradesWithSwapFromHotbar(t *testing.T) {
	w := armorWorld()
	openTestUserInventory(w)
	w.Armour[0] = item(idIronHelmet, 1)
	w.Inventory[2] = item(idDiamondHelmet, 1)
	m := NewAutoArmor()
	m.setEnabled(true)
	ctx := &fakeCtx{}
	_ = m.OnTick(ctx, w)
	reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 1 {
		t.Fatalf("want 1 request, got %d", len(reqs))
	}
	act, ok := reqs[0].Requests[0].Actions[0].(*protocol.SwapStackRequestAction)
	if !ok {
		t.Fatalf("want Swap, got %T", reqs[0].Requests[0].Actions[0])
	}
	if act.Source.Container.ContainerID != protocol.ContainerHotBar || act.Destination.StackNetworkID != item(idIronHelmet, 1).StackNetworkID {
		t.Fatalf("bad swap %+v", act)
	}
	if w.Armour[0].Stack.NetworkID != idDiamondHelmet || w.Inventory[2].Stack.NetworkID != idIronHelmet {
		t.Fatalf("items not swapped locally")
	}
}

func TestAutoArmorNoUpgradeCases(t *testing.T) {
	w := armorWorld()
	openTestUserInventory(w)
	w.Armour[0] = item(idDiamondHelmet, 1)
	w.Inventory[0] = item(idIronHelmet, 1)    // worse
	w.Inventory[1] = item(idDiamondHelmet, 1) // equal, not strictly better
	w.Inventory[2] = item(idDiamondSword, 1)  // not armor
	m := NewAutoArmor()
	m.setEnabled(true)
	ctx := &fakeCtx{}
	_ = m.OnTick(ctx, w)
	if len(ctx.toServer) != 0 {
		t.Fatalf("expected no request, got %d", len(ctx.toServer))
	}
}

func TestAutoArmorTurtleHelmetEqualsIron(t *testing.T) {
	w := armorWorld()
	openTestUserInventory(w)
	w.Armour[0] = item(idIronHelmet, 1)
	w.Inventory[0] = item(idTurtleHelmet, 1)
	m := NewAutoArmor()
	m.setEnabled(true)
	ctx := &fakeCtx{}
	_ = m.OnTick(ctx, w)
	if len(ctx.toServer) != 0 {
		t.Fatalf("turtle must not replace iron")
	}
	w.Armour[0] = item(idLeatherHelmet, 1)
	m.ticks = 0
	_ = m.OnTick(ctx, w)
	if len(ctx.toServer) != 1 {
		t.Fatalf("turtle should replace leather")
	}
}

func TestAutoArmorKeepsElytra(t *testing.T) {
	w := armorWorld()
	openTestUserInventory(w)
	w.Armour[1] = item(idElytra, 1)
	w.Inventory[0] = item(idDiamondChest, 1)
	m := NewAutoArmor()
	m.setEnabled(true)
	ctx := &fakeCtx{}
	_ = m.OnTick(ctx, w)
	if len(ctx.toServer) != 0 {
		t.Fatalf("elytra must be kept")
	}
	m.keepElytra.Value = false
	w.Self.Gliding = true
	m.ticks = 0
	_ = m.OnTick(ctx, w)
	if len(ctx.toServer) != 0 {
		t.Fatalf("the elytra must stay on mid-glide even with keepelytra off")
	}
	w.Self.Gliding = false
	m.ticks = 0
	_ = m.OnTick(ctx, w)
	if len(sentTo[*packet.ItemStackRequest](ctx.toServer)) != 1 {
		t.Fatalf("elytra should be replaceable when keepelytra is off")
	}
}

func TestAutoArmorDelayAndDead(t *testing.T) {
	w := armorWorld()
	openTestUserInventory(w)
	w.Inventory[0] = item(idIronHelmet, 1)
	m := NewAutoArmor()
	m.setEnabled(true)
	ctx := &fakeCtx{}
	w.Self.Dead = true
	_ = m.OnTick(ctx, w)
	if len(ctx.toServer) != 0 {
		t.Fatalf("must not act while dead")
	}
	w.Self.Dead = false
	_ = m.OnTick(ctx, w) // swap, pending now
	if len(ctx.toServer) != 1 {
		t.Fatalf("expected swap")
	}
	for range 30 { // pending blocks further swaps
		_ = m.OnTick(ctx, w)
	}
	if len(ctx.toServer) != 1 {
		t.Fatalf("one swap at a time, got %d", len(ctx.toServer))
	}
}

func TestAutoArmorResponseHandling(t *testing.T) {
	w := armorWorld()
	openTestUserInventory(w)
	piece := item(idIronHelmet, 1)
	w.Inventory[5] = piece
	m := NewAutoArmor()
	m.setEnabled(true)
	ctx := &fakeCtx{}
	_ = m.OnTick(ctx, w)
	firstID := sentTo[*packet.ItemStackRequest](ctx.toServer)[0].Requests[0].RequestID

	// Unrelated response untouched.
	orig := &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: -5}}}
	if out, drop := serverInv(ctx, w, orig); drop || out != orig {
		t.Fatalf("unrelated response must pass through")
	}

	// Rejection rolls back and resends real slots; mixed packet keeps the client's response.
	ctx.toClient = nil
	out, drop := serverInv(ctx, w, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{
		{RequestID: -3}, {RequestID: firstID, Status: protocol.ItemStackResponseStatusError},
	}})
	if drop || len(out.(*packet.ItemStackResponse).Responses) != 1 {
		t.Fatalf("expected only client response kept")
	}
	if w.Inventory[5].StackNetworkID != piece.StackNetworkID || w.Armour[0].Stack.Count != 0 {
		t.Fatalf("rollback failed")
	}
	slots := sentTo[*packet.InventorySlot](ctx.toClient)
	if len(slots) != 2 || slots[0].NewItem.StackNetworkID != piece.StackNetworkID || slots[1].WindowID != protocol.WindowIDArmour {
		t.Fatalf("client not resynced: %+v", slots)
	}
	if len(m.pending) != 0 {
		t.Fatalf("pending not cleared")
	}
	for range refusedRetryTicks {
		_ = m.OnTick(ctx, w)
	}
	if n := len(sentTo[*packet.ItemStackRequest](ctx.toServer)); n != 1 {
		t.Fatalf("a refused swap was sent again right away: %d requests", n)
	}

	// Successful response is swallowed and keeps the optimistic state.
	m.ticks = 0
	_ = m.OnTick(ctx, w)
	secondID := sentTo[*packet.ItemStackRequest](ctx.toServer)[1].Requests[0].RequestID
	out, drop = serverInv(ctx, w, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: secondID}}})
	if !drop || out != nil {
		t.Fatalf("our OK response must be dropped")
	}
	if w.Armour[0].StackNetworkID != piece.StackNetworkID {
		t.Fatalf("OK response must keep equipped piece")
	}
}
