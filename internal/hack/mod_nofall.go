package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// NoFall resets fall damage by toggling glide input flags once a fall exceeds 3 blocks.
type NoFall struct {
	*Base

	hasLastY    bool
	lastY       float32
	fallDist    float32
	sentForFall bool
	pendingStop bool
}

func init() { Register(func() Module { return NewNoFall() }) }

// NewNoFall returns a disabled NoFall module.
func NewNoFall() *NoFall {
	return &NoFall{
		Base: NewBase("nofall", "NoFall", CatPlayer, "Tries to skip fall damage. Realms and current servers count the fall themselves, so expect it to do nothing there."),
	}
}

func (m *NoFall) reset() {
	m.hasLastY = false
	m.lastY = 0
	m.fallDist = 0
	m.sentForFall = false
	m.pendingStop = false
}

func (m *NoFall) OnDisable(Ctx, *World) error {
	m.reset()
	return nil
}

func (m *NoFall) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	reset := false
	switch p := pk.(type) {
	case *packet.Respawn, *packet.ChangeDimension, *packet.CorrectPlayerMovePrediction:
		reset = true
	case *packet.MovePlayer:
		reset = p.EntityRuntimeID == w.Self.RuntimeID // a teleport is not a fall
	}
	if reset {
		m.hasLastY = false
		m.fallDist = 0
		m.sentForFall = false
		m.pendingStop = false
	}
	return pk, false
}

// OnClientPacket tracks downward Y deltas from PlayerAuthInput and sets InputFlagStartGliding
// then InputFlagStopGliding on consecutive inputs (Bedrock 1.26 server-authoritative movement
// uses PlayerAuthInput glide flags instead of PlayerActionStartGlide/StopGlide).
func (m *NoFall) OnClientPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok {
		return pk, false
	}
	hasFlags := p.InputData.Present() && p.InputData.Len() > packet.InputFlagStopGliding

	if m.pendingStop && hasFlags {
		p.InputData.Set(packet.InputFlagStopGliding)
		m.pendingStop = false
	}

	if !m.hasLastY {
		m.hasLastY = true
		m.lastY = p.Position.Y()
		return p, false
	}

	dy := m.lastY - p.Position.Y()
	m.lastY = p.Position.Y()

	if dy > 0 {
		m.fallDist += dy
		if m.fallDist > 3 && !m.sentForFall && hasFlags {
			p.InputData.Set(packet.InputFlagStartGliding)
			m.sentForFall = true
			m.pendingStop = true
		}
	} else {
		m.fallDist = 0
		m.sentForFall = false
	}
	return p, false
}
