package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Velocity cancels or scales knockback received via SetActorMotion.
type Velocity struct {
	*Base
	horizontal *FloatSetting
	vertical   *FloatSetting
}

func init() { Register(func() Module { return NewVelocity() }) }

// NewVelocity returns a disabled Velocity module.
func NewVelocity() *Velocity {
	b := NewBase("velocity", "Velocity", CatCombat,
		"Less knockback on your screen (0 = none). Realms and current servers still push you, so you may be pulled back.")
	return &Velocity{
		Base:       b,
		horizontal: b.Float("horizontal", "Horizontal", 0, 0, 100, 1),
		vertical:   b.Float("vertical", "Vertical", 0, 0, 100, 1),
	}
}

func (m *Velocity) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.SetActorMotion)
	if !ok || p.EntityRuntimeID != w.Self.RuntimeID {
		return pk, false
	}
	h := float32(m.horizontal.Value / 100.0)
	v := float32(m.vertical.Value / 100.0)
	if h == 0 && v == 0 {
		return nil, true
	}
	p.Velocity[0] *= h
	p.Velocity[1] *= v
	p.Velocity[2] *= h
	return p, false
}
