package hack

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// AirPlace turns a right-click into empty air while holding a block into a placement in the air
// cell N blocks along your look direction. It rewrites the client's own ClickAir interaction into
// a ClickBlock on that (replaceable) air cell, which the server fills in place.
type AirPlace struct {
	*Base
	distance *IntSetting
}

func init() { Register(func() Module { return NewAirPlace() }) }

// NewAirPlace returns a disabled AirPlace.
func NewAirPlace() *AirPlace {
	b := NewBase("airplace", "AirPlace", CatWorld, "Right-click air with a block to place it in mid-air where you look.")
	return &AirPlace{Base: b, distance: b.Int("distance", "Distance (blocks)", 3, 1, 5)}
}

func (m *AirPlace) OnClientPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok || w.Self.Dead {
		return pk, false
	}
	use, ok := p.ItemInteractionData.Value()
	if !ok || use.ActionType != protocol.UseItemActionClickAir || use.HeldItem.Stack.BlockRuntimeID == 0 {
		return pk, false
	}
	target := airPlaceTarget(p.Position, p.Pitch, p.Yaw, float64(m.distance.Value))
	if name, loaded := w.Block(target[0], target[1], target[2]); !loaded || !isAirBlock(name) {
		return pk, false
	}
	feet := p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
	fx, fy, fz := int32(math.Floor(float64(feet.X()))), int32(math.Floor(float64(feet.Y()))), int32(math.Floor(float64(feet.Z())))
	if target[0] == fx && target[2] == fz && (target[1] == fy || target[1] == fy+1) {
		return pk, false // would place inside the player
	}
	var rid uint32
	if w.BlockIDAt != nil {
		rid, _ = w.BlockIDAt(target[0], target[1], target[2])
	}
	use.ActionType = protocol.UseItemActionClickBlock
	use.BlockPosition = target
	use.BlockFace = 1
	use.ClickedPosition = mgl32.Vec3{0.5, 0.5, 0.5}
	use.BlockRuntimeID = rid
	use.ClientPrediction = protocol.ClientPredictionSuccess
	p.ItemInteractionData = protocol.Option(use)
	return p, false
}

// airPlaceTarget returns the block cell dist blocks from eye along the Bedrock look direction.
func airPlaceTarget(eye mgl32.Vec3, pitch, yaw float32, dist float64) protocol.BlockPos {
	yr, pr := float64(yaw)*math.Pi/180, float64(pitch)*math.Pi/180
	dx := -math.Sin(yr) * math.Cos(pr)
	dy := -math.Sin(pr)
	dz := math.Cos(yr) * math.Cos(pr)
	return protocol.BlockPos{
		int32(math.Floor(float64(eye.X()) + dx*dist)),
		int32(math.Floor(float64(eye.Y()) + dy*dist)),
		int32(math.Floor(float64(eye.Z()) + dz*dist)),
	}
}
