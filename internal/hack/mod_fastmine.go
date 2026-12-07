package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const fastMineDuration int32 = 1_000_000

// FastMine gives client-side Haste so blocks break faster. Each level is +20% dig speed.
// The server still times breaks with its own effects, so too high a level can make blocks
// pop back (the server rejects the early break).
type FastMine struct {
	*Base
	level *IntSetting

	server  *packet.MobEffect // real Haste from the server (beacon, potion), restored on disable
	applied int
}

func init() { Register(func() Module { return NewFastMine() }) }

// NewFastMine returns a disabled FastMine module.
func NewFastMine() *FastMine {
	b := NewBase("fastmine", "Fast Mine", CatWorld,
		"Breaks blocks faster with client-side Haste. Each level is +20% speed. If blocks pop back, lower the level.")
	return &FastMine{Base: b, level: b.Int("level", "Speed level", 2, 1, 10)}
}

func (m *FastMine) haste(w *World) *packet.MobEffect {
	m.applied = m.level.Value
	return &packet.MobEffect{
		EntityRuntimeID: w.Self.RuntimeID,
		Operation:       packet.MobEffectAdd,
		EffectType:      packet.EffectHaste,
		Amplifier:       int32(m.level.Value - 1),
		Duration:        fastMineDuration,
		Tick:            w.Self.Tick,
		Ambient:         true,
	}
}

func (m *FastMine) OnEnable(ctx Ctx, w *World) error { return ctx.SendToClient(m.haste(w)) }

func (m *FastMine) OnDisable(ctx Ctx, w *World) error {
	if m.server != nil {
		return ctx.SendToClient(m.server)
	}
	return ctx.SendToClient(&packet.MobEffect{
		EntityRuntimeID: w.Self.RuntimeID,
		Operation:       packet.MobEffectRemove,
		EffectType:      packet.EffectHaste,
		Tick:            w.Self.Tick,
	})
}

func (m *FastMine) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.MobEffect:
		if p.EntityRuntimeID != w.Self.RuntimeID || p.EffectType != packet.EffectHaste {
			return pk, false
		}
		if p.Operation == packet.MobEffectRemove {
			m.server = nil
			return nil, true // keep ours
		}
		cp := *p
		cp.Operation = packet.MobEffectAdd
		m.server = &cp
		if p.Amplifier >= int32(m.level.Value-1) {
			return pk, false // the real effect is stronger
		}
		return m.haste(w), false
	case *packet.Respawn:
		if p.State == packet.RespawnStateReadyToSpawn {
			m.server, m.applied = nil, -1 // death cleared every effect; OnTick re-applies after the respawn lands
		}
	case *packet.ChangeDimension:
		m.applied = -1 // re-apply on the next tick, after the client has switched dimension
	}
	return pk, false
}

func (m *FastMine) OnTick(ctx Ctx, w *World) error {
	if m.level.Value == m.applied {
		return nil
	}
	return ctx.SendToClient(m.haste(w))
}
