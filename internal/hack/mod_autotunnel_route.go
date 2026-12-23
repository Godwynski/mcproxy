package hack

import (
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"mcproxy/internal/miner"
	"mcproxy/internal/supervise"
	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Ancient Debris mode plans covered 3D routes (up, down and around) to the nearest safe debris in the
// whole cached area, instead of tunneling at one height and only seeing what the tunnel passes.
const (
	debrisScanRadius  = 64    // Ancient Debris this close, in any direction, is a target
	debrisRescanTicks = 40    // look again for debris (and nearer ones) every 2 s
	debrisPlanGoals   = 24    // nearest debris handed to one route search
	debrisPlanBudget  = 30000 // route search expansions (~1 s off the tick); a failed search retries after debrisRetryTicks
	debrisRouteMinY   = 5     // feet stay above the Nether's bedrock floor ...
	debrisRouteMaxY   = 119   // ... and below its bedrock roof
)

var (
	debrisHashes = xray.ResolveBlockHashes("ancient_debris")
	lavaHashes   = xray.ResolveBlockHashes("lava")
)

type blockLookup func(x, y, z int32) (string, bool)

// rescanDebris refreshes the debris and lava found in the chunk cache around the player, and asks for
// a new plan when a debris nearer than the current goal shows up.
func (m *AutoTunnel) rescanDebris(w *World, cur miner.Pos) {
	if m.debrisScanAt > m.tickCount || w.ScanBlocksNear == nil {
		return
	}
	m.debrisScanAt = m.tickCount + debrisRescanTicks
	prunePosSet(m.debrisSeen, cur, 128)
	prunePosMapUntil(m.debrisSkip, cur, 128, m.tickCount)
	scan := func(r int32, hashes map[uint32]bool) []BlockHit {
		return w.ScanBlocksNear(w.Self.Dimension, float32(cur.X)+0.5, float32(cur.Y)+0.5, float32(cur.Z)+0.5, float32(r),
			func(id uint32) bool { return hashes[id] })
	}
	m.debrisIdx = miner.OreIndex{}
	for _, h := range scan(debrisScanRadius, debrisHashes) {
		m.debrisIdx.Add(miner.Pos{X: h.X, Y: h.Y, Z: h.Z})
	}
	m.lavaIdx = map[[2]int32][]int32{}
	for _, h := range scan(debrisScanRadius+tunnelLavaCrowdRadius+2, lavaHashes) {
		k := [2]int32{h.X, h.Z}
		m.lavaIdx[k] = append(m.lavaIdx[k], h.Y)
	}
	m.lavaIdxOn = true
	if m.hasGoal {
		near := m.debrisIdx.Nearest(cur, 1, debrisScanRadius, m.debrisSkipped)
		if len(near) > 0 && dist2(near[0], cur) < dist2(m.goal, cur) {
			m.replan = true
		}
	}
}

func dist2(a, b miner.Pos) int64 {
	dx, dy, dz := int64(a.X-b.X), int64(a.Y-b.Y), int64(a.Z-b.Z)
	return dx*dx + dy*dy + dz*dz
}

func (m *AutoTunnel) debrisSkipped(p miner.Pos) bool {
	until, ok := m.debrisSkip[p]
	return ok && m.tickCount < until
}

// debrisPlan is one finished route search.
type debrisPlan struct {
	start miner.Pos
	ores  []miner.Pos
	out   miner.PlanOutcome
}

// planDebrisRoute plans a covered route to the nearest (cheapest to reach) safe Ancient Debris. The
// search runs off the tick on snapshots (a hopeless one can take a second or two); meanwhile the
// player waits and true is returned with no route yet.
func (m *AutoTunnel) planDebrisRoute(ctx Ctx, w *World, cur miner.Pos) bool {
	if m.planCh != nil {
		select {
		case res := <-m.planCh:
			m.planCh = nil
			if res.start == cur {
				return m.applyDebrisPlan(ctx, res)
			}
		default:
			m.walking = false
			m.lastProgressTick = m.tickCount
			m.statusNote = "planning a route to Ancient Debris"
			return true
		}
	}
	ores := m.debrisCandidates(ctx, w, cur)
	if len(ores) == 0 {
		return false
	}
	s, dir := m.planSearch(w), m.lastDir
	run := func() debrisPlan {
		return debrisPlan{start: cur, ores: ores, out: miner.PlanOresBounded(s.grid(), cur, dir, ores, debrisScanRadius, s.options())}
	}
	if w.BlockIDsSub == nil || !m.lavaIdxOn { // no chunk snapshots or lava index to read off the tick (tests)
		return m.applyDebrisPlan(ctx, run())
	}
	ch := make(chan debrisPlan, 1)
	m.planCh = ch
	go func() {
		if err := supervise.Run(slog.Default(), "autotunnel.route", func() error {
			ch <- run()
			return nil
		}); err != nil {
			ch <- debrisPlan{start: cur, ores: ores, out: miner.PlanOutcome{Failure: miner.PlanNoSafeRoute}}
		}
	}()
	m.walking = false
	m.statusNote = "planning a route to Ancient Debris"
	return true
}

// debrisCandidates lists the nearest debris worth a route search and approves the lava to plug for them.
func (m *AutoTunnel) debrisCandidates(ctx Ctx, w *World, cur miner.Pos) []miner.Pos {
	clear(m.plugOK)
	m.skipHold = true // count them all first
	defer func() { m.skipHold = false; m.saySkipped(ctx) }()
	var ores []miner.Pos
	for _, d := range m.debrisIdx.Nearest(cur, debrisPlanGoals*2, debrisScanRadius, m.debrisSkipped) {
		if !isAncientDebris(w, d) {
			m.debrisIdx.Remove(d)
			continue
		}
		if m.length.Value > 0 && m.forwardOffset(d) > m.length.Value {
			continue
		}
		plugs, why := debrisPlugs(w, d)
		if why != "" {
			m.skipDebris(ctx, d, why, true)
			continue
		}
		for _, l := range plugs {
			m.plugOK[l] = d
		}
		if ores = append(ores, d); len(ores) == debrisPlanGoals {
			break
		}
	}
	return ores
}

func (m *AutoTunnel) applyDebrisPlan(ctx Ctx, res debrisPlan) bool {
	cur, ores, out := res.start, res.ores, res.out
	if out.Failure == miner.PlanInvalidStart {
		slog.Info("autotunnel: not standing in a cell a route can start from", "at", cur)
		clear(m.plugOK)
		return false
	}
	if out.Failure != miner.PlanOK || len(out.Plan.Steps) == 0 {
		why := string(out.Failure)
		if why == "" { // we already stand where it is in reach, but the shell dig would not open it
			why, ores = "cannot dig it safely from here", []miner.Pos{out.Plan.Target}
		}
		slog.Info("autotunnel: no covered route to Ancient Debris", "from", cur, "debris", len(ores), "nearest", ores[0], "why", why, "expanded", out.Plan.Expanded)
		for _, d := range ores {
			m.skipDebris(ctx, d, why, false)
		}
		clear(m.plugOK)
		return false
	}
	route := make([]tunnelStep, len(out.Plan.Steps))
	for i, s := range out.Plan.Steps {
		route[i] = tunnelStep{Feet: s.Feet, Dir: s.Dir, Kind: s.Kind, Planned: true}
	}
	m.route, m.replan, m.chunkWaiting = route, false, false
	slog.Info("autotunnel: route to Ancient Debris", "from", cur, "debris", out.Plan.Target, "steps", len(route),
		"cost", out.Plan.Cost, "expanded", out.Plan.Expanded, "candidates", len(ores))
	m.headFor(ctx, out.Plan.Target, len(route))
	return true
}

// debrisSearch is everything a route search reads: live for re-checking a step on the tick, or
// snapshots for a search running off it.
type debrisSearch struct {
	look    blockLookup
	floors  *World // block shapes only
	timing  *World // tools and effects for break times
	reserve int
	walked  map[miner.Pos]bool
	crowd   func(miner.Pos) int // lava around a feet cell (see tunnelLavaCrowdMax)
}

func (m *AutoTunnel) liveSearch(w *World) debrisSearch {
	look := m.overlay(m.liveBlock(w))
	return debrisSearch{look: look, floors: &World{BlockAt: look, BlockStateAt: w.BlockStateAt}, timing: w, reserve: m.pickReserve.Value, walked: m.walked,
		crowd: func(p miner.Pos) int { return m.lavaAround(w, p, tunnelLavaCrowdRadius, -2, tunnelLavaOverhead) }}
}

func (m *AutoTunnel) planSearch(w *World) debrisSearch {
	s := m.liveSearch(w)
	if !m.lavaIdxOn {
		return s
	}
	plug, idx := maps.Clone(m.plugOK), m.lavaIdx // the index map is replaced on rescan, never changed
	s.look = plugOverlay(plug, minerBlockLookup(w))
	s.floors = &World{BlockAt: s.look, BlockStateAt: w.BlockStateAt}
	s.timing = snapshotTunnelWorld(w)
	prunePosSet(m.walked, selfFeetPos(w), 128)
	s.walked = maps.Clone(m.walked)
	s.crowd = func(p miner.Pos) int { return countLava(idx, plug, p, tunnelLavaCrowdRadius, -2, tunnelLavaOverhead) }
	return s
}

// snapshotTunnelWorld copies what break times read: the hotbar, its item names and the effects.
func snapshotTunnelWorld(w *World) *World {
	s := &World{Self: w.Self, Inventory: slices.Clone(w.Inventory), ItemNames: map[int32]string{},
		Effects: maps.Clone(w.Effects), Armour: slices.Clone(w.Armour)}
	s.Self.OnGround, s.Self.InputData = true, protocol.InputFlags{} // dug standing, never mid-jump
	for _, it := range s.Inventory[:min(9, len(s.Inventory))] {
		if id := it.Stack.NetworkID; id != 0 {
			s.ItemNames[id] = w.ItemName(it)
		}
	}
	return s
}

// overlay makes lava approved for plugging read as bedrock: a wall the route never digs, which
// plugNextTo fills before any block next to it is opened.
func (m *AutoTunnel) overlay(look blockLookup) blockLookup { return plugOverlay(m.plugOK, look) }

func plugOverlay(plug map[miner.Pos]miner.Pos, look blockLookup) blockLookup {
	return func(x, y, z int32) (string, bool) {
		if _, ok := plug[miner.Pos{X: x, Y: y, Z: z}]; ok {
			return "minecraft:bedrock", true
		}
		return look(x, y, z)
	}
}

func (s debrisSearch) grid() *miner.CachedGrid {
	return miner.NewCachedGrid(s.look, func(name string) int {
		if strings.TrimPrefix(name, "minecraft:") == "ancient_debris" {
			return 0 // mined on the way for free: never a reason to go around it
		}
		slot, why := tunnelToolFor(s.timing, name, s.reserve)
		if why != "" {
			return -1
		}
		ticks, ok := breakTicksFor(s.timing, name, s.timing.Inventory[slot])
		if !ok {
			return -1
		}
		return max(0, ticks-1) // an instant break still takes its tick
	})
}

func (s debrisSearch) options() miner.Options {
	o := miner.DefaultOptions()
	o.MaxExpansions, o.HeuristicWeight = debrisPlanBudget, 1.5 // within 1.5x of the cheapest route, far fewer expansions
	o.MinY, o.MaxY = debrisRouteMinY, debrisRouteMaxY
	o.CoveredTunnel, o.Walked = true, s.walked // goals: debris in the body (columnDig takes the ones overhead)
	blocked := map[miner.Pos]bool{}
	o.Steep = tooSteep(s.floors)
	o.Blocked = func(feet miner.Pos) bool {
		b, seen := blocked[feet]
		if !seen {
			b = s.blocked(feet)
			blocked[feet] = b
		}
		return b
	}
	return o
}

// blocked reports a feet cell a route must never stand in: soul sand or a fence underfoot (it slows the player or
// desyncs the walk), lava up to tunnelLavaOverhead+1 above, or too much lava around.
func (s debrisSearch) blocked(feet miner.Pos) bool {
	if name, _ := s.look(feet.X, feet.Y-1, feet.Z); strings.TrimPrefix(name, "minecraft:") == "soul_sand" || noFooting(s.floors)(feet) {
		return true
	}
	for dy := int32(2); dy <= tunnelLavaOverhead+1; dy++ {
		if name, _ := s.look(feet.X, feet.Y+dy, feet.Z); isLava(name) {
			return true
		}
	}
	return s.crowd(feet) > tunnelLavaCrowdMax
}

// stepPlanned digs and walks one step of a planned debris route, re-checked against the world as it is
// now. Anything that makes it unsafe drops the route, and the next tick plans a new one.
func (m *AutoTunnel) stepPlanned(ctx Ctx, w *World, p *packet.PlayerAuthInput, feet miner.Pos, step tunnelStep) {
	if m.airborne() { // mid-jump or mid-drop: the feet cell is not a real standing cell yet
		return
	}
	dy := map[miner.StepKind]int32{miner.Flat: 0, miner.Up: 1, miner.Down: -1}[step.Kind]
	if m.walking && step.midStep(feet) {
		return
	}
	if abs32(step.Feet.X-feet.X)+abs32(step.Feet.Z-feet.Z) != 1 || step.Feet.Y-feet.Y != dy {
		m.route, m.walking = nil, false
		return
	}
	live := m.liveSearch(w)
	dig, ok := miner.CheckStep(live.grid(), feet, step.minerStep(), live.options())
	if !ok {
		m.dropRoute(ctx, step.Feet, "the way there is no longer safe")
		return
	}
	// Ancient Debris last, so its drop falls into the cell already opened under it.
	slices.SortStableFunc(dig, func(a, b miner.Pos) int {
		da, db := isAncientDebris(w, a), isAncientDebris(w, b)
		switch {
		case da == db:
			return 0
		case db:
			return -1
		}
		return 1
	})
	for _, c := range dig {
		m.walking = false
		if blockCenterDist(p.Position, protocol.BlockPos{c.X, c.Y, c.Z}) > maxBlockReach {
			m.dropRoute(ctx, c, "out of reach")
			return
		}
		if lava, ok := m.plugNextTo(w, c); ok {
			m.beginPlug(ctx, w, c, lava)
			return
		}
		if lavaTouches(w, c) {
			m.dropRoute(ctx, c, "lava touches it")
			return
		}
		name, _ := w.Block(c.X, c.Y, c.Z)
		m.startBreakCell(ctx, w, p, c, name)
		m.syncWorldState(w)
		return
	}
	m.walking = true
	m.chunkWaiting = false
	m.statusNote = fmt.Sprintf("heading to Ancient Debris at %d %d %d, %d steps left", m.goal.X, m.goal.Y, m.goal.Z, len(m.route))
	m.syncWorldState(w)
}

func (m *AutoTunnel) airborne() bool { return m.pup != nil && m.pup.engaged && !m.pup.body.onGround }

// midStep reports feet on a block edge in the middle of the step (up: landed with the centre still over
// the lower cell; down: centre over the lower cell, not dropped yet): neither end of it, keep walking.
func (s tunnelStep) midStep(feet miner.Pos) bool {
	switch s.Kind {
	case miner.Up:
		return feet == tunnelAdd(s.Feet, miner.Pos{X: -s.Dir.X, Z: -s.Dir.Z})
	case miner.Down:
		return feet == tunnelAbove(s.Feet, 1)
	}
	return false
}

func (s tunnelStep) minerStep() miner.Step { return miner.Step{Feet: s.Feet, Kind: s.Kind, Dir: s.Dir} }

// liveBlock reads the world as it is now (planning uses one chunk snapshot instead).
func (m *AutoTunnel) liveBlock(w *World) blockLookup {
	return func(x, y, z int32) (string, bool) { return w.Block(x, y, z) }
}

// dropRoute gives up the current route; its debris waits debrisRetryTicks before it is tried again.
func (m *AutoTunnel) dropRoute(ctx Ctx, at miner.Pos, why string) {
	slog.Info("autotunnel: dropped route to Ancient Debris", "debris", m.goal, "at", at, "why", why)
	if m.hasGoal {
		m.skipDebris(ctx, m.goal, "", false)
	}
	m.route, m.walking, m.hasGoal = nil, false, false
}
