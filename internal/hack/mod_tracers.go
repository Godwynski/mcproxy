package hack

import (
	"image/color"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	tracersNamespace    uint64  = uint64(0x5452) << 48
	tracersIDMask       uint64  = 0x0000FFFFFFFFFFFF
	tracersMaxShapes            = 64
	tracersMaxPerPacket         = 128
	tracersMoveThresh   float32 = 0.1
	tracersStartDist    float32 = 0.5
)

var (
	tracersColorFriend  = color.RGBA{R: 60, G: 220, B: 255, A: 255}
	tracersColorPlayer  = color.RGBA{R: 255, G: 50, B: 50, A: 255}
	tracersColorHostile = color.RGBA{R: 255, G: 150, B: 30, A: 255}
	tracersColorPassive = color.RGBA{R: 60, G: 235, B: 80, A: 255}
)

type tracersDrawn struct {
	start mgl32.Vec3
	end   mgl32.Vec3
	col   color.RGBA
	dim   int32
}

// Tracers draws lines from just in front of the player's eyes to nearby entities.
type Tracers struct {
	*Base
	rangeS *FloatSetting
	who    targetFilter

	tick  uint64
	drawn map[uint64]tracersDrawn
}

func init() { Register(func() Module { return NewTracers() }) }

// NewTracers returns a disabled Tracers module.
func NewTracers() *Tracers {
	b := NewBase("tracers", "Tracers", CatRender, "Draws lines from your view to nearby players and mobs.")
	who := b.richTargetSettings(targetOpts{
		players: true, hostile: false, passive: false,
		rangeDef: 64, rangeMin: 8, rangeMax: 128, rangeStep: 4,
		ignoreFriends: false,
	})
	return &Tracers{
		Base:   b,
		rangeS: who.rng,
		who:    who,
		drawn:  map[uint64]tracersDrawn{},
	}
}

func (m *Tracers) OnEnable(Ctx, *World) error {
	m.tick = 0
	return nil
}

func (m *Tracers) OnDisable(ctx Ctx, _ *World) error {
	m.tick = 0
	if len(m.drawn) == 0 {
		return nil
	}
	removals := make([]protocol.PrimitiveShape, 0, len(m.drawn))
	for id := range m.drawn {
		removals = append(removals, tracersRemoveShape(id))
	}
	clear(m.drawn)
	return tracersSendBatched(ctx, removals)
}

func (m *Tracers) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	if _, ok := pk.(*packet.ChangeDimension); ok {
		clear(m.drawn)
	}
	return pk, false
}

func (m *Tracers) OnTick(ctx Ctx, w *World) error {
	run := m.tick%2 == 0
	m.tick++
	if !run {
		return nil
	}

	targets := m.who.selectTargets(w, nil)
	if len(targets) > tracersMaxShapes {
		targets = targets[:tracersMaxShapes]
	}

	dim := w.Self.Dimension
	maxDist := float32(m.rangeS.Value) + 12
	start := w.Self.Pos.Add(LookVector(w.Self.Yaw, w.Self.Pitch).Mul(tracersStartDist))
	keepIDs := make(map[uint64]struct{}, len(targets))
	var updates []protocol.PrimitiveShape

	for _, e := range targets {
		id := tracersShapeID(e.RuntimeID)
		keepIDs[id] = struct{}{}
		end := tracersHitboxCenter(e)
		col := tracersEntityColor(e)
		sig := tracersDrawn{start: start, end: end, col: col, dim: dim}

		prev, ok := m.drawn[id]
		if !ok || prev.dim != dim || prev.col != col ||
			start.Sub(prev.start).Len() > tracersMoveThresh ||
			end.Sub(prev.end).Len() > tracersMoveThresh {
			m.drawn[id] = sig
			updates = append(updates, protocol.PrimitiveShape{
				NetworkID:         id,
				DimensionID:       protocol.Option(dim),
				Type:              protocol.Option(protocol.PrimitiveShapeLine),
				Location:          protocol.Option(start),
				Scale:             protocol.Option(float32(1.0)),
				MaxRenderDistance: protocol.Option(maxDist),
				Colour:            protocol.Option(col),
				ExtraShapeData:    &protocol.LineShape{LineEndLocation: end},
			})
		}
	}

	var delta []protocol.PrimitiveShape
	for id := range m.drawn {
		if _, keep := keepIDs[id]; !keep {
			delta = append(delta, tracersRemoveShape(id))
			delete(m.drawn, id)
		}
	}
	delta = append(delta, updates...)
	return tracersSendBatched(ctx, delta)
}

func tracersShapeID(rt uint64) uint64 {
	return tracersNamespace | (rt & tracersIDMask)
}

func tracersHitboxCenter(e *Entity) mgl32.Vec3 {
	feet := e.Pos
	if e.IsPlayer {
		feet = feet.Sub(mgl32.Vec3{0, EyeHeight, 0})
	}
	return feet.Add(mgl32.Vec3{0, espEntityBounds(e).Y() / 2, 0})
}

func tracersEntityColor(e *Entity) color.RGBA {
	switch {
	case e.IsPlayer && IsFriend(e.Name):
		return tracersColorFriend
	case e.IsPlayer:
		return tracersColorPlayer
	case e.IsHostile():
		return tracersColorHostile
	default:
		return tracersColorPassive
	}
}

func tracersRemoveShape(id uint64) protocol.PrimitiveShape {
	return protocol.PrimitiveShape{
		NetworkID:      id,
		ExtraShapeData: &protocol.LastShape{},
	}
}

func tracersSendBatched(ctx Ctx, shapes []protocol.PrimitiveShape) error {
	for i := 0; i < len(shapes); i += tracersMaxPerPacket {
		end := min(i+tracersMaxPerPacket, len(shapes))
		chunk := make([]protocol.PrimitiveShape, end-i)
		copy(chunk, shapes[i:end])
		if err := ctx.SendToClient(&packet.PrimitiveShapes{Shapes: chunk}); err != nil {
			return err
		}
	}
	return nil
}
