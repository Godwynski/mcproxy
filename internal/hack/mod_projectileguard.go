package hack

import (
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	projectileGuardReach         = 3.0
	projectileGuardCooldownTicks = 4
	projectileGuardMaxLead       = 2.0  // never reach more than this many blocks past melee reach
	projectileGuardAimRange      = 12.0 // start facing the ghast once its fireball is this close
	projectileGuardGhastCenter   = 2.0  // ghast body center above its position
)

// ProjectileGuard ("Fireball Swat") punches back the only projectiles a hit can deflect: ghast
// fireballs and shulker bullets. Blocking everything else (arrows, tridents, melee) is AutoShield.
type ProjectileGuard struct {
	*Base
	silent360  *BoolSetting
	aimBack    *BoolSetting
	lagLead    *IntSetting
	vt         velTracker
	lastAttack uint64
}

func init() { Register(func() Module { return NewProjectileGuard() }) }

func NewProjectileGuard() *ProjectileGuard {
	b := NewBase("projectileguard", "Fireball Swat", CatCombat,
		"Punches ghast fireballs and shulker bullets away within melee reach (360° or crosshair-only). Arrows and melee: use AutoShield.")
	return &ProjectileGuard{
		Base:      b,
		silent360: b.Bool("silent_360", "360° Auto Swat", true),
		aimBack:   b.Bool("aim_back", "Aim Swats Back at the Ghast (360° only)", true),
		lagLead:   b.Int("lag_lead", "Lag Lead Ticks", 2, 0, 6),
	}
}

func (m *ProjectileGuard) OnDisable(Ctx, *World) error {
	m.lastAttack = 0
	m.vt.reset()
	return nil
}

func (m *ProjectileGuard) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	m.vt.observe(w, pk)
	return pk, false
}

// closing is how fast (blocks/tick) the entity is approaching point at; <= 0 when moving away.
func (m *ProjectileGuard) closing(e *Entity, at mgl32.Vec3) float32 {
	to := at.Sub(e.Pos)
	if to.LenSqr() < 1e-6 {
		return 0
	}
	return m.vt.vel[e.RuntimeID].Dot(to.Normalize())
}

// reach is melee reach plus the ground an approaching projectile covers during the lag lead: what
// we see is already stale, and the server checks the hit against where it is when the hit arrives.
func (m *ProjectileGuard) reach(e *Entity, eye mgl32.Vec3) float32 {
	lead := float32(0)
	if m.lagLead != nil {
		lead = min(m.closing(e, eye)*float32(m.lagLead.Value), projectileGuardMaxLead)
	}
	return projectileGuardReach + max(lead, 0)
}

func projectileGuardRadius(e *Entity) float32 {
	switch strings.TrimPrefix(e.Type, "minecraft:") {
	case "fireball":
		return 0.45
	case "shulker_bullet":
		return 0.2
	}
	return 0
}

func (m *ProjectileGuard) OnTick(ctx Ctx, w *World) error {
	m.vt.prune(w)
	tick := w.Self.Tick
	if tick == 0 || w.Self.Dead || w.Self.GameMode == packet.GameTypeSpectator ||
		(m.lastAttack != 0 && tick >= m.lastAttack && tick-m.lastAttack < projectileGuardCooldownTicks) {
		return nil
	}

	eye := w.Self.Pos
	direction := LookVector(w.Self.Yaw, w.Self.Pitch)
	anyAngle := m.silent360 == nil || m.silent360.Value
	var target *Entity
	var bestDist float32
	for _, entity := range w.Entities {
		radius := projectileGuardRadius(entity)
		if radius == 0 || entity.RuntimeID == w.Self.RuntimeID {
			continue
		}
		reach := m.reach(entity, eye)
		dist := w.Distance(entity)
		if dist > reach {
			continue
		}
		if !anyAngle {
			margin := mgl32.Vec3{radius, radius, radius}
			var hit bool
			dist, hit = triggerbotRayHit(eye, direction, entity.Pos.Sub(margin), entity.Pos.Add(margin), reach)
			if !hit {
				continue
			}
		}
		if target != nil && (dist > bestDist || (dist == bestDist && entity.RuntimeID >= target.RuntimeID)) {
			continue
		}
		if !minerSees(w, eye, entity.Pos) {
			continue
		}
		target, bestDist = entity, dist
	}
	if target == nil {
		return nil
	}
	m.lastAttack = tick
	return attackEntity(ctx, w, target, true)
}

// shooter guesses which ghast fired fb: the one lying most nearly back along its flight path.
func (m *ProjectileGuard) shooter(w *World, fb *Entity) *Entity {
	back := m.vt.vel[fb.RuntimeID].Mul(-1)
	if back.LenSqr() < 1e-6 {
		return nil
	}
	back = back.Normalize()
	var best *Entity
	bestCos := float32(0.8) // within ~37° of the path back
	for _, e := range w.Entities {
		if strings.TrimPrefix(e.Type, "minecraft:") != "ghast" {
			continue
		}
		to := e.Pos.Add(mgl32.Vec3{0, projectileGuardGhastCenter, 0}).Sub(fb.Pos)
		if to.LenSqr() < 1e-6 {
			continue
		}
		if c := to.Normalize().Dot(back); c > bestCos {
			best, bestCos = e, c
		}
	}
	return best
}

// OnClientPacket faces the server-side rotation at the ghast while its fireball closes in, so the
// swat (which flies where you face) goes back at it. Your camera does not move.
func (m *ProjectileGuard) OnClientPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok || w == nil || m.aimBack == nil || !m.aimBack.Value || (m.silent360 != nil && !m.silent360.Value) ||
		w.Self.Dead || w.Self.GameMode == packet.GameTypeSpectator {
		return pk, false
	}
	var ghast *Entity
	bestDist := float32(projectileGuardAimRange)
	for _, e := range w.Entities {
		if strings.TrimPrefix(e.Type, "minecraft:") != "fireball" || m.closing(e, p.Position) <= 0 {
			continue
		}
		d := p.Position.Sub(e.Pos).Len()
		if d > bestDist {
			continue
		}
		if g := m.shooter(w, e); g != nil {
			ghast, bestDist = g, d
		}
	}
	if ghast == nil {
		return pk, false
	}
	yaw, pitch := lookAngles(p.Position, ghast.Pos.Add(mgl32.Vec3{0, projectileGuardGhastCenter, 0}))
	p.Yaw, p.Pitch, p.HeadYaw = yaw, pitch, yaw
	return p, false
}
