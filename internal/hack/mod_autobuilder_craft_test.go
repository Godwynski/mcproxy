package hack

import (
	"testing"

	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestAutoBuilderCraftsAdvertisedRecipeWithActualStackIDs(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	config := DefaultBuilderConfig()
	config.Anchor, config.Mode, config.Material = mcstructure.Pos{X: 2, Y: 64}, "full", "full"
	b := fixtureManagedBuilder(w, config)
	b.structure.Blocks[0].Name, b.structure.Blocks[0].ItemName = "minecraft:oak_planks", "minecraft:oak_planks"
	b.blueprint = b.structure.Transform("planks", config.Anchor, 0, "none")
	w.ItemNames[19] = "minecraft:oak_log"
	w.Inventory[0] = item(19, 2)
	w.Inventory[0].StackNetworkID = 23
	grid.set(2, 63, 0, "minecraft:stone", nil)
	manager := NewManager(ctx, w, "", []Module{b})

	manager.HandleClient(authInput(w.Self.Pos, 1))
	if len(sentTo[*packet.Interact](ctx.toServer)) != 0 {
		t.Fatal("opened crafting before receiving server recipes")
	}
	manager.HandleServer(&packet.CraftingData{ClearRecipes: true, ShapedRecipes: []protocol.ShapedRecipe{
		{Width: 1, Height: 1, Block: "crafting_table", RecipeNetworkID: 3984,
			Input:  []protocol.ItemDescriptorCount{{Descriptor: &protocol.DefaultItemDescriptor{Name: "minecraft:oak_log", MetadataValue: 32767}, Count: 1}},
			Output: []protocol.ItemStack{item(11, 4).Stack}},
	}})

	manager.HandleClient(authInput(w.Self.Pos, 2))
	if len(sentTo[*packet.ItemStackRequest](ctx.toServer)) != 0 {
		t.Fatal("sent a craft before inventory was opened by the server")
	}
	manager.HandleServer(&packet.ContainerOpen{WindowID: 5, ContainerType: 0xff})
	requests := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(requests) != 1 || len(requests[0].Requests[0].Actions) != 4 {
		t.Fatalf("expected one four-action craft, got %+v", requests)
	}
	req := requests[0].Requests[0]
	craft := req.Actions[0].(*protocol.AutoCraftRecipeStackRequestAction)
	consume := req.Actions[2].(*protocol.ConsumeStackRequestAction)
	take := req.Actions[3].(*protocol.TakeStackRequestAction)
	if craft.RecipeNetworkID != 3984 || craft.NumberOfCrafts != 1 || req.FilterCause != -1 ||
		consume.Source.StackNetworkID != 23 || consume.Count != 1 || req.RequestID >= 0 ||
		take.Source.StackNetworkID != req.RequestID || take.Source.Slot != 50 || take.Destination.Slot != 9 ||
		take.Count != 4 || w.Inventory[9].Stack.Count != 0 {
		t.Fatalf("used invalid crafting semantics: %+v, %+v, %+v", craft, consume, take)
	}
	manager.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
		RequestID: req.RequestID, Status: protocol.ItemStackResponseStatusOK, ContainerInfo: []protocol.StackResponseContainerInfo{{
			Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
			SlotInfo: []protocol.StackResponseSlotInfo{
				{Slot: 0, Count: 1, StackNetworkID: 23}, {Slot: 9, Count: 4, StackNetworkID: 30},
			},
		}},
	}}})
	if w.Inventory[0].Stack.Count != 1 || w.ItemName(w.Inventory[9]) != "minecraft:oak_planks" || w.Inventory[9].StackNetworkID != 30 {
		t.Fatalf("missed authoritative inventory changes: source %+v output %+v", w.Inventory[0], w.Inventory[9])
	}
}

func TestAutoBuilderDoesNotCraftWithProtectedOrReservedInputs(t *testing.T) {
	w, _ := builderTestWorld()
	config := DefaultBuilderConfig()
	config.Anchor, config.Mode, config.Material = mcstructure.Pos{X: 2, Y: 64}, "full", "full"
	b := fixtureManagedBuilder(w, config)
	w.ItemNames[19] = "minecraft:oak_log"
	w.Inventory[0] = item(19, 1)
	w.Inventory[0].StackNetworkID = 22
	recipe := builderRecipe{id: 7, name: "minecraft:oak_planks", output: item(11, 4).Stack, inputs: []protocol.ItemDescriptorCount{{
		Descriptor: &protocol.DefaultItemDescriptor{Name: "minecraft:oak_log", MetadataValue: 32767}, Count: 1,
	}}}
	plan, deficit := builderRecipeInputs(w, recipe, map[string]int{"minecraft:oak_log": 1})
	if len(plan.slots) != 0 || deficit != "minecraft:oak_log" {
		t.Fatal("recipe consumed a log reserved for the blueprint")
	}
	b.observeServerPacket(w, &packet.CraftingData{ShapelessRecipes: []protocol.ShapelessRecipe{{
		Block: "crafting_table", RecipeNetworkID: 12, Output: []protocol.ItemStack{item(11, 4).Stack},
		Input: []protocol.ItemDescriptorCount{
			{Descriptor: &protocol.DefaultItemDescriptor{Name: "minecraft:cooked_beef"}, Count: 1},
		},
	}}})
	if len(b.craftRecipes["minecraft:oak_planks"]) != 0 {
		t.Fatal("registered recipe that consumes protected food")
	}
}
