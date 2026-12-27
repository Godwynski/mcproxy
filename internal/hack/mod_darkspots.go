package hack

import (
	"image/color"

	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	darkMarkNS   uint64  = 0x4453 << 48
	darkCadence          = 20 // ticks between looks at whether something changed
	darkMoved    float32 = 3
	darkMarkSize float32 = 0.8
)

var (
	darkColorAny  = color.RGBA{R: 255, G: 60, B: 50, A: 255}
	darkColorSome = color.RGBA{R: 255, G: 200, B: 60, A: 255}
)

// darkQuery is everything a search depends on. A result is good until it changes.
type darkQuery struct {
	eye           mgl32.Vec3
	dim           int32
	rev           uint64
	radius, limit int32
	some          bool
}

// DarkSpots marks the floor nearby where hostile mobs can spawn, so it can be lit up.
// The search runs on its own goroutine (see mod_darkspots_light.go).
type DarkSpots struct {
	*Base
	rangeS *FloatSetting
	limit  *IntSetting
	some   *BoolSetting
	walls  *BoolSetting

	tick    uint64
	asked   darkQuery
	hasAsk  bool
	results chan []darkSpot // the search under way, or nil
	spots   []darkSpot      // of the last search
	drawn   map[uint64]darkLook
	toldEnd bool
}

type darkLook struct{ some, walls bool }

func init() { Register(func() Module { return NewDarkSpots() }) }

// NewDarkSpots returns a disabled Dark Spots module.
func NewDarkSpots() *DarkSpots {
	b := NewBase("darkspots", "Dark Spots", CatRender, "Marks the floor nearby where hostile mobs can spawn, so you can light it up. Red: any time. Yellow: only at night, or in the Nether only zombified piglins. Piglins, magma cubes and ghasts ignore light, and so do endermen in the End, where nothing is marked.")
	return &DarkSpots{
		Base:   b,
		rangeS: b.Float("range", "Range", 16, 8, 24, 4),
		limit:  b.Int("max_spots", "Max spots", 80, 10, 300),
		some:   b.Bool("yellow", "Show yellow spots", true),
		walls:  b.Bool("walls", "See through walls", false),
		drawn:  map[uint64]darkLook{},
	}
}

// forget drops the last search and the one under way.
func (m *DarkSpots) forget() {
	m.tick, m.hasAsk, m.results, m.spots = 0, false, nil, nil
}

func (m *DarkSpots) OnEnable(Ctx, *World) error {
	m.forget()
	m.toldEnd = false
	return nil
}

func (m *DarkSpots) OnDisable(ctx Ctx, _ *World) error {
	m.forget()
	return m.draw(ctx, 0)
}

func (m *DarkSpots) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	if _, ok := pk.(*packet.ChangeDimension); ok {
		m.forget()
		clear(m.drawn) // the client drops them with the dimension
	}
	return pk, false
}

func (m *DarkSpots) OnTick(ctx Ctx, w *World) error {
	if w.BlockIDsSub == nil {
		return nil
	}
	if m.results != nil {
		select {
		case m.spots = <-m.results:
			m.results = nil
			return m.draw(ctx, m.asked.dim)
		default:
			return nil
		}
	}
	m.tick++
	if m.tick%darkCadence != 1 {
		return nil
	}
	if w.Self.Dimension == packet.DimensionEnd && !m.toldEnd {
		m.toldEnd = true
		if err := ctx.Say("Dark Spots: endermen in the End spawn in any light, so nothing is marked here."); err != nil {
			return err
		}
	}
	q := darkQuery{eye: w.Self.Pos, dim: w.Self.Dimension, radius: int32(m.rangeS.Value), limit: int32(m.limit.Value), some: m.some.Value}
	if w.ChunkRevision != nil {
		q.rev = w.ChunkRevision()
	}
	if m.hasAsk && q.eye.Sub(m.asked.eye).Len() < darkMoved {
		q.eye = m.asked.eye
	}
	if m.hasAsk && q == m.asked {
		return m.draw(ctx, q.dim) // a display setting may have changed
	}
	m.asked, m.hasAsk = q, true
	blocks, done := w.BlockIDsSub, make(chan []darkSpot, 1)
	m.results = done
	go func() { done <- findDarkSpots(blocks, q) }()
	return nil
}

// draw brings the client's marks in line with the spots found.
func (m *DarkSpots) draw(ctx Ctx, dim int32) error {
	want := map[uint64]darkLook{}
	var send []protocol.PrimitiveShape
	for _, s := range m.spots {
		id, look := blockespPackID(darkMarkNS, dim, s.x, s.y, s.z), darkLook{s.some, m.walls.Value}
		want[id] = look
		if was, ok := m.drawn[id]; !ok || was != look {
			send = append(send, darkMark(id, dim, s, look.walls, float32(m.rangeS.Max)+16))
		}
	}
	for id := range m.drawn {
		if _, keep := want[id]; !keep {
			send = append(send, removeShape(id))
		}
	}
	m.drawn = want
	if ctx == nil {
		return nil
	}
	return sendShapesBatched(ctx, send)
}

// darkMark is a thin plate on the floor, or a frame on it that shows through walls.
func darkMark(id uint64, dim int32, s darkSpot, walls bool, maxDist float32) protocol.PrimitiveShape {
	col := darkColorAny
	if s.some {
		col = darkColorSome
	}
	top := mgl32.Vec3{float32(s.x) + 0.5, float32(s.y) + 1, float32(s.z) + 0.5}
	if walls {
		face := xray.VisibleBlockFaces(top[0], top[1]+1, top[2], s.x, s.y, s.z, 0, false)[0] // seen from above: the top
		return xray.MakeBlockFaceShape(id, dim, top.Sub(mgl32.Vec3{0, 0.5, 0}).Add(face.Offset), face.Rotation, col, maxDist)
	}
	sh := xray.MakeBlockBoxShape(id, dim, top.Add(mgl32.Vec3{0, 0.03, 0}), col, maxDist)
	sh.ExtraShapeData = &protocol.BoxShape{BoxBound: mgl32.Vec3{darkMarkSize, 0.04, darkMarkSize}}
	return sh
}
