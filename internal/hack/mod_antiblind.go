package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// AntiBlind drops server-applied Blindness, Darkness and Nausea effects for the local player.
type AntiBlind struct {
	*Base
	blindness, darkness, nausea *BoolSetting
}

func init() { Register(func() Module { return NewAntiBlind() }) }

// NewAntiBlind returns a disabled AntiBlind module.
func NewAntiBlind() *AntiBlind {
	b := NewBase("antiblind", "AntiBlind", CatRender, "Blocks Blindness, Darkness and Nausea effects.")
	return &AntiBlind{
		Base:      b,
		blindness: b.Bool("blindness", "Block Blindness", true),
		darkness:  b.Bool("darkness", "Block Darkness", true),
		nausea:    b.Bool("nausea", "Block Nausea", true),
	}
}

func (m *AntiBlind) blocked(effect int32) bool {
	switch effect {
	case packet.EffectBlindness:
		return m.blindness.Value
	case packet.EffectDarkness:
		return m.darkness.Value
	case packet.EffectNausea:
		return m.nausea.Value
	}
	return false
}

func (m *AntiBlind) OnEnable(ctx Ctx, w *World) error {
	for _, e := range []int32{packet.EffectBlindness, packet.EffectDarkness, packet.EffectNausea} {
		if !m.blocked(e) {
			continue
		}
		if err := ctx.SendToClient(&packet.MobEffect{
			EntityRuntimeID: w.Self.RuntimeID,
			Operation:       packet.MobEffectRemove,
			EffectType:      e,
			Tick:            w.Self.Tick,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (m *AntiBlind) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.MobEffect)
	if !ok || p.EntityRuntimeID != w.Self.RuntimeID || p.Operation == packet.MobEffectRemove {
		return pk, false
	}
	return pk, m.blocked(p.EffectType)
}
