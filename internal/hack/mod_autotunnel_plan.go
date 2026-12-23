package hack

import (
	"container/heap"
	"fmt"
	"math"
	"strings"

	"mcproxy/internal/miner"
)

// Choosing the next cells to dig.

func (m *AutoTunnel) waitUnloadedOrHalt(ctx Ctx, w *World, reason string) {
	m.walking = false
	if !m.chunkWaiting {
		m.chunkWaiting = true
		m.chunkWaitSince = m.tickCount
	}
	m.statusNote = "waiting for chunks ahead"
	if m.tickCount-m.chunkWaitSince >= tunnelChunkWaitTicks {
		m.halt(ctx, w, reason, false)
	}
}

func (m *AutoTunnel) planNextStep(ctx Ctx, w *World, cur miner.Pos) {
	if m.debrisMode {
		if m.planDebrisRoute(ctx, w, cur) {
			return
		}
		m.recenterLane(cur) // no debris reachable: explore straight on from here
	}
	next := tunnelAdd(cur, m.dir)

	// Centerline check includes full forward lookahead out to lava_margin.
	reason := m.inspectTunnelStep(w, cur, next, m.dir, true)
	if reason == "" {
		m.chunkWaiting = false
		floorName, _ := w.Block(next.X, next.Y-1, next.Z)
		m.route = []tunnelStep{{
			Feet:   next,
			Dir:    m.dir,
			Bridge: !tunnelSupports(miner.Classify(floorName)),
		}}
		return
	}
	if isUnloadedReason(reason) && !m.detour.Value {
		m.waitUnloadedOrHalt(ctx, w, reason)
		return
	}
	if !m.detour.Value {
		m.halt(ctx, w, reason, true)
		return
	}

	route, ok := m.planTunnelRoute(w, cur)
	if !ok {
		if isUnloadedReason(reason) {
			m.waitUnloadedOrHalt(ctx, w, reason)
			return
		}
		if m.debrisMode && m.length.Value == 0 && m.turnAround(ctx, w, cur, reason) {
			return
		}
		m.halt(ctx, w, fmt.Sprintf("%s — no safe detour within ±%d blocks", reason, m.detourRange.Value), true)
		return
	}
	m.chunkWaiting = false
	m.detours++
	m.route = route
	m.statusNote = fmt.Sprintf("detouring around %s (%d steps)", reason, len(route))
	if ctx != nil {
		_ = ctx.Say(fmt.Sprintf("§eTunnel:§r detouring around %s (%d steps)", reason, len(route)))
	}
}

// recenterLane moves the tunnel's centre line sideways onto cur, keeping forward progress,
// so detours are searched around where the player is, not where the run started.
func (m *AutoTunnel) recenterLane(cur miner.Pos) {
	fwd := int32(m.forwardOffset(cur))
	m.origin = miner.Pos{X: cur.X - m.dir.X*fwd, Y: m.origin.Y, Z: cur.Z - m.dir.Z*fwd}
}

// turnAround lets an endless debris run turn left or right when the way ahead is blocked
// (a cave or lava field) instead of stopping. Backward is never safe: it is the dug tunnel.
func (m *AutoTunnel) turnAround(ctx Ctx, w *World, cur miner.Pos, reason string) bool {
	oldDir, oldOrigin := m.dir, m.origin
	for _, d := range []miner.Pos{{X: -oldDir.Z, Z: oldDir.X}, {X: oldDir.Z, Z: -oldDir.X}} {
		m.dir, m.origin = d, miner.Pos{X: cur.X, Y: oldOrigin.Y, Z: cur.Z}
		var route []tunnelStep
		next := tunnelAdd(cur, d)
		if m.inspectTunnelStep(w, cur, next, d, true) == "" {
			floorName, _ := w.Block(next.X, next.Y-1, next.Z)
			route = []tunnelStep{{Feet: next, Dir: d, Bridge: !tunnelSupports(miner.Classify(floorName))}}
		} else if r, ok := m.planTunnelRoute(w, cur); ok {
			route = r
		} else {
			continue
		}
		m.chunkWaiting = false
		m.detours++
		m.route = route
		m.statusNote = fmt.Sprintf("turned %s around %s", dirLabel(d.X, d.Z), reason)
		if ctx != nil {
			_ = ctx.Say(fmt.Sprintf("§eTunnel:§r turning %s around %s", dirLabel(d.X, d.Z), reason))
		}
		return true
	}
	m.dir, m.origin = oldDir, oldOrigin
	return false
}

func isUnloadedReason(reason string) bool {
	return strings.Contains(reason, "unloaded")
}

// planDetour finds the lowest-cost safe horizontal detour at cur.Y staying within ±detour_range
// laterally of the tunnel centerline, reaching forward progress past the hazard (preferring
// return to centerline lat==0).
func (m *AutoTunnel) planTunnelRoute(w *World, cur miner.Pos) ([]tunnelStep, bool) {
	curFwd := m.forwardOffset(cur)
	minFwd := curFwd - 1
	maxFwd := curFwd + m.detourRange.Value + 4
	maxLat := m.detourRange.Value

	type dNode struct {
		pos    miner.Pos
		dir    miner.Pos
		cost   int
		parent int
		bridge bool
	}
	nodes := []dNode{{pos: cur, dir: m.dir, parent: -1}}
	bestCost := map[miner.Pos]int{cur: 0}
	queue := &routeQueue{{idx: 0}} // cheapest first

	goalIdx := -1
	goalScore := math.MaxInt

	// Target at least 2 forward blocks past cur (or 1 if length stops sooner), preferring lat==0.
	wantFwd := curFwd + 2
	if m.length.Value > 0 && curFwd+1 >= m.length.Value {
		wantFwd = m.length.Value
	}

	latDir := miner.Pos{X: -m.dir.Z, Z: m.dir.X}
	// Candidate move order: forward first, then lateral left/right, then backward.
	dirs := [4]miner.Pos{m.dir, latDir, {X: -latDir.X, Z: -latDir.Z}, {X: -m.dir.X, Z: -m.dir.Z}}

	for queue.Len() > 0 && len(nodes) < tunnelMaxDetourNodes {
		idx := heap.Pop(queue).(routeItem).idx
		n := nodes[idx]
		if n.cost > bestCost[n.pos] {
			continue
		}

		fwd := m.forwardOffset(n.pos)
		lat := m.lateralOffset(n.pos)
		if idx != 0 && fwd >= wantFwd {
			// Prefer returning to centerline, then lower cost, provided the next straight step is also safe
			// (or we just reached wantFwd safely).
			nextClear := m.inspectTunnelStep(w, n.pos, tunnelAdd(n.pos, m.dir), m.dir, true) == ""
			score := n.cost
			if lat != 0 {
				score += 40 + absInt(lat)*12
			}
			if !nextClear {
				score += 200
			}
			if score < goalScore {
				goalScore = score
				goalIdx = idx
			}
			if lat == 0 && nextClear {
				break
			}
		}

		for _, d := range dirs {
			np := tunnelAdd(n.pos, d)
			if nf, nl := m.forwardOffset(np), m.lateralOffset(np); nf < minFwd || nf > maxFwd || absInt(nl) > maxLat {
				continue
			}
			if m.inspectTunnelStep(w, n.pos, np, d, false) != "" {
				continue
			}
			stepCost, bridge, ok := m.stepEstimateCost(w, np)
			if !ok {
				continue
			}
			if d != n.dir {
				stepCost += 4
			}
			nc := n.cost + stepCost
			if prev, seen := bestCost[np]; seen && prev <= nc {
				continue
			}
			bestCost[np] = nc
			heap.Push(queue, routeItem{cost: nc, idx: len(nodes)})
			nodes = append(nodes, dNode{pos: np, dir: d, cost: nc, parent: idx, bridge: bridge})
		}
	}

	if goalIdx < 0 {
		return nil, false
	}
	var rev []tunnelStep
	for id := goalIdx; id > 0; id = nodes[id].parent {
		n := nodes[id]
		rev = append(rev, tunnelStep{Feet: n.pos, Dir: n.dir, Bridge: n.bridge})
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev, len(rev) > 0
}

type routeItem struct{ cost, idx int }

// routeQueue is a min-heap of route search nodes by cost.
type routeQueue []routeItem

func (q routeQueue) Len() int           { return len(q) }
func (q routeQueue) Less(i, j int) bool { return q[i].cost < q[j].cost }
func (q routeQueue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *routeQueue) Push(x any)        { *q = append(*q, x.(routeItem)) }
func (q *routeQueue) Pop() any {
	old := *q
	it := old[len(old)-1]
	*q = old[:len(old)-1]
	return it
}

func (m *AutoTunnel) stepEstimateCost(w *World, p miner.Pos) (cost int, bridge bool, ok bool) {
	cost = 5 // base walk ticks
	floorName, fOk := w.Block(p.X, p.Y-1, p.Z)
	if !fOk {
		return 0, false, false
	}
	if !tunnelSupports(miner.Classify(floorName)) {
		bridge = true
		cost += 25 // prefer solid-ground detours over bridging gaps
	}
	for _, cell := range [2]miner.Pos{tunnelAbove(p, 1), p} {
		name, okB := w.Block(cell.X, cell.Y, cell.Z)
		if !okB {
			return 0, false, false
		}
		if tunnelClear(miner.Classify(name)) {
			continue
		}
		slot, status := tunnelToolFor(w, name, m.pickReserve.Value)
		if status != "" || slot < 0 || slot >= len(w.Inventory) {
			return 0, false, false
		}
		if strings.TrimPrefix(name, "minecraft:") == "ancient_debris" {
			continue // mined anyway: its long break must not make body debris look farther than ceiling debris
		}
		ticks, known := breakTicksFor(w, name, w.Inventory[slot])
		if !known {
			return 0, false, false
		}
		cost += ticks
	}
	return cost, bridge, true
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
