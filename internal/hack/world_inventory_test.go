package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestWorldItemStackRequestMoveAndAutoToolImmediate(t *testing.T) {
	w := autoToolTestWorld(map[protocol.BlockPos]string{
		{1, 64, 0}: "minecraft:stone",
	})
	pick := item(7, 1) // netherite_pickaxe
	pick.StackNetworkID = 42
	w.Inventory[0] = item(1, 64) // cobblestone
	w.Inventory[8] = pick
	w.Self.HeldSlot = 0

	ctx := &fakeCtx{}
	m := NewManager(ctx, w, "", []Module{NewAutoTool()})
	if err := m.SetEnabled("autotool", true); err != nil {
		t.Fatal(err)
	}

	// Player drags pickaxe from hotbar slot 8 -> cursor -> hotbar slot 2 (standard Bedrock 2-step).
	take := &protocol.TakeStackRequestAction{}
	take.Count = 1
	take.Source = protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: protocol.ContainerHotBar},
		Slot:           8,
		StackNetworkID: 42,
	}
	take.Destination = protocol.StackRequestSlotInfo{
		Container: protocol.FullContainerName{ContainerID: protocol.ContainerCursor},
		Slot:      0,
	}
	m.HandleClient(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{{
		RequestID: 1,
		Actions:   []protocol.StackRequestAction{take},
	}}})

	place := &protocol.PlaceStackRequestAction{}
	place.Count = 1
	place.Source = protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: protocol.ContainerCursor},
		Slot:           0,
		StackNetworkID: 42,
	}
	place.Destination = protocol.StackRequestSlotInfo{
		Container: protocol.FullContainerName{ContainerID: protocol.ContainerHotBar},
		Slot:      2,
	}
	m.HandleClient(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{{
		RequestID: 3,
		Actions:   []protocol.StackRequestAction{place},
	}}})

	// Before any ItemStackResponse arrives, World.Inventory must already reflect slot 2 (not 8).
	if got := w.ItemName(w.Inventory[2]); got != "minecraft:netherite_pickaxe" {
		t.Fatalf("slot 2 = %q, want minecraft:netherite_pickaxe", got)
	}
	if w.Inventory[8].Stack.Count != 0 {
		t.Fatalf("slot 8 still occupied: %+v", w.Inventory[8])
	}

	// AutoTool must immediately switch to slot 2, not stale slot 8.
	m.HandleClient(startBreakAuthInput(protocol.BlockPos{1, 64, 0}, 1))
	if w.Self.HeldSlot != 2 {
		t.Fatalf("AutoTool HeldSlot = %d, want 2", w.Self.HeldSlot)
	}

	// Server OK response updates StackNetworkID cleanly.
	m.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{
		{
			RequestID: 3,
			Status:    protocol.ItemStackResponseStatusOK,
			ContainerInfo: []protocol.StackResponseContainerInfo{{
				Container: protocol.FullContainerName{ContainerID: protocol.ContainerHotBar},
				SlotInfo:  []protocol.StackResponseSlotInfo{{Slot: 2, HotbarSlot: 2, Count: 1, StackNetworkID: 99}},
			}},
		},
	}})
	if w.Inventory[2].StackNetworkID != 99 {
		t.Fatalf("slot 2 StackNetworkID = %d, want 99", w.Inventory[2].StackNetworkID)
	}
}

func TestWorldItemStackRequestSwapAndRollbackOnError(t *testing.T) {
	w := autoToolTestWorld(nil)
	w.Inventory[2] = item(1, 32) // cobblestone
	w.Inventory[8] = item(6, 1)  // diamond_pickaxe

	m := NewManager(&fakeCtx{}, w, "", nil)
	m.HandleClient(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{{
		RequestID: 11,
		Actions: []protocol.StackRequestAction{&protocol.SwapStackRequestAction{
			Source: protocol.StackRequestSlotInfo{
				Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
				Slot:      8,
			},
			Destination: protocol.StackRequestSlotInfo{
				Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
				Slot:      2,
			},
		}},
	}}})
	if w.ItemName(w.Inventory[2]) != "minecraft:diamond_pickaxe" || w.ItemName(w.Inventory[8]) != "minecraft:cobblestone" {
		t.Fatalf("after swap: slot2=%q slot8=%q", w.ItemName(w.Inventory[2]), w.ItemName(w.Inventory[8]))
	}

	// Server rejects request 11 -> must roll back cleanly.
	m.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
		RequestID: 11,
		Status:    protocol.ItemStackResponseStatusError,
	}}})
	if w.ItemName(w.Inventory[8]) != "minecraft:diamond_pickaxe" || w.ItemName(w.Inventory[2]) != "minecraft:cobblestone" {
		t.Fatalf("after rollback: slot2=%q slot8=%q", w.ItemName(w.Inventory[2]), w.ItemName(w.Inventory[8]))
	}
}

func TestWorldItemStackRequestDrop(t *testing.T) {
	w := autoToolTestWorld(nil)
	w.Inventory[4] = item(1, 10)
	m := NewManager(&fakeCtx{}, w, "", nil)

	m.HandleClient(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{{
		RequestID: 21,
		Actions: []protocol.StackRequestAction{&protocol.DropStackRequestAction{
			Count: 4,
			Source: protocol.StackRequestSlotInfo{
				Container: protocol.FullContainerName{ContainerID: protocol.ContainerHotBar},
				Slot:      4,
			},
		}},
	}}})
	if w.Inventory[4].Stack.Count != 6 {
		t.Fatalf("after drop 4: count=%d, want 6", w.Inventory[4].Stack.Count)
	}
}

func TestZombifiedPiglinNotHostile(t *testing.T) {
	for _, typ := range []string{"minecraft:zombie_pigman", "zombie_pigman", "minecraft:zombified_piglin", "zombified_piglin"} {
		if (&Entity{Type: typ}).IsHostile() {
			t.Fatalf("%q reported as hostile; zombified piglins must be neutral", typ)
		}
	}
	if !(&Entity{Type: "minecraft:piglin_brute"}).IsHostile() {
		t.Fatal("piglin_brute should remain hostile")
	}
}
