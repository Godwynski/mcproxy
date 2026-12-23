package hack

import (
	"math"

	"mcproxy/internal/mcstructure"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// Which block is placed next.

func (m *AutoBuilder) activeLayerRange() (minY, maxY int32) {
	if m.blueprint == nil || len(m.blueprint.Layers) == 0 {
		return 0, -1
	}
	last := int32(len(m.blueprint.Layers) - 1)
	switch m.layerMode.Value {
	case "single":
		y := min(max(0, m.activeLayer), last)
		return y, y
	case "all":
		return 0, last
	default: // "auto"
		y := min(max(0, m.activeLayer), last)
		hi := min(last, y+builderAutoLayerFallback)
		return y, hi
	}
}

func (m *AutoBuilder) pickNextCandidate(w *World, eye mgl32.Vec3, tick uint64) (builderCandidate, bool) {
	if m.blueprint == nil {
		return builderCandidate{}, false
	}
	reach := math.Min(m.reach.Value, builderMaxReach)
	serverEye, drifted := m.serverEye(eye, tick)
	minY, maxY := m.activeLayerRange()
	feet := eye.Sub(mgl32.Vec3{0, EyeHeight, 0})

	supportFn := func(p mcstructure.Pos) (bool, string) {
		return m.supportAt(w, p)
	}

	var best builderCandidate
	found := false
	algorithm := "bottom_up"
	if m.job != nil {
		algorithm = m.job.Config.Algorithm
	}
	point := builderFloor(eye)
	radius := int32(math.Ceil(reach))
	loX, hiX := max(point.X-radius, m.blueprint.BoundsMin.X), min(point.X+radius, m.blueprint.BoundsMax.X)
	loZ, hiZ := max(point.Z-radius, m.blueprint.BoundsMin.Z), min(point.Z+radius, m.blueprint.BoundsMax.Z)
	if m.job != nil && m.layerMode.Value != "single" && algorithm != "bottom_up" {
		minY, maxY = 0, int32(len(m.blueprint.Layers)-1)
	}
	minY, maxY = max(minY, point.Y-radius-m.origin.Y), min(maxY, point.Y+radius-m.origin.Y)
	if m.insideCap > 0 {
		maxY = min(maxY, m.insideCap-1)
	}
	if at := m.drain.spring; m.springOpen(w) { // nothing else goes on before that one
		loX, hiX, loZ, hiZ, minY, maxY = at.X, at.X, at.Z, at.Z, at.Y-m.origin.Y, at.Y-m.origin.Y
	}

	for y := minY; y <= maxY; y++ {
		for x := loX; x <= hiX; x++ {
			for z := loZ; z <= hiZ; z++ {
				i, ok := m.blueprint.ByPos[mcstructure.Pos{X: x, Y: m.origin.Y + y, Z: z}]
				if !ok {
					continue
				}
				b := m.now(w, m.blueprint.Blocks[i])
				if !m.scoped(b) || m.skipCells[b.Pos] || !m.matchesFilter(w, b) {
					continue
				}
				if m.places.busy(b.Pos) {
					continue
				}
				if m.attempts[b.Pos] >= m.maxAttempts.Value {
					continue
				}
				if m.places.skipped(b.Pos, tick) {
					continue
				}
				dist := blockCenterDist(eye, protocol.BlockPos{b.Pos.X, b.Pos.Y, b.Pos.Z})
				if dist > reach {
					continue
				}
				if drifted && blockCenterDist(serverEye, protocol.BlockPos{b.Pos.X, b.Pos.Y, b.Pos.Z}) > builderServerReach {
					continue
				}

				cellState, _, _ := m.classifyWorldCell(w, b)
				if cellState != cellEmpty && cellState != cellNeedsMore {
					continue
				}
				if !m.placementSpace(w, feet, b) || m.untilled(w, b.Pos) || m.hingeWaits(w, b) {
					continue
				}

				doubleStep := cellState == cellNeedsMore
				clickable := func(plan mcstructure.PlacementPlan) bool { return m.reachable(w, eye, plan, reach) }
				plan, ok := mcstructure.PlanPlacementWhere(b, supportFn, doubleStep, clickable)
				if !ok && !doubleStep && m.airPlace.Value {
					plan, ok = mcstructure.PlanAirPlacement(b, clickable)
				}
				if !ok {
					continue
				}
				if m.smartOrient.Value && !mcstructure.TurnsRight(b, eye) ||
					blockCenterDist(eye, protocol.BlockPos{plan.Support.X, plan.Support.Y, plan.Support.Z}) > reach+0.5 {
					continue
				}

				hbSlot := m.stockedHotbarSlot(w, b)
				mainSlot := -1
				if hbSlot < 0 {
					if !m.autoPull.Value {
						continue
					}
					mainSlot = findMainInvItemForBlock(w, b)
					if mainSlot < 0 {
						continue
					}
				}

				cand := builderCandidate{
					block:      b,
					plan:       plan,
					hotbarSlot: hbSlot,
					mainSlot:   mainSlot,
					dist:       dist,
				}
				if !found || m.outranks(cand, best, w.Self.HeldSlot, algorithm) {
					best = cand
					found = true
				}
			}
		}
		// In "auto" layer mode, if the primary active layer already has a buildable block in reach,
		// finish it before spilling onto activeLayer+1.
		if (found || m.poolWaits(w, y)) && m.layerMode.Value == "auto" && algorithm == "bottom_up" {
			break
		}
	}
	return best, found
}

func (m *AutoBuilder) outranks(a, b builderCandidate, held int, algorithm string) bool {
	switch algorithm {
	case "nearest":
		if a.dist != b.dist {
			return a.dist < b.dist
		}
	case "materials":
		if (a.hotbarSlot == held) != (b.hotbarSlot == held) {
			return a.hotbarSlot == held
		}
	case "sections":
		as, bs := a.block.Local, b.block.Local
		if as.X/16 != bs.X/16 {
			return as.X/16 < bs.X/16
		}
		if as.Z/16 != bs.Z/16 {
			return as.Z/16 < bs.Z/16
		}
	case "adaptive":
		if (a.block.Layer == m.activeLayer) != (b.block.Layer == m.activeLayer) {
			return a.block.Layer == m.activeLayer
		}
		aCost, bCost := a.dist, b.dist
		if a.hotbarSlot != held {
			aCost += 0.55
		}
		if b.hotbarSlot != held {
			bCost += 0.55
		}
		if aCost != bCost {
			return aCost < bCost
		}
	}
	return betterBuilderCandidate(a, b)
}

func betterBuilderCandidate(a, b builderCandidate) bool {
	if a.block.Layer != b.block.Layer {
		return a.block.Layer < b.block.Layer
	}
	aHot := a.hotbarSlot >= 0
	bHot := b.hotbarSlot >= 0
	if aHot != bHot {
		return aHot
	}
	if a.plan.Priority != b.plan.Priority {
		return a.plan.Priority < b.plan.Priority
	}
	return a.dist < b.dist
}

func playerIntersectsBlock(feet mgl32.Vec3, pos mcstructure.Pos) bool {
	const eps = 0.001
	pMinX, pMaxX := float64(feet.X())-0.3+eps, float64(feet.X())+0.3-eps
	pMinY, pMaxY := float64(feet.Y())+eps, float64(feet.Y())+1.8-eps
	pMinZ, pMaxZ := float64(feet.Z())-0.3+eps, float64(feet.Z())+0.3-eps

	bMinX, bMaxX := float64(pos.X), float64(pos.X+1)
	bMinY, bMaxY := float64(pos.Y), float64(pos.Y+1)
	bMinZ, bMaxZ := float64(pos.Z), float64(pos.Z+1)

	return pMinX < bMaxX && pMaxX > bMinX &&
		pMinY < bMaxY && pMaxY > bMinY &&
		pMinZ < bMaxZ && pMaxZ > bMinZ
}
