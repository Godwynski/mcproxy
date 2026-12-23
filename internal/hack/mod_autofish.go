package hack

import (
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const autofishHookRange = 40 // blocks; casts can land far from the player

// AutoFish reels in a bite and recasts the rod.
type AutoFish struct {
	*Base
	autoRecast *BoolSetting
	recast     *IntSetting
	wait       int // ticks until recast; -1 = none scheduled
}

func init() { Register(func() Module { return NewAutoFish() }) }

// NewAutoFish returns a disabled AutoFish module.
func NewAutoFish() *AutoFish {
	b := NewBase("autofish", "AutoFish", CatPlayer, "Automatically reels in fish and recasts.")
	return &AutoFish{
		Base:       b,
		autoRecast: b.Bool("autorecast", "Recast", true),
		recast:     b.Int("recast", "Recast delay (ticks)", 15, 1, 100),
		wait:       -1,
	}
}

func (m *AutoFish) OnDisable(Ctx, *World) error {
	m.wait = -1
	return nil
}

func (m *AutoFish) holdingRod(w *World) bool {
	return strings.TrimPrefix(w.ItemName(w.HeldItem()), "minecraft:") == "fishing_rod"
}

func (m *AutoFish) useRod(ctx Ctx, w *World) error {
	return ctx.SendToServer(&packet.InventoryTransaction{
		TransactionData: &protocol.UseItemTransactionData{
			ActionType:       protocol.UseItemActionClickAir,
			TriggerType:      protocol.TriggerTypePlayerInput,
			HotBarSlot:       int32(w.Self.HeldSlot),
			Hand:             protocol.HandSlotMainHand,
			HeldItem:         w.HeldItem(),
			Position:         w.Self.Pos,
			ClientPrediction: protocol.ClientPredictionSuccess,
		},
	})
}

// OnServerPacket reels in on the bite event of your own hook (checked live on BDS 1.26.70).
func (m *AutoFish) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.ActorEvent)
	if !ok || p.EventType != packet.ActorEventFishhookHookTime || m.wait >= 0 || w.Self.Dead || !m.holdingRod(w) {
		return pk, false
	}
	hook := w.Entities[p.EntityRuntimeID]
	if hook == nil || strings.TrimPrefix(hook.Type, "minecraft:") != "fishing_hook" {
		return pk, false
	}
	if hook.Owner != 0 && hook.Owner != w.Self.UniqueID {
		return pk, false // someone fishing next to you
	}
	if hook.Pos.Sub(w.Self.Pos).Len() > autofishHookRange {
		return pk, false
	}
	if err := m.useRod(ctx, w); err == nil && m.autoRecast.Value {
		m.wait = m.recast.Value
	}
	return pk, false
}

func (m *AutoFish) OnTick(ctx Ctx, w *World) error {
	if m.wait < 0 {
		return nil
	}
	if w.Self.Dead {
		m.wait = -1
		return nil
	}
	if w.Self.SlotBorrowed() {
		return nil
	}
	if !m.holdingRod(w) {
		m.wait = -1
		return nil
	}
	if m.wait--; m.wait > 0 {
		return nil
	}
	m.wait = -1
	return m.useRod(ctx, w)
}
