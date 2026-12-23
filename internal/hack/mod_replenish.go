package hack

import (
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	replenishCooldownTicks = 8
	// refusedRetryTicks is how long a module waits after the server refused its item move, so a move
	// that can never work does not flicker in the inventory several times a second.
	refusedRetryTicks = 100
)

// AutoReplenish tops up low hotbar stacks from matching stacks in the main inventory.
type AutoReplenish struct {
	*Base
	min      *IntSetting
	cooldown int
	pending  map[int32]func()
}

func init() { Register(func() Module { return NewAutoReplenish() }) }

// NewAutoReplenish returns a disabled AutoReplenish module.
func NewAutoReplenish() *AutoReplenish {
	b := NewBase("replenish", "AutoReplenish", CatPlayer, "Refills low hotbar stacks from the main inventory.")
	return &AutoReplenish{
		Base:    b,
		min:     b.Int("min", "Min stack", 8, 1, 63),
		pending: map[int32]func(){},
	}
}

func (m *AutoReplenish) OnDisable(Ctx, *World) error {
	m.cooldown = 0
	return nil
}

// itemMaxStack is the largest stack the game allows for an item (1, 16 or 64); 0 for an empty name.
func itemMaxStack(name string) int {
	base := strings.ToLower(strings.TrimPrefix(name, "minecraft:"))
	if base == "" {
		return 0
	}
	if itemMaxDurability(base) > 0 {
		return 1
	}
	switch base {
	case "totem_of_undying", "fishing_rod", "flint_and_steel", "shears", "saddle",
		"potion", "splash_potion", "lingering_potion", "enchanted_book", "writable_book",
		"mushroom_stew", "rabbit_stew", "beetroot_soup", "suspicious_stew",
		"cake", "spyglass", "shulker_box", "brush", "carrot_on_a_stick", "warped_fungus_on_a_stick",
		"bundle", "goat_horn", "bed", "boat", "minecart", "wolf_armor":
		return 1
	case "ender_pearl", "egg", "blue_egg", "brown_egg", "snowball", "ice_ball", "bucket", "honey_bottle",
		"armor_stand", "wind_charge", "banner", "written_book":
		return 16
	}
	if strings.HasPrefix(base, "music_disc_") {
		return 1
	}
	for _, suf := range []string{"_boat", "_raft", "_minecart", "_bed", "_shulker_box", "_bucket", "_bundle", "_harness",
		"_horse_armor", "_nautilus_armor", "_banner_pattern"} {
		if strings.HasSuffix(base, suf) {
			return 1
		}
	}
	if strings.HasSuffix(base, "_sign") {
		return 16
	}
	return 64
}

func replenishSameItem(a, b protocol.ItemInstance) bool {
	if a.Stack.NetworkID == 0 || b.Stack.NetworkID == 0 {
		return false
	}
	if a.Stack.NetworkID != b.Stack.NetworkID ||
		a.Stack.MetadataValue != b.Stack.MetadataValue ||
		a.Stack.BlockRuntimeID != b.Stack.BlockRuntimeID {
		return false
	}
	return len(a.Stack.NBTData) == 0 && len(b.Stack.NBTData) == 0
}

func (m *AutoReplenish) OnTick(ctx Ctx, w *World) error {
	if w.Self.Dead {
		return nil
	}
	if m.cooldown > 0 {
		m.cooldown--
		return nil
	}
	if len(w.Inventory) < 10 {
		return nil
	}

	limit := min(36, len(w.Inventory))
	for dstSlot := 0; dstSlot < 9; dstSlot++ {
		hb := w.Inventory[dstSlot]
		if hb.Stack.NetworkID == 0 || hb.Stack.Count == 0 {
			continue
		}
		if int(hb.Stack.Count) >= m.min.Value {
			continue
		}
		maxStack := itemMaxStack(w.ItemName(hb))
		if maxStack <= 1 {
			continue
		}
		space := maxStack - int(hb.Stack.Count)
		if space <= 0 {
			continue
		}

		srcSlot := -1
		for i := 9; i < limit; i++ {
			if w.Inventory[i].Stack.Count > 0 && replenishSameItem(hb, w.Inventory[i]) {
				srcSlot = i
				break
			}
		}
		if srcSlot < 0 {
			continue
		}

		src := w.Inventory[srcSlot]
		move := min(int(src.Stack.Count), space)
		reqID := w.Inv.NextRequestID()
		if m.pending == nil {
			m.pending = map[int32]func(){}
		}
		m.cooldown = replenishCooldownTicks

		act := &protocol.PlaceStackRequestAction{}
		act.Count = byte(move)
		act.Source = protocol.StackRequestSlotInfo{
			Container:      protocol.FullContainerName{ContainerID: protocol.ContainerInventory},
			Slot:           byte(srcSlot),
			StackNetworkID: src.StackNetworkID,
		}
		act.Destination = protocol.StackRequestSlotInfo{
			Container:      protocol.FullContainerName{ContainerID: protocol.ContainerHotBar},
			Slot:           byte(dstSlot),
			StackNetworkID: hb.StackNetworkID,
		}

		undo := func() {
			delete(m.pending, reqID)
			m.cooldown = refusedRetryTicks
			w.Inventory[srcSlot], w.Inventory[dstSlot] = src, hb
			_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(srcSlot), NewItem: src})
			_ = ctx.SendToClient(&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(dstSlot), NewItem: hb})
		}
		m.pending[reqID] = undo
		done := func(r protocol.ItemStackResponse) {
			if _, mine := m.pending[reqID]; !mine {
				return
			}
			if r.Status != protocol.ItemStackResponseStatusOK {
				undo()
				return
			}
			delete(m.pending, reqID)
			w.applyStackSlots(ctx, r)
		}
		if err := w.Inv.Send(ctx, w.Self.RuntimeID, protocol.ItemStackRequest{RequestID: reqID, Actions: []protocol.StackRequestAction{act}}, undo, done); err != nil {
			delete(m.pending, reqID)
			return err
		}

		var newSrc protocol.ItemInstance
		if move < int(src.Stack.Count) {
			newSrc = src
			newSrc.Stack.Count -= uint16(move)
		}
		newDst := hb
		newDst.Stack.Count += uint16(move)
		w.Inventory[srcSlot] = newSrc
		w.Inventory[dstSlot] = newDst

		if err := ctx.SendToClient(&packet.InventorySlot{
			WindowID: protocol.WindowIDInventory,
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
	return nil
}
