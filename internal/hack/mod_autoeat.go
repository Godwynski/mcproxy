package hack

import (
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type autoeatState int

const (
	autoeatIdle autoeatState = iota
	autoeatEating
)

var autoeatFoods = setOf(
	"cooked_beef", "cooked_porkchop", "cooked_chicken", "cooked_mutton", "cooked_rabbit",
	"cooked_cod", "cooked_salmon", "cooked_fish",
	"bread", "baked_potato", "golden_carrot", "carrot",
	"apple", "golden_apple", "enchanted_golden_apple",
	"melon_slice", "sweet_berries", "glow_berries", "cookie", "pumpkin_pie",
	"beetroot", "potato", "dried_kelp",
	"mushroom_stew", "rabbit_stew", "beetroot_soup", "suspicious_stew",
)

// autoeatLast are too precious, or may poison you: eaten only when nothing else is there and you are too
// hungry to sprint, or when a list of allowed foods names them.
var autoeatLast = setOf("golden_apple", "enchanted_golden_apple", "suspicious_stew")

func autoeatIsFood(name string) bool {
	if name == "" {
		return false
	}
	return autoeatFoods[strings.TrimPrefix(name, "minecraft:")]
}

// AutoEat automatically switches to food in the hotbar and eats it when hunger is low.
type AutoEat struct {
	*Base
	threshold *IntSetting

	state        autoeatState
	origSlot     int
	foodSlot     int
	foodItem     protocol.ItemInstance
	ticksLeft    int
	needStartUse bool
	cooldown     int
	allowedFoods map[string]bool
}

func init() { Register(func() Module { return NewAutoEat() }) }

// NewAutoEat returns a disabled AutoEat.
func NewAutoEat() *AutoEat {
	b := NewBase("autoeat", "AutoEat", CatPlayer, "Automatically eats hotbar food when hunger drops.")
	return &AutoEat{
		Base:      b,
		threshold: b.Int("threshold", "Hunger threshold", 14, 1, 19),
	}
}

func (m *AutoEat) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch pk.(type) {
	case *packet.Respawn, *packet.ChangeDimension:
		w.Self.setSlotBorrow(slotBorrowAutoEat, false)
		m.reset()
	}
	return pk, false
}

func (m *AutoEat) OnDisable(ctx Ctx, w *World) error {
	if m.state == autoeatEating {
		if w.Self.HeldSlot == m.foodSlot {
			_ = ctx.SendToServer(&packet.InventoryTransaction{
				TransactionData: &protocol.ReleaseItemTransactionData{
					ActionType:   protocol.ReleaseItemActionRelease,
					HotBarSlot:   int32(m.foodSlot),
					HeldItem:     m.foodItem,
					HeadPosition: w.Self.Pos,
					Hand:         protocol.HandSlotMainHand,
				},
			})
			m.switchBack(ctx, w)
		}
	}
	w.Self.setSlotBorrow(slotBorrowAutoEat, false)
	m.reset()
	return nil
}

func (m *AutoEat) reset() {
	m.state = autoeatIdle
	m.origSlot = 0
	m.foodSlot = 0
	m.foodItem = protocol.ItemInstance{}
	m.ticksLeft = 0
	m.needStartUse = false
	m.cooldown = 0
}

// switchBack restores the slot held before eating, unless the player picked another slot meanwhile.
func (m *AutoEat) switchBack(ctx Ctx, w *World) {
	if m.origSlot == m.foodSlot || w.Self.HeldSlot != m.foodSlot || w.Self.SlotBorrowedByOther(slotBorrowAutoEat) {
		return
	}
	equipHotbarSlot(ctx, w, m.origSlot)
}

func autoeatFindAllowedFood(w *World, allowed map[string]bool) (int, protocol.ItemInstance, bool) {
	last := -1
	for i, it := range w.Inventory[:min(9, len(w.Inventory))] {
		name := w.ItemName(it)
		if !autoeatIsFood(name) || (allowed != nil && !allowed[name]) {
			continue
		}
		if !autoeatLast[strings.TrimPrefix(name, "minecraft:")] {
			return i, it, true
		}
		if last < 0 {
			last = i
		}
	}
	if last < 0 || (allowed == nil && w.Self.Hunger > 6) {
		return -1, protocol.ItemInstance{}, false
	}
	return last, w.Inventory[last], true
}

// OnClientPacket injects item-use data into PlayerAuthInput on Bedrock 1.26.
// Bedrock 1.26 uses server-authoritative movement where right-clicking an item in air
// is sent on PlayerAuthInput (InputFlagPerformItemInteraction + InputFlagStartUsingItem +
// ItemInteractionData with UseItemActionClickAir), followed by InventoryTransaction
// ReleaseItemTransactionData (ReleaseItemActionConsume) once the eat duration finishes.
func (m *AutoEat) OnClientPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if m.state != autoeatEating {
		return pk, false
	}
	if w.Self.Dead || w.Self.HeldSlot != m.foodSlot {
		w.Self.setSlotBorrow(slotBorrowAutoEat, false)
		return pk, false
	}
	if !m.needStartUse {
		return pk, false
	}
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok || !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagStartUsingItem {
		return pk, false
	}
	if _, already := p.ItemInteractionData.Value(); already || p.InputData.Load(packet.InputFlagPerformItemInteraction) {
		return pk, false
	}
	p.InputData.Set(packet.InputFlagPerformItemInteraction)
	p.InputData.Set(packet.InputFlagStartUsingItem)
	p.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{
		ActionType:       protocol.UseItemActionClickAir,
		TriggerType:      protocol.TriggerTypePlayerInput,
		HotBarSlot:       int32(m.foodSlot),
		Hand:             protocol.HandSlotMainHand,
		HeldItem:         m.foodItem,
		Position:         w.Self.Pos,
		ClientPrediction: protocol.ClientPredictionSuccess,
	})
	m.needStartUse = false
	return p, false
}

func (m *AutoEat) OnTick(ctx Ctx, w *World) error {
	if w.Self.Dead {
		w.Self.setSlotBorrow(slotBorrowAutoEat, false)
		if m.state == autoeatEating {
			m.reset()
		}
		return nil
	}

	if m.state == autoeatIdle {
		if m.cooldown > 0 {
			m.cooldown--
			return nil
		}
		if w.Self.Hunger > float32(m.threshold.Value) {
			return nil
		}
		if w.Self.SlotBorrowedByOther(slotBorrowAutoEat) || w.Self.MinerActive() {
			return nil // the miner eats by itself, standing still and skipping risky foods
		}
		slot, food, ok := autoeatFindAllowedFood(w, m.allowedFoods)
		if !ok {
			return nil
		}
		m.origSlot = w.Self.HeldSlot
		m.foodSlot = slot
		m.foodItem = food
		m.ticksLeft = 32
		m.needStartUse = true
		m.state = autoeatEating
		w.Self.setSlotBorrow(slotBorrowAutoEat, true)
		if m.foodSlot != m.origSlot {
			equipHotbarSlot(ctx, w, m.foodSlot)
		}
		return nil
	}

	// autoeatEating
	if w.Self.HeldSlot != m.foodSlot {
		// The player manually switched slots while eating: stop claiming the slot immediately
		// so other modules (like TreeChop) aren't paused, and don't fight the player's slot.
		w.Self.setSlotBorrow(slotBorrowAutoEat, false)
	}
	if m.ticksLeft > 0 {
		m.ticksLeft--
		if m.ticksLeft > 0 {
			return nil
		}
	}

	if w.Self.HeldSlot == m.foodSlot {
		_ = ctx.SendToServer(&packet.InventoryTransaction{
			TransactionData: &protocol.ReleaseItemTransactionData{
				ActionType:   protocol.ReleaseItemActionConsume,
				HotBarSlot:   int32(m.foodSlot),
				HeldItem:     m.foodItem,
				HeadPosition: w.Self.Pos,
				Hand:         protocol.HandSlotMainHand,
			},
		})
		m.switchBack(ctx, w)
	}
	w.Self.setSlotBorrow(slotBorrowAutoEat, false)
	m.reset()
	m.cooldown = 10
	return nil
}
