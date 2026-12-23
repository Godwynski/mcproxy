package hack

import (
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type autopotionState int

const (
	autopotionIdle autopotionState = iota
	autopotionThrowing
	autopotionDrinking
)

// Bedrock potion types are identified by ItemType.MetadataValue (aux value) rather than Java-style
// NBT strings. Standard Bedrock potion aux values (healing and regeneration checked live on BDS 1.26.70):
//   - Healing (Instant Health): 21 (I), 22 (II)
//   - Regeneration:             28 (I), 29 (I+), 30 (II)
//   - Strength:                 31 (I), 32 (I+), 33 (II)
type potionKind int

const (
	potionNone potionKind = iota
	potionHealing
	potionRegen
	potionStrength
)

func classifyPotionMeta(meta uint32) potionKind {
	switch meta {
	case 21, 22:
		return potionHealing
	case 28, 29, 30:
		return potionRegen
	case 31, 32, 33:
		return potionStrength
	default:
		return potionNone
	}
}

// autopotionRank returns a preference score (higher is better, 0 = unusable) and whether the item
// is a splash potion. Splash healing is preferred first, followed by drinkable healing/regen/strength.
func autopotionRank(name string, meta uint32) (rank int, splash bool) {
	base := strings.TrimPrefix(name, "minecraft:")
	kind := classifyPotionMeta(meta)
	if kind == potionNone {
		return 0, false
	}
	switch base {
	case "splash_potion":
		switch kind {
		case potionHealing:
			return 6, true
		case potionRegen:
			return 3, true
		case potionStrength:
			return 1, true
		}
	case "potion":
		switch kind {
		case potionHealing:
			return 5, false
		case potionRegen:
			return 4, false
		case potionStrength:
			return 2, false
		}
	}
	return 0, false
}

// AutoPotion automatically throws a splash healing potion (looking down) or drinks a healing,
// regeneration or strength potion from the hotbar when health drops below the threshold.
type AutoPotion struct {
	*Base
	health   *IntSetting
	cooldown *IntSetting

	state         autopotionState
	origSlot      int
	potSlot       int
	potItem       protocol.ItemInstance
	ticksLeft     int
	needUse       bool
	aimedDown     bool // the server has seen the look at the feet
	cooldownTicks int
}

func init() { Register(func() Module { return NewAutoPotion() }) }

// NewAutoPotion returns a disabled AutoPotion module.
func NewAutoPotion() *AutoPotion {
	b := NewBase("autopotion", "AutoPotion", CatCombat, "Automatically throws or drinks healing, regeneration or strength potions when low on health.")
	return &AutoPotion{
		Base:     b,
		health:   b.Int("health", "Health threshold", 8, 1, 19),
		cooldown: b.Int("cooldown", "Cooldown (ticks)", 40, 10, 200),
	}
}

func (m *AutoPotion) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch pk.(type) {
	case *packet.Respawn, *packet.ChangeDimension:
		w.Self.setSlotBorrow(slotBorrowAutoPotion, false)
		m.reset()
	}
	return pk, false
}

func (m *AutoPotion) OnDisable(ctx Ctx, w *World) error {
	if m.state == autopotionDrinking {
		if w.Self.HeldSlot == m.potSlot {
			_ = ctx.SendToServer(&packet.InventoryTransaction{
				TransactionData: &protocol.ReleaseItemTransactionData{
					ActionType:   protocol.ReleaseItemActionRelease,
					HotBarSlot:   int32(m.potSlot),
					HeldItem:     m.potItem,
					HeadPosition: w.Self.Pos,
					Hand:         protocol.HandSlotMainHand,
				},
			})
			m.switchBack(ctx, w)
		}
	} else if m.state == autopotionThrowing {
		m.switchBack(ctx, w)
	}
	w.Self.setSlotBorrow(slotBorrowAutoPotion, false)
	m.reset()
	m.cooldownTicks = 0
	return nil
}

func (m *AutoPotion) reset() {
	m.state = autopotionIdle
	m.origSlot = 0
	m.potSlot = 0
	m.potItem = protocol.ItemInstance{}
	m.ticksLeft = 0
	m.needUse = false
	m.aimedDown = false
}

func (m *AutoPotion) switchBack(ctx Ctx, w *World) {
	if m.origSlot == m.potSlot || w.Self.HeldSlot != m.potSlot || w.Self.SlotBorrowedByOther(slotBorrowAutoPotion) {
		return
	}
	equipHotbarSlot(ctx, w, m.origSlot)
}

func autopotionFindHotbar(w *World) (slot int, it protocol.ItemInstance, splash bool, ok bool) {
	limit := min(9, len(w.Inventory))
	bestRank := 0
	slot = -1
	for i := 0; i < limit; i++ {
		cur := w.Inventory[i]
		name := w.ItemName(cur)
		if name == "" {
			continue
		}
		rank, isSplash := autopotionRank(name, cur.Stack.MetadataValue)
		if rank > bestRank {
			bestRank = rank
			slot = i
			it = cur
			splash = isSplash
		}
	}
	return slot, it, splash, slot >= 0
}

// OnClientPacket attaches the potion use to the next PlayerAuthInput.
// For splash potions, Pitch and InteractPitch are set to 90 (straight down) for the throw and the
// input before it: the server throws along the look of the previous tick (live on BDS 1.26.70). The
// next client packet restores normal look angles.
func (m *AutoPotion) OnClientPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if m.state == autopotionIdle {
		return pk, false
	}
	if w.Self.Dead || w.Self.HeldSlot != m.potSlot {
		w.Self.setSlotBorrow(slotBorrowAutoPotion, false)
		return pk, false
	}
	if !m.needUse {
		return pk, false
	}
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok || !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagStartUsingItem {
		return pk, false
	}
	if _, already := p.ItemInteractionData.Value(); already || p.InputData.Load(packet.InputFlagPerformItemInteraction) {
		return pk, false
	}
	if m.state == autopotionThrowing {
		p.Pitch, p.InteractPitch = 90, 90
		if !m.aimedDown {
			m.aimedDown = true
			return p, false
		}
	}
	p.InputData.Set(packet.InputFlagPerformItemInteraction)
	if m.state == autopotionDrinking {
		p.InputData.Set(packet.InputFlagStartUsingItem)
	}
	p.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{
		ActionType:       protocol.UseItemActionClickAir,
		TriggerType:      protocol.TriggerTypePlayerInput,
		HotBarSlot:       int32(m.potSlot),
		Hand:             protocol.HandSlotMainHand,
		HeldItem:         m.potItem,
		Position:         w.Self.Pos,
		ClientPrediction: protocol.ClientPredictionSuccess,
	})
	m.needUse = false
	return p, false
}

func (m *AutoPotion) OnTick(ctx Ctx, w *World) error {
	if w.Self.Dead {
		w.Self.setSlotBorrow(slotBorrowAutoPotion, false)
		if m.state != autopotionIdle {
			m.reset()
		}
		return nil
	}

	switch m.state {
	case autopotionIdle:
		if m.cooldownTicks > 0 {
			m.cooldownTicks--
			return nil
		}
		if w.Self.Health > float32(m.health.Value) {
			return nil
		}
		if w.Self.SlotBorrowedByOther(slotBorrowAutoPotion) {
			return nil
		}
		slot, pot, splash, ok := autopotionFindHotbar(w)
		if !ok {
			return nil
		}
		m.origSlot = w.Self.HeldSlot
		m.potSlot = slot
		m.potItem = pot
		m.needUse = true
		if splash {
			m.state = autopotionThrowing
		} else {
			m.state = autopotionDrinking
			m.ticksLeft = 32
		}
		w.Self.setSlotBorrow(slotBorrowAutoPotion, true)
		if m.potSlot != m.origSlot {
			equipHotbarSlot(ctx, w, m.potSlot)
		}
		return nil

	case autopotionThrowing:
		if w.Self.HeldSlot != m.potSlot {
			w.Self.setSlotBorrow(slotBorrowAutoPotion, false)
			m.reset()
			m.cooldownTicks = m.cooldown.Value
			return nil
		}
		// Wait until OnClientPacket has injected the pitch-90 throw before swapping back,
		// so MobEquipment does not overtake the PlayerAuthInput on the server.
		if m.needUse {
			return nil
		}
		m.switchBack(ctx, w)
		w.Self.setSlotBorrow(slotBorrowAutoPotion, false)
		m.reset()
		m.cooldownTicks = m.cooldown.Value
		return nil

	case autopotionDrinking:
		if w.Self.HeldSlot != m.potSlot {
			w.Self.setSlotBorrow(slotBorrowAutoPotion, false)
		}
		if m.ticksLeft > 0 {
			m.ticksLeft--
			if m.ticksLeft > 0 {
				return nil
			}
		}
		if w.Self.HeldSlot == m.potSlot {
			_ = ctx.SendToServer(&packet.InventoryTransaction{
				TransactionData: &protocol.ReleaseItemTransactionData{
					ActionType:   protocol.ReleaseItemActionConsume,
					HotBarSlot:   int32(m.potSlot),
					HeldItem:     m.potItem,
					HeadPosition: w.Self.Pos,
					Hand:         protocol.HandSlotMainHand,
				},
			})
			m.switchBack(ctx, w)
		}
		w.Self.setSlotBorrow(slotBorrowAutoPotion, false)
		m.reset()
		m.cooldownTicks = m.cooldown.Value
		return nil
	}
	return nil
}
