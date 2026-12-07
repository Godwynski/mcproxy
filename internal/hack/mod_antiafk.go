package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// AntiAFK periodically jumps to prevent idle kicks.
type AntiAFK struct {
	*Base
	interval *IntSetting

	ticks    int
	wantJump bool
}

func init() { Register(func() Module { return NewAntiAFK() }) }

// NewAntiAFK returns a disabled AntiAFK.
func NewAntiAFK() *AntiAFK {
	b := NewBase("antiafk", "AntiAFK", CatPlayer, "Jumps periodically to avoid idle kicks.")
	return &AntiAFK{
		Base:     b,
		interval: b.Int("interval", "Interval (s)", 30, 5, 300),
	}
}

func (m *AntiAFK) OnEnable(Ctx, *World) error {
	m.ticks = 0
	m.wantJump = false
	return nil
}

func (m *AntiAFK) OnDisable(Ctx, *World) error {
	m.ticks = 0
	m.wantJump = false
	return nil
}

func (m *AntiAFK) OnTick(Ctx, *World) error {
	m.ticks++
	if m.ticks >= m.interval.Value*20 {
		m.ticks = 0
		m.wantJump = true
	}
	return nil
}

func (m *AntiAFK) OnClientPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	if !m.wantJump {
		return pk, false
	}
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok || !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagStartJumping {
		return pk, false
	}
	p.InputData.Set(packet.InputFlagStartJumping)
	p.InputData.Set(packet.InputFlagJumping)
	p.InputData.Set(packet.InputFlagJumpDown)
	m.wantJump = false
	return p, false
}
