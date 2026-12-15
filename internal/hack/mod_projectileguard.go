package hack

import (
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	projectileGuardReach         = 3.0
	projectileGuardCooldownTicks = 4
)

// ProjectileGuard swats melee-hittable projectiles (ghast fireballs and shulker bullets).
type ProjectileGuard struct {
	*Base
	silent360  *BoolSetting
	lastAttack uint64
}

func init() { Register(func() Module { return NewProjectileGuard() }) }

func NewProjectileGuard() *ProjectileGuard {
	b := NewBase("projectileguard", "Projectile Guard", CatCombat,
		"Swats ghast fireballs and shulker bullets within melee reach (360° or crosshair-only).")
	return &ProjectileGuard{
		Base:      b,
		silent360: b.Bool("silent_360", "360° Auto Swat", true),
	}
}

func (m *ProjectileGuard) OnDisable(Ctx, *World) error {
	m.lastAttack = 0
	return nil
}

func (m *ProjectileGuard) OnTick(ctx Ctx, w *World) error {
	tick := w.Self.Tick
	if tick == 0 || w.Self.Dead || w.Self.GameMode == packet.GameTypeSpectator ||
		(m.lastAttack != 0 && tick >= m.lastAttack && tick-m.lastAttack < projectileGuardCooldownTicks) {
		return nil
	}

	eye := w.Self.Pos
	direction := LookVector(w.Self.Yaw, w.Self.Pitch)
	anyAngle := m.silent360 == nil || m.silent360.Value
	bestDist := float32(projectileGuardReach)
	var target *Entity
	for _, entity := range w.Entities {
		var radius float32
		switch strings.TrimPrefix(entity.Type, "minecraft:") {
		case "fireball":
			radius = 0.45
		case "shulker_bullet":
			radius = 0.2
		default:
			continue
		}
		if entity.RuntimeID == w.Self.RuntimeID {
			continue
		}
		eDist := w.Distance(entity)
		if eDist > projectileGuardReach {
			continue
		}
		dist := eDist
		if !anyAngle {
			margin := mgl32.Vec3{radius, radius, radius}
			var hit bool
			dist, hit = triggerbotRayHit(eye, direction, entity.Pos.Sub(margin), entity.Pos.Add(margin), bestDist)
			if !hit {
				continue
			}
		} else if dist > bestDist {
			continue
		}
		if (target != nil && dist == bestDist && entity.RuntimeID >= target.RuntimeID) ||
			!minerSees(w, eye, entity.Pos) {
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
