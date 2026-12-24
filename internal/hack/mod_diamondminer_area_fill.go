package hack

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	areaFillReach       = 5.0
	areaFillPlacePerTk  = 4
	areaFillMaxPipeline = 4
	areaFillInFlightTk  = 20
	areaFillRefusalTk   = 2
	areaFillMaxRetries  = 4
	areaFillSkipBackoff = 60
)

// areaFillState tracks in-flight floor and fluid-plug placements for Area Mine.
type areaFillState struct {
	places     placementTracker[protocol.BlockPos, borePlaceMeta]
	plugged    map[miner.Pos]bool // interior cells placed to kill a fluid source; wait until adjacent water clears before mining back out
	swapSettle int
	hasLook    bool
	look       mgl32.Vec3
}

func (f *areaFillState) reset() {
	f.places.reset()
	f.plugged = make(map[miner.Pos]bool)
	f.swapSettle = 0
	f.hasLook = false
	f.look = mgl32.Vec3{}
}

func (f *areaFillState) ensureInit() {
	f.places.ensureInit()
	if f.plugged == nil {
		f.plugged = make(map[miner.Pos]bool)
	}
}

func (m *DiamondMiner) areaFillFloorEnabled() bool {
	return m.area.active && m.areaFillFloor != nil && m.areaFillFloor.Value
}

func (m *DiamondMiner) areaPlugFluidsEnabled() bool {
	return m.area.active && m.areaPlugFluids != nil && m.areaPlugFluids.Value
}

func (m *DiamondMiner) areaFillEnabled() bool {
	return m.areaFillFloorEnabled() || m.areaPlugFluidsEnabled()
}

func areaIsFluid(name string) bool {
	return isLava(name) || miner.Classify(name) == miner.Water
}

// areaIsFluidSource reports whether p holds a fluid source block (liquid_depth == 0 in Bedrock,
// or non-flowing water/lava name when block states are unavailable).
func areaIsFluidSource(w *World, p miner.Pos) bool {
	if w == nil {
		return false
	}
	name, states, ok := w.BlockState(p.X, p.Y, p.Z)
	if !ok || !areaIsFluid(name) {
		return false
	}
	if states != nil {
		if raw, has := states["liquid_depth"]; has {
			switch d := raw.(type) {
			case int32:
				return d == 0
			case int64:
				return d == 0
			case int:
				return d == 0
			case int16:
				return d == 0
			case int8:
				return d == 0
			case uint8:
				return d == 0
			}
		}
	}
	short := strings.TrimPrefix(name, "minecraft:")
	return short == "water" || short == "lava"
}

// areaHoldPluggedBlock reports whether an interior block placed to kill a fluid source should stay
// intact until adjacent fluid cells are gone (prevents 2x2 infinite water pools from reforming).
func (m *DiamondMiner) areaHoldPluggedBlock(w *World, p miner.Pos) bool {
	if !m.area.active || !m.area.fill.plugged[p] || w == nil {
		return false
	}
	for _, d := range [5]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}} {
		if nb, ok := w.Block(p.X+d.X, p.Y+d.Y, p.Z+d.Z); ok && areaIsFluid(nb) {
			return true
		}
	}
	delete(m.area.fill.plugged, p)
	return false
}

// areaFillerSlot returns the hotbar slot (0..8) with the most common stone or dirt, the held one
// first, or -1. Nothing else is used up: a shulker box or diamond block is never floor.
func areaFillerSlot(w *World, uses *builderUses) int {
	if w == nil {
		return -1
	}
	best, bestCount := -1, 0
	for i := 0; i < min(9, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		if uses != nil {
			it = uses.held(w, i)
		}
		if n := areaFillerCount(w, it); n > 0 && (n > bestCount || i == w.Self.HeldSlot) {
			best, bestCount = i, n
			if i == w.Self.HeldSlot {
				break
			}
		}
	}
	return best
}

func areaFillerCount(w *World, it protocol.ItemInstance) int {
	if !tunnelPlaceBlocks[strings.TrimPrefix(w.ItemName(it), "minecraft:")] {
		return 0
	}
	return int(it.Stack.Count)
}

// areaMainFillerSlot returns the best main-inventory slot (9..35) holding filler, or -1.
func areaMainFillerSlot(w *World) int {
	if w == nil {
		return -1
	}
	best, bestCount := -1, 0
	for i := 9; i < min(36, len(w.Inventory)); i++ {
		if n := areaFillerCount(w, w.Inventory[i]); n > bestCount {
			best, bestCount = i, n
		}
	}
	return best
}

// areaHasAnyFiller reports whether the player has filler blocks in either hotbar or main inventory.
func areaHasAnyFiller(w *World, uses *builderUses) bool {
	return areaFillerSlot(w, uses) >= 0 || areaMainFillerSlot(w) >= 0
}

// areaNeedsFillerRestock returns a main-inventory filler slot when Area Mine needs blocks on the hotbar.
func (m *DiamondMiner) areaNeedsFillerRestock(w *World) (int, bool) {
	if !m.areaFillEnabled() || w == nil {
		return -1, false
	}
	if areaFillerSlot(w, &m.area.fill.places.uses) >= 0 {
		return -1, false
	}
	if src := areaMainFillerSlot(w); src >= 9 {
		return src, true
	}
	return -1, false
}

// areaOnBlockUpdate updates in-flight floor/fluid placements when BDS confirms or rejects a block.
func (m *DiamondMiner) areaOnBlockUpdate(w *World, pos protocol.BlockPos, rid uint32) {
	if !m.area.active {
		return
	}
	f := &m.area.fill
	if f.places.len() == 0 {
		return
	}
	if !f.places.busy(pos) {
		return
	}
	name, ok := xray.BlockName(rid)
	if !ok && w != nil {
		name, ok = w.Block(pos[0], pos[1], pos[2])
	}
	if !ok {
		return
	}
	var curTick uint64
	if w != nil {
		curTick = w.Self.Tick
	}
	inf, confirmed := f.places.onBlockUpdate(pos, curTick, 1, areaFillRefusalTk, m.tickCount, func(borePlaceMeta) (bool, bool) {
		return boreCanSupportPlace(name), boreCanPlaceInto(name)
	})
	if confirmed {
		mpos := miner.Pos{X: pos[0], Y: pos[1], Z: pos[2]}
		if inf.meta.wasLava && m.area.contains(mpos) {
			f.ensureInit()
			f.plugged[mpos] = true
			m.ores.Add(mpos)
			m.area.left = m.ores.Len()
		}
		m.lastProgressTick = m.tickCount
	}
}

func (m *DiamondMiner) areaReapFillInFlight(w *World, tick uint64) {
	f := &m.area.fill
	f.places.reap(tick, areaFillInFlightTk, true,
		func(pos protocol.BlockPos, inf inFlightPlacement[borePlaceMeta]) bool {
			name, ok := w.Block(pos[0], pos[1], pos[2])
			if !ok || !boreCanSupportPlace(name) {
				return false
			}
			mpos := miner.Pos{X: pos[0], Y: pos[1], Z: pos[2]}
			if inf.meta.wasLava && m.area.contains(mpos) {
				f.ensureInit()
				f.plugged[mpos] = true
				m.ores.Add(mpos)
				m.area.left = m.ores.Len()
			}
			m.lastProgressTick = m.tickCount
			return true
		},
		func(pos protocol.BlockPos, _ inFlightPlacement[borePlaceMeta]) bool {
			f.places.recordFail(pos, areaFillMaxRetries, m.tickCount+areaFillSkipBackoff)
			return true
		},
	)
	f.places.settleUses(tick)
}

// areaFillLook returns the puppet aim target while placing floor or fluid-plug blocks.
func (m *DiamondMiner) areaFillLook() (mgl32.Vec3, bool) {
	if !m.area.active || !m.area.fill.hasLook {
		return mgl32.Vec3{}, false
	}
	return m.area.fill.look, true
}

// areaCollectPlacements finds reachable floor holes and fluid cells to plug in priority order:
//  1. Walkable floor support under feet and next planned step (when areaFillFloor is on).
//  2. Lava and water inside the selected area or spilling in from 1-block borders (when areaPlugFluids is on).
//  3. Permanent bottom floor plane at Y = a.min.Y - 1 across the selected box (when areaFillFloor is on).
//
// Dry cave air outside the selected box is never walled off.
func (m *DiamondMiner) areaCollectPlacements(w *World, eye mgl32.Vec3, feet miner.Pos) []boreCandidate {
	a := &m.area
	f := &a.fill
	var out []boreCandidate
	seen := make(map[protocol.BlockPos]bool)
	virtualSolid := make(map[protocol.BlockPos]bool, 16)

	tryAdd := func(pos miner.Pos, requireFluid, isFloor bool) {
		bp := protocol.BlockPos{pos.X, pos.Y, pos.Z}
		if seen[bp] {
			return
		}
		if f.places.busy(bp) {
			return
		}
		if f.places.skipped(bp, m.tickCount) {
			return
		}
		name, ok := w.Block(pos.X, pos.Y, pos.Z)
		if !ok || !boreCanPlaceInto(name) {
			return
		}
		fluid := areaIsFluid(name)
		if requireFluid && !fluid {
			return
		}
		if placerHitsPlayer(eye, bp) {
			return
		}
		if blockCenterDist(eye, bp) > areaFillReach {
			return
		}
		sup, face, clicked, chained, supOK := boreSupportFor(w, bp, false, virtualSolid)
		if !supOK {
			return
		}
		seen[bp] = true
		virtualSolid[bp] = true
		out = append(out, boreCandidate{
			pos:     bp,
			support: sup,
			face:    face,
			clicked: clicked,
			wasLava: fluid,
			isFloor: isFloor,
			chained: chained,
		})
	}

	// Priority 1: Walkable floor directly under feet and next planned step.
	if m.areaFillFloorEnabled() {
		if m.hasActiveStep() {
			st := m.plan.Steps[m.stepIdx]
			tryAdd(miner.Pos{X: st.Feet.X, Y: st.Feet.Y - 1, Z: st.Feet.Z}, false, true)
		}
		// Floor inside the box is dug up again later: only bridge there once no way on was found, and never fill
		// a cell the route goes through.
		floorY, reach := feet.Y-1, int32(0)
		if m.consecutiveFailures > 0 {
			reach = 3
		}
		route := map[miner.Pos]bool{}
		if m.hasActiveStep() {
			for _, st := range m.plan.Steps[m.stepIdx:] {
				route[st.Feet] = true
				for _, d := range st.Dig {
					route[d] = true
				}
			}
		}
		if floorY >= a.min.Y-1 {
			for dist := int32(0); dist <= reach; dist++ {
				for dx := -dist; dx <= dist; dx++ {
					for dz := -dist; dz <= dist; dz++ {
						if absInt32(dx) != dist && absInt32(dz) != dist {
							continue
						}
						x, z := feet.X+dx, feet.Z+dz
						if x < a.min.X || x > a.max.X || z < a.min.Z || z > a.max.Z {
							continue
						}
						if p := (miner.Pos{X: x, Y: floorY, Z: z}); !route[p] {
							tryAdd(p, false, true)
						}
					}
				}
			}
		}
	}

	// Priority 2: Lava & water inside the selected box and 1-block spilling borders (never dry cave air).
	// Order: (0) border sources, (1) interior sources, (2) border flowing fluids, (3) interior flowing fluids
	// (only if no sources were found in reach), scanning top-down so springs/waterfalls stop at the source.
	if m.areaPlugFluidsEnabled() {
		r := int32(math.Ceil(areaFillReach))
		minX := max(a.min.X-1, feet.X-r)
		maxX := min(a.max.X+1, feet.X+r)
		minY := max(a.min.Y-1, feet.Y-r)
		maxY := min(a.max.Y+1, feet.Y+r+1)
		minZ := max(a.min.Z-1, feet.Z-r)
		maxZ := min(a.max.Z+1, feet.Z+r)
		beforeFluids := len(out)
		for pass := 0; pass < 4; pass++ {
			if pass == 3 && len(out) > beforeFluids {
				// Sources or border inflows are already being plugged; let interior flowing water drain naturally.
				break
			}
			for y := maxY; y >= minY; y-- {
				for x := minX; x <= maxX; x++ {
					for z := minZ; z <= maxZ; z++ {
						p := miner.Pos{X: x, Y: y, Z: z}
						inBox := a.contains(p)
						border := !inBox && areaBordersBox(a, p)
						if !inBox && !border {
							continue
						}
						src := areaIsFluidSource(w, p)
						switch pass {
						case 0:
							if !border || !src {
								continue
							}
						case 1:
							if !inBox || !src {
								continue
							}
						case 2:
							if !border || src {
								continue
							}
						case 3:
							if !inBox || src {
								continue
							}
						}
						tryAdd(p, true, false)
					}
				}
			}
		}
	}

	// Priority 3: Permanent full solid floor plane under the bottom of the selected box (Y = a.min.Y - 1).
	if m.areaFillFloorEnabled() {
		r := int32(math.Ceil(areaFillReach))
		botY := a.min.Y - 1
		if absInt32(feet.Y-botY) <= r+1 {
			minX := max(a.min.X, feet.X-r)
			maxX := min(a.max.X, feet.X+r)
			minZ := max(a.min.Z, feet.Z-r)
			maxZ := min(a.max.Z, feet.Z+r)
			for x := minX; x <= maxX; x++ {
				for z := minZ; z <= maxZ; z++ {
					tryAdd(miner.Pos{X: x, Y: botY, Z: z}, false, true)
				}
			}
		}
	}

	return out
}

// areaBordersBox reports whether p (outside a) is 6-adjacent to at least one cell inside a.
func areaBordersBox(a *minerArea, p miner.Pos) bool {
	if !a.set {
		return false
	}
	inX := p.X >= a.min.X && p.X <= a.max.X
	inY := p.Y >= a.min.Y && p.Y <= a.max.Y
	inZ := p.Z >= a.min.Z && p.Z <= a.max.Z
	if inX && inY && (p.Z == a.min.Z-1 || p.Z == a.max.Z+1) {
		return true
	}
	if inX && inZ && (p.Y == a.min.Y-1 || p.Y == a.max.Y+1) {
		return true
	}
	if inY && inZ && (p.X == a.min.X-1 || p.X == a.max.X+1) {
		return true
	}
	return false
}

// areaStepFill runs floor building and fluid plugging on each PlayerAuthInput tick during Area Mine.
// It returns true when it owns the tick (swapping, placing, or waiting for newly placed blocks).
func (m *DiamondMiner) areaStepFill(ctx Ctx, w *World, p *packet.PlayerAuthInput, feet miner.Pos) bool {
	f := &m.area.fill
	f.hasLook = false
	if !m.areaFillEnabled() || w == nil || p == nil || !m.area.set || m.hopping(w) {
		return false
	}
	f.ensureInit()
	f.places.uses.observe(w)
	m.areaReapFillInFlight(w, p.Tick)

	if f.swapSettle > 0 {
		f.swapSettle--
		m.setForward(ctx, w, false)
		return true
	}

	candidates := m.areaCollectPlacements(w, p.Position, feet)
	if len(candidates) == 0 {
		// Brief hold while fresh placements confirm so chained floor tiles finish without swap ping-pong.
		if f.places.len() > 0 && toolRank(w.ItemName(w.HeldItem()), "pickaxe") == 0 {
			for _, inf := range f.places.inFlight {
				if p.Tick <= inf.sentTick+3 {
					m.setForward(ctx, w, false)
					return true
				}
			}
		}
		return false
	}

	slot := areaFillerSlot(w, &f.places.uses)
	if slot < 0 {
		// Main inventory restock runs in OnTick via supplies; pause movement if blocks are available.
		if areaMainFillerSlot(w) >= 9 {
			m.setForward(ctx, w, false)
			m.lastProgressTick = m.tickCount
			return true
		}
		return false
	}

	m.setForward(ctx, w, false)
	if w.Self.HeldSlot != slot {
		equipHotbarSlot(ctx, w, slot)
		f.swapSettle = 1
		c := candidates[0]
		f.hasLook = true
		f.look = boreClickPoint(c.support, c.clicked)
		m.lastProgressTick = m.tickCount
		return true
	}

	held := f.places.uses.held(w, slot)
	pipelineCap := max(1, areaFillMaxPipeline*areaFillPlacePerTk-f.places.len())
	limit := min(areaFillPlacePerTk, int(held.Stack.Count), pipelineCap, len(candidates))
	if limit <= 0 {
		return false
	}

	for i := 0; i < limit; i++ {
		c := candidates[i]
		it := held
		it.Stack.Count -= uint16(i)
		use := clickBlockUse(w, c.support, c.face, c.clicked, slot, it, p.Position)
		if c.chained && held.Stack.BlockRuntimeID != 0 {
			use.BlockRuntimeID = uint32(held.Stack.BlockRuntimeID)
		}
		if ctx != nil {
			_ = ctx.SendToServer(&packet.InventoryTransaction{TransactionData: &use})
		}
		f.places.send(c.pos, p.Tick, slot, borePlaceMeta{wasLava: c.wasLava, isFloor: c.isFloor})
		f.places.noteSend(c.pos, areaFillMaxRetries, m.tickCount+areaFillSkipBackoff)
	}
	if ctx != nil {
		_ = ctx.SendToServer(&packet.Animate{ActionType: packet.AnimateActionSwingArm, EntityRuntimeID: w.Self.RuntimeID})
	}
	f.places.uses.note(w, slot, limit, p.Tick)
	c := candidates[0]
	f.hasLook = true
	f.look = boreClickPoint(c.support, c.clicked)
	m.lastProgressTick = m.tickCount
	return true
}

// areaSafeToDig returns whether Area Mine may safely dig p, allowing falling gravel/sand columns
// and (when fluid plugging is active with filler blocks) solid blocks adjacent to lava/water.
func (m *DiamondMiner) areaSafeToDig(w *World, p miner.Pos) bool {
	if m.areaHoldPluggedBlock(w, p) {
		return false
	}
	if miner.SafeToDigWith(liveWorldGrid{w: w}, p, m.isUnsafe()) {
		return true
	}
	if !m.area.active {
		return false
	}
	name, ok := w.Block(p.X, p.Y, p.Z)
	if !ok || !minerAreaBreakable(name) {
		return false
	}
	// Never dig unknown/unloaded borders or unbreakable blocks; check 6-neighbors.
	plugFluids := m.areaPlugFluidsEnabled() && areaHasAnyFiller(w, &m.area.fill.places.uses)
	for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
		nb, nbOK := w.Block(p.X+d.X, p.Y+d.Y, p.Z+d.Z)
		if !nbOK {
			return false
		}
		cls := miner.Classify(nb)
		if cls == miner.Lava || cls == miner.Water {
			if !plugFluids {
				return false
			}
		}
		// Falling gravel/sand above p is allowed in Area Mine (tryClearHead & rescan clear dropped columns).
	}
	return true
}

// areaUrgentFluidWalkGoals returns a walk goal toward a nearby fluid source (border or interior,
// within 12 blocks) when the player is standing in fluid or a source is actively flooding the area,
// so the miner plugs the source before trying to dig while being pushed by current.
func (m *DiamondMiner) areaUrgentFluidWalkGoals(w *World, feet miner.Pos) []miner.Pos {
	if !m.areaPlugFluidsEnabled() || !areaHasAnyFiller(w, &m.area.fill.places.uses) || w == nil {
		return nil
	}
	a := &m.area
	f := &a.fill
	const scanR = 12
	minX := max(a.min.X-1, feet.X-scanR)
	maxX := min(a.max.X+1, feet.X+scanR)
	minY := max(a.min.Y-1, feet.Y-6)
	maxY := min(a.max.Y+1, feet.Y+6)
	minZ := max(a.min.Z-1, feet.Z-scanR)
	maxZ := min(a.max.Z+1, feet.Z+scanR)

	var goals []miner.Pos
	bestDist := int32(1 << 30)
	for y := maxY; y >= minY; y-- {
		for x := minX; x <= maxX; x++ {
			for z := minZ; z <= maxZ; z++ {
				p := miner.Pos{X: x, Y: y, Z: z}
				if !a.contains(p) && !areaBordersBox(a, p) {
					continue
				}
				if f.places.skipped(protocol.BlockPos{p.X, p.Y, p.Z}, m.tickCount) {
					continue
				}
				if !areaIsFluidSource(w, p) {
					continue
				}
				// Find a nearby standable cell (at target Y or Y+1) to bring p inside 5-block placement reach.
				for _, off := range [8]miner.Pos{
					{X: 1, Y: 0, Z: 0}, {X: -1, Y: 0, Z: 0}, {X: 0, Y: 0, Z: 1}, {X: 0, Y: 0, Z: -1},
					{X: 1, Y: 1, Z: 0}, {X: -1, Y: 1, Z: 0}, {X: 0, Y: 1, Z: 1}, {X: 0, Y: 1, Z: -1},
				} {
					stand := miner.Pos{X: p.X + off.X, Y: p.Y + off.Y, Z: p.Z + off.Z}
					if stand == feet {
						continue
					}
					if !miner.StandableWith(liveWorldGrid{w: w}, stand, true) || noFooting(w)(stand) {
						continue
					}
					d := absInt32(stand.X-feet.X) + absInt32(stand.Y-feet.Y) + absInt32(stand.Z-feet.Z)
					if d < bestDist {
						bestDist = d
						goals = append(goals[:0], stand)
					}
				}
			}
		}
	}
	return goals
}

// areaFillWalkGoals returns standable/nearby targets when the box interior is cleared (or fluid/floor
// holes remain out of reach) so the player walks over and finishes building the full bottom floor
// and plugging remaining interior fluid pockets.
func (m *DiamondMiner) areaFillWalkGoals(w *World, feet miner.Pos) []miner.Pos {
	if !m.areaFillEnabled() || !areaHasAnyFiller(w, &m.area.fill.places.uses) {
		return nil
	}
	a := &m.area
	f := &a.fill
	var goals []miner.Pos
	bestDist := int32(1 << 30)
	addCandidate := func(target miner.Pos) {
		if f.places.skipped(protocol.BlockPos{target.X, target.Y, target.Z}, m.tickCount) {
			return
		}
		// Find an adjacent solid cell we can navigate toward (so the target comes into 5-block reach).
		for _, off := range [5]miner.Pos{{X: 0, Y: 1, Z: 0}, {X: 1, Y: 1, Z: 0}, {X: -1, Y: 1, Z: 0}, {X: 0, Y: 1, Z: 1}, {X: 0, Y: 1, Z: -1}} {
			stand := miner.Pos{X: target.X + off.X, Y: target.Y + off.Y, Z: target.Z + off.Z}
			if stand == feet {
				continue
			}
			if !miner.StandableWith(liveWorldGrid{w: w}, stand, true) || noFooting(w)(stand) {
				continue
			}
			d := absInt32(stand.X-feet.X) + absInt32(stand.Y-feet.Y) + absInt32(stand.Z-feet.Z)
			if d < bestDist {
				bestDist = d
				goals = append(goals[:0], stand)
			}
		}
	}

	if m.areaPlugFluidsEnabled() {
		for x := a.min.X; x <= a.max.X; x++ {
			for y := a.min.Y; y <= a.max.Y; y++ {
				for z := a.min.Z; z <= a.max.Z; z++ {
					if name, ok := w.Block(x, y, z); ok && areaIsFluid(name) {
						addCandidate(miner.Pos{X: x, Y: y, Z: z})
					}
				}
			}
		}
	}
	if len(goals) == 0 && m.areaFillFloorEnabled() {
		botY := a.min.Y - 1
		for x := a.min.X; x <= a.max.X; x++ {
			for z := a.min.Z; z <= a.max.Z; z++ {
				if name, ok := w.Block(x, botY, z); ok && boreCanPlaceInto(name) {
					addCandidate(miner.Pos{X: x, Y: botY, Z: z})
				}
			}
		}
	}
	return goals
}

// areaDownCommand shifts the selected box N levels deeper directly below a.min.Y on the same X/Z
// footprint and immediately starts mining that deeper slice.
func (m *DiamondMiner) areaDownCommand(ctx Ctx, w *World, args []string) error {
	a := &m.area
	if !a.set {
		return ctx.Say("Area: no area selected (select an area first).")
	}
	depth := int32(1)
	if len(args) >= 1 {
		n, err := strconv.ParseInt(args[0], 10, 32)
		if err != nil || n < 1 || n > 64 {
			return ctx.Say("Area: dig down 1 to 64 blocks.")
		}
		depth = int32(n)
	}
	newMaxY := a.min.Y - 1
	if newMaxY < areaWorldMinY {
		return ctx.Say(fmt.Sprintf("Area: already at world bottom (Y %d).", areaWorldMinY))
	}
	if why := m.cannotStart(w, true); why != "" { // the box stays where it is, or each try would move it deeper
		return ctx.Say("Area: not started, " + why + ".")
	}
	newMinY := max(int32(areaWorldMinY), a.min.Y-depth)
	a.min.Y = newMinY
	a.max.Y = newMaxY
	return m.areaCommand(ctx, w, []string{"start"})
}

// nonToolHotbarSlot returns an empty or non-durability hotbar slot so non-pick blocks (dirt, gravel,
// sand, wood) never sacrifice pickaxe durability when no matching shovel/axe/hoe is on the hotbar.
func nonToolHotbarSlot(w *World) (int, bool) {
	if w == nil {
		return -1, false
	}
	isNonTool := func(it protocol.ItemInstance) bool {
		if it.Stack.NetworkID == 0 || it.Stack.Count == 0 {
			return true
		}
		if _, _, hasDur := itemDurabilityLeft(w, it); hasDur {
			return false
		}
		name := w.ItemName(it)
		for _, k := range []string{"pickaxe", "shovel", "axe", "hoe", "sword", "shears"} {
			if toolRank(name, k) > 0 {
				return false
			}
		}
		return true
	}
	cur := w.Self.HeldSlot
	if cur >= 0 && cur < 9 && cur < len(w.Inventory) && isNonTool(w.Inventory[cur]) {
		return cur, true
	}
	for s := 0; s < min(9, len(w.Inventory)); s++ {
		if w.Inventory[s].Stack.NetworkID == 0 || w.Inventory[s].Stack.Count == 0 {
			return s, true
		}
	}
	for s := 0; s < min(9, len(w.Inventory)); s++ {
		if isNonTool(w.Inventory[s]) {
			return s, true
		}
	}
	return -1, false
}
