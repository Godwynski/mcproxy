package hack

import (
	"math"
	"strings"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func builderFloor(vec mgl32.Vec3) mcstructure.Pos {
	return mcstructure.Pos{X: int32(math.Floor(float64(vec[0]))), Y: int32(math.Floor(float64(vec[1]))), Z: int32(math.Floor(float64(vec[2])))}
}

func builderWater(name string) bool {
	switch strings.TrimPrefix(name, "minecraft:") {
	case "water", "flowing_water", "bubble_column":
		return true
	}
	return false
}

func builderHazard(name string) bool {
	switch strings.TrimPrefix(name, "minecraft:") {
	case "lava", "flowing_lava", "fire", "soul_fire", "campfire", "soul_campfire",
		"magma", "magma_block", "cactus", "powder_snow", "water", "flowing_water", "bubble_column":
		return true
	}
	return false
}

func builderSevereHazard(name string) bool {
	return builderHazard(name) && !builderWater(name)
}

func (m *AutoBuilder) builderDanger(w *World, eye mgl32.Vec3) string {
	switch {
	case w.Self.Dead:
		return "Player is dead"
	case !builderSurvival(w):
		return "Survival mode is required"
	case w.Self.Dimension != m.originDim:
		return "Switch to the job’s dimension"
	case w.Self.Health < float32(m.minHealth.Value):
		return "Health is below the minimum"
	case w.Self.Dimension == packet.DimensionOverworld && !m.allowNight.Value && w.DayTime >= 13000 && w.DayTime < 23000:
		return "Waiting for daylight"
	case !w.Self.OnGround && m.job != nil && m.job.Config.automatic():
		return "Waiting for stable footing"
	}
	// A player flying past (elytra, jumping) steers themselves: mobs and the cells around their feet
	// matter to a builder that stands and walks, not to one that only places while they fly.
	if !w.Self.OnGround {
		if w.Self.Hunger < float32(m.minHunger.Value) {
			return "Hunger is below the minimum"
		}
		return ""
	}
	if entity := m.nearbyThreat(w, eye); entity != nil {
		if strings.TrimPrefix(entity.Type, "minecraft:") == "creeper" {
			return "Creeper nearby"
		}
		return "Hostile mob nearby"
	}
	feet := builderFloor(eye.Sub(mgl32.Vec3{0, EyeHeight, 0}))
	for y := feet.Y - 1; y <= feet.Y+1; y++ {
		known, _, name := m.blockInfoAt(w, mcstructure.Pos{X: feet.X, Y: y, Z: feet.Z})
		if !known {
			return "Waiting for the player’s chunk to load"
		}
		if builderSevereHazard(name) || (builderWater(name) && (y > feet.Y || (m.job != nil && m.job.Config.automatic() && !m.job.Config.AllowWater))) {
			return "Unsafe block under or around the player"
		}
		if y > feet.Y && !mcstructure.IsReplaceableBlock(name) && !mcstructure.IsNonSolidBlock(name) {
			return "Player head space is obstructed"
		}
	}
	if w.Self.Hunger < float32(m.minHunger.Value) {
		return "Hunger is below the minimum"
	}
	return ""
}

func (m *AutoBuilder) nearbyThreat(w *World, eye mgl32.Vec3) *Entity {
	var nearest *Entity
	best := float32(36)
	avoid := m.avoidMobs.Value || (m.job != nil && m.job.Config.Defend)
	for _, entity := range w.Entities {
		if entity == nil || !entity.IsHostile() || (!avoid && strings.TrimPrefix(entity.Type, "minecraft:") != "creeper") {
			continue
		}
		dist := entity.Pos.Sub(eye).LenSqr()
		if dist < best || dist == best && (nearest == nil || entity.RuntimeID < nearest.RuntimeID) {
			nearest, best = entity, dist
		}
	}
	return nearest
}

func (m *AutoBuilder) defendAgainstHostile(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if ctx == nil || m.job == nil || !m.job.Config.automatic() || !m.job.Config.Defend ||
		m.tick < m.defendAfter || w.Container != nil || m.pendingInv != nil ||
		w.Self.SlotBorrowed() || w.Self.Breaking() || m.movementOwned(w) {
		return false
	}
	target := m.nearbyThreat(w, p.Position)
	if target == nil || target.RuntimeID == 0 || target.IsPlayer || strings.TrimPrefix(target.Type, "minecraft:") == "creeper" ||
		target.Pos.Add(mgl32.Vec3{0, 0.9, 0}).Sub(p.Position).LenSqr() > 2.75*2.75 {
		return false
	}
	cell := builderFloor(target.Pos.Add(mgl32.Vec3{0, 0.9, 0}))
	visible := false
	for face, normal := range builderFaceNormal {
		nearFace := normal.Mul(0.45).Add(mgl32.Vec3{0.5, 0.5, 0.5})
		if m.canClick(w, p.Position, mcstructure.PlacementPlan{Support: cell, Face: int32(face), Clicked: nearFace}, 3) {
			visible = true
			break
		}
	}
	if !visible {
		return false
	}
	best, rank := -1, 0
	for i, stack := range w.Inventory[:min(9, len(w.Inventory))] {
		strength := toolRank(w.ItemName(stack), "sword")
		left, _, known := itemDurabilityLeft(w, stack)
		if strength > rank && known && left > m.job.Config.MinTool {
			best, rank = i, strength
		}
	}
	if best < 0 {
		return false
	}
	m.borrowBuilderSlot(ctx, w, best)
	if attackEntity(ctx, w, target, true) != nil {
		m.releaseBorrowedSlot(ctx, w)
		return false
	}
	m.defendAfter = m.tick + 12
	m.activity = "Defending against a nearby hostile"
	return true
}

func (m *AutoBuilder) tickBuilderFood(ctx Ctx, w *World) {
	if ctx == nil || m.eater == nil || !m.job.Config.AutoEat || m.job.Config.Mode == "manual" ||
		w.Container != nil || m.pendingInv != nil || m.excavation.active || m.movementOwned(w) {
		return
	}
	if m.mgr != nil {
		if other := m.mgr.byID["autoeat"]; other != nil && other.Enabled() && m.eater.state == autoeatIdle {
			return
		}
	}
	if reason := m.builderDanger(w, w.Self.Pos); reason != "" && reason != "Hunger is below the minimum" {
		if m.eater.state == autoeatEating {
			_ = m.eater.OnDisable(ctx, w)
		}
		return
	}
	if m.eater.state == autoeatEating || w.Self.Hunger <= float32(m.eater.threshold.Value) {
		m.stopNavigation()
		_ = m.eater.OnTick(ctx, w)
		if m.eater.state == autoeatEating {
			m.activity = "Eating from the hotbar"
		}
	}
}

func (m *AutoBuilder) placementSpace(w *World, feet mgl32.Vec3, b mcstructure.PlacedBlock) bool {
	if !b.NonSolid && builderCellOccupied(w, feet, b.Pos) {
		return false
	}
	if !b.NonSolid && m.job != nil && m.job.Config.automatic() && m.blocksExit(w, feet, b.Pos) {
		return false
	}
	if companion, ok := mcstructure.Companion(b); ok {
		if m.job != nil {
			local := m.localAt(companion)
			if !builderContainsLocal(local, m.blueprint.Size) || !m.selectedLocal(local) || m.skipCells[companion] {
				return false
			}
		}
		loaded, _, name := m.blockInfoAt(w, companion)
		if !loaded || builderHazard(name) || name == "" || !mcstructure.IsReplaceableBlock(name) ||
			builderCellOccupied(w, feet, companion) {
			return false
		}
		if companion.Y == b.Pos.Y {
			companion.Y--
			if support, name := m.supportAt(w, companion); !support || builderHazard(name) {
				return false
			}
		}
	}
	_, _, name := m.blockInfoAt(w, b.Pos)
	if b.Name == "minecraft:water" && !m.containedWater(w, b.Pos) {
		return false
	}
	return !builderHazard(name)
}

func (m *AutoBuilder) blocksExit(w *World, feet mgl32.Vec3, proposed mcstructure.Pos) bool {
	at := builderFloor(feet)
	if abs32(at.X-proposed.X)+abs32(at.Z-proposed.Z) != 1 || proposed.Y < at.Y || proposed.Y > at.Y+1 {
		return false
	}
	grid := builderWalkGrid{builder: m, world: w}
	cell := miner.Pos{X: proposed.X, Y: at.Y, Z: proposed.Z}
	if !grid.standing(cell) {
		return false
	}
	for _, step := range [...]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}} {
		next := miner.Pos{X: at.X + step.X, Y: at.Y, Z: at.Z + step.Z}
		if next != cell && grid.standing(next) {
			return false
		}
	}
	return true
}

func (m *AutoBuilder) containedWater(w *World, cell mcstructure.Pos) bool {
	grid := builderWalkGrid{builder: m, world: w}
	for _, offset := range [...]miner.Pos{{Y: -1}, {X: -1}, {X: 1}, {Z: -1}, {Z: 1}} {
		p := miner.Pos{X: cell.X + offset.X, Y: cell.Y + offset.Y, Z: cell.Z + offset.Z}
		if grid.Class(p) != miner.Unbreakable {
			loaded, _, name := m.blockInfoAt(w, mcstructure.Pos(p))
			if !loaded || name != "minecraft:water" || offset.Y == -1 {
				return false
			}
		}
	}
	return true
}

func builderCellOccupied(w *World, feet mgl32.Vec3, pos mcstructure.Pos) bool {
	if playerIntersectsBlock(feet, pos) {
		return true
	}
	for _, entity := range w.Entities {
		if entity != nil && entity.IsLiving() && playerIntersectsBlock(entity.Pos, pos) {
			return true
		}
	}
	return false
}

var builderFaceNormal = [...]mgl32.Vec3{{0, -1, 0}, {0, 1, 0}, {0, 0, -1}, {0, 0, 1}, {-1, 0, 0}, {1, 0, 0}}

// canClick follows the actual hit point. Unknown or occupied voxels before the support block
// obscure the face, even when the block itself would be within nominal reach.
func (m *AutoBuilder) canClick(w *World, eye mgl32.Vec3, plan mcstructure.PlacementPlan, reach float64) bool {
	n := builderFaceNormal[plan.Face]
	hit := mgl32.Vec3{float32(plan.Support.X) + plan.Clicked[0], float32(plan.Support.Y) + plan.Clicked[1], float32(plan.Support.Z) + plan.Clicked[2]}
	delta := hit.Sub(eye)
	if float64(delta.LenSqr()) > reach*reach || delta.Dot(n) >= 0 {
		return false
	}
	hit = hit.Sub(n.Mul(0.0005))
	delta = hit.Sub(eye)
	cell := builderFloor(eye)
	coords := [3]*int32{&cell.X, &cell.Y, &cell.Z}
	var velocity [3]int32
	var next, stride [3]float64
	for i := range coords {
		dir := float64(delta[i])
		switch {
		case dir > 0:
			velocity[i], next[i], stride[i] = 1, (float64(*coords[i]+1)-float64(eye[i]))/dir, 1/dir
		case dir < 0:
			velocity[i], next[i], stride[i] = -1, (float64(*coords[i])-float64(eye[i]))/dir, -1/dir
		default:
			next[i] = math.Inf(1)
		}
	}
	for i := 0; i < 32; i++ {
		if cell == plan.Support {
			return true
		}
		loaded, rid, name := m.blockInfoAt(w, cell)
		if !loaded || builderSevereHazard(name) || (!replaceableBlockHashes[rid] && !mcstructure.IsReplaceableBlock(name) && !mcstructure.IsNonSolidBlock(name)) {
			return false
		}
		t := min(next[0], next[1], next[2])
		if t > 1 {
			return false
		}
		for axis := range coords {
			if next[axis] == t {
				*coords[axis] += velocity[axis]
				next[axis] += stride[axis]
			}
		}
	}
	return false
}
