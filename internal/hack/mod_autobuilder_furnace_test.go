package hack

import (
	"testing"

	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestAutoBuilderFurnaceRequiresDesignatedWindowAndConfirmsEachMove(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	wantPos := mcstructure.Pos{X: 3, Y: 64}
	furnacePos := mcstructure.Pos{X: 1, Y: 64, Z: 2}
	config := DefaultBuilderConfig()
	config.Anchor, config.Furnace, config.Mode, config.Material = wantPos, &furnacePos, "full", "full"
	b := fixtureManagedBuilder(w, config)
	b.structure.Blocks[0].Name, b.structure.Blocks[0].ItemName = "minecraft:stone", "minecraft:stone"
	b.blueprint = b.structure.Transform("stone", wantPos, 0, "none")
	manager := NewManager(ctx, w, "", []Module{b})
	w.ItemNames[19], w.ItemNames[20] = "minecraft:coal", "minecraft:stone"
	makeStack := func(itemID int32, count uint16, network int32) protocol.ItemInstance {
		stack := item(itemID, count)
		stack.StackNetworkID = network
		return stack
	}
	w.Inventory[0], w.Inventory[3] = makeStack(10, 4, 81), makeStack(19, 2, 82)
	grid.set(3, 63, 0, "minecraft:dirt", nil)
	grid.set(1, 64, 2, "minecraft:furnace", nil)
	initial := authInput(w.Self.Pos, 1)
	manager.HandleClient(initial)
	use, sent := initial.ItemInteractionData.Value()
	if !sent || use.BlockPosition != (protocol.BlockPos{1, 64, 2}) {
		t.Fatalf("expected a normal click on the designated furnace: %+v", use)
	}

	observe := func(window byte, pos protocol.BlockPos, stacks []protocol.ItemInstance) {
		manager.HandleServer(&packet.ContainerOpen{WindowID: window, ContainerPosition: pos, ContainerType: protocol.ContainerTypeFurnace})
		manager.HandleServer(&packet.InventoryContent{WindowID: uint32(window), Content: stacks})
	}
	observe(4, protocol.BlockPos{2, 64, 0}, make([]protocol.ItemInstance, 3))
	manager.HandleClient(authInput(w.Self.Pos, 2))
	if len(sentTo[*packet.ItemStackRequest](ctx.toServer)) != 0 {
		t.Fatal("used an undesignated furnace")
	}
	manager.HandleServer(&packet.ContainerClose{WindowID: 4})
	observe(5, protocol.BlockPos{1, 64, 2}, make([]protocol.ItemInstance, 3))

	getLatest := func(n int) protocol.ItemStackRequest {
		t.Helper()
		requests := sentTo[*packet.ItemStackRequest](ctx.toServer)
		if len(requests) != n {
			t.Fatalf("expected %d requests, got %d", n, len(requests))
		}
		return requests[n-1].Requests[0]
	}
	respond := func(req protocol.ItemStackRequest, part byte, physicalSlot, physicalCount byte, physicalID int32, playerSlot, playerCount byte, playerID int32) {
		_, dropped := manager.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{
			{RequestID: req.RequestID, Status: protocol.ItemStackResponseStatusOK, ContainerInfo: []protocol.StackResponseContainerInfo{
				{Container: protocol.FullContainerName{ContainerID: part}, SlotInfo: []protocol.StackResponseSlotInfo{
					{Slot: physicalSlot, Count: physicalCount, StackNetworkID: physicalID},
				}},
				{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory}, SlotInfo: []protocol.StackResponseSlotInfo{
					{Slot: playerSlot, Count: playerCount, StackNetworkID: playerID},
				}},
			}},
		}})
		if !dropped {
			t.Fatal("the builder did not reconcile its own stack response")
		}
	}
	manager.HandleClient(authInput(w.Self.Pos, 3))
	ingredients := getLatest(1)
	move := ingredients.Actions[0].(*protocol.PlaceStackRequestAction)
	if move.Destination.Container.ContainerID != protocol.ContainerFurnaceIngredient || move.Source.StackNetworkID != 81 ||
		move.Count != 1 || b.job.Smelting.Fed || w.Inventory[0].Stack.Count != 4 {
		t.Fatalf("invalid or optimistic ingredient move: %+v", move)
	}
	respond(ingredients, protocol.ContainerFurnaceIngredient, 0, 1, 83, 0, 3, 81)
	manager.HandleClient(authInput(w.Self.Pos, 4))
	fuel := getLatest(2)
	move = fuel.Actions[0].(*protocol.PlaceStackRequestAction)
	if !b.job.Smelting.Fed || move.Destination.Container.ContainerID != protocol.ContainerFurnaceFuel ||
		move.Source.StackNetworkID != 82 || move.Count != 1 {
		t.Fatalf("unexpected fuel move: %+v", move)
	}
	respond(fuel, protocol.ContainerFurnaceFuel, 1, 1, 84, 3, 1, 82)
	manager.HandleServer(&packet.InventoryContent{WindowID: 5, Content: []protocol.ItemInstance{
		{}, {}, makeStack(20, 1, 85),
	}})
	manager.HandleClient(authInput(w.Self.Pos, 5))
	result := getLatest(3)
	take := result.Actions[0].(*protocol.TakeStackRequestAction)
	if take.Source.Container.ContainerID != protocol.ContainerFurnaceResult || take.Source.StackNetworkID != 85 ||
		take.Destination.Slot != 9 || w.Inventory[9].Stack.Count != 0 {
		t.Fatalf("result was not retrieved through its actual slot: %+v", take)
	}
	respond(result, protocol.ContainerFurnaceResult, 2, 0, 0, 9, 1, 86)
	if b.job.Smelting != nil || w.ItemName(w.Inventory[9]) != "minecraft:stone" || w.Inventory[9].StackNetworkID != 86 {
		t.Fatalf("expected confirmed smelting progress and real item: %+v %+v", b.job.Smelting, w.Inventory[9])
	}
}
