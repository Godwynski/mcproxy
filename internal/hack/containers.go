package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// OpenContainer tracks the external container currently open on the client.
type OpenContainer struct {
	WindowID       byte
	Type           byte
	Pos            protocol.BlockPos
	EntityUniqueID int64
	// FullContainer is the protocol container name reported by InventoryContent, if any.
	FullContainer protocol.FullContainerName
	// Content holds each slot's ItemInstance, preserving StackNetworkID for ItemStackRequest.
	Content []protocol.ItemInstance
	// Block names the block that was opened, "" when it is an entity or not loaded.
	Block string
	// ContentLoaded becomes true once the server sends InventoryContent or InventorySlot for this window.
	ContentLoaded bool
}

// IsLootable reports whether the container is a chest, barrel, shulker box, ender chest, or
// chest entity (cart/boat). In Bedrock protocol, chests, barrels, shulker boxes and ender chests
// all open with ContainerTypeContainer.
func (c *OpenContainer) IsLootable() bool {
	if c == nil {
		return false
	}
	switch c.Type {
	case protocol.ContainerTypeContainer, protocol.ContainerTypeCartChest, protocol.ContainerTypeChestBoat:
		return true
	default:
		return false
	}
}

// StackContainer returns the FullContainerName to use as the source in ItemStackRequest.
// Prefers the FullContainerName from InventoryContent when present. Servers mostly leave it out, and refuse
// requests that name a shulker box or barrel as ContainerLevelEntity, the one for chests.
func (c *OpenContainer) StackContainer() protocol.FullContainerName {
	if c != nil && c.FullContainer.ContainerID != 0 {
		return c.FullContainer
	}
	switch {
	case c != nil && isShulkerBox(c.Block):
		return protocol.FullContainerName{ContainerID: protocol.ContainerShulkerBox}
	case c != nil && c.Block == "minecraft:barrel":
		return protocol.FullContainerName{ContainerID: protocol.ContainerBarrel}
	}
	return protocol.FullContainerName{ContainerID: protocol.ContainerLevelEntity}
}

func (w *World) observeContainerServer(pk packet.Packet) {
	switch p := pk.(type) {
	case *packet.ContainerOpen:
		if p.WindowID == protocol.WindowIDInventory {
			return
		}
		w.Container = &OpenContainer{
			WindowID:       p.WindowID,
			Type:           p.ContainerType,
			Pos:            p.ContainerPosition,
			EntityUniqueID: p.ContainerEntityUniqueID,
		}
		if p.ContainerType == protocol.ContainerTypeContainer {
			w.Container.Block, _ = w.Block(p.ContainerPosition[0], p.ContainerPosition[1], p.ContainerPosition[2])
		}
	case *packet.ContainerClose:
		if w.Container != nil && p.WindowID == w.Container.WindowID {
			w.Container = nil
		}
	case *packet.ChangeDimension:
		w.Container = nil
	case *packet.InventoryContent:
		if w.Container != nil && p.WindowID == uint32(w.Container.WindowID) {
			w.Container.Content = append(w.Container.Content[:0], p.Content...)
			w.Container.ContentLoaded = true
			if p.Container.ContainerID != 0 {
				w.Container.FullContainer = p.Container
			}
		}
	case *packet.InventorySlot:
		if w.Container != nil && p.WindowID == uint32(w.Container.WindowID) {
			if p.Slot >= 128 { // guard against bad slot numbers growing the slice without bound
				return
			}
			for int(p.Slot) >= len(w.Container.Content) {
				w.Container.Content = append(w.Container.Content, protocol.ItemInstance{})
			}
			w.Container.Content[p.Slot] = p.NewItem
			w.Container.ContentLoaded = true
			if c, ok := p.Container.Value(); ok && c.ContainerID != 0 {
				w.Container.FullContainer = c
			}
		}
	}
}

func (w *World) observeContainerClient(pk packet.Packet) {
	if p, ok := pk.(*packet.ContainerClose); ok {
		if w.Container != nil && p.WindowID == w.Container.WindowID {
			w.Container = nil
		}
	}
}
