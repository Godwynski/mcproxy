package hack

import (
	"image/color"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	breadcrumbsNamespace    uint64  = uint64(0x4243) << 48
	breadcrumbsIDMask       uint64  = 0x0000FFFFFFFFFFFF
	breadcrumbsMaxPerPacket         = 128
	breadcrumbsRedrawTicks          = 10
	breadcrumbsStepDist     float32 = 3.0
	breadcrumbsRenderDist   float32 = 256.0
)

var breadcrumbsColor = color.RGBA{R: 80, G: 210, B: 255, A: 255}

type crumbPoint struct {
	seq uint64
	pos mgl32.Vec3
}

// Breadcrumbs records the player's movement trail and draws it with debug line shapes.
type Breadcrumbs struct {
	*Base
	maxPoints *IntSetting

	tick    uint64
	nextSeq uint64
	points  []crumbPoint
	drawn   map[uint64]bool
}

func init() { Register(func() Module { return NewBreadcrumbs() }) }

// NewBreadcrumbs returns a disabled Breadcrumbs module.
func NewBreadcrumbs() *Breadcrumbs {
	b := NewBase("breadcrumbs", "Breadcrumbs", CatRender, "Draws a trail of debug lines behind your path.")
	return &Breadcrumbs{
		Base:      b,
		maxPoints: b.Int("maxpoints", "Max points", 200, 10, 500),
		drawn:     map[uint64]bool{},
	}
}

func (m *Breadcrumbs) OnEnable(Ctx, *World) error {
	m.tick = 0
	return nil
}

func (m *Breadcrumbs) OnDisable(ctx Ctx, _ *World) error {
	m.tick = 0
	m.points = nil
	return m.clearShapes(ctx)
}

func (m *Breadcrumbs) OnServerPacket(ctx Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	if _, ok := pk.(*packet.ChangeDimension); ok {
		m.points = nil
		_ = m.clearShapes(ctx)
	}
	return pk, false
}

func (m *Breadcrumbs) clearShapes(ctx Ctx) error {
	if len(m.drawn) == 0 {
		return nil
	}
	removals := make([]protocol.PrimitiveShape, 0, len(m.drawn))
	for id := range m.drawn {
		removals = append(removals, breadcrumbsRemoveShape(id))
	}
	clear(m.drawn)
	return breadcrumbsSendBatched(ctx, removals)
}

func (m *Breadcrumbs) OnTick(ctx Ctx, w *World) error {
	// Record breadcrumbs every tick so turns aren't missed between redraws.
	pos := w.Self.Feet().Add(mgl32.Vec3{0, 0.1, 0})
	if len(m.points) == 0 || pos.Sub(m.points[len(m.points)-1].pos).Len() > breadcrumbsStepDist {
		m.nextSeq++
		m.points = append(m.points, crumbPoint{seq: m.nextSeq, pos: pos})
	}
	capN := max(2, m.maxPoints.Value)
	if len(m.points) > capN {
		m.points = append([]crumbPoint(nil), m.points[len(m.points)-capN:]...)
	}

	run := m.tick%breadcrumbsRedrawTicks == 0
	m.tick++
	if !run {
		return nil
	}

	dim := w.Self.Dimension
	keepIDs := make(map[uint64]bool, max(0, len(m.points)-1))
	var delta []protocol.PrimitiveShape

	for i := 1; i < len(m.points); i++ {
		id := breadcrumbsShapeID(m.points[i].seq)
		keepIDs[id] = true
		if !m.drawn[id] {
			m.drawn[id] = true
			delta = append(delta, protocol.PrimitiveShape{
				NetworkID:         id,
				DimensionID:       protocol.Option(dim),
				Type:              protocol.Option(protocol.PrimitiveShapeLine),
				Location:          protocol.Option(m.points[i-1].pos),
				Scale:             protocol.Option(float32(1.0)),
				MaxRenderDistance: protocol.Option(breadcrumbsRenderDist),
				Colour:            protocol.Option(breadcrumbsColor),
				ExtraShapeData:    &protocol.LineShape{LineEndLocation: m.points[i].pos},
			})
		}
	}

	for id := range m.drawn {
		if !keepIDs[id] {
			delta = append(delta, breadcrumbsRemoveShape(id))
			delete(m.drawn, id)
		}
	}

	if len(delta) == 0 {
		return nil
	}
	return breadcrumbsSendBatched(ctx, delta)
}

func breadcrumbsShapeID(seq uint64) uint64 {
	return breadcrumbsNamespace | (seq & breadcrumbsIDMask)
}

func breadcrumbsRemoveShape(id uint64) protocol.PrimitiveShape {
	return protocol.PrimitiveShape{
		NetworkID:      id,
		ExtraShapeData: &protocol.LastShape{},
	}
}

func breadcrumbsSendBatched(ctx Ctx, shapes []protocol.PrimitiveShape) error {
	for i := 0; i < len(shapes); i += breadcrumbsMaxPerPacket {
		end := min(i+breadcrumbsMaxPerPacket, len(shapes))
		chunk := make([]protocol.PrimitiveShape, end-i)
		copy(chunk, shapes[i:end])
		if err := ctx.SendToClient(&packet.PrimitiveShapes{Shapes: chunk}); err != nil {
			return err
		}
	}
	return nil
}
