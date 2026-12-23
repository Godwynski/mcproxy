package hack

import (
	"log/slog"
	"math"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Area Mine reaches tree tops and roofs no route leads to by climbing on its own filler blocks: jump,
// place one underfoot, mine what comes into reach, then dig the pillar away again on the way down.

const (
	areaClimbMax      = 24 // blocks
	areaClimbSide     = 2  // columns away a leftover may be from the pillar
	areaClimbEyeGap   = 3  // the feet stop this far below the highest leftover
	areaClimbWait     = 20 // ticks for the server to show a placed block
	areaClimbMaxFails = 3
	areaClimbTries    = 8 // walks and climbs in a row that bring nothing down
	areaSafeDrop      = 3 // blocks that hurt nobody
)

type areaClimbPhase uint8

const (
	areaClimbAim areaClimbPhase = iota
	areaClimbJump
	areaClimbPlaced
	areaClimbDown
)

type areaClimb struct {
	on     bool
	base   int32     // feet height on the ground
	top    int32     // feet height to reach
	col    miner.Pos // cell the player stands in
	phase  areaClimbPhase
	ticks  int
	fails  int
	looked bool              // this height's reach has been queued; climbing down: the next step has been hung
	tried  map[miner.Pos]int // ground cells already climbed from or walked to
	tries  int               // since a leftover was last mined
	left   int               // leftovers at the last try
}

// areaClimbSpot finds the ground cell whose pillar gets closest to the leftovers for the least walking
// and building, and the feet height to climb to.
func (m *DiamondMiner) areaClimbSpot(w *World, feet miner.Pos) (spot miner.Pos, top int32, ok bool) {
	a := &m.area
	noFoot, best := noFooting(w), int32(math.MaxInt32)
	blocks := int32(0)
	for _, it := range w.Inventory[:min(9, len(w.Inventory))] {
		blocks += int32(areaFillerCount(w, it))
	}
	open := func(p miner.Pos) bool {
		name, known := w.Block(p.X, p.Y, p.Z)
		return known && (minerCellClear(w, p) || a.contains(p) && minerAreaBreakable(name) && m.safeToDig(w, p))
	}
	left := m.ores.Nearest(feet, minerMaxOreGoals*4, minerAreaFarDist, nil)
	for _, p := range left {
		for x := max(a.min.X, p.X-areaClimbSide); x <= min(a.max.X, p.X+areaClimbSide); x++ {
			for z := max(a.min.Z, p.Z-areaClimbSide); z <= min(a.max.Z, p.Z+areaClimbSide); z++ {
				for s := (miner.Pos{X: x, Y: p.Y - areaClimbEyeGap, Z: z}); s.Y >= p.Y-areaClimbEyeGap-areaClimbMax && open(s) && open(miner.Pos{X: s.X, Y: s.Y + 1, Z: s.Z}); s.Y-- {
					height := p.Y - areaClimbEyeGap - s.Y
					cost := absInt32(s.X-feet.X) + absInt32(s.Y-feet.Y) + absInt32(s.Z-feet.Z) + 2*height
					if height < 1 || height > blocks || cost >= best || a.climb.tried[s] >= areaClimbMaxFails ||
						!miner.StandableWith(liveWorldGrid{w: w}, s, m.isUnsafe()) || noFoot(s) || !levelFloor(w, s) {
						continue
					}
					spot, top, best, ok = s, p.Y-areaClimbEyeGap, cost, true
				}
			}
		}
	}
	// Go on up while more leftovers hang over the same spot.
	for _, p := range left {
		if ok && absInt32(p.X-spot.X) <= areaClimbSide && absInt32(p.Z-spot.Z) <= areaClimbSide {
			top = max(top, min(p.Y-areaClimbEyeGap, spot.Y+min(blocks, areaClimbMax)))
		}
	}
	return spot, top, ok
}

// areaStrandedBase returns the feet height on the ground under a player who stands on a leftover with nothing
// below it, as after digging from the bottom up.
func (m *DiamondMiner) areaStrandedBase(w *World, feet miner.Pos) (base int32, ok bool) {
	under := minerFloor(feet)
	if name, _ := w.Block(under.X, under.Y, under.Z); !m.area.contains(under) || !minerAreaBreakable(name) || !minerCellClear(w, minerFloor(under)) {
		return 0, false
	}
	p := minerFloor(under)
	for ; feet.Y-p.Y <= areaClimbMax && minerCellClear(w, p); p = minerFloor(p) {
	}
	if drop := feet.Y - p.Y - 1; !minerCellSolid(w, p) || drop > areaSafeDrop && areaFillerSlot(w, nil) < 0 {
		return 0, false
	}
	return p.Y + 1, true
}

// areaStartClimb walks to a climbing spot, or starts climbing when already there. It returns false when
// nothing left can be reached this way.
func (m *DiamondMiner) areaStartClimb(ctx Ctx, w *World, feet miner.Pos) bool {
	c := &m.area.climb
	if m.ores.Len() == 0 || !m.areaFillFloorEnabled() || m.pup == nil || !m.pup.engaged || !m.pup.body.onGround {
		return false
	}
	if m.ores.Len() != c.left {
		c.tries, c.left = 0, m.ores.Len()
	}
	if c.tries >= areaClimbTries {
		return false
	}
	if base, ok := m.areaStrandedBase(w, feet); ok {
		c.tries++
		slog.Debug("miner climbs down", "from", feet, "to", base, "left", m.ores.Len())
		m.state = minerStateMining
		*c = areaClimb{on: true, base: base, col: feet, phase: areaClimbDown, tried: c.tried, tries: c.tries, left: c.left}
		return true
	}
	spot, top, ok := m.areaClimbSpot(w, feet)
	if !ok {
		return false
	}
	if c.tried == nil {
		c.tried = map[miner.Pos]int{}
	}
	c.tried[spot]++
	c.tries++
	m.state = minerStateMining
	if spot != feet {
		m.dispatchPlan(ctx, w, m.buildPlanRequest(w, minerPlanExplore, feet, nil, spot))
		return true
	}
	slog.Debug("miner climb", "from", feet, "to", top, "left", m.ores.Len())
	*c = areaClimb{on: true, base: feet.Y, top: top, col: feet, tried: c.tried, tries: c.tries, left: c.left}
	return true
}

// areaClimbInput runs one tick of the climb. It returns true when it used the tick.
func (m *DiamondMiner) areaClimbInput(ctx Ctx, w *World, p *packet.PlayerAuthInput, feet miner.Pos) bool {
	c := &m.area.climb
	if !c.on {
		return false
	}
	if !m.area.active || m.state != minerStateMining || m.pup == nil || !m.pup.engaged || feet.X != c.col.X || feet.Z != c.col.Z {
		slog.Debug("miner climb dropped", "feet", feet, "climb", c.col, "state", m.state)
		c.on = false
		return false
	}
	m.setForward(ctx, w, false)
	m.lastProgressTick = m.tickCount
	body := &m.pup.body
	if body.onGround && feet.Y != c.col.Y && c.phase != areaClimbJump { // one up, or one down
		c.col, c.ticks, c.fails, c.looked = feet, 0, 0, false
		if c.phase == areaClimbPlaced {
			c.phase = areaClimbAim
		}
	}
	centre := mgl32.Vec2{float32(c.col.X) + 0.5 - body.feet[0], float32(c.col.Z) + 0.5 - body.feet[2]}
	c.ticks++
	switch c.phase {
	case areaClimbAim:
		if !body.onGround || centre.Len() > 0.12 || (mgl32.Vec2{body.vel[0], body.vel[2]}).Len() > 0.003 {
			if c.ticks > 3*areaClimbWait {
				c.phase = areaClimbDown
			}
			return true
		}
		if !c.looked {
			c.looked = true
			m.enqueueAreaReach(w, feet, p.Position)
		}
		if len(m.shellQueue) > 0 || len(m.area.pending) > 0 {
			c.ticks = 0
			return false // mine what is in reach here first
		}
		slot := areaFillerSlot(w, nil)
		if feet.Y >= c.top || slot < 0 || !minerCellClear(w, miner.Pos{X: feet.X, Y: feet.Y + 2, Z: feet.Z}) || c.fails >= areaClimbMaxFails {
			c.phase = areaClimbDown
			return true
		}
		if w.Self.HeldSlot != slot {
			equipHotbarSlot(ctx, w, slot)
			c.ticks = 0
			return true
		}
		if c.ticks >= 3 {
			c.phase, c.ticks = areaClimbJump, 0
		}
	case areaClimbJump:
		slot := w.Self.HeldSlot
		if body.feet[1] >= float32(c.col.Y)+1.05 && body.vel[1] > 0 &&
			injectClickBlock(w, p, protocol.BlockPos{c.col.X, c.col.Y - 1, c.col.Z}, slot, w.Inventory[slot]) {
			c.phase, c.ticks = areaClimbPlaced, 0
		} else if c.ticks > areaClimbWait {
			c.phase, c.ticks = areaClimbAim, 0
			c.fails++
		}
	case areaClimbPlaced:
		if c.ticks > areaClimbWait { // refused: still standing where the jump began
			c.phase, c.ticks = areaClimbAim, 0
			c.fails++
		}
	case areaClimbDown:
		under := minerFloor(feet)
		name, ok := w.Block(under.X, under.Y, under.Z)
		late := c.ticks > 5*areaClimbWait
		if feet.Y > c.base && !late && (!body.onGround || minerCellClear(w, under)) {
			return true // about to drop into the cell just dug
		}
		if feet.Y <= c.base || !ok || !m.safeToDig(w, under) || late {
			slog.Debug("miner climb done", "feet", feet, "base", c.base, "under", name)
			c.on = false
			m.hasScanned = false
			return false
		}
		if feet.Y-c.base > areaSafeDrop && minerCellClear(w, minerFloor(under)) { // hang the next step under this one
			slot := areaFillerSlot(w, nil)
			if slot >= 0 && w.Self.HeldSlot != slot {
				equipHotbarSlot(ctx, w, slot)
				c.looked = false
			} else if slot >= 0 && !c.looked {
				c.looked = injectClickBlockFace(w, p, protocol.BlockPos{under.X, under.Y, under.Z}, 0, mgl32.Vec3{0.5, 0, 0.5}, slot, w.Inventory[slot])
			}
			return true
		}
		m.breakingShell = false
		m.startBreakCell(ctx, w, p, under, name, miner.Classify(name))
	}
	return true
}

// areaClimbGoal keeps the player on the pillar's centre line and jumps when it is time to place.
func (m *DiamondMiner) areaClimbGoal() (puppetGoal, bool) {
	c := &m.area.climb
	if !c.on {
		return puppetGoal{}, false
	}
	at := mgl32.Vec2{float32(c.col.X) + 0.5, float32(c.col.Z) + 0.5}
	g := puppetGoal{active: true, stop: true, target: at, jumpNow: c.phase == areaClimbJump}
	if g.jumpNow || c.phase == areaClimbPlaced {
		g.look = protocol.Option(mgl32.Vec3{at[0], float32(c.col.Y), at[1]})
	}
	return g, true
}
