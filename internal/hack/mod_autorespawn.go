package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// AutoRespawn automatically sends respawn packets after death.
type AutoRespawn struct {
	*Base
	delay *IntSetting

	pending   bool
	waitTicks int
	sent      bool
	wasDead   bool
}

func init() { Register(func() Module { return NewAutoRespawn() }) }

// NewAutoRespawn returns a disabled AutoRespawn.
func NewAutoRespawn() *AutoRespawn {
	b := NewBase("autorespawn", "AutoRespawn", CatPlayer, "Automatically respawns after dying.")
	return &AutoRespawn{
		Base:  b,
		delay: b.Int("delay", "Delay (ticks)", 10, 0, 100),
	}
}

func (m *AutoRespawn) OnDisable(Ctx, *World) error {
	m.pending = false
	m.waitTicks = 0
	m.sent = false
	m.wasDead = false
	return nil
}

func (m *AutoRespawn) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.Respawn)
	if !ok {
		return pk, false
	}
	if p.EntityRuntimeID != 0 && p.EntityRuntimeID != w.Self.RuntimeID {
		return pk, false
	}
	switch p.State {
	case packet.RespawnStateSearchingForSpawn:
		if !m.pending && !m.sent {
			m.pending = true
			m.waitTicks = m.delay.Value
		}
	case packet.RespawnStateReadyToSpawn:
		if m.sent {
			// BDS ignores a respawn click that comes before this answer (live 2026-12-22): you would
			// look alive while the server still counts you as dead.
			m.click(ctx, w)
		}
		m.pending = false
		m.sent = false
	}
	return pk, false
}

func (m *AutoRespawn) OnTick(ctx Ctx, w *World) error {
	if !w.Self.Dead && m.wasDead {
		m.pending = false
		m.sent = false
	}
	m.wasDead = w.Self.Dead

	if w.Self.Dead && !m.pending && !m.sent {
		m.pending = true
		m.waitTicks = m.delay.Value
	}
	if !m.pending {
		return nil
	}
	if m.waitTicks > 0 {
		m.waitTicks--
		return nil
	}

	_ = ctx.SendToServer(&packet.Respawn{
		State:           packet.RespawnStateClientReadyToSpawn,
		EntityRuntimeID: w.Self.RuntimeID,
	})
	m.click(ctx, w) // for servers that skip the "ready" answer
	m.pending = false
	m.sent = true
	return nil
}

func (m *AutoRespawn) click(ctx Ctx, w *World) {
	_ = ctx.SendToServer(&packet.PlayerAction{
		EntityRuntimeID: w.Self.RuntimeID,
		ActionType:      protocol.PlayerActionRespawn,
	})
}
