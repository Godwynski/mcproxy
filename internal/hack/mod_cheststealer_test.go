package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func openTestChest(w *World, winID byte, items ...protocol.ItemInstance) {
	w.ObserveServer(&packet.ContainerOpen{
		WindowID:          winID,
		ContainerType:     protocol.ContainerTypeContainer,
		ContainerPosition: protocol.BlockPos{5, 64, 5},
	})
	w.ObserveServer(&packet.InventoryContent{
		WindowID:  uint32(winID),
		Container: protocol.FullContainerName{ContainerID: protocol.ContainerLevelEntity},
		Content:   items,
	})
}

func TestChestStealer_HappyPathAndPacing(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	mod := NewChestStealer()
	m := NewManager(ctx, w, "", []Module{mod})
	_ = m.SetEnabled("cheststealer", true)

	openTestChest(w, 2, item(11, 1), item(13, 16))

	// Tick 1: steals slot 0 (diamond_sword) into hotbar slot 0.
	_ = mod.OnTick(ctx, w)
	reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 1 {
		t.Fatalf("expected 1 ItemStackRequest on tick 1, got %d", len(reqs))
	}
	req0 := reqs[0].Requests[0]
	if req0.RequestID >= 0 {
		t.Fatalf("expected negative RequestID, got %d", req0.RequestID)
	}
	act0, ok := req0.Actions[0].(*protocol.PlaceStackRequestAction)
	if !ok {
		t.Fatalf("expected PlaceStackRequestAction, got %T", req0.Actions[0])
	}
	if act0.Count != 1 || act0.Source.Container.ContainerID != protocol.ContainerLevelEntity ||
		act0.Source.Slot != 0 || act0.Source.StackNetworkID != 1011 ||
		act0.Destination.Container.ContainerID != protocol.ContainerHotBar || act0.Destination.Slot != 0 {
		t.Fatalf("unexpected PlaceStackRequestAction: %+v", act0)
	}

	// Tick 2: default delay is 2, so tick 2 is skipped.
	_ = mod.OnTick(ctx, w)
	if len(sentTo[*packet.ItemStackRequest](ctx.toServer)) != 1 {
		t.Fatalf("expected delay of 2 ticks before second steal")
	}

	// Tick 3: steals slot 1 (cobblestone) into hotbar slot 1.
	_ = mod.OnTick(ctx, w)
	reqs = sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 2 {
		t.Fatalf("expected 2 ItemStackRequests on tick 3, got %d", len(reqs))
	}

	// ItemStackResponse for our request IDs is swallowed; unrelated response is preserved.
	otherResp := protocol.ItemStackResponse{RequestID: -1, Status: protocol.ItemStackResponseStatusOK}
	out, drop := m.HandleServer(&packet.ItemStackResponse{
		Responses: []protocol.ItemStackResponse{
			{RequestID: req0.RequestID, Status: protocol.ItemStackResponseStatusOK},
			otherResp,
		},
	})
	if drop {
		t.Fatalf("should not drop response packet when unrelated response remains")
	}
	kept := out.(*packet.ItemStackResponse).Responses
	if len(kept) != 1 || kept[0].RequestID != -1 {
		t.Fatalf("expected only unrelated response kept, got %+v", kept)
	}
}

func TestChestStealer_MergeStacksAndAutoClose(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	// Put 50 cobblestone in inventory slot 10; chest has 20 cobblestone.
	w.Inventory[10] = item(13, 50)
	// Fill all other inventory slots so only merging into slot 10 can fit the first 14, and slot 0 is empty for remainder.
	for i := 1; i < 36; i++ {
		if i == 10 {
			continue
		}
		w.Inventory[i] = item(11, 1)
	}

	mod := NewChestStealer()
	m := NewManager(ctx, w, "", []Module{mod})
	_ = m.Set("cheststealer", "delay", "1")
	_ = m.Set("cheststealer", "autoclose", "on")
	_ = m.SetEnabled("cheststealer", true)

	// ContainerOpen before InventoryContent arrives must not trigger premature autoclose.
	w.ObserveServer(&packet.ContainerOpen{
		WindowID:          2,
		ContainerType:     protocol.ContainerTypeContainer,
		ContainerPosition: protocol.BlockPos{5, 64, 5},
	})
	_ = mod.OnTick(ctx, w)
	if len(sentTo[*packet.ContainerClose](ctx.toServer)) != 0 || w.Container == nil {
		t.Fatalf("autoclose fired before InventoryContent arrived")
	}

	openTestChest(w, 2, item(13, 20))

	// Tick 1: merges 14 cobblestone into slot 10 (50 -> 64), leaving 6 in chest.
	_ = mod.OnTick(ctx, w)
	if w.Inventory[10].Stack.Count != 64 || w.Container.Content[0].Stack.Count != 6 {
		t.Fatalf("expected merge 14 into slot 10, inv=%d chest=%d", w.Inventory[10].Stack.Count, w.Container.Content[0].Stack.Count)
	}

	// Tick 2: moves remaining 6 into empty slot 0.
	_ = mod.OnTick(ctx, w)
	if w.Inventory[0].Stack.Count != 6 || w.Container.Content[0].Stack.Count != 0 {
		t.Fatalf("expected remaining 6 in slot 0, inv0=%d chest=%d", w.Inventory[0].Stack.Count, w.Container.Content[0].Stack.Count)
	}

	// Tick 3: chest empty -> autoclose sends ContainerClose to server & client.
	_ = mod.OnTick(ctx, w)
	srvClose := sentTo[*packet.ContainerClose](ctx.toServer)
	cliClose := sentTo[*packet.ContainerClose](ctx.toClient)
	if len(srvClose) != 1 || srvClose[0].WindowID != 2 || len(cliClose) != 1 || cliClose[0].WindowID != 2 {
		t.Fatalf("expected ContainerClose on server and client, srv=%+v cli=%+v", srvClose, cliClose)
	}
	if w.Container != nil {
		t.Fatalf("expected w.Container cleared after autoclose")
	}
}

func TestChestStealer_ValuablesFilterAndFullInvAndDisabled(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	w.ItemNames[20] = "minecraft:iron_ingot"
	w.ItemNames[21] = "minecraft:wooden_sword"

	enchSword := item(21, 1)
	enchSword.Stack.NBTData = map[string]any{"ench": []any{map[string]any{"id": int16(9), "lvl": int16(1)}}}

	mod := NewChestStealer()
	m := NewManager(ctx, w, "", []Module{mod})
	_ = m.Set("cheststealer", "delay", "1")
	_ = m.Set("cheststealer", "valuables", "on")

	// Disabled module does nothing.
	openTestChest(w, 2, item(13, 64), item(20, 4), enchSword)
	if mod.Enabled() {
		t.Fatalf("expected disabled by default")
	}
	if len(ctx.toServer) != 0 {
		t.Fatalf("disabled module should not send packets")
	}

	// Enable: steals iron_ingot and enchanted wooden_sword, skips cobblestone.
	_ = m.SetEnabled("cheststealer", true)
	_ = mod.OnTick(ctx, w)
	_ = mod.OnTick(ctx, w)
	_ = mod.OnTick(ctx, w)
	if len(sentTo[*packet.ItemStackRequest](ctx.toServer)) != 2 {
		t.Fatalf("expected 2 valuable steals (iron + enchanted), got %d", len(sentTo[*packet.ItemStackRequest](ctx.toServer)))
	}
	if w.Container.Content[0].Stack.Count != 64 {
		t.Fatalf("cobblestone should have been skipped")
	}

	// Full inventory stops stealing.
	for i := range 36 {
		w.Inventory[i] = item(11, 1)
	}
	openTestChest(w, 3, item(20, 4))
	before := len(sentTo[*packet.ItemStackRequest](ctx.toServer))
	_ = mod.OnTick(ctx, w)
	if len(sentTo[*packet.ItemStackRequest](ctx.toServer)) != before {
		t.Fatalf("expected no steal when inventory is full")
	}

	// Non-lootable container (furnace) is ignored.
	w.Inventory[0] = protocol.ItemInstance{}
	w.ObserveServer(&packet.ContainerOpen{WindowID: 4, ContainerType: protocol.ContainerTypeFurnace})
	w.ObserveServer(&packet.InventoryContent{WindowID: 4, Content: []protocol.ItemInstance{item(20, 4)}})
	_ = mod.OnTick(ctx, w)
	if len(sentTo[*packet.ItemStackRequest](ctx.toServer)) != before {
		t.Fatalf("expected furnace to be ignored by ChestStealer")
	}
}

// Signs stack to 16 and saddles/beds to 1; the stealer must not merge past that.
func TestChestStealerRespectsSmallStackSizes(t *testing.T) {
	w := testWorld()
	w.ItemNames[40] = "minecraft:oak_sign"
	w.ItemNames[41] = "minecraft:saddle"
	w.ItemNames[42] = "minecraft:red_bed"
	for i := range w.Inventory {
		w.Inventory[i] = protocol.ItemInstance{}
	}
	w.Inventory[3] = item(40, 10)
	w.Inventory[4] = item(41, 1)
	w.Inventory[5] = item(42, 1)

	if slot, n := cheststealerFindDest(w, "minecraft:oak_sign", item(40, 20)); slot != 3 || n != 6 {
		t.Fatalf("sign: slot %d count %d, want merge 6 into slot 3", slot, n)
	}
	if slot, _ := cheststealerFindDest(w, "minecraft:saddle", item(41, 1)); slot == 4 {
		t.Fatal("saddle merged onto a saddle")
	}
	if slot, _ := cheststealerFindDest(w, "minecraft:red_bed", item(42, 1)); slot == 5 {
		t.Fatal("bed merged onto a bed")
	}
	for name, want := range map[string]int{
		"minecraft:cobblestone": 64, "minecraft:oak_sign": 16, "minecraft:ender_pearl": 16,
		"minecraft:diamond_sword": 1, "minecraft:shulker_box": 1, "minecraft:white_shulker_box": 1,
		"minecraft:oak_boat": 1, "minecraft:potion": 1, "": 0,
	} {
		if got := itemMaxStack(name); got != want {
			t.Errorf("itemMaxStack(%q) = %d, want %d", name, got, want)
		}
	}
}

// Replenish and ChestStealer both used to start at request ID -3001, so each could claim the other's response.
func TestInventoryModulesUseDistinctRequestIDs(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	openTestUserInventory(w)
	rep, steal := NewAutoReplenish(), NewChestStealer()
	_ = rep.OnEnable(ctx, w)
	_ = steal.OnEnable(ctx, w)

	w.Inventory[2] = item(13, 7)
	w.Inventory[15] = item(13, 64)
	_ = rep.OnTick(ctx, w)
	openTestChest(w, 2, item(11, 1))
	_ = steal.OnTick(ctx, w)

	reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 2 {
		t.Fatalf("want one request from each module, got %d", len(reqs))
	}
	if a, b := reqs[0].Requests[0].RequestID, reqs[1].Requests[0].RequestID; a == b {
		t.Fatalf("both modules sent request ID %d", a)
	}
}

// A rejected steal puts both slots back; an accepted one is swallowed and keeps the move.
func TestChestStealerRejectedMoveIsUndone(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	steal := NewChestStealer()
	_ = steal.OnEnable(ctx, w)
	loot := item(11, 5)
	openTestChest(w, 2, loot)
	_ = steal.OnTick(ctx, w)
	reqs := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(reqs) != 1 {
		t.Fatalf("want 1 request, got %d", len(reqs))
	}
	dst := int(reqs[0].Requests[0].Actions[0].(*protocol.PlaceStackRequestAction).Destination.Slot)
	if w.Container.Content[0].Stack.Count != 0 || w.Inventory[dst].Stack.Count != 5 {
		t.Fatalf("move not predicted: chest=%+v inv=%+v", w.Container.Content[0], w.Inventory[dst])
	}
	ctx.toClient = nil
	out, drop := serverInv(ctx, w, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{
		{RequestID: reqs[0].Requests[0].RequestID, Status: protocol.ItemStackResponseStatusError},
	}})
	if !drop || out != nil {
		t.Fatal("answer to the stealer's request leaked to the client")
	}
	if w.Container.Content[0].Stack.Count != 5 || w.Inventory[dst].Stack.Count != 0 {
		t.Fatalf("rejected move not undone: chest=%+v inv=%+v", w.Container.Content[0], w.Inventory[dst])
	}
	if n := len(sentTo[*packet.InventorySlot](ctx.toClient)); n != 2 {
		t.Fatalf("client not resynced: %d slot packets", n)
	}

	// The refused slot is left alone while this chest is open, and tried again in the next one.
	for range 10 {
		_ = steal.OnTick(ctx, w)
	}
	if n := len(sentTo[*packet.ItemStackRequest](ctx.toServer)); n != 1 {
		t.Fatalf("asked for the refused item again: %d requests", n)
	}
	openTestChest(w, 3, loot)
	_ = steal.OnTick(ctx, w)
	if n := len(sentTo[*packet.ItemStackRequest](ctx.toServer)); n != 2 {
		t.Fatalf("a new chest should be looted: %d requests", n)
	}
}
