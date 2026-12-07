package hack

import (
	"fmt"
	"image/color"
	"strings"

	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	itemespBoxNS        uint64  = uint64(0x4945) << 48
	itemespWallNS       uint64  = uint64(0x4957) << 48
	itemespLabelNS      uint64  = uint64(0x494C) << 48
	itemespIDMask       uint64  = 0x0000FFFFFFFFFFFF
	itemespMaxShapes            = 80
	itemespMaxPerPacket         = 128
	itemespCadence              = 4
	itemespMoveThresh   float32 = 0.05
	itemespFrame                = xray.BlockFrameText
	itemespFrameScale   float32 = 0.95
	itemespLabelScale   float32 = 0.75
)

var (
	itemespColor = color.RGBA{R: 255, G: 225, B: 50, A: 255}
	itemespBound = mgl32.Vec3{0.4, 0.4, 0.4}
)

type itemespDrawn struct {
	pos      mgl32.Vec3
	label    string
	dim      int32
	walls    bool
	labels   bool
	attached int64
}

// ItemESP highlights dropped items in 3D with an optional name filter and distance labels.
type ItemESP struct {
	*Base
	rangeS *FloatSetting
	filter *StringSetting
	labels *BoolSetting
	walls  *BoolSetting

	tick  uint64
	drawn map[uint64]itemespDrawn
}

func init() { Register(func() Module { return NewItemESP() }) }

// NewItemESP returns a disabled ItemESP module.
func NewItemESP() *ItemESP {
	b := NewBase("itemesp", "ItemESP", CatRender, "Highlights dropped items with an optional comma-separated name filter.")
	return &ItemESP{
		Base:   b,
		rangeS: b.Float("range", "Range", 48, 8, 128, 4),
		filter: b.textSetting("filter", "Filter", ""),
		labels: b.Bool("labels", "Labels", true),
		walls:  b.Bool("walls", "Through Walls", true),
		drawn:  map[uint64]itemespDrawn{},
	}
}

func (m *ItemESP) OnEnable(Ctx, *World) error {
	m.tick = 0
	return nil
}

func (m *ItemESP) OnDisable(ctx Ctx, _ *World) error {
	m.tick = 0
	if len(m.drawn) == 0 {
		return nil
	}
	removals := make([]protocol.PrimitiveShape, 0, len(m.drawn)*3)
	for id, d := range m.drawn {
		removals = append(removals, itemespRemoveShape(id))
		if d.walls {
			removals = append(removals, itemespRemoveShape(itemespWallID(id)))
		}
		if d.labels {
			removals = append(removals, itemespRemoveShape(itemespLabelID(id)))
		}
	}
	clear(m.drawn)
	return itemespSendBatched(ctx, removals)
}

func (m *ItemESP) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	if _, ok := pk.(*packet.ChangeDimension); ok {
		clear(m.drawn)
	}
	return pk, false
}

func (m *ItemESP) OnTick(ctx Ctx, w *World) error {
	run := m.tick%itemespCadence == 0
	m.tick++
	if !run {
		return nil
	}

	tokens := itemespParseFilter(m.filter.Value)
	targets := w.Nearby(float32(m.rangeS.Value), func(e *Entity) bool {
		return e.IsItem() && itemespMatches(e.Name, tokens)
	})
	if len(targets) > itemespMaxShapes {
		targets = targets[:itemespMaxShapes]
	}

	dim := w.Self.Dimension
	maxDist := float32(m.rangeS.Value) + 12
	walls := m.walls.Value
	labels := m.labels.Value
	keepIDs := make(map[uint64]struct{}, len(targets))
	var updates []protocol.PrimitiveShape

	for _, e := range targets {
		id := itemespShapeID(e.RuntimeID)
		keepIDs[id] = struct{}{}
		attachID := e.UniqueID
		loc := e.Pos.Add(mgl32.Vec3{0, 0.2, 0})
		labelPos := e.Pos.Add(mgl32.Vec3{0, 0.65, 0})
		if attachID != 0 {
			loc = mgl32.Vec3{0, 0.2, 0}
			labelPos = mgl32.Vec3{0, 0.65, 0}
		}
		label := itemespFormatLabel(w, e)
		sig := itemespDrawn{pos: loc, label: label, dim: dim, walls: walls, labels: labels, attached: attachID}

		prev, ok := m.drawn[id]
		if ok && prev.walls && !walls {
			updates = append(updates, itemespRemoveShape(itemespWallID(id)))
		}
		if ok && prev.labels && !labels {
			updates = append(updates, itemespRemoveShape(itemespLabelID(id)))
		}
		moved := !ok || (attachID == 0 && loc.Sub(prev.pos).Len() > itemespMoveThresh)
		attachChanged := !ok || prev.attached != attachID
		if moved || attachChanged || prev.dim != dim || prev.walls != walls || prev.labels != labels || (labels && prev.label != label) {
			m.drawn[id] = sig
			if moved || attachChanged || prev.dim != dim {
				sh := protocol.PrimitiveShape{
					NetworkID:         id,
					DimensionID:       protocol.Option(dim),
					Type:              protocol.Option(protocol.PrimitiveShapeBox),
					Location:          protocol.Option(loc),
					Scale:             protocol.Option(float32(1.0)),
					MaxRenderDistance: protocol.Option(maxDist),
					Colour:            protocol.Option(itemespColor),
					ExtraShapeData:    &protocol.BoxShape{BoxBound: itemespBound},
				}
				if attachID != 0 {
					sh.AttachedToEntityID = protocol.Option(attachID)
				}
				updates = append(updates, sh)
			}
			if walls && (moved || attachChanged || prev.dim != dim || !prev.walls) {
				sh := protocol.PrimitiveShape{
					NetworkID:         itemespWallID(id),
					DimensionID:       protocol.Option(dim),
					Type:              protocol.Option(protocol.PrimitiveShapeText),
					Location:          protocol.Option(loc),
					Scale:             protocol.Option(itemespFrameScale),
					MaxRenderDistance: protocol.Option(maxDist),
					Colour:            protocol.Option(itemespColor),
					ExtraShapeData: &protocol.TextShape{
						Text:             itemespFrame,
						BackgroundColour: protocol.Option(color.RGBA{R: 0, G: 0, B: 0, A: 0}),
						LineGapHeight:    xray.BlockFaceLineGap,
						DepthTest:        false,
						ShowBackface:     false,
						ShowBackfaceText: true,
					},
				}
				if attachID != 0 {
					sh.AttachedToEntityID = protocol.Option(attachID)
				}
				updates = append(updates, sh)
			}
			if labels && (moved || attachChanged || prev.dim != dim || !prev.labels || prev.label != label) {
				sh := protocol.PrimitiveShape{
					NetworkID:         itemespLabelID(id),
					DimensionID:       protocol.Option(dim),
					Type:              protocol.Option(protocol.PrimitiveShapeText),
					Location:          protocol.Option(labelPos),
					Scale:             protocol.Option(itemespLabelScale),
					MaxRenderDistance: protocol.Option(maxDist),
					Colour:            protocol.Option(itemespColor),
					ExtraShapeData: &protocol.TextShape{
						Text:             label,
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
	}

	var delta []protocol.PrimitiveShape
	for id, d := range m.drawn {
		if _, keep := keepIDs[id]; !keep {
			delta = append(delta, itemespRemoveShape(id))
			if d.walls {
				delta = append(delta, itemespRemoveShape(itemespWallID(id)))
			}
			if d.labels {
				delta = append(delta, itemespRemoveShape(itemespLabelID(id)))
			}
			delete(m.drawn, id)
		}
	}
	delta = append(delta, updates...)
	return itemespSendBatched(ctx, delta)
}

func itemespParseFilter(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		tok := strings.ToLower(strings.TrimSpace(p))
		if tok != "" {
			out = append(out, tok)
		}
	}
	return out
}

func itemespMatches(itemName string, tokens []string) bool {
	if len(tokens) == 0 {
		return true
	}
	nl := strings.ToLower(strings.TrimSpace(itemName))
	if nl == "" {
		return false
	}
	short := strings.TrimPrefix(nl, "minecraft:")
	for _, tok := range tokens {
		tokUnder := strings.ReplaceAll(tok, " ", "_")
		if strings.Contains(nl, tok) || strings.Contains(short, tokUnder) {
			return true
		}
	}
	return false
}

func itemespFormatLabel(w *World, e *Entity) string {
	name := strings.TrimPrefix(e.Name, "minecraft:")
	if name == "" {
		name = "item"
	}
	dist := espBucketDistance(w.Distance(e))
	if e.ItemCount > 1 {
		return fmt.Sprintf("§e%dx %s§r §7%dm", e.ItemCount, name, dist)
	}
	return fmt.Sprintf("§e%s§r §7%dm", name, dist)
}

func itemespShapeID(rt uint64) uint64    { return itemespBoxNS | (rt & itemespIDMask) }
func itemespWallID(boxID uint64) uint64  { return itemespWallNS | (boxID & itemespIDMask) }
func itemespLabelID(boxID uint64) uint64 { return itemespLabelNS | (boxID & itemespIDMask) }
func itemespRemoveShape(id uint64) protocol.PrimitiveShape {
	return protocol.PrimitiveShape{NetworkID: id, ExtraShapeData: &protocol.LastShape{}}
}

func itemespSendBatched(ctx Ctx, shapes []protocol.PrimitiveShape) error {
	for i := 0; i < len(shapes); i += itemespMaxPerPacket {
		end := min(i+itemespMaxPerPacket, len(shapes))
		chunk := make([]protocol.PrimitiveShape, end-i)
		copy(chunk, shapes[i:end])
		if err := ctx.SendToClient(&packet.PrimitiveShapes{Shapes: chunk}); err != nil {
			return err
		}
	}
	return nil
}
