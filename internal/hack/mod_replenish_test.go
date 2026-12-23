package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestAutoReplenishRefillsAndSwallowsResponse(t *testing.T) {
	w := testWorld()
	openTestUserInventory(w)
	ctx := &fakeCtx{}
	m := NewAutoReplenish()
	_ = m.OnEnable(ctx, w)

	// Hotbar slot 2 has 8 cobblestone (at threshold -> no refill).
	w.Inventory[2] = item(13, 8)
	w.Inventory[15] = item(13, 64)
	w.Inventory[15].StackNetworkID = 2015
	_ = m.OnTick(ctx, w)
	if len(ctx.toServer) != 0 {
		t.Fatalf("stack at threshold (8) should not refill")
	}

	// Drops to 7 -> refills 57 from slot 15 into slot 2 (to 64, leaving 7 in slot 15).
	w.Inventory[2].Stack.Count = 7
	_ = m.OnTick(ctx, w)

	reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 1 || len(reqs[0].Requests) != 1 {
		t.Fatalf("got %d ItemStackRequests, want 1", len(reqs))
	}
	req := reqs[0].Requests[0]
	act, ok := req.Actions[0].(*protocol.PlaceStackRequestAction)
	if !ok {
		t.Fatalf("action = %T, want *PlaceStackRequestAction", req.Actions[0])
	}
	if act.Count != 57 ||
		act.Source.Container.ContainerID != protocol.ContainerInventory || act.Source.Slot != 15 || act.Source.StackNetworkID != 2015 ||
		act.Destination.Container.ContainerID != protocol.ContainerHotBar || act.Destination.Slot != 2 {
		t.Fatalf("unexpected PlaceStackRequestAction: %+v", act)
	}
	if w.Inventory[2].Stack.Count != 64 || w.Inventory[15].Stack.Count != 7 {
		t.Fatalf("optimistic counts: dst=%d src=%d, want 64 and 7", w.Inventory[2].Stack.Count, w.Inventory[15].Stack.Count)
	}
	slots := sentTo[*packet.InventorySlot](ctx.toClient)
	if len(slots) != 2 {
		t.Fatalf("sent %d InventorySlot updates to client, want 2", len(slots))
	}

	// Response for our request ID is swallowed; unrelated response passes through.
	resp := &packet.ItemStackResponse{
		Responses: []protocol.ItemStackResponse{
			{Status: protocol.ItemStackResponseStatusOK, RequestID: req.RequestID},
			{Status: protocol.ItemStackResponseStatusOK, RequestID: 999},
		},
	}
	out, drop := serverInv(ctx, w, resp)
	if drop {
		t.Fatalf("mixed response should not be fully dropped")
	}
	kept := out.(*packet.ItemStackResponse).Responses
	if len(kept) != 1 || kept[0].RequestID != 999 {
		t.Fatalf("kept responses = %+v, want only 999", kept)
	}
}

func TestAutoReplenishCooldownAndOnePerTick(t *testing.T) {
	w := testWorld()
	openTestUserInventory(w)
	ctx := &fakeCtx{}
	m := NewAutoReplenish()
	_ = m.OnEnable(ctx, w)

	// Two low hotbar stacks with matching reserves in main inventory.
	w.Inventory[0] = item(13, 3) // cobblestone
	w.Inventory[1] = item(12, 2) // cooked_beef
	w.Inventory[10] = item(13, 20)
	w.Inventory[11] = item(12, 16)

	// Tick 1: only one refill sent.
	_ = m.OnTick(ctx, w)
	if len(sentTo[*packet.ItemStackRequest](ctx.toServer)) != 1 {
		t.Fatalf("expected 1 refill on first tick, got %d", len(sentTo[*packet.ItemStackRequest](ctx.toServer)))
	}

	// During cooldown ticks: no second refill yet.
	ctx.toServer = nil
	for range replenishCooldownTicks {
		_ = m.OnTick(ctx, w)
	}
	if len(sentTo[*packet.ItemStackRequest](ctx.toServer)) != 0 {
		t.Fatalf("refilled during cooldown")
	}

	// After cooldown: second hotbar stack refills.
	_ = m.OnTick(ctx, w)
	if len(sentTo[*packet.ItemStackRequest](ctx.toServer)) != 1 {
		t.Fatalf("expected second refill after cooldown")
	}
	if w.Inventory[1].Stack.Count != 18 || w.Inventory[11].Stack.Count != 0 {
		t.Fatalf("second stack counts: dst=%d src=%d, want 18 and 0", w.Inventory[1].Stack.Count, w.Inventory[11].Stack.Count)
	}
}

func TestAutoReplenishSkipsNonStackableAndRespectsStack16(t *testing.T) {
	w := testWorld()
	openTestUserInventory(w)
	w.ItemNames[30] = "minecraft:ender_pearl"
	ctx := &fakeCtx{}
	m := NewAutoReplenish()
	_ = m.OnEnable(ctx, w)

	// Non-stackable diamond sword and totem should never trigger replenish.
	w.Inventory[0] = item(11, 1) // diamond_sword
	w.Inventory[9] = item(11, 1)
	w.Inventory[1] = item(10, 1) // totem_of_undying
	w.Inventory[10] = item(10, 1)
	_ = m.OnTick(ctx, w)
	if len(ctx.toServer) != 0 {
		t.Fatalf("non-stackable items triggered replenish")
	}

	// Ender pearl stacks to 16: 4 in hotbar + 16 in inv -> moves 12 (leaving 4).
	w.Inventory[2] = item(30, 4)
	w.Inventory[12] = item(30, 16)
	_ = m.OnTick(ctx, w)
	reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 1 {
		t.Fatalf("expected ender_pearl refill")
	}
	act := reqs[0].Requests[0].Actions[0].(*protocol.PlaceStackRequestAction)
	if act.Count != 12 {
		t.Fatalf("ender_pearl move count = %d, want 12 (max stack 16)", act.Count)
	}
}

func TestAutoReplenishDisabledSendsNothing(t *testing.T) {
	w := testWorld()
	openTestUserInventory(w)
	ctx := &fakeCtx{}
	m := NewAutoReplenish()
	mgr := NewManager(ctx, w, "", []Module{m})
	if m.Enabled() {
		t.Fatalf("expected module disabled by default")
	}
	w.Inventory[0] = item(13, 2)
	w.Inventory[10] = item(13, 64)
	resp := &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: -3001}}}
	out, drop := mgr.HandleServer(resp)
	if drop || out != resp || len(ctx.toServer) != 0 || len(ctx.toClient) != 0 {
		t.Fatalf("disabled replenish acted: drop=%v server=%d client=%d", drop, len(ctx.toServer), len(ctx.toClient))
	}
}

func TestItemMaxStack(t *testing.T) {
	for name, want := range map[string]int{
		"": 0, "minecraft:cobblestone": 64, "minecraft:golden_apple": 64, "minecraft:oak_sign": 16, "minecraft:banner": 16,
		"minecraft:blue_egg": 16, "minecraft:bucket": 16, "minecraft:cod_bucket": 1, "minecraft:lava_bucket": 1,
		"minecraft:bundle": 1, "minecraft:red_bundle": 1, "minecraft:green_harness": 1, "minecraft:music_disc_cat": 1,
		"minecraft:creeper_banner_pattern": 1, "minecraft:bamboo_chest_raft": 1, "minecraft:bed": 1, "minecraft:minecart": 1,
		"minecraft:copper_pickaxe": 1, "minecraft:copper_boots": 1, "minecraft:iron_spear": 1, "minecraft:iron_nautilus_armor": 1,
	} {
		if got := itemMaxStack(name); got != want {
			t.Errorf("itemMaxStack(%q) = %d, want %d", name, got, want)
		}
	}
	if minerStackable("minecraft:filled_map") || minerStackable("minecraft:cod_bucket") || !minerStackable("minecraft:cobblestone") {
		t.Error("the miner merges what cannot stack, or not what can")
	}
}

func TestAutoReplenishWaitsAfterARefusal(t *testing.T) {
	w := testWorld()
	openTestUserInventory(w)
	ctx := &fakeCtx{}
	m := NewAutoReplenish()
	w.Inventory[0], w.Inventory[9] = item(13, 2), item(13, 30)
	_ = m.OnTick(ctx, w)
	reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 1 {
		t.Fatalf("want 1 request, got %d", len(reqs))
	}
	serverInv(ctx, w, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{
		{RequestID: reqs[0].Requests[0].RequestID, Status: protocol.ItemStackResponseStatusError},
	}})
	if w.Inventory[0].Stack.Count != 2 || w.Inventory[9].Stack.Count != 30 {
		t.Fatalf("refused move not undone: %d and %d", w.Inventory[0].Stack.Count, w.Inventory[9].Stack.Count)
	}
	for range refusedRetryTicks {
		_ = m.OnTick(ctx, w)
	}
	if n := len(sentTo[*packet.ItemStackRequest](ctx.toServer)); n != 1 {
		t.Fatalf("asked again right away: %d requests", n)
	}
	_ = m.OnTick(ctx, w)
	if n := len(sentTo[*packet.ItemStackRequest](ctx.toServer)); n != 2 {
		t.Fatalf("never asked again: %d requests", n)
	}
}
