package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const fullbrightDuration int32 = 1_000_000

// Fullbright applies client-side Night Vision so dark areas are fully lit.
type Fullbright struct {
	*Base
	reapply bool
}

func init() { Register(func() Module { return NewFullbright() }) }

// NewFullbright returns a disabled Fullbright module.
func NewFullbright() *Fullbright {
	return &Fullbright{
		Base: NewBase("fullbright", "Fullbright", CatRender, "Gives client-side Night Vision with no particles."),
	}
}

func (m *Fullbright) OnEnable(ctx Ctx, w *World) error {
	return fullbrightApply(ctx, w)
}

func (m *Fullbright) OnDisable(ctx Ctx, w *World) error {
	return ctx.SendToClient(&packet.MobEffect{
		EntityRuntimeID: w.Self.RuntimeID,
		Operation:       packet.MobEffectRemove,
		EffectType:      packet.EffectNightVision,
		Tick:            w.Self.Tick,
	})
}

// OnServerPacket runs before the packet reaches the client, so re-applying here would land before the
// respawn/dimension change wipes effects. Flag it and re-apply on the next tick instead.
func (m *Fullbright) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.Respawn:
		m.reapply = m.reapply || p.State == packet.RespawnStateReadyToSpawn
	case *packet.ChangeDimension:
		m.reapply = true
	case *packet.MobEffect:
		// Milk or an expiring potion removes Night Vision; keep ours.
		if p.EntityRuntimeID == w.Self.RuntimeID && p.EffectType == packet.EffectNightVision && p.Operation == packet.MobEffectRemove {
			m.reapply = true
		}
	}
	return pk, false
}

func (m *Fullbright) OnTick(ctx Ctx, w *World) error {
	if !m.reapply {
		return nil
	}
	m.reapply = false
	return fullbrightApply(ctx, w)
}

func fullbrightApply(ctx Ctx, w *World) error {
	return ctx.SendToClient(&packet.MobEffect{
		EntityRuntimeID: w.Self.RuntimeID,
		Operation:       packet.MobEffectAdd,
		EffectType:      packet.EffectNightVision,
		Amplifier:       0,
		Particles:       false,
		Duration:        fullbrightDuration,
		Tick:            w.Self.Tick,
		Ambient:         true,
	})
}
