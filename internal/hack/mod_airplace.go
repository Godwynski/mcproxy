package hack

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// AirPlace places the held block in the air cell N blocks along your look direction. Triggers:
// "use" rewrites the client's ClickAir (right-click air) into a ClickBlock on that air cell;
// "swing" turns a missed swing (punching/tapping air) while holding a block into one. The vanilla
// client often sends nothing for right-clicking air with a block, so the swing trigger is the
// reliable one. The server fills a clicked replaceable cell in place.
type AirPlace struct {
	*Base
	distance *IntSetting
	trigger  *EnumSetting
}

func init() { Register(func() Module { return NewAirPlace() }) }

// NewAirPlace returns a disabled AirPlace.
func NewAirPlace() *AirPlace {
	b := NewBase("airplace", "AirPlace", CatWorld, "Hold a block and punch or right-click air to place it in mid-air where you look.")
	return &AirPlace{Base: b,
		distance: b.Int("distance", "Distance (blocks)", 3, 1, 5),
		trigger:  b.Enum("trigger", "Trigger", "both", "both", "swing", "use"),
	}
}

func (m *AirPlace) onUse() bool   { return m.trigger.Value != "swing" }
func (m *AirPlace) onSwing() bool { return m.trigger.Value != "use" }

func (m *AirPlace) OnClientPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if w.Self.Dead {
		return pk, false
	}
	switch p := pk.(type) {
	case *packet.PlayerAuthInput:
		if use, ok := p.ItemInteractionData.Value(); ok {
			if m.onUse() && use.ActionType == protocol.UseItemActionClickAir && use.HeldItem.Stack.BlockRuntimeID != 0 {
				if m.rewrite(w, &use, p.Position, p.Pitch, p.Yaw) {
					p.ItemInteractionData = protocol.Option(use)
					return p, false
				}
			}
			return pk, false
		}
		if !m.onSwing() || !p.InputData.Load(packet.InputFlagMissedSwing) {
			return pk, false
		}
		held := w.HeldItem()
		if held.Stack.BlockRuntimeID == 0 || held.Stack.Count == 0 {
			return pk, false
		}
		use := protocol.UseItemTransactionData{HotBarSlot: int32(w.Self.HeldSlot), HeldItem: held}
		if !m.rewrite(w, &use, p.Position, p.Pitch, p.Yaw) {
			return pk, false
		}
		p.InputData.Set(packet.InputFlagPerformItemInteraction)
		p.ItemInteractionData = protocol.Option(use)
		return p, false
	case *packet.InventoryTransaction:
		use, ok := p.TransactionData.(*protocol.UseItemTransactionData)
		if !ok || !m.onUse() || use.ActionType != protocol.UseItemActionClickAir || use.HeldItem.Stack.BlockRuntimeID == 0 {
			return pk, false
		}
		m.rewrite(w, use, use.Position, w.Self.Pitch, w.Self.Yaw)
	}
	return pk, false
}

// rewrite turns use into a ClickBlock on the air cell ahead of eye. It reports false (use untouched)
// when that cell is not loaded air or overlaps the player.
func (m *AirPlace) rewrite(w *World, use *protocol.UseItemTransactionData, eye mgl32.Vec3, pitch, yaw float32) bool {
	target := airPlaceTarget(eye, pitch, yaw, float64(m.distance.Value))
	if name, loaded := w.Block(target[0], target[1], target[2]); !loaded || !isAirBlock(name) {
		return false
	}
	feet := eye.Sub(mgl32.Vec3{0, EyeHeight, 0})
	fx, fy, fz := int32(math.Floor(float64(feet.X()))), int32(math.Floor(float64(feet.Y()))), int32(math.Floor(float64(feet.Z())))
	if target[0] == fx && target[2] == fz && (target[1] == fy || target[1] == fy+1) {
		return false // would place inside the player
	}
	*use = clickBlockUse(w, target, 1, mgl32.Vec3{0.5, 0.5, 0.5}, int(use.HotBarSlot), use.HeldItem, eye)
	return true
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
