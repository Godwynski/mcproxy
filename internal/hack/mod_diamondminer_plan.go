package hack

import (
	"fmt"
	"log/slog"
	"maps"

	"mcproxy/internal/miner"
	"mcproxy/internal/supervise"
	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// Finding ores and planning the way to them, off the packet path.

func (m *DiamondMiner) scanOres(w *World) {
	if w.ScanBlocksNear == nil {
		return
	}
	hits := w.ScanBlocksNear(
		w.Self.Dimension,
		w.Self.Pos.X(), w.Self.Pos.Y(), w.Self.Pos.Z(),
		float32(m.maxOreDist.Value),
		func(id uint32) bool { return diamondOreHashes[id] },
	)
	m.ores = miner.OreIndex{}
	for _, h := range hits {
		p := miner.Pos{X: h.X, Y: h.Y, Z: h.Z}
		if name, ok := w.Block(h.X, h.Y, h.Z); ok && miner.Classify(name) != miner.Ore {
			m.ores.Remove(p)
			continue
		}
		m.ores.Add(p)
	}
}

func (m *DiamondMiner) candidateOres(w *World, feet miner.Pos) []miner.Pos {
	if m.tickCount < m.oreRest {
		return nil
	}
	raw := m.ores.Nearest(feet, minerMaxOreGoals*2, int32(m.maxOreDist.Value), func(p miner.Pos) bool {
		f := m.targetFails[p]
		return f.count >= minerMaxTargetFails && f.expires > m.tickCount
	})
	out := make([]miner.Pos, 0, min(len(raw), minerMaxOreGoals))
	for _, p := range raw {
		if name, ok := w.Block(p.X, p.Y, p.Z); ok && miner.Classify(name) != miner.Ore {
			m.ores.Remove(p)
			continue
		}
		out = append(out, p)
		if len(out) >= minerMaxOreGoals {
			break
		}
	}
	return out
}

// pickSlot picks the hotbar pickaxe for a block: forOre picks for diamond ore, else for stone/deepslate.
func (m *DiamondMiner) isUnsafe() bool {
	if m.area.active {
		return (m.areaUnsafe != nil && m.areaUnsafe.Value) || (m.unsafeMode != nil && m.unsafeMode.Value)
	}
	return m.unsafeMode != nil && m.unsafeMode.Value
}

func (m *DiamondMiner) safeToDig(w *World, p miner.Pos) bool {
	if m.area.active {
		return m.areaSafeToDig(w, p)
	}
	return miner.SafeToDigWith(liveWorldGrid{w: w}, p, m.isUnsafe())
}

func (m *DiamondMiner) ignoringInventory() bool {
	return m.area.active || (m.ignoreFullInv != nil && m.ignoreFullInv.Value)
}

func (m *DiamondMiner) toolSlotFor(w *World, blockName string, cls miner.Class) (int, bool) {
	if cls != miner.Ore {
		if preferred := preferredTools(blockName); len(preferred) > 0 && preferred[0] != "pickaxe" {
			if slot := bestDurableHotbarTool(w, preferred, m.pickMinDurability()); slot >= 0 {
				return slot, true
			}
			if slot, ok := nonToolHotbarSlot(w); ok {
				return slot, true
			}
		}
	}
	return m.pickSlot(w, cls == miner.Ore)
}

func (m *DiamondMiner) pickSlot(w *World, forOre bool) (int, bool) {
	preferSilk := forOre && m.silkTouchOnOre != nil && m.silkTouchOnOre.Value
	return minerPickForWith(w, forOre, forOre && !preferSilk && m.fortuneOnOre.Value, preferSilk, m.pickMinDurability())
}

// pickMinDurability keeps a reserve on each pick while mining; on the way home a worn pick may still
// dig through what blocks the route.
func (m *DiamondMiner) pickMinDurability() int {
	if m.state == minerStateReturn {
		return 2
	}
	return max(m.pickReserve.Value, 10)
}

func (m *DiamondMiner) buildPlanRequest(w *World, kind minerPlanKind, start miner.Pos, ores []miner.Pos, goal miner.Pos) minerPlanRequest {
	m.planGen++
	dx, dz := cardinalForward(w.Self.Yaw)
	opts := miner.DefaultOptions()
	opts.AllowStepUp = m.allowStepUp.Value
	opts.Unsafe = m.isUnsafe()
	if m.tunnelOnly != nil && m.tunnelOnly.Value && !m.area.active {
		opts.CoveredTunnel = true
		if len(m.walked) > 0 {
			prunePosSet(m.walked, start, 128)
			opts.Walked = maps.Clone(m.walked)
		}
	}
	maxOreDist := m.maxOreDist.Value
	if m.area.active {
		opts.ReachBelow = 4
		opts.MaxExpansions = 40000
		maxOreDist = max(maxOreDist, 128)
	}

	// Prune expired skip cells and snapshot active ones.
	var skipSnap map[miner.Pos]struct{}
	for p, exp := range m.skipCells {
		if m.tickCount >= exp {
			delete(m.skipCells, p)
			continue
		}
		if skipSnap == nil {
			skipSnap = make(map[miner.Pos]struct{}, len(m.skipCells))
		}
		skipSnap[p] = struct{}{}
	}

	effSlot, hasEff := m.pickSlot(w, false)
	fortSlot, hasFort := m.pickSlot(w, true)
	var effPick, fortPick protocol.ItemInstance
	if hasEff {
		effPick = w.Inventory[effSlot]
	}
	if hasFort {
		fortPick = w.Inventory[fortSlot]
	}

	blockAt := minerBlockLookup(w)
	if m.plugEnabled() && len(m.plugOK) > 0 {
		blockAt = plugOverlay(maps.Clone(m.plugOK), blockAt) // the plan runs off-thread
	}

	recent := m.breadcrumbs.ReversePath()
	if len(recent) > 64 {
		recent = recent[:64]
	}
	return minerPlanRequest{
		gen:          m.planGen,
		dimension:    w.Self.Dimension,
		kind:         kind,
		start:        start,
		startDir:     miner.Pos{X: dx, Z: dz},
		ores:         append([]miner.Pos(nil), ores...),
		goal:         goal,
		targetY:      int32(m.targetY.Value),
		maxOreDist:   maxOreDist,
		recentVisits: recent,
		opts:         opts,
		blockAt:      blockAt,
		floors:       &World{BlockAt: blockAt, BlockStateAt: w.BlockStateAt},
		skip:         skipSnap,
		snapWorld:    snapshotWorldForTiming(w, effPick, fortPick),
		effPick:      effPick,
		fortPick:     fortPick,
		hasFortPick:  hasFort,
		fortuneOnOre: m.fortuneOnOre.Value,
	}
}

// One immutable snapshot per sub-chunk gives a plan a consistent local view.
// Live execution still checks current blocks via World.Block.
func minerBlockLookup(w *World) func(x, y, z int32) (string, bool) {
	bulk, fallback, dim := w.BlockIDsSub, w.BlockAt, w.Self.Dimension
	if bulk == nil {
		return fallback
	}
	loaded := make(map[miner.Pos]*[4096]uint32)
	return func(x, y, z int32) (string, bool) {
		key := miner.Pos{X: x >> 4, Y: y >> 4, Z: z >> 4}
		ids, seen := loaded[key]
		if !seen {
			if chunk, ok := bulk(dim, key.X, key.Y, key.Z); ok {
				ids = chunk
			}
			loaded[key] = ids
		}
		if ids != nil {
			index := (x&15)<<8 | (z&15)<<4 | (y & 15)
			if name, ok := xray.BlockName(ids[index]); ok {
				return name, true
			}
		}
		if fallback == nil {
			return "", false
		}
		return fallback(x, y, z)
	}
}

func (m *DiamondMiner) requestOrePlan(ctx Ctx, w *World, feet miner.Pos, ores []miner.Pos) {
	m.approvePlugs(w, ores)
	req := m.buildPlanRequest(w, minerPlanOre, feet, ores, miner.Pos{})
	m.dispatchPlan(ctx, w, req)
}

func (m *DiamondMiner) requestExplorePlan(ctx Ctx, w *World, feet miner.Pos) {
	// Keep going the way we were travelling; the camera yaw is the user's in packet mode, not ours.
	if m.exploreDir == (miner.Pos{}) {
		if m.lastDir.X != 0 || m.lastDir.Z != 0 {
			m.exploreDir = miner.Pos{X: m.lastDir.X, Z: m.lastDir.Z}
		} else {
			dx, dz := cardinalForward(w.Self.Yaw)
			m.exploreDir = miner.Pos{X: dx, Z: dz}
		}
	}
	dx, dz := m.exploreDir.X, m.exploreDir.Z
	ty := int32(m.targetY.Value)
	goalY := ty
	if feet.Y-ty > minerExploreDist {
		goalY = feet.Y - minerExploreDist
	} else if ty-feet.Y > minerExploreDist {
		if m.allowStepUp.Value {
			goalY = feet.Y + minerExploreDist
		} else {
			goalY = feet.Y
		}
	} else if ty > feet.Y && !m.allowStepUp.Value {
		goalY = feet.Y
	}
	goal := miner.Pos{X: feet.X + dx*minerExploreDist, Y: goalY, Z: feet.Z + dz*minerExploreDist}
	req := m.buildPlanRequest(w, minerPlanExplore, feet, nil, goal)
	m.dispatchPlan(ctx, w, req)
}

func (m *DiamondMiner) requestReturnPlan(ctx Ctx, w *World, feet miner.Pos) {
	req := m.buildPlanRequest(w, minerPlanReturn, feet, nil, m.home)
	m.dispatchPlan(ctx, w, req)
}

func (m *DiamondMiner) dispatchPlan(ctx Ctx, w *World, req minerPlanRequest) {
	if !m.canPlan() {
		return
	}
	m.planPending = true
	if m.syncTest {
		res := executePlanRequest(req)
		m.applyPlanResult(ctx, w, res)
		return
	}
	done := make(chan minerPlanResult, 1)
	m.planCh = done
	go func() {
		if err := supervise.Run(slog.Default(), "diamondminer.plan", func() error {
			done <- executePlanRequest(req)
			return nil
		}); err != nil {
			done <- minerPlanResult{
				gen:       req.gen,
				start:     req.start,
				dimension: req.dimension,
				kind:      req.kind,
				failure:   miner.PlanNoSafeRoute,
				ores:      req.ores,
				goal:      req.goal,
			}
		}
	}()
}

func (m *DiamondMiner) canPlan() bool { return !m.planPending && m.planCh == nil }

func (m *DiamondMiner) pollPlanResult(ctx Ctx, w *World) {
	select {
	case res := <-m.planCh:
		m.planCh = nil
		m.applyPlanResult(ctx, w, res)
	default:
	}
}

func (m *DiamondMiner) applyPlanResult(ctx Ctx, w *World, res minerPlanResult) {
	if res.gen != m.planGen {
		return // stale result discarded
	}
	m.planPending = false
	if res.dimension != w.Self.Dimension || res.start != selfFeetPos(w) {
		m.stopPlan(ctx, w)
		return
	}
	if res.ok && len(res.plan.Steps) > 0 {
		slog.Debug("miner plan", "kind", res.kind, "via", res.via, "start", res.start, "target", res.plan.Target,
			"steps", len(res.plan.Steps), "cost", res.plan.Cost, "expanded", res.plan.Expanded, "first", res.plan.Steps[0])
		m.plan = res.plan
		m.planKind = res.kind
		m.stepIdx = 0
		m.lastProgressTick = m.tickCount
		if res.via == "frontier" || res.via == "escape-tunnel" {
			m.sv.recoveryReason = res.via
		} else if res.kind == minerPlanOre && (m.sv.recoveryReason == "frontier" || m.sv.recoveryReason == "escape-tunnel" || m.sv.recoveryReason == "no-target-rotate") {
			m.sv.recoveryReason = ""
		}
		switch miner.PlanFailure(m.sv.recoveryReason) {
		case miner.PlanInvalidStart, miner.PlanBudgetExhausted, miner.PlanUnknownTerrain, miner.PlanNoSafeRoute:
			m.sv.recoveryReason = "" // it found a way
		}
		if res.kind == minerPlanExplore {
			m.exploreTurns, m.chunkWaits = 0, 0
		} else {
			m.oreFails = 0
		}
		return
	}

	// Plan failed.
	slog.Debug("miner plan failed", "kind", res.kind, "failure", res.failure, "start", res.start, "ores", len(res.ores), "goal", res.goal)
	if res.failure != miner.PlanOK && !m.sv.packetRecovering && !m.sv.manualYielded {
		m.sv.recoveryReason = string(res.failure)
	}
	m.stopPlan(ctx, w)
	switch res.kind {
	case minerPlanReturn:
		// Fall back to reversing our breadcrumbs when A* home cannot reach (e.g. unloaded chunks).
		if steps := m.breadcrumbSteps(selfFeetPos(w), 0); len(steps) > 0 {
			m.plan = miner.Plan{Steps: steps, Target: steps[len(steps)-1].Feet}
			m.planKind = minerPlanReturn
			m.stepIdx = 0
			m.lastProgressTick = m.tickCount
			return
		}
	case minerPlanOre:
		// Unreachable ores are blacklisted after a few tries (recordTargetFailure); that alone must
		// not halt the run: the next tick plans other ores or explores (live 2026-11-26).
		for _, ore := range res.ores {
			m.recordTargetFailure(ore)
			if !m.area.active && (res.failure == miner.PlanBudgetExhausted || res.failure == miner.PlanNoSafeRoute) {
				f := m.targetFails[ore] // the same search from here gives the same answer
				f.count = minerMaxTargetFails
				m.targetFails[ore] = f
			}
		}
		if m.oreFails++; m.oreFails >= minerOrePlanFails && !m.area.active {
			m.oreFails, m.oreRest = 0, m.tickCount+minerOreRestTicks
		}
		return
	case minerPlanExplore:
		if m.area.active {
			// Mark floor cell below unreachable walk goal so areaFillWalkGoals moves on.
			m.area.fill.places.skip(protocol.BlockPos{res.goal.X, res.goal.Y - 1, res.goal.Z}, m.tickCount+areaFillSkipBackoff)
			m.area.fill.places.skip(protocol.BlockPos{res.goal.X, res.goal.Y, res.goal.Z}, m.tickCount+areaFillSkipBackoff)
			return
		}
		// Chunks ahead not loaded yet (common on Realms): wait for them before calling it a dead end.
		if res.failure == miner.PlanUnknownTerrain && m.chunkWaits < minerChunkWaitTries {
			m.chunkWaits++
			m.chunkWaitTil = m.tickCount + minerChunkWaitTicks
			m.lastProgressTick = m.tickCount
			return
		}
		m.chunkWaits = 0
		// Blocked this way (lava, bedrock, unknown chunks): turn 90° and try again; only all four
		// directions failing counts as a failure.
		m.exploreDir = miner.Pos{X: -m.exploreDir.Z, Z: m.exploreDir.X}
		if m.exploreTurns++; m.exploreTurns < 4 {
			return
		}
		m.exploreTurns = 0
	}

	m.consecutiveFailures++
	if m.consecutiveFailures >= minerMaxConsecutiveFails {
		if m.keepRunning != nil && m.keepRunning.Value && !m.area.active {
			m.autoRecoverRun(ctx, w, fmt.Sprintf("plan failures (%d)", m.consecutiveFailures))
			return
		}
		m.halt(ctx, w, fmt.Sprintf("gave up after %d failed tries in a row", m.consecutiveFailures))
	}
}

func executePlanRequest(req minerPlanRequest) minerPlanResult {
	res := minerPlanResult{
		gen:       req.gen,
		start:     req.start,
		dimension: req.dimension,
		kind:      req.kind,
		ores:      req.ores,
		goal:      req.goal,
	}
	timing := func(blockName string) int {
		pick := req.effPick
		if miner.Classify(blockName) == miner.Ore && req.fortuneOnOre && req.hasFortPick {
			pick = req.fortPick
		}
		ticks, ok := breakTicksFor(req.snapWorld, blockName, pick)
		if !ok {
			return -1
		}
		return ticks
	}
	req.opts.Blocked, req.opts.Steep = noFooting(req.floors), tooSteep(req.floors)
	baseGrid := miner.NewCachedGrid(req.blockAt, timing)
	var g miner.Grid = baseGrid
	if len(req.skip) > 0 {
		g = &penalisedGrid{CachedGrid: baseGrid, skip: req.skip}
	}

	switch req.kind {
	case minerPlanOre:
		maxDist := req.maxOreDist
		if maxDist <= 0 {
			maxDist = 48
		}
		out := miner.PlanOresBounded(g, req.start, req.startDir, req.ores, maxDist, req.opts)
		res.plan, res.failure = out.Plan, out.Failure
		if out.Failure == miner.PlanOK && len(out.Plan.Steps) > 0 {
			res.ok, res.via = true, "ores"
		}
	case minerPlanReturn:
		res.plan, res.ok = miner.PlanTo(g, req.start, req.startDir, req.goal, req.opts)
		if res.ok {
			res.via = "return"
		} else {
			res.failure = miner.PlanNoSafeRoute
		}
	case minerPlanExplore:
		budget := req.opts.MaxExpansions
		const escapeReserve = 64
		frontierReserve := min(4000, max(0, budget-escapeReserve)/4)
		exploreBudget := max(0, budget-frontierReserve-escapeReserve)

		if exploreBudget > 0 {
			eOpts := req.opts
			eOpts.MaxExpansions = exploreBudget
			res.plan, res.ok = miner.PlanTo(g, req.start, req.startDir, req.goal, eOpts)
			budget = max(0, budget-res.plan.Expanded)
			exploreBudget = max(0, exploreBudget-res.plan.Expanded)
			if res.ok {
				res.via = "explore"
			}
		}
		if !res.ok && exploreBudget > 0 {
			// Fall back to shorter distances along the same heading if the far cell is blocked/unloaded.
			for _, dist := range []int32{8, 4} {
				if exploreBudget <= 0 {
					break
				}
				gy := req.targetY
				if req.start.Y-gy > dist {
					gy = req.start.Y - dist
				} else if gy-req.start.Y > dist {
					if req.opts.AllowStepUp {
						gy = req.start.Y + dist
					} else {
						gy = req.start.Y
					}
				} else if gy > req.start.Y && !req.opts.AllowStepUp {
					gy = req.start.Y
				}
				alt := miner.Pos{
					X: req.start.X + req.startDir.X*dist,
					Y: gy,
					Z: req.start.Z + req.startDir.Z*dist,
				}
				eOpts := req.opts
				eOpts.MaxExpansions = exploreBudget
				p, ok := miner.PlanTo(g, req.start, req.startDir, alt, eOpts)
				budget = max(0, budget-p.Expanded)
				exploreBudget = max(0, exploreBudget-p.Expanded)
				if ok {
					res.plan, res.ok, res.via = p, true, "explore"
					break
				}
			}
		}
		if !res.ok && exploreBudget > 0 && req.opts.CoveredTunnel {
			// Cave-bypass candidates: try lateral (left/right) and vertical offsets around a cave.
			left := miner.Pos{X: -req.startDir.Z, Z: req.startDir.X}
			if left == (miner.Pos{}) {
				left = miner.Pos{X: 0, Z: 1}
			}
			offsets := [][3]int32{
				{8, 4, 0}, {8, -4, 0}, {4, 4, 0}, {4, -4, 0},
				{8, 0, -2}, {8, 0, 2}, {6, 4, -2}, {6, -4, -2},
				{0, 6, 0}, {0, -6, 0},
			}
			for _, off := range offsets {
				if exploreBudget <= 0 {
					break
				}
				if off[2] > 0 && !req.opts.AllowStepUp {
					continue
				}
				gy := max(int32(-60), min(int32(-16), req.start.Y+off[2]))
				alt := miner.Pos{
					X: req.start.X + req.startDir.X*off[0] + left.X*off[1],
					Y: gy,
					Z: req.start.Z + req.startDir.Z*off[0] + left.Z*off[1],
				}
				eOpts := req.opts
				eOpts.MaxExpansions = min(exploreBudget, 2500)
				p, ok := miner.PlanTo(g, req.start, req.startDir, alt, eOpts)
				budget = max(0, budget-p.Expanded)
				exploreBudget = max(0, exploreBudget-p.Expanded)
				if ok {
					res.plan, res.ok, res.via = p, true, "explore"
					break
				}
			}
		}
		if !res.ok && budget > escapeReserve {
			fOpts := req.opts
			fOpts.MaxExpansions = min(4000, budget-escapeReserve)
			out := miner.PlanFrontier(g, req.start, req.startDir, fOpts, miner.FrontierOptions{
				RecentVisits: req.recentVisits,
			})
			budget = max(0, budget-out.Plan.Expanded)
			if out.Failure == miner.PlanOK && len(out.Plan.Steps) > 0 {
				res.plan, res.ok, res.via = out.Plan, true, "frontier"
			} else {
				res.failure = out.Failure
			}
		}
		if !res.ok && budget > 0 {
			escOpts := req.opts
			escOpts.MaxExpansions = min(escapeReserve, budget)
			out := miner.PlanEscapeTunnel(g, req.start, req.startDir, escOpts, req.recentVisits)
			if out.Failure == miner.PlanOK && len(out.Plan.Steps) > 0 {
				res.plan, res.ok, res.via = out.Plan, true, "escape-tunnel"
			} else if res.failure == miner.PlanOK || res.failure == miner.PlanNoSafeRoute {
				res.failure = out.Failure
			}
		}
	}
	return res
}

type penalisedGrid struct {
	*miner.CachedGrid
	skip map[miner.Pos]struct{}
}

// Class forbids digging skip cells. Cells that are already open stay walkable: once dug (often by
// the very step that tripped the watchdog) the player may be standing in them.
func (g *penalisedGrid) Class(p miner.Pos) miner.Class {
	c := g.CachedGrid.Class(p)
	if _, blocked := g.skip[p]; blocked && c != miner.Air && c != miner.Passable {
		return miner.Avoid
	}
	return c
}

type liveWorldGrid struct{ w *World }

func (g liveWorldGrid) Class(p miner.Pos) miner.Class {
	name, ok := g.w.Block(p.X, p.Y, p.Z)
	if !ok {
		return miner.Unknown
	}
	return miner.Classify(name)
}

func (g liveWorldGrid) BreakTicks(miner.Pos) int { return 0 }

func safeToDigLive(w *World, p miner.Pos) bool {
	return miner.SafeToDig(liveWorldGrid{w: w}, p)
}

func snapshotWorldForTiming(w *World, effPick, fortPick protocol.ItemInstance) *World {
	snap := &World{
		Self:      w.Self,
		ItemNames: make(map[int32]string, 2),
		Effects:   make(map[int32]EffectState, len(w.Effects)),
		Armour:    append([]protocol.ItemInstance(nil), w.Armour...),
	}
	if effPick.Stack.NetworkID != 0 {
		snap.ItemNames[effPick.Stack.NetworkID] = w.ItemName(effPick)
	}
	if fortPick.Stack.NetworkID != 0 {
		snap.ItemNames[fortPick.Stack.NetworkID] = w.ItemName(fortPick)
	}
	for k, v := range w.Effects {
		snap.Effects[k] = v
	}
	if playerUnderwater(w) {
		snap.BlockAt = func(x, y, z int32) (string, bool) { return "minecraft:water", true }
	}
	return snap
}
