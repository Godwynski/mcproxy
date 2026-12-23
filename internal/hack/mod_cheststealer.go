package hack

import (
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// ChestStealer moves items from an open chest, barrel, shulker box or ender chest into the
// player's inventory using ItemStackRequest.
type ChestStealer struct {
	*Base
	delay     *IntSetting
	valuables *BoolSetting
	autoclose *BoolSetting

	ticks   int
	from    *OpenContainer // the container refused belongs to
	refused map[int]bool   // its slots the server would not let go of
}

func init() { Register(func() Module { return NewChestStealer() }) }

// NewChestStealer returns a disabled ChestStealer module.
func NewChestStealer() *ChestStealer {
	b := NewBase("cheststealer", "ChestStealer", CatPlayer, "Automatically loots items from open chests, barrels, shulker boxes and ender chests.")
	return &ChestStealer{
		Base:      b,
		delay:     b.Int("delay", "Delay (ticks)", 2, 1, 20),
		valuables: b.Bool("valuables", "Valuables only", false),
		autoclose: b.Bool("autoclose", "Auto close", false),
	}
}

func (m *ChestStealer) OnDisable(Ctx, *World) error {
	m.ticks = 0
	return nil
}

func (m *ChestStealer) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	if _, ok := pk.(*packet.ContainerClose); ok {
		m.ticks = 0
	}
	return pk, false
}

func (m *ChestStealer) OnTick(ctx Ctx, w *World) error {
	if w.Self.Dead || w.Container == nil || !w.Container.IsLootable() {
		m.ticks = 0
		return nil
	}
	if !w.Container.ContentLoaded {
		return nil
	}
	if m.ticks > 0 {
		m.ticks--
		return nil
	}

	c := w.Container
	if m.from != c {
		m.from, m.refused = c, map[int]bool{}
	}
	srcSlot, dstSlot, moveCount := m.nextMove(w, c)
	if srcSlot < 0 {
		if m.autoclose.Value {
			_ = ctx.SendToServer(&packet.ContainerClose{
				WindowID:      c.WindowID,
				ContainerType: c.Type,
				ServerSide:    false,
			})
			_ = ctx.SendToClient(&packet.ContainerClose{
				WindowID:      c.WindowID,
				ContainerType: c.Type,
				ServerSide:    true,
			})
			w.Container = nil
		}
		return nil
	}

	src := c.Content[srcSlot]
	dst := w.Inventory[dstSlot]

	dstContainer := byte(protocol.ContainerInventory)
	if dstSlot < 9 {
		dstContainer = protocol.ContainerHotBar
	}

	reqID := w.Inv.NextRequestID()
	m.ticks = m.delay.Value - 1

	act := &protocol.PlaceStackRequestAction{}
	act.Count = byte(moveCount)
	act.Source = protocol.StackRequestSlotInfo{
		Container:      c.StackContainer(),
		Slot:           byte(srcSlot),
		StackNetworkID: src.StackNetworkID,
	}
	act.Destination = protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: dstContainer},
		Slot:           byte(dstSlot),
		StackNetworkID: dst.StackNetworkID,
	}

	if err := ctx.SendToServer(&packet.ItemStackRequest{
		Requests: []protocol.ItemStackRequest{{
			RequestID: reqID,
			Actions:   []protocol.StackRequestAction{act},
		}},
	}); err != nil {
		return err
	}

	var newSrc protocol.ItemInstance
	if src.Stack.Count > moveCount {
		newSrc = src
		newSrc.Stack.Count -= moveCount
	}
	var newDst protocol.ItemInstance
	if dst.Stack.NetworkID == 0 || dst.Stack.Count == 0 {
		newDst = src
		newDst.Stack.Count = moveCount
	} else {
		newDst = dst
		newDst.Stack.Count += moveCount
	}
	c.Content[srcSlot] = newSrc
	w.Inventory[dstSlot] = newDst
	w.Inv.Expect(reqID, func(r protocol.ItemStackResponse) {
		if r.Status == protocol.ItemStackResponseStatusOK {
			w.applyStackSlots(ctx, r)
			return
		}
		if m.from == c {
			m.refused[srcSlot] = true
		}
		// Undo only slots that still show this move; a later move may have changed them since.
		if w.Container == c && srcSlot < len(c.Content) && sameStack(c.Content[srcSlot], newSrc) {
			c.Content[srcSlot] = src
			_ = ctx.SendToClient(&packet.InventorySlot{WindowID: uint32(c.WindowID), Slot: uint32(srcSlot), NewItem: src})
		}
		if dstSlot < len(w.Inventory) && sameStack(w.Inventory[dstSlot], newDst) {
			w.Inventory[dstSlot] = dst
			_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(dstSlot), NewItem: dst})
		}
	})

	if err := ctx.SendToClient(&packet.InventorySlot{
		WindowID: uint32(c.WindowID),
		Slot:     uint32(srcSlot),
		NewItem:  newSrc,
	}); err != nil {
		return err
	}
	return ctx.SendToClient(&packet.InventorySlot{
		WindowID: protocol.WindowIDInventory,
		Slot:     uint32(dstSlot),
		NewItem:  newDst,
	})
}

func (m *ChestStealer) nextMove(w *World, c *OpenContainer) (srcSlot, dstSlot int, moveCount uint16) {
	for i, it := range c.Content {
		if it.Stack.NetworkID == 0 || it.Stack.Count == 0 || m.refused[i] {
			continue
		}
		name := w.ItemName(it)
		if m.valuables.Value && !cheststealerIsValuable(name, it) {
			continue
		}
		dst, count := cheststealerFindDest(w, name, it)
		if dst >= 0 && count > 0 {
			return i, dst, count
		}
	}
	return -1, -1, 0
}

func cheststealerFindDest(w *World, name string, src protocol.ItemInstance) (int, uint16) {
	limit := min(36, len(w.Inventory))
	maxStack := uint16(itemMaxStack(name))

	// Prefer merging into an existing compatible stack when neither stack carries custom NBT.
	if maxStack > 1 && len(src.Stack.NBTData) == 0 {
		for i := 0; i < limit; i++ {
			dst := w.Inventory[i]
			if dst.Stack.NetworkID == src.Stack.NetworkID &&
				dst.Stack.MetadataValue == src.Stack.MetadataValue &&
				dst.Stack.Count > 0 && dst.Stack.Count < maxStack &&
				len(dst.Stack.NBTData) == 0 {
				space := maxStack - dst.Stack.Count
				return i, min(src.Stack.Count, space)
			}
		}
	}
	// Otherwise use the first empty slot.
	for i := 0; i < limit; i++ {
		dst := w.Inventory[i]
		if dst.Stack.NetworkID == 0 || dst.Stack.Count == 0 {
			return i, min(src.Stack.Count, 255)
		}
	}
	return -1, 0
}

func cheststealerIsValuable(name string, it protocol.ItemInstance) bool {
	if _, ok := it.Stack.NBTData["ench"]; ok {
		return true
	}
	base := strings.ToLower(strings.TrimPrefix(name, "minecraft:"))
	if base == "" {
		return false
	}
	for _, kw := range []string{"diamond", "netherite", "emerald", "gold", "iron", "enchanted",
		"ancient_debris", "elytra", "totem", "shulker", "trident", "mace", "heavy_core", "nether_star", "beacon", "smithing_template", "music_disc"} {
		if strings.Contains(base, kw) {
			return true
		}
	}
	return false
}

// sameStack reports whether a slot still holds exactly the predicted stack.
func sameStack(a, b protocol.ItemInstance) bool {
	return a.StackNetworkID == b.StackNetworkID && a.Stack.NetworkID == b.Stack.NetworkID && a.Stack.Count == b.Stack.Count
}
