package hack

import "github.com/go-gl/mathgl/mgl32"

// The ender dragon is far bigger than the default 0.6x1.8 box DistanceToBox assumes.
// shortcut: one static box around its position, not per-part hitboxes; tune these if live hits miss.
const (
	dragonHalfWidth = 4
	dragonHeight    = 4
)

// DragonAura is KillAura that only ever attacks the ender dragon.
type DragonAura struct {
	*KillAura // reused for dead-dragon tracking (OnServerPacket) and OnDisable

	reach *FloatSetting
	cps   *IntSetting
	swing *BoolSetting
}

func init() { Register(func() Module { return NewDragonAura() }) }

// NewDragonAura returns a disabled DragonAura module.
func NewDragonAura() *DragonAura {
	b := NewBase("dragonaura", "DragonAura", CatCombat, "KillAura for the ender dragon only.")
	return &DragonAura{
		KillAura: &KillAura{Base: b},
		reach:    b.Float("range", "Range", 5, 1, 7, 0.1),
		cps:      b.Int("cps", "CPS", 10, 1, 20),
		swing:    b.Bool("swing", "Swing", true),
	}
}

func dragonDistance(w *World, e *Entity) float32 {
	eye, p := w.Self.Pos, e.Pos
	return eye.Sub(mgl32.Vec3{
		clamp32(eye.X(), p.X()-dragonHalfWidth, p.X()+dragonHalfWidth),
		clamp32(eye.Y(), p.Y(), p.Y()+dragonHeight),
		clamp32(eye.Z(), p.Z()-dragonHalfWidth, p.Z()+dragonHalfWidth),
	}).Len()
}

func (m *DragonAura) OnTick(ctx Ctx, w *World) error {
	pruneDead(m.dead, w)
	if w.Self.Dead || w.Self.Tick == 0 {
		return nil
	}
	m.acc += m.cps.Value
	if m.acc < 20 {
		return nil
	}
	for _, e := range w.Entities {
		if e.Type != "minecraft:ender_dragon" || e.Health < 0 || m.dead[e.RuntimeID] ||
			dragonDistance(w, e) > float32(m.reach.Value) {
			continue
		}
		m.acc -= 20
		return attackEntity(ctx, w, e, m.swing.Value)
	}
	m.acc = 20
	return nil
}
