package hack

import (
	"image/color"
	"math"
	"strings"

	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	espNamespace  uint64  = uint64(0x4553) << 48
	espWallNS     uint64  = uint64(0x4557) << 48
	espIDMask     uint64  = 0x0000FFFFFFFFFFFF
	espMaxShapes          = 96
	espMoveThresh float32 = 0.05
)

var (
	espColorFriend  = color.RGBA{R: 60, G: 220, B: 255, A: 255}
	espColorPlayer  = color.RGBA{R: 255, G: 50, B: 50, A: 255}
	espColorHostile = color.RGBA{R: 255, G: 150, B: 30, A: 255}
	espColorPassive = color.RGBA{R: 60, G: 235, B: 80, A: 255}
	espColorItem    = color.RGBA{R: 255, G: 235, B: 40, A: 255}

	espBoundActor = mgl32.Vec3{0.6, 1.8, 0.6}
	espBoundItem  = mgl32.Vec3{0.4, 0.4, 0.4}
)

type espDrawn struct {
	pos      mgl32.Vec3
	bound    mgl32.Vec3
	col      color.RGBA
	dim      int32
	walls    bool
	attached int64
}

// Box and line debug shapes are always depth-tested by the client; only text shapes can
// skip the depth test. The through-wall marker is therefore a hollow outline drawn with
// box-drawing glyphs and explicit transparent background (A=0, zero interior shading).
const (
	espFrameTall  = "┏━┓\n┃  ┃\n┃  ┃\n┃  ┃\n┗━┛"
	espFrameWide  = xray.BlockFrameText
	espFrameItem  = xray.BlockFrameText
	espScaleActor = float32(1.8)  // the tall frame is then as high as the mob
	espRiseTall   = float32(0.36) // like xray.BlockFrameRise, per unit of scale
	espRiseWide   = xray.BlockFrameRise / xray.BlockFrameScale
	espScaleItem  = float32(0.95)
)

// ESP draws coloured 3D wireframe boxes and hollow zero-shading through-wall outlines around
// nearby tracked entities, attaching directly to entity unique IDs for smooth 60 FPS tracking.
type ESP struct {
	*Base
	rangeS     *FloatSetting
	who        targetFilter
	items      *BoolSetting
	itemFilter *StringSetting
	walls      *BoolSetting

	tick  uint64
	drawn map[uint64]espDrawn
}

func init() { Register(func() Module { return NewESP() }) }

// NewESP returns a disabled ESP module.
func NewESP() *ESP {
	b := NewBase("esp", "ESP", CatRender, "Draws hollow 3D boxes around nearby players, mobs and items.")
	who := b.richTargetSettings(targetOpts{
		players: true, hostile: true, passive: true,
		rangeDef: 64, rangeMin: 8, rangeMax: 128, rangeStep: 4,
		ignoreFriends: false,
	})
	return &ESP{
		Base:       b,
		rangeS:     who.rng,
		who:        who,
		items:      b.Bool("items", "Items", false),
		itemFilter: b.textSetting("item_filter", "Item Filter", ""),
		walls:      b.Bool("walls", "Through Walls", true),
		drawn:      map[uint64]espDrawn{},
	}
}

func (m *ESP) OnEnable(Ctx, *World) error {
	m.tick = 0
	return nil
}

func (m *ESP) OnDisable(ctx Ctx, _ *World) error {
	m.tick = 0
	if len(m.drawn) == 0 {
		return nil
	}
	removals := make([]protocol.PrimitiveShape, 0, len(m.drawn)*2)
	for id, d := range m.drawn {
		removals = append(removals, removeShape(id))
		if d.walls {
			removals = append(removals, removeShape(espWallID(id)))
		}
	}
	clear(m.drawn)
	return sendShapesBatched(ctx, removals)
}

func (m *ESP) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	if _, ok := pk.(*packet.ChangeDimension); ok {
		clear(m.drawn)
	}
	return pk, false
}

func (m *ESP) OnTick(ctx Ctx, w *World) error {
	run := m.tick%2 == 0
	m.tick++
	if !run {
		return nil
	}

	targets := m.who.selectTargets(w, m.espKeep)
	if len(targets) > espMaxShapes {
		targets = targets[:espMaxShapes]
	}

	dim := w.Self.Dimension
	maxDist := float32(m.rangeS.Value) + 12
	keepIDs := make(map[uint64]struct{}, len(targets))
	var updates []protocol.PrimitiveShape

	for _, e := range targets {
		id := espShapeID(e.RuntimeID)
		keepIDs[id] = struct{}{}
		center, bound := espBoxGeometry(e)
		col := espEntityColor(e)
		walls := m.walls.Value
		attachID := e.UniqueID
		loc := center
		if attachID != 0 {
			// When AttachedToEntityID is set, Location is a relative offset from the actor root.
			loc = mgl32.Vec3{0, bound.Y() / 2, 0}
		}
		sig := espDrawn{pos: loc, bound: bound, col: col, dim: dim, walls: walls, attached: attachID}

		prev, ok := m.drawn[id]
		if ok && prev.walls && !walls {
			updates = append(updates, removeShape(espWallID(id)))
		}
		moved := !ok || (attachID == 0 && loc.Sub(prev.pos).Len() > espMoveThresh)
		changed := !ok || prev.dim != dim || prev.col != col || prev.bound != bound || prev.walls != walls || prev.attached != attachID || moved
		if changed {
			m.drawn[id] = sig
			boxShape := protocol.PrimitiveShape{
				NetworkID:         id,
				DimensionID:       protocol.Option(dim),
				Type:              protocol.Option(protocol.PrimitiveShapeBox),
				Location:          protocol.Option(loc),
				Scale:             protocol.Option(float32(1.0)),
				MaxRenderDistance: protocol.Option(maxDist),
				Colour:            protocol.Option(col),
				ExtraShapeData:    &protocol.BoxShape{BoxBound: bound},
			}
			if attachID != 0 {
				boxShape.AttachedToEntityID = protocol.Option(attachID)
			}
			updates = append(updates, boxShape)
			if walls {
				updates = append(updates, espWallShape(espWallID(id), dim, loc, bound, col, e.IsItem(), attachID, maxDist))
			}
		}
	}

	var delta []protocol.PrimitiveShape
	for id, d := range m.drawn {
		if _, keep := keepIDs[id]; !keep {
			delta = append(delta, removeShape(id))
			if d.walls {
				delta = append(delta, removeShape(espWallID(id)))
			}
			delete(m.drawn, id)
		}
	}
	delta = append(delta, updates...)
	return sendShapesBatched(ctx, delta)
}

func (m *ESP) espKeep(e *Entity) bool {
	if e.IsItem() {
		if !m.items.Value {
			return false
		}
		return espMatchesItemFilter(e, m.itemFilter.Value)
	}
	return m.who.match(e)
}

func espMatchesItemFilter(e *Entity, raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	name := strings.ToLower(e.Name)
	item := strings.ToLower(e.ItemName)
	for _, tok := range strings.Split(raw, ",") {
		tok = strings.ToLower(strings.TrimSpace(tok))
		if tok == "" {
			continue
		}
		if strings.Contains(name, tok) || strings.Contains(item, tok) {
			return true
		}
	}
	return false
}

// espWallID maps a box shape ID to the ID of its through-wall frame.
func espWallID(boxID uint64) uint64 { return espWallNS | (boxID & espIDMask) }

// espWallFrameFor chooses a hollow frame and scale that fit bound's shape, and how far above the middle it starts.
func espWallFrameFor(bound mgl32.Vec3, item bool) (text string, scale, rise float32) {
	if item {
		return espFrameItem, espScaleItem, espScaleItem * espRiseWide
	}
	if bound.Y() >= bound.X()*2 {
		// Players, zombies, creepers: 5 lines, a quarter as wide as high.
		scale = espScaleActor * (bound.Y() / 1.8)
		return espFrameTall, scale, scale * espRiseTall
	}
	// Compact or wide mob frame: 3 lines tall, calibrated to height and width.
	scale = xray.BlockFrameScale * max(bound.Y(), bound.X()*0.75)
	return espFrameWide, scale, scale * espRiseWide
}

// espWallShape is a hollow, zero-shading outline around the hitbox that renders through walls.
func espWallShape(id uint64, dim int32, loc, bound mgl32.Vec3, col color.RGBA, item bool, attachID int64, maxDist float32) protocol.PrimitiveShape {
	text, scale, rise := espWallFrameFor(bound, item)
	sh := protocol.PrimitiveShape{
		NetworkID:         id,
		DimensionID:       protocol.Option(dim),
		Type:              protocol.Option(protocol.PrimitiveShapeText),
		Location:          protocol.Option(loc.Add(mgl32.Vec3{0, rise, 0})),
		Scale:             protocol.Option(scale),
		MaxRenderDistance: protocol.Option(maxDist),
		Colour:            protocol.Option(col),
		ExtraShapeData: &protocol.TextShape{
			Text:             text,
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
	return sh
}

func espShapeID(rt uint64) uint64 {
	return espNamespace | (rt & espIDMask)
}

func clampESPDim(v float32) float32 {
	if v < 0.2 {
		return 0.2
	}
	if v > 16.0 {
		return 16.0
	}
	return v
}

// espBucketDistance rounds distances to 1m (<15m), 2m (15-30m), or 5m (>30m) to avoid label packet churn.
func espBucketDistance(d float32) int {
	if d < 0 {
		d = 0
	}
	r := int(math.Round(float64(d)))
	switch {
	case r < 15:
		return r
	case r <= 30:
		return ((r + 1) / 2) * 2
	default:
		return ((r + 2) / 5) * 5
	}
}

// espEntityBounds returns exact protocol hitbox dimensions when available, or Bedrock defaults per mob type.
func espEntityBounds(e *Entity) mgl32.Vec3 {
	if e.IsItem() {
		return espBoundItem
	}
	if e.Width > 0 && e.Height > 0 {
		scale := e.Scale
		if scale <= 0 {
			scale = 1
		}
		w := clampESPDim(e.Width * scale)
		h := clampESPDim(e.Height * scale)
		return mgl32.Vec3{w, h, w}
	}
	if e.IsPlayer {
		return espBoundActor
	}
	switch strings.TrimPrefix(strings.ToLower(e.Type), "minecraft:") {
	case "zombie", "husk", "drowned", "zombie_villager", "zombie_villager_v2",
		"villager", "villager_v2", "pillager", "vindicator", "evocation_illager", "witch", "wandering_trader":
		return mgl32.Vec3{0.6, 1.95, 0.6}
	case "skeleton", "stray", "bogged":
		return mgl32.Vec3{0.6, 1.99, 0.6}
	case "spider":
		return mgl32.Vec3{1.4, 0.9, 1.4}
	case "cave_spider":
		return mgl32.Vec3{0.7, 0.5, 0.7}
	case "enderman":
		return mgl32.Vec3{0.6, 2.9, 0.6}
	case "creaking":
		return mgl32.Vec3{0.9, 2.7, 0.9}
	case "wither_skeleton":
		return mgl32.Vec3{0.7, 2.4, 0.7}
	case "ghast":
		return mgl32.Vec3{4.0, 4.0, 4.0}
	case "ender_dragon":
		return mgl32.Vec3{4.0, 4.0, 4.0}
	case "wither":
		return mgl32.Vec3{0.9, 3.5, 0.9}
	case "iron_golem":
		return mgl32.Vec3{1.4, 2.7, 1.4}
	case "warden":
		return mgl32.Vec3{0.9, 2.9, 0.9}
	case "ravager":
		return mgl32.Vec3{1.95, 2.2, 1.95}
	case "hoglin", "zoglin":
		return mgl32.Vec3{1.4, 1.4, 1.4}
	case "sniffer":
		return mgl32.Vec3{1.9, 1.75, 1.9}
	case "panda":
		return mgl32.Vec3{1.3, 1.25, 1.3}
	case "polar_bear":
		return mgl32.Vec3{1.4, 1.4, 1.4}
	case "cow", "mooshroom":
		return mgl32.Vec3{0.9, 1.4, 0.9}
	case "pig":
		return mgl32.Vec3{0.9, 0.9, 0.9}
	case "sheep", "goat":
		return mgl32.Vec3{0.9, 1.3, 0.9}
	case "chicken", "rabbit", "parrot":
		return mgl32.Vec3{0.4, 0.7, 0.4}
	case "wolf", "cat", "ocelot", "fox":
		return mgl32.Vec3{0.6, 0.85, 0.6}
	case "horse", "donkey", "mule", "llama", "trader_llama", "skeleton_horse", "zombie_horse", "camel":
		return mgl32.Vec3{1.4, 1.6, 1.4}
	case "silverfish", "endermite", "bat", "bee", "vex":
		return mgl32.Vec3{0.4, 0.4, 0.4}
	case "allay":
		return mgl32.Vec3{0.35, 0.6, 0.35}
	case "armadillo":
		return mgl32.Vec3{0.7, 0.65, 0.7}
	case "phantom":
		return mgl32.Vec3{0.9, 0.5, 0.9}
	case "squid", "glow_squid":
		return mgl32.Vec3{0.8, 0.8, 0.8}
	case "axolotl":
		return mgl32.Vec3{0.75, 0.42, 0.75}
	case "turtle":
		return mgl32.Vec3{1.2, 0.4, 1.2}
	case "frog":
		return mgl32.Vec3{0.5, 0.5, 0.5}
	case "dolphin":
		return mgl32.Vec3{0.9, 0.6, 0.9}
	case "cod", "salmon", "tropical_fish", "pufferfish":
		return mgl32.Vec3{0.5, 0.3, 0.5}
	case "slime", "magma_cube", "shulker":
		return mgl32.Vec3{1.0, 1.0, 1.0}
	case "creeper":
		return mgl32.Vec3{0.6, 1.7, 0.6}
	default:
		return espBoundActor
	}
}

func espBoxGeometry(e *Entity) (center, bound mgl32.Vec3) {
	bound = espEntityBounds(e)
	if e.IsItem() {
		return e.Pos.Add(mgl32.Vec3{0, bound.Y() / 2, 0}), bound
	}
	feet := e.Pos
	if e.IsPlayer {
		feet = feet.Sub(mgl32.Vec3{0, EyeHeight, 0})
	}
	return feet.Add(mgl32.Vec3{0, bound.Y() / 2, 0}), bound
}

func espEntityColor(e *Entity) color.RGBA {
	switch {
	case e.IsPlayer && IsFriend(e.Name):
		return espColorFriend
	case e.IsPlayer:
		return espColorPlayer
	case e.IsItem():
		return espColorItem
	case e.IsHostile():
		return espColorHostile
	default:
		return espColorPassive
	}
}
