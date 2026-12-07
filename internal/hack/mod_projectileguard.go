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

// ProjectileGuard swats melee-hittable projectiles under the crosshair.
type ProjectileGuard struct {
	*Base
	lastAttack uint64
}

func init() { Register(func() Module { return NewProjectileGuard() }) }

func NewProjectileGuard() *ProjectileGuard {
	return &ProjectileGuard{Base: NewBase("projectileguard", "Projectile Guard", CatCombat,
		"Swats ghast fireballs and shulker bullets under your crosshair within melee reach.")}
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
		if entity.RuntimeID == w.Self.RuntimeID || w.Distance(entity) > projectileGuardReach {
			continue
		}
		margin := mgl32.Vec3{radius, radius, radius}
		dist, hit := triggerbotRayHit(eye, direction, entity.Pos.Sub(margin), entity.Pos.Add(margin), bestDist)
		if !hit || (target != nil && dist == bestDist && entity.RuntimeID >= target.RuntimeID) ||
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
