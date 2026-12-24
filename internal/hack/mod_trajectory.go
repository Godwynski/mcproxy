package hack

import (
	"fmt"
	"image/color"
	"math"
	"strings"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	trajectoryNS         uint64  = uint64(0x544A) << 48
	trajectoryMarkID             = trajectoryNS | 0xFFFF
	trajectoryLabelID            = trajectoryNS | 0xFFFE
	trajectoryMaxTicks           = 300
	trajectoryMaxLines           = 48
	trajectoryRefresh            = 4 // inputs between two looks at a path whose aim did not change: mobs move
	trajectoryRenderDist float32 = 400
	trajectoryMarkSize   float32 = 0.6
	trajectorySneakDrop  float32 = 0.35 // a sneaking player throws from this much lower
	bowFullTicks                 = 20

	enchantRiptide int16 = 30
)

var (
	trajectoryColorPath   = color.RGBA{R: 255, G: 255, B: 255, A: 255}
	trajectoryColorBlock  = color.RGBA{R: 60, G: 235, B: 80, A: 255}
	trajectoryColorEntity = color.RGBA{R: 255, G: 60, B: 60, A: 255}
	trajectoryColorLava   = color.RGBA{R: 255, G: 140, B: 20, A: 255}
)

// projectile is how a thrown or shot item flies. Every tick it moves by its velocity; then the velocity is
// multiplied by drag and gravity is taken off. All measured on BDS 1.26.70 with cmd/probebench -only throws,
// except the crossbow, which has the speed vanilla documents.
type projectile struct {
	speed   float32
	drag    float32
	gravity float32
	drop    float32 // starts this much below the eyes
	lob     float32 // degrees above the crosshair it leaves when looking level
	water   float32 // drag in water and lava
	bow     bool    // a weapon: hidden when the player only wants throwables
}

var projectiles = map[string]projectile{
	"ender_pearl":       {speed: 1.5, drag: 1, gravity: 0.025, water: 1},
	"snowball":          {speed: 1.5, drag: 0.99, gravity: 0.03, drop: 0.1, water: 0.6},
	"egg":               {speed: 1.5, drag: 0.99, gravity: 0.03, water: 0.6},
	"blue_egg":          {speed: 1.5, drag: 0.99, gravity: 0.03, water: 0.6},
	"brown_egg":         {speed: 1.5, drag: 0.99, gravity: 0.03, water: 0.6},
	"splash_potion":     {speed: 0.5, drag: 0.99, gravity: 0.05, lob: 20, water: 0.6},
	"lingering_potion":  {speed: 0.5, drag: 0.99, gravity: 0.05, lob: 20, water: 0.6},
	"experience_bottle": {speed: 0.5, drag: 0.99, gravity: 0.05, lob: 20, water: 0.6},
	"wind_charge":       {speed: 2.27, drag: 1, drop: 0.1, water: 1},
	"trident":           {speed: 4, drag: 0.99, gravity: 0.1, drop: 0.1, water: 0.99, bow: true},
	"bow":               {speed: 3, drag: 0.99, gravity: 0.05, drop: 0.1, water: 0.6, bow: true},
	"crossbow":          {speed: 3.15, drag: 0.99, gravity: 0.05, drop: 0.1, water: 0.6, bow: true},
}

// bowPower is the share of full speed an arrow gets from a bow drawn for ticks.
func bowPower(ticks uint64) float32 {
	f := min(1, float32(ticks)/bowFullTicks)
	return (f*f + 2*f) / 3
}

// flight is a predicted path: one point per tick, the last one where it ends.
type flight struct {
	points []mgl32.Vec3
	normal mgl32.Vec3 // of the block face it hits, zero when it hits none
	block  bool
	entity *Entity
	inLava bool
}

// fly predicts the path of p thrown from eye. It ends at the first block or creature, or where the world is
// not loaded.
func (p projectile) fly(w *World, eye mgl32.Vec3, yaw, pitch float32, targets []*Entity) flight {
	if p.lob != 0 {
		pitch -= p.lob * float32(math.Cos(float64(mgl32.DegToRad(pitch))))
	}
	pos := eye.Sub(mgl32.Vec3{0, p.drop, 0})
	vel := LookVector(yaw, pitch).Mul(p.speed)
	out := flight{points: []mgl32.Vec3{pos}}
	for range trajectoryMaxTicks {
		dist := vel.Len()
		if dist < 1e-4 {
			break
		}
		dir := vel.Mul(1 / dist)
		at, normal, hit, loaded := blockOnRay(w, pos, dir, dist)
		if hit {
			dist, out.block, out.normal = at, true, normal
		}
		for _, e := range targets {
			lo, hi := e.box()
			if d, ok := triggerbotRayHit(pos, dir, lo, hi, dist); ok && d < dist {
				dist, out.entity, out.block = d, e, false
			}
		}
		pos = pos.Add(dir.Mul(dist))
		out.points = append(out.points, pos)
		class := classAt(w, pos)
		out.inLava = class == miner.Lava
		if out.block || out.entity != nil || !loaded {
			break
		}
		drag := p.drag
		if class == miner.Water || class == miner.Lava {
			drag = p.water
		}
		vel = vel.Mul(drag)
		vel[1] -= p.gravity
	}
	return out
}

func classAt(w *World, p mgl32.Vec3) miner.Class {
	c := posFromVec3(p)
	name, ok := w.Block(c.X, c.Y, c.Z)
	if !ok {
		return miner.Unknown
	}
	return miner.Classify(name)
}

// blockOnRay finds the first thing a projectile bounces off between from and from+dir*reach. loaded is false
// when the ray leaves the known world first.
func blockOnRay(w *World, from, dir mgl32.Vec3, reach float32) (at float32, normal mgl32.Vec3, hit, loaded bool) {
	loaded = true
	walkRay(from, dir, float64(reach), func(c miner.Pos) bool {
		name, states, ok := w.BlockState(c.X, c.Y, c.Z)
		if !ok {
			loaded = false
			return false
		}
		switch miner.Classify(name) {
		case miner.Air, miner.Passable, miner.Water, miner.Lava:
			return true
		}
		top := shapeOf(name, states).top
		if top <= 0 {
			return true
		}
		lo := mgl32.Vec3{float32(c.X), float32(c.Y), float32(c.Z)}
		hi := lo.Add(mgl32.Vec3{1, top, 1})
		d, ok := triggerbotRayHit(from, dir, lo, hi, reach)
		if !ok {
			return true
		}
		at, hit, normal = d, true, faceNormal(from.Add(dir.Mul(d)), dir, lo, hi)
		return false
	})
	return at, normal, hit, loaded
}

// faceNormal is the side of the box lo-hi that p, a point on it, was reached through.
func faceNormal(p, dir, lo, hi mgl32.Vec3) (n mgl32.Vec3) {
	best, axis := float32(math.MaxFloat32), 1
	for i := range 3 {
		side := lo[i]
		if dir[i] < 0 {
			side = hi[i]
		}
		if gap := mgl32.Abs(p[i] - side); dir[i] != 0 && gap < best {
			best, axis = gap, i
		}
	}
	n[axis] = 1
	if dir[axis] > 0 {
		n[axis] = -1
	}
	return n
}

// Trajectory draws where the throwable or bow in hand would fly and what it would hit.
type Trajectory struct {
	*Base
	weapons *BoolSetting
	label   *BoolSetting

	inputs uint64
	drawn  map[uint64]trajectoryShape
	last   trajectoryAim
	drawAt uint64 // input on which the bow in hand was drawn, 0 = it is not
}

// trajectoryAim is everything the path depends on besides the world.
type trajectoryAim struct {
	kind       projectile
	eye        mgl32.Vec3
	yaw, pitch float32
	dim        int32
}

// trajectoryShape is what a shape on the client looks like now.
type trajectoryShape struct {
	a, b mgl32.Vec3
	col  color.RGBA
	text string
}

func init() { Register(func() Module { return NewTrajectory() }) }

// NewTrajectory returns a disabled Trajectory module.
func NewTrajectory() *Trajectory {
	b := NewBase("trajectory", "Trajectory", CatRender,
		"Shows where the ender pearl, potion, snowball, egg, trident or bow in your hand would fly and land.")
	return &Trajectory{
		Base:    b,
		weapons: b.Bool("weapons", "Bows and tridents too", true),
		label:   b.Bool("label", "Show distance", true),
		drawn:   map[uint64]trajectoryShape{},
	}
}

func (m *Trajectory) OnEnable(Ctx, *World) error {
	m.last, m.drawAt = trajectoryAim{}, 0
	return nil
}

func (m *Trajectory) OnDisable(ctx Ctx, _ *World) error { return m.show(ctx, 0, nil) }

func (m *Trajectory) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	if _, ok := pk.(*packet.ChangeDimension); ok {
		clear(m.drawn) // the client drops them with the dimension
		m.last = trajectoryAim{}
	}
	return pk, false
}

func (m *Trajectory) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.InventoryTransaction:
		switch d := p.TransactionData.(type) {
		case *protocol.UseItemTransactionData:
			if d.ActionType == protocol.UseItemActionClickAir {
				m.startDraw()
			}
		case *protocol.ReleaseItemTransactionData:
			m.drawAt = 0
		}
	case *packet.MobEquipment:
		m.drawAt = 0
	case *packet.PlayerAuthInput:
		m.inputs++
		if use, ok := p.ItemInteractionData.Value(); ok && use.ActionType == protocol.UseItemActionClickAir || hasInput(p, packet.InputFlagStartUsingItem) {
			m.startDraw()
		}
		_ = m.aim(ctx, w, p)
	}
	return pk, false
}

func (m *Trajectory) startDraw() {
	if m.drawAt == 0 {
		m.drawAt = max(m.inputs, 1)
	}
}

// inHand returns how the held item flies when it is let go now.
func (m *Trajectory) inHand(w *World) (projectile, bool) {
	it := w.HeldItem()
	name := strings.TrimPrefix(w.ItemName(it), "minecraft:")
	p, ok := projectiles[name]
	if !ok || p.bow && !m.weapons.Value || itemEnchants(it)[enchantRiptide] > 0 { // riptide throws the player
		return projectile{}, false
	}
	if name == "bow" && m.drawAt != 0 { // not drawn yet: show the full shot
		p.speed *= bowPower(max(m.inputs-m.drawAt, 2)) // the shortest draw that shoots
	}
	return p, true
}

func (m *Trajectory) aim(ctx Ctx, w *World, in *packet.PlayerAuthInput) error {
	p, ok := m.inHand(w)
	if !ok || w.Self.Dead || w.Container != nil {
		m.last = trajectoryAim{}
		return m.show(ctx, w.Self.Dimension, nil)
	}
	eye := in.Position
	if hasInput(in, packet.InputFlagSneaking) {
		eye[1] -= trajectorySneakDrop
	}
	now := trajectoryAim{kind: p, eye: eye, yaw: in.Yaw, pitch: in.Pitch, dim: w.Self.Dimension}
	if now == m.last && m.inputs%trajectoryRefresh != 0 {
		return nil
	}
	m.last = now
	targets := w.Nearby(128, func(e *Entity) bool { return e.IsLiving() })
	return m.show(ctx, now.dim, m.shapes(w, p.fly(w, eye, in.Yaw, in.Pitch, targets), eye))
}

// shapes turns a path into lines, a marker on what it hits and the distance to it.
func (m *Trajectory) shapes(w *World, f flight, eye mgl32.Vec3) map[uint64]trajectoryShape {
	out := map[uint64]trajectoryShape{}
	n := len(f.points) - 1
	if n < 1 {
		return out
	}
	step := (n + trajectoryMaxLines - 1) / trajectoryMaxLines
	for i, id := 0, trajectoryNS; i < n; i, id = i+step, id+1 {
		out[id] = trajectoryShape{a: f.points[i], b: f.points[min(i+step, n)], col: trajectoryColorPath}
	}
	end := f.points[n]
	text := fmt.Sprintf("%.0f m", end.Sub(eye).Len())
	mark := trajectoryShape{a: end, col: trajectoryColorBlock}
	switch {
	case f.entity != nil:
		lo, hi := f.entity.box()
		mark = trajectoryShape{a: lo.Add(hi).Mul(0.5), b: hi.Sub(lo), col: trajectoryColorEntity}
		text = plainName(f.entity.Label()) + ", " + text
	case f.block:
		mark.b = mgl32.Vec3{trajectoryMarkSize, trajectoryMarkSize, trajectoryMarkSize}
		for i := range 3 {
			if f.normal[i] != 0 {
				mark.b[i] = 0.02
			}
		}
		mark.a = end.Add(f.normal.Mul(0.02))
	default:
		return out // still in the air where the known world ends
	}
	if f.inLava {
		mark.col, text = trajectoryColorLava, "lava, "+text
	}
	out[trajectoryMarkID] = mark
	if m.label.Value {
		out[trajectoryLabelID] = trajectoryShape{a: end.Add(mgl32.Vec3{0, 0.6, 0}), col: mark.col, text: text}
	}
	return out
}

// show makes the client show exactly want, sending only what changed.
func (m *Trajectory) show(ctx Ctx, dim int32, want map[uint64]trajectoryShape) error {
	var delta []protocol.PrimitiveShape
	for id := range m.drawn {
		if _, keep := want[id]; !keep {
			delta = append(delta, removeShape(id))
			delete(m.drawn, id)
		}
	}
	for id, s := range want {
		if old, ok := m.drawn[id]; ok && old == s {
			continue
		}
		m.drawn[id] = s
		switch id {
		case trajectoryMarkID:
			delta = append(delta, makeBuilderBoundsBoxShape(id, dim, s.a, s.b, s.col, trajectoryRenderDist))
		case trajectoryLabelID:
			delta = append(delta, makeBuilderLabelShape(id, dim, s.a, s.text, s.col, trajectoryRenderDist))
		default:
			delta = append(delta, protocol.PrimitiveShape{
				NetworkID:         id,
				DimensionID:       protocol.Option(dim),
				Type:              protocol.Option(protocol.PrimitiveShapeLine),
				Location:          protocol.Option(s.a),
				Scale:             protocol.Option(float32(1)),
				MaxRenderDistance: protocol.Option(trajectoryRenderDist),
				Colour:            protocol.Option(s.col),
				ExtraShapeData:    &protocol.LineShape{LineEndLocation: s.b},
			})
		}
	}
	return sendShapesBatched(ctx, delta)
}
