package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestContainerTracking_Lifecycle(t *testing.T) {
	w := testWorld()
	if w.Container != nil {
		t.Fatalf("expected nil container initially")
	}

	pos := protocol.BlockPos{10, 64, -20}
	w.ObserveServer(&packet.ContainerOpen{
		WindowID:          3,
		ContainerType:     protocol.ContainerTypeContainer,
		ContainerPosition: pos,
	})
	if w.Container == nil {
		t.Fatalf("expected container to be tracked after ContainerOpen")
	}
	if w.Container.WindowID != 3 || w.Container.Type != protocol.ContainerTypeContainer || w.Container.Pos != pos {
		t.Fatalf("unexpected container metadata: %+v", w.Container)
	}
	if !w.Container.IsLootable() {
		t.Fatalf("expected chest container to be lootable")
	}
	if got := w.Container.StackContainer().ContainerID; got != protocol.ContainerLevelEntity {
		t.Fatalf("expected fallback ContainerLevelEntity, got %d", got)
	}

	// Populate via InventoryContent, preserving StackNetworkID and FullContainerName.
	it0 := protocol.ItemInstance{
		StackNetworkID: 777,
		Stack:          protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 11}, Count: 1},
	}
	it1 := protocol.ItemInstance{
		StackNetworkID: 888,
		Stack:          protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 13}, Count: 32},
	}
	w.ObserveServer(&packet.InventoryContent{
		WindowID:  3,
		Container: protocol.FullContainerName{ContainerID: protocol.ContainerBarrel},
		Content:   []protocol.ItemInstance{it0, it1},
	})
	if len(w.Container.Content) != 2 || w.Container.Content[0].StackNetworkID != 777 || w.Container.Content[1].StackNetworkID != 888 {
		t.Fatalf("expected stack network IDs preserved, got %+v", w.Container.Content)
	}
	if got := w.Container.StackContainer().ContainerID; got != protocol.ContainerBarrel {
		t.Fatalf("expected FullContainerName from InventoryContent (ContainerBarrel), got %d", got)
	}

	// Update a single slot via InventorySlot.
	it5 := protocol.ItemInstance{
		StackNetworkID: 999,
		Stack:          protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 12}, Count: 5},
	}
	w.ObserveServer(&packet.InventorySlot{
		WindowID: 3,
		Slot:     5,
		NewItem:  it5,
	})
	if len(w.Container.Content) != 6 || w.Container.Content[5].StackNetworkID != 999 || w.Container.Content[5].Stack.Count != 5 {
		t.Fatalf("unexpected slot 5 after InventorySlot: %+v", w.Container.Content)
	}

	// Unrelated window ID does not overwrite or close the tracked container.
	w.ObserveServer(&packet.InventorySlot{WindowID: 9, Slot: 0, NewItem: item(10, 1)})
	w.ObserveServer(&packet.ContainerClose{WindowID: 9})
	if w.Container == nil || w.Container.Content[0].StackNetworkID != 777 {
		t.Fatalf("unrelated window mutated tracked container")
	}

	// Server ContainerClose clears it.
	w.ObserveServer(&packet.ContainerClose{WindowID: 3})
	if w.Container != nil {
		t.Fatalf("expected container cleared on server ContainerClose")
	}
}

func TestContainerTracking_ClientCloseAndEdgeCases(t *testing.T) {
	w := testWorld()

	// WindowIDInventory (0) should not open an external container.
	w.ObserveServer(&packet.ContainerOpen{
		WindowID:      protocol.WindowIDInventory,
		ContainerType: protocol.ContainerTypeContainer,
	})
	if w.Container != nil {
		t.Fatalf("did not expect WindowIDInventory to set w.Container")
	}

	// Open and close from client side.
	w.ObserveServer(&packet.ContainerOpen{
		WindowID:          4,
		ContainerType:     protocol.ContainerTypeFurnace,
		ContainerPosition: protocol.BlockPos{1, 2, 3},
	})
	if w.Container == nil || w.Container.IsLootable() {
		t.Fatalf("furnace should be tracked and non-lootable")
	}
	// Huge slot index is safely ignored.
	w.ObserveServer(&packet.InventorySlot{WindowID: 4, Slot: 500, NewItem: item(13, 1)})
	if len(w.Container.Content) != 0 {
		t.Fatalf("expected out-of-range slot to be ignored")
	}

	w.ObserveClient(&packet.ContainerClose{WindowID: 4})
	if w.Container != nil {
		t.Fatalf("expected container cleared on client ContainerClose")
	}

	// Dimension change also clears an open container.
	w.ObserveServer(&packet.ContainerOpen{WindowID: 5, ContainerType: protocol.ContainerTypeContainer})
	w.ObserveServer(&packet.ChangeDimension{Dimension: 1})
	if w.Container != nil {
		t.Fatalf("expected container cleared on ChangeDimension")
	}
}

// Real servers send no container name with the content. The name in requests then follows from the block.
func TestStackContainerFollowsTheOpenedBlock(t *testing.T) {
	for block, want := range map[string]byte{
		"minecraft:chest":              protocol.ContainerLevelEntity,
		"minecraft:barrel":             protocol.ContainerBarrel,
		"minecraft:undyed_shulker_box": protocol.ContainerShulkerBox,
		"minecraft:lime_shulker_box":   protocol.ContainerShulkerBox,
		"":                             protocol.ContainerLevelEntity,
	} {
		w := testWorld()
		w.BlockAt = func(x, y, z int32) (string, bool) { return block, block != "" && x == 1 && y == 64 && z == -2 }
		w.ObserveServer(&packet.ContainerOpen{WindowID: 3, ContainerType: protocol.ContainerTypeContainer, ContainerPosition: protocol.BlockPos{1, 64, -2}})
		w.ObserveServer(&packet.InventoryContent{WindowID: 3, Content: []protocol.ItemInstance{item(11, 1)}})
		if got := w.Container.StackContainer().ContainerID; got != want {
			t.Errorf("%q: container %d, want %d", block, got, want)
		}
	}
	if got := (*OpenContainer)(nil).StackContainer().ContainerID; got != protocol.ContainerLevelEntity {
		t.Errorf("no container: %d", got)
	}
}
