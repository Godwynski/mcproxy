package hack

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// TriggerBot automatically attacks the living entity under the player's crosshair.
type TriggerBot struct {
	*Base
	rng *FloatSetting
	cps *IntSetting
	who targetFilter

	acc  int
	dead map[uint64]bool
}

func init() { Register(func() Module { return NewTriggerBot() }) }

// NewTriggerBot returns a disabled TriggerBot module.
func NewTriggerBot() *TriggerBot {
	b := NewBase("triggerbot", "TriggerBot", CatCombat, "Attacks the living entity under your crosshair.")
	who := b.richTargetSettings(targetOpts{
		players: true, hostile: true, passive: true,
		rangeDef: 3.5, rangeMin: 1, rangeMax: 6, rangeStep: 0.1,
		ignoreFriends: true,
	})
	return &TriggerBot{
		Base: b,
		rng:  who.rng,
		cps:  b.Int("cps", "CPS", 8, 1, 20),
		who:  who,
	}
}

func (m *TriggerBot) OnDisable(Ctx, *World) error {
	m.acc = 0
	m.dead = nil
	return nil
}

func (m *TriggerBot) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.UpdateAttributes:
		for _, a := range p.Attributes {
			if a.Name == "minecraft:health" {
				if a.Value <= 0 {
					if m.dead == nil {
						m.dead = map[uint64]bool{}
					}
					m.dead[p.EntityRuntimeID] = true
				} else {
					delete(m.dead, p.EntityRuntimeID)
				}
			}
		}
	case *packet.AddActor:
		delete(m.dead, p.EntityRuntimeID)
	case *packet.AddPlayer:
		delete(m.dead, p.EntityRuntimeID)
	case *packet.ChangeDimension:
		m.dead = nil
	}
	return pk, false
}

func (m *TriggerBot) OnTick(ctx Ctx, w *World) error {
	pruneDead(m.dead, w)
	if w.Self.Dead || w.Self.Tick == 0 {
		return nil
	}
	m.acc += m.cps.Value
	if m.acc < 20 {
		return nil
	}

	target := m.triggerbotPick(w)
	if target == nil {
		m.acc = 20
		return nil
	}
	m.acc -= 20
	return attackEntity(ctx, w, target, true)
}

func (m *TriggerBot) triggerbotPick(w *World) *Entity {
	orig := w.Self.Pos
	dir := LookVector(w.Self.Yaw, w.Self.Pitch)
	maxDist := float32(m.rng.Value)
	bl := parseTargetBlacklist(m.who.blacklist.Value)

	var hits []*Entity
	var best *Entity
	bestDist := maxDist + 1
	for _, e := range w.Entities {
		if e.RuntimeID == w.Self.RuntimeID || !e.IsLiving() || e.Health < 0 || m.dead[e.RuntimeID] {
			continue
		}
		if !m.who.match(e) || !m.who.allowWorld(w, e, bl) {
			continue
		}
		bmin, bmax := triggerbotEntityBox(e)
		if dist, hit := triggerbotRayHit(orig, dir, bmin, bmax, maxDist); hit {
			hits = append(hits, e)
			if dist < bestDist {
				best = e
				bestDist = dist
			}
		}
	}
	if len(hits) <= 1 || m.who.priority.Value == targetPrioClosest {
		return best
	}
	m.who.sortTargets(w, hits)
	return hits[0]
}

func triggerbotEntityBox(e *Entity) (bmin, bmax mgl32.Vec3) {
	feet := e.Pos
	if e.IsPlayer {
		feet = feet.Sub(mgl32.Vec3{0, EyeHeight, 0})
	}
	bmin = mgl32.Vec3{feet.X() - 0.3, feet.Y(), feet.Z() - 0.3}
	bmax = mgl32.Vec3{feet.X() + 0.3, feet.Y() + 1.8, feet.Z() + 0.3}
	return bmin, bmax
}

func triggerbotRayHit(orig, dir, bmin, bmax mgl32.Vec3, maxDist float32) (float32, bool) {
	tMin := float32(0)
	tMax := maxDist
	for i := range 3 {
		if math.Abs(float64(dir[i])) < 1e-8 {
			if orig[i] < bmin[i] || orig[i] > bmax[i] {
				return 0, false
			}
			continue
		}
		invD := 1.0 / dir[i]
		t1 := (bmin[i] - orig[i]) * invD
		t2 := (bmax[i] - orig[i]) * invD
		if t1 > t2 {
			t1, t2 = t2, t1
		}
		if t1 > tMin {
			tMin = t1
		}
		if t2 < tMax {
			tMax = t2
		}
		if tMin > tMax {
			return 0, false
		}
	}
	return tMin, true
}
