package hack

import (
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// SafeWalk prevents walking off edges over 2+ deep drops or lava by setting Bedrock sneak
// input flags on PlayerAuthInput. Setting sneak flags is less likely to rubber-band than
// zeroing horizontal movement because server-authoritative physics natively edge-clamps a
// sneaking player without conflicting with client position predictions.
type SafeWalk struct {
	*Base
	hasLast  bool
	lastPos  mgl32.Vec3
	sneaking bool
}

func init() { Register(func() Module { return NewSafeWalk() }) }

// NewSafeWalk returns a disabled SafeWalk module.
func NewSafeWalk() *SafeWalk {
	return &SafeWalk{
		Base: NewBase("safewalk", "SafeWalk", CatMovement, "Sneaks automatically at edges over 2+ deep air or lava."),
	}
}

func (m *SafeWalk) reset() {
	m.hasLast = false
	m.lastPos = mgl32.Vec3{}
	m.sneaking = false
}

func (m *SafeWalk) OnEnable(Ctx, *World) error  { m.reset(); return nil }
func (m *SafeWalk) OnDisable(Ctx, *World) error { m.reset(); return nil }

func (m *SafeWalk) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.Respawn, *packet.ChangeDimension, *packet.CorrectPlayerMovePrediction:
		m.reset()
	case *packet.MovePlayer:
		if p.EntityRuntimeID == w.Self.RuntimeID {
			m.reset()
		}
	}
	return pk, false
}

func (m *SafeWalk) OnClientPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok || !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagStopSneaking {
		return pk, false
	}
	prevPos, hadLast := m.lastPos, m.hasLast
	m.lastPos = p.Position
	m.hasLast = true

	if w.Self.Dead {
		m.sneaking = false
		return p, false
	}
	// Do not interfere when the player is already sneaking on their own.
	if p.InputData.Load(packet.InputFlagSneaking) || p.InputData.Load(packet.InputFlagSneakDown) {
		m.sneaking = false
		return p, false
	}

	release := func() (packet.Packet, bool) {
		if m.sneaking {
			p.InputData.Set(packet.InputFlagStopSneaking)
			m.sneaking = false
		}
		return p, false
	}

	onGround := p.InputData.Load(packet.InputFlagVerticalCollision) &&
		!p.InputData.Load(packet.InputFlagJumping) &&
		!p.InputData.Load(packet.InputFlagStartJumping) &&
		p.Delta.Y() <= 0.05
	if hadLast && math.Abs(float64(p.Position.Y()-prevPos.Y())) > 0.05 {
		onGround = false
	}
	if !onGround {
		return release()
	}

	dx, dz := safeWalkMoveDelta(p, prevPos, hadLast)
	dist := float32(math.Hypot(float64(dx), float64(dz)))
	if dist < 1e-4 {
		return release()
	}

	// Check the leading edge of the player's 0.6-wide hitbox at the next position.
	feet := p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
	nextX := feet.X() + dx + (dx/dist)*0.3
	nextZ := feet.Z() + dz + (dz/dist)*0.3
	bx := int32(math.Floor(float64(nextX)))
	by := int32(math.Floor(float64(feet.Y())))
	bz := int32(math.Floor(float64(nextZ)))

	b1, ok1 := w.Block(bx, by-1, bz)
	b2, ok2 := w.Block(bx, by-2, bz)
	if !ok1 || !ok2 {
		return release()
	}
	if !isSafeWalkHazard(b1) || !isSafeWalkHazard(b2) {
		return release()
	}

	if !m.sneaking {
		p.InputData.Set(packet.InputFlagStartSneaking)
		m.sneaking = true
	}
	p.InputData.Set(packet.InputFlagSneaking)
	p.InputData.Set(packet.InputFlagSneakDown)
	p.InputData.Unset(packet.InputFlagSprinting)
	p.InputData.Unset(packet.InputFlagSprintDown)
	return p, false
}

func safeWalkMoveDelta(p *packet.PlayerAuthInput, prevPos mgl32.Vec3, hadLast bool) (float32, float32) {
	if p.Delta.X()*p.Delta.X()+p.Delta.Z()*p.Delta.Z() > 1e-6 {
		return p.Delta.X(), p.Delta.Z()
	}
	if p.MoveVector.X() != 0 || p.MoveVector.Y() != 0 {
		yaw := float64(p.Yaw) * math.Pi / 180
		sinY, cosY := math.Sin(yaw), math.Cos(yaw)
		fwd, strafe := float64(p.MoveVector.Y()), float64(p.MoveVector.X())
		return float32((-sinY*fwd + cosY*strafe) * 0.25), float32((cosY*fwd + sinY*strafe) * 0.25)
	}
	if hadLast {
		dx, dz := p.Position.X()-prevPos.X(), p.Position.Z()-prevPos.Z()
		if dx*dx+dz*dz > 1e-6 {
			return dx, dz
		}
	}
	return 0, 0
}

func isSafeWalkHazard(blockName string) bool {
	switch strings.TrimPrefix(blockName, "minecraft:") {
	case "air", "cave_air", "void_air", "lava", "flowing_lava":
		return true
	default:
		return false
	}
}
