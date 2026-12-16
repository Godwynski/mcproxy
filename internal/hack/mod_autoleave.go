package hack

import (
	"fmt"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// AutoLeave disconnects the client when health falls to the threshold. It fires once per enable.
// The first health reading after enable (including every join) is only a baseline: leaving on it
// would kick a low-health player straight back out on every rejoin, so they could never recover.
type AutoLeave struct {
	*Base
	health   *IntSetting
	totemPop *BoolSetting
	fired    bool
	last     float32 // last health seen this enable; 0 = no baseline yet
}

func init() { Register(func() Module { return NewAutoLeave() }) }

// NewAutoLeave returns a disabled AutoLeave module.
func NewAutoLeave() *AutoLeave {
	b := NewBase("autoleave", "AutoLeave", CatPlayer, "Disconnects when health drops to the threshold or a totem pops.")
	return &AutoLeave{
		Base:     b,
		health:   b.Int("health", "Health (half-hearts)", 6, 1, 19),
		totemPop: b.Bool("totem_pop", "Leave On Totem Pop", false),
	}
}

func (m *AutoLeave) OnEnable(Ctx, *World) error { m.fired, m.last = false, 0; return nil }

func (m *AutoLeave) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if m.fired || w.Self.Dead {
		return pk, false
	}
	if ev, ok := pk.(*packet.ActorEvent); ok {
		if m.totemPop != nil && m.totemPop.Value && ev.EntityRuntimeID == w.Self.RuntimeID && ev.EventType == packet.ActorEventTalismanActivate {
			m.fired = true
			_ = ctx.SendToClient(&packet.Disconnect{Message: "AutoLeave: totem popped"})
		}
		return pk, false
	}
	p, ok := pk.(*packet.UpdateAttributes)
	if !ok || p.EntityRuntimeID != w.Self.RuntimeID {
		return pk, false
	}
	for _, a := range p.Attributes {
		if a.Name != "minecraft:health" || a.Value <= 0 {
			continue
		}
		prev := m.last
		m.last = a.Value
		if a.Value > float32(m.health.Value) {
			continue
		}
		if prev == 0 {
			_ = ctx.Say(fmt.Sprintf("§cAutoLeave: health is low (%g). Heal up; it leaves if health drops further.", a.Value))
			continue
		}
		if a.Value >= prev {
			continue
		}
		m.fired = true
		_ = ctx.SendToClient(&packet.Disconnect{Message: fmt.Sprintf("AutoLeave: health was %g", a.Value)})
		break
	}
	return pk, false
}
