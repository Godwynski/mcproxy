package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// AutoSprint makes the server see you sprinting whenever you walk forward. This is the reference
// module: a client-packet hook that rewrites PlayerAuthInput.
type AutoSprint struct {
	*Base
	sprinting bool
}

func init() { Register(func() Module { return NewAutoSprint() }) }

// NewAutoSprint returns a disabled AutoSprint.
func NewAutoSprint() *AutoSprint {
	return &AutoSprint{Base: NewBase("autosprint", "AutoSprint", CatMovement, "Sprints automatically while you walk forward.")}
}

func (m *AutoSprint) OnDisable(Ctx, *World) error { m.sprinting = false; return nil }

func (m *AutoSprint) OnClientPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok || !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagStopSprinting {
		return pk, false
	}
	forward := p.InputData.Load(packet.InputFlagUp) || p.MoveVector.Y() > 0.5
	blocked := p.InputData.Load(packet.InputFlagSneaking) || p.InputData.Load(packet.InputFlagHorizontalCollision)
	want := forward && !blocked
	switch {
	case want && !m.sprinting:
		p.InputData.Set(packet.InputFlagStartSprinting)
		p.InputData.Set(packet.InputFlagSprinting)
		p.InputData.Set(packet.InputFlagSprintDown)
		m.sprinting = true
	case want:
		p.InputData.Set(packet.InputFlagSprinting)
		p.InputData.Set(packet.InputFlagSprintDown)
	case !want && m.sprinting:
		if !p.InputData.Load(packet.InputFlagSprinting) || blocked {
			p.InputData.Unset(packet.InputFlagSprinting)
			p.InputData.Set(packet.InputFlagStopSprinting)
		}
		m.sprinting = false
	}
	return p, false
}
