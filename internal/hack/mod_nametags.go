package hack

import (
	"fmt"
	"image/color"
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	nametagsNamespace    uint64 = uint64(0x4E54) << 48
	nametagsIDMask       uint64 = 0x0000FFFFFFFFFFFF
	nametagsMaxShapes           = 80
	nametagsMaxPerPacket        = 128
	nametagsCadence             = 5
)

var (
	nametagsColorDefault = color.RGBA{R: 255, G: 255, B: 255, A: 255}
	nametagsColorFriend  = color.RGBA{R: 60, G: 220, B: 255, A: 255}
)

type nametagsDrawn struct {
	text     string
	pos      mgl32.Vec3
	col      color.RGBA
	dim      int32
	attached int64
}

// Nametags renders through-wall name, health and distance labels above nearby entities.
type Nametags struct {
	*Base
	rangeS *FloatSetting
	who    targetFilter

	tick  uint64
	drawn map[uint64]nametagsDrawn
}

func init() { Register(func() Module { return NewNametags() }) }

// NewNametags returns a disabled Nametags module.
func NewNametags() *Nametags {
	b := NewBase("nametags", "Nametags", CatRender, "Shows through-wall name, health and distance tags above entities.")
	who := b.richTargetSettings(targetOpts{
		players: true, hostile: false, passive: false,
		rangeDef: 64, rangeMin: 8, rangeMax: 128, rangeStep: 4,
		ignoreFriends: false,
	})
	return &Nametags{
		Base:   b,
		rangeS: who.rng,
		who:    who,
		drawn:  map[uint64]nametagsDrawn{},
	}
}

func (m *Nametags) OnEnable(Ctx, *World) error {
	m.tick = 0
	return nil
}

func (m *Nametags) OnDisable(ctx Ctx, _ *World) error {
	m.tick = 0
	if len(m.drawn) == 0 {
		return nil
	}
	removals := make([]protocol.PrimitiveShape, 0, len(m.drawn))
	for id := range m.drawn {
		removals = append(removals, nametagsRemoveShape(id))
	}
	clear(m.drawn)
	return nametagsSendBatched(ctx, removals)
}

func (m *Nametags) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	if _, ok := pk.(*packet.ChangeDimension); ok {
		clear(m.drawn)
	}
	return pk, false
}

func (m *Nametags) OnTick(ctx Ctx, w *World) error {
	run := m.tick%nametagsCadence == 0
	m.tick++
	if !run {
		return nil
	}

	targets := m.who.selectTargets(w, nil)
	if len(targets) > nametagsMaxShapes {
		targets = targets[:nametagsMaxShapes]
	}

	dim := w.Self.Dimension
	maxDist := float32(m.rangeS.Value) + 12
	keepIDs := make(map[uint64]struct{}, len(targets))
	var updates []protocol.PrimitiveShape

	for _, e := range targets {
		id := nametagsShapeID(e.RuntimeID)
		keepIDs[id] = struct{}{}
		attachID := e.UniqueID
		pos := nametagsLabelPos(e)
		if attachID != 0 {
			pos = mgl32.Vec3{0, espEntityBounds(e).Y() + 0.45, 0}
		}
		text := nametagsFormat(w, e)
		col := nametagsColorDefault
		if e.IsPlayer && IsFriend(e.Name) {
			col = nametagsColorFriend
		}
		sig := nametagsDrawn{text: text, pos: pos, col: col, dim: dim, attached: attachID}

		prev, ok := m.drawn[id]
		if !ok || prev != sig {
			m.drawn[id] = sig
			sh := protocol.PrimitiveShape{
				NetworkID:         id,
				DimensionID:       protocol.Option(dim),
				Type:              protocol.Option(protocol.PrimitiveShapeText),
				Location:          protocol.Option(pos),
				Scale:             protocol.Option(float32(0.85)),
				MaxRenderDistance: protocol.Option(maxDist),
				Colour:            protocol.Option(col),
				ExtraShapeData: &protocol.TextShape{
					Text:             text,
					UseRotation:      false,
					BackgroundColour: protocol.Option(color.RGBA{R: 0, G: 0, B: 0, A: 110}),
					DepthTest:        false,
					ShowBackface:     true,
					ShowBackfaceText: true,
				},
			}
			if attachID != 0 {
				sh.AttachedToEntityID = protocol.Option(attachID)
			}
			updates = append(updates, sh)
		}
	}

	var delta []protocol.PrimitiveShape
	for id := range m.drawn {
		if _, keep := keepIDs[id]; !keep {
			delta = append(delta, nametagsRemoveShape(id))
			delete(m.drawn, id)
		}
	}
	delta = append(delta, updates...)
	return nametagsSendBatched(ctx, delta)
}

func nametagsShapeID(rt uint64) uint64 {
	return nametagsNamespace | (rt & nametagsIDMask)
}

func nametagsLabelPos(e *Entity) mgl32.Vec3 {
	feet := e.Pos
	if e.IsPlayer {
		feet = feet.Sub(mgl32.Vec3{0, EyeHeight, 0})
	}
	return feet.Add(mgl32.Vec3{0, espEntityBounds(e).Y() + 0.45, 0})
}

func nametagsFormat(w *World, e *Entity) string {
	name := e.Name
	if name == "" {
		name = strings.TrimPrefix(e.Type, "minecraft:")
	}
	if e.IsPlayer && IsFriend(e.Name) {
		name = "§b" + name + "§r"
	}
	dist := espBucketDistance(w.Distance(e))
	if e.Health > 0 {
		hp := max(1, int(math.Round(float64(e.Health))))
		return fmt.Sprintf("%s §c%d❤§r §7%dm", name, hp, dist)
	}
	return fmt.Sprintf("%s §7%dm", name, dist)
}

func nametagsRemoveShape(id uint64) protocol.PrimitiveShape {
	return protocol.PrimitiveShape{
		NetworkID:      id,
		ExtraShapeData: &protocol.LastShape{},
	}
}

func nametagsSendBatched(ctx Ctx, shapes []protocol.PrimitiveShape) error {
	for i := 0; i < len(shapes); i += nametagsMaxPerPacket {
		end := min(i+nametagsMaxPerPacket, len(shapes))
		chunk := make([]protocol.PrimitiveShape, end-i)
		copy(chunk, shapes[i:end])
		if err := ctx.SendToClient(&packet.PrimitiveShapes{Shapes: chunk}); err != nil {
			return err
		}
	}
	return nil
}
