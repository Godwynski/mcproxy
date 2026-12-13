package miner

import "math"

type Options struct {
	MaxExpansions                            int
	TurnPenalty, StepUpPenalty, WaterPenalty int
	AllowStepUp                              bool
	MinY, MaxY                               int32
	WalkTicks                                int
	HeuristicWeight     float64 // Zero uses 1.0. Values above 1 trade optimality for search speed.
	HorizontalHeuristic bool    // Use only horizontal travel cost as a benchmark baseline.
	Unsafe              bool    // Permit digging next to fluids, under falling blocks, and along unknown edges.
	ReachBelow          int32   // Extra cells below each target ore to treat as reachable standing goals (e.g. 4 for ceiling blocks).
}

func DefaultOptions() Options {
	return Options{
		MaxExpansions: 20000, TurnPenalty: 6, StepUpPenalty: 8, WaterPenalty: 8,
		AllowStepUp: true, MinY: -63, MaxY: 319, WalkTicks: 5, HeuristicWeight: 1.5,
	}
}

type StepKind uint8

const (
	Flat StepKind = iota
	Down
	Up
)

type Step struct {
	Feet Pos
	Kind StepKind
	Dig  []Pos // Top first.
	Dir  Pos   // Unit cardinal direction.
}

type Plan struct {
	Steps    []Step
	Cost     int
	Target   Pos // Ore cell for PlanToOres, feet cell for PlanTo.
	Expanded int
}

func PlanToOres(g Grid, start, startDir Pos, ores []Pos, o Options) (Plan, bool) {
	return search(g, start, startDir, oreGoals(ores, o), o)
}

func oreGoals(ores []Pos, o Options) map[Pos]Pos {
	maxDrop := max(int32(1), o.ReachBelow)
	goals := make(map[Pos]Pos, len(ores)*2)
	for _, ore := range ores {
		for dy := int32(0); dy <= maxDrop; dy++ {
			feet := ore.above(-dy)
			if feet.Y >= o.MinY && feet.Y <= o.MaxY {
				if _, exists := goals[feet]; !exists {
					goals[feet] = ore
				}
			}
		}
	}
	return goals
}

func PlanTo(g Grid, start, startDir, goal Pos, o Options) (Plan, bool) {
	if goal.Y < o.MinY || goal.Y > o.MaxY {
		return Plan{}, false
	}
	return search(g, start, startDir, map[Pos]Pos{goal: goal}, o)
}

// PlanToAny plans one path to the cheapest of the supplied reachable feet cells.
func PlanToAny(g Grid, start, startDir Pos, targets []Pos, o Options) (Plan, bool) {
	goals := make(map[Pos]Pos, len(targets))
	for _, target := range targets {
		if target.Y >= o.MinY && target.Y <= o.MaxY {
			goals[target] = target
		}
	}
	return search(g, start, startDir, goals, o)
}

type state struct{ feet, dir Pos }

// key packs a search state into one word (Pos key plus 3 bits of heading) so the hot maps hash
// a uint64 instead of a 24-byte struct.
func (s state) key() uint64 {
	var d uint64
	switch s.dir {
	case Pos{X: 1}:
		d = 1
	case Pos{X: -1}:
		d = 2
	case Pos{Z: 1}:
		d = 3
	case Pos{Z: -1}:
		d = 4
	}
	return s.feet.key()<<3 | d
}

type edge struct {
	kind StepKind
	dig  [3]Pos
	n    int
}

type node struct {
	state
	edge
	cost          int
	score         float64
	parent, depth int
}

// pathGrid overlays digs on the branch currently being expanded. Switching
// branches rolls back to their common ancestor and replays the new suffix.
type pathGrid struct {
	Grid
	dug              map[uint64]struct{}
	neighbors        map[uint64]neighborSafety
	current          int
	blockedByUnknown bool
	suffix           []int
}

type neighborSafety struct{ lava, water, unknown bool }

func (g *pathGrid) Class(p Pos) Class {
	if _, ok := g.dug[p.key()]; ok {
		return Air
	}
	return g.Grid.Class(p)
}

func (g *pathGrid) nearby(p Pos) neighborSafety {
	if safety, ok := g.neighbors[p.key()]; ok {
		return safety
	}
	// Digs only turn breakable cells to air. Fluids and unknown cells
	// cannot change along a candidate route.
	var safety neighborSafety
	for _, dir := range adjacent {
		switch g.Grid.Class(p.add(dir)) {
		case Lava:
			safety.lava = true
		case Water:
			safety.water = true
		case Unknown:
			safety.unknown = true
		}
	}
	g.neighbors[p.key()] = safety
	return safety
}

func (g *pathGrid) switchPath(nodes []node, next int) {
	from, to := g.current, next
	g.suffix = g.suffix[:0]
	for from != to {
		if nodes[from].depth >= nodes[to].depth {
			n := &nodes[from]
			for _, p := range n.dig[:n.n] {
				delete(g.dug, p.key())
			}
			from = n.parent
		} else {
			g.suffix = append(g.suffix, to)
			to = nodes[to].parent
		}
	}
	for _, index := range g.suffix {
		n := &nodes[index]
		for _, p := range n.dig[:n.n] {
			g.dug[p.key()] = struct{}{}
		}
	}
	g.current = next
}

func search(g Grid, start, startDir Pos, goals map[Pos]Pos, o Options) (Plan, bool) {
	result := searchOutcome(g, start, startDir, goals, o, nil)
	return result.Plan, result.Failure == PlanOK
}

func validOptions(o Options) bool {
	return o.MinY <= o.MaxY && o.WalkTicks >= 0 && o.TurnPenalty >= 0 &&
		o.StepUpPenalty >= 0 && o.WaterPenalty >= 0 && o.MaxExpansions >= 0 &&
		(o.HeuristicWeight == 0 || o.HeuristicWeight >= 1) && !math.IsInf(o.HeuristicWeight, 0)
}

func searchOutcome(g Grid, start, startDir Pos, goals map[Pos]Pos, o Options, frontier func(Pos) (int, bool)) PlanOutcome {
	if !validOptions(o) || start.Y < o.MinY || start.Y > o.MaxY || !StandableWith(g, start, o.Unsafe) {
		return PlanOutcome{Failure: PlanInvalidStart}
	}
	if o.HeuristicWeight == 0 {
		o.HeuristicWeight = 1
	}
	if target, ok := goals[start]; ok {
		return PlanOutcome{Plan: Plan{Target: target}}
	}
	view := pathGrid{Grid: g, dug: make(map[uint64]struct{}), neighbors: make(map[uint64]neighborSafety)}
	bounds := goalBounds(&view, goals, o)
	if frontier == nil && len(bounds) == 0 {
		return PlanOutcome{Failure: terrainFailure(&view)}
	}
	if frontier != nil {
		bounds = nil
	}

	initial := state{start, startDir}
	nodes := []node{{state: initial, score: routeEstimate(start, edge{}, bounds, nil, o), parent: -1}}
	open := nodeHeap{0}
	best := map[uint64]int{initial.key(): 0}
	result := Plan{}
	chosen, rank := -1, math.MaxInt
	failure := PlanNoSafeRoute
	for len(open) != 0 {
		id := open.pop(nodes)
		n := nodes[id]
		if best[n.state.key()] != id {
			continue
		}
		if target, ok := goals[n.feet]; ok {
			result.Steps, result.Cost, result.Target = buildSteps(nodes, id), n.cost, target
			return PlanOutcome{Plan: result}
		}
		if frontier != nil {
			if n.cost >= rank {
				break
			}
			if penalty, ok := frontier(n.feet); ok && penalty < rank-n.cost {
				chosen, rank = id, n.cost+penalty
			}
		}
		if result.Expanded == o.MaxExpansions {
			failure = PlanBudgetExhausted
			break
		}
		result.Expanded++
		view.switchPath(nodes, id)
		for _, dir := range cardinal {
			turn := 0
			if n.dir != (Pos{}) && n.dir != dir {
				turn = o.TurnPenalty
			}
			for kind := Flat; kind <= Up; kind++ {
				if kind == Up && !o.AllowStepUp {
					break
				}
				next := n.feet.add(dir)
				switch kind {
				case Down:
					next = next.above(-1)
				case Up:
					next = next.above(1)
				}
				if next.Y < o.MinY || next.Y > o.MaxY {
					continue
				}
				e, cost, ok := move(&view, n.feet, next, kind, o)
				if !ok || (frontier != nil && e.n != 0) {
					continue
				}
				cost += n.cost + turn
				s := state{next, dir}
				// Merge routes at a common feet position and heading to
				// bound the search in terrain with many dig histories.
				if previous, ok := best[s.key()]; ok && nodes[previous].cost <= cost {
					continue
				}
				child := len(nodes)
				score := float64(cost) + routeEstimate(next, e, bounds, view.dug, o)
				nodes = append(nodes, node{s, e, cost, score, id, n.depth + 1})
				best[s.key()] = child
				open.push(nodes, child)
			}
		}
	}
	if chosen >= 0 {
		result.Steps, result.Cost, result.Target = buildSteps(nodes, chosen), nodes[chosen].cost, nodes[chosen].feet
		return PlanOutcome{Plan: result}
	}
	if failure != PlanBudgetExhausted {
		failure = terrainFailure(&view)
	}
	return PlanOutcome{Plan: result, Failure: failure}
}

func routeEstimate(p Pos, e edge, goals []goalBound, dug map[uint64]struct{}, o Options) float64 {
	if len(goals) == 0 {
		return 0
	}
	return estimate(p, e, goals, dug, o)
}

type goalBound struct {
	feet       Pos
	breakTicks [2]int
}

func goalBounds(g *pathGrid, goals map[Pos]Pos, o Options) []goalBound {
	bounds := make([]goalBound, 0, len(goals))
nextGoal:
	for feet, target := range goals {
		if !supportsAt(g.Grid, feet.above(-1), o.Unsafe) {
			g.blockedByUnknown = g.blockedByUnknown || g.Grid.Class(feet.above(-1)) == Unknown
			continue
		}
		// Reach-below standing cells (2+ blocks below target) must already be open air so
		// the miner never digs tunnels below a box's floor just to stand under a solid pile.
		reachBelow := target.Y-feet.Y >= 2
		bound := goalBound{feet: feet}
		for dy := range bound.breakTicks {
			p := feet.above(int32(dy))
			class := g.Grid.Class(p)
			if reachBelow && !class.clear() {
				continue nextGoal
			}
			if !o.Unsafe {
				neighbors := g.nearby(p)
				if neighbors.lava || (!class.clear() && (!class.breakable() || neighbors.unknown || neighbors.water)) {
					g.blockedByUnknown = g.blockedByUnknown || class == Unknown || neighbors.unknown
					continue nextGoal
				}
			} else if !class.clear() && !class.breakable() {
				continue nextGoal
			}
			if class.breakable() {
				ticks := g.Grid.BreakTicks(p)
				if ticks < 0 {
					continue nextGoal
				}
				bound.breakTicks[dy] = ticks
			}
		}
		bounds = append(bounds, bound)
	}
	return bounds
}

func estimate(p Pos, e edge, goals []goalBound, dug map[uint64]struct{}, o Options) float64 {
	best := math.Inf(1)
	for _, goal := range goals {
		steps := axisDistance(p.X, goal.feet.X) + axisDistance(p.Z, goal.feet.Z)
		if !o.HorizontalHeuristic {
			// A single step can advance both axes, so only their maximum
			// is a lower bound on travel.
			steps = max(steps, axisDistance(p.Y, goal.feet.Y))
		}
		cost := float64(steps) * float64(o.WalkTicks)
		if cost >= best {
			continue
		}
		if !o.HorizontalHeuristic {
		nextBlock:
			for dy, ticks := range goal.breakTicks {
				if ticks == 0 {
					continue
				}
				block := goal.feet.above(int32(dy))
				if _, cleared := dug[block.key()]; cleared {
					continue
				}
				for _, cleared := range e.dig[:e.n] {
					if cleared == block {
						continue nextBlock
					}
				}
				cost += float64(ticks)
			}
		}
		best = min(best, cost)
	}
	return best * o.HeuristicWeight
}

func move(g *pathGrid, from, to Pos, kind StepKind, o Options) (edge, int, bool) {
	e := edge{kind: kind}
	if !supportsAt(g, to.above(-1), o.Unsafe) {
		g.blockedByUnknown = g.blockedByUnknown || g.Class(to.above(-1)) == Unknown
		return e, 0, false
	}
	cost := o.WalkTicks
	cells := [3]Pos{to.above(1), to}
	count := 2
	switch kind {
	case Down:
		cells = [3]Pos{to.above(2), to.above(1), to}
		count = 3
	case Up:
		cells = [3]Pos{from.above(2), to.above(1), to}
		count = 3
		cost += o.StepUpPenalty
	}
	nearWater := false
	for _, p := range cells[:count] {
		class := g.Class(p)
		if !o.Unsafe {
			if !class.clear() && (!class.breakable() || g.Class(p.above(1)) == Falling) {
				g.blockedByUnknown = g.blockedByUnknown || class == Unknown
				return e, 0, false
			}
			neighbors := g.nearby(p)
			if neighbors.lava || (!class.clear() && (neighbors.water || neighbors.unknown)) {
				g.blockedByUnknown = g.blockedByUnknown || neighbors.unknown
				return e, 0, false
			}
			nearWater = nearWater || neighbors.water
		} else if !class.clear() && !class.breakable() {
			return e, 0, false
		}
		if class.breakable() {
			ticks := g.BreakTicks(p)
			if ticks < 0 {
				return e, 0, false
			}
			e.dig[e.n] = p
			e.n++
			cost += ticks
		}
	}
	if nearWater {
		cost += o.WaterPenalty
	}
	return e, cost, true
}

func buildSteps(nodes []node, id int) []Step {
	if nodes[id].depth == 0 {
		return nil
	}
	steps := make([]Step, nodes[id].depth)
	for i := len(steps) - 1; i >= 0; i-- {
		n := &nodes[id]
		steps[i] = Step{n.feet, n.kind, append([]Pos(nil), n.dig[:n.n]...), n.dir}
		id = n.parent
	}
	return steps
}

// The heap stores node indexes so pushing an edge does not box an interface.
type nodeHeap []int

func lower(nodes []node, a, b int) bool {
	x, y := &nodes[a], &nodes[b]
	if x.score != y.score {
		return x.score < y.score
	}
	if x.cost != y.cost {
		return x.cost > y.cost
	}
	return a < b
}

func (h *nodeHeap) push(nodes []node, id int) {
	*h = append(*h, id)
	indexes := *h
	for i := len(indexes) - 1; i > 0; {
		parent := (i - 1) / 2
		if !lower(nodes, indexes[i], indexes[parent]) {
			break
		}
		indexes[i], indexes[parent] = indexes[parent], indexes[i]
		i = parent
	}
}

func (h *nodeHeap) pop(nodes []node) int {
	indexes := *h
	first, last := indexes[0], len(indexes)-1
	indexes[0] = indexes[last]
	indexes = indexes[:last]
	*h = indexes
	for i := 0; 2*i+1 < len(indexes); {
		child := 2*i + 1
		if child+1 < len(indexes) && lower(nodes, indexes[child+1], indexes[child]) {
			child++
		}
		if !lower(nodes, indexes[child], indexes[i]) {
			break
		}
		indexes[i], indexes[child] = indexes[child], indexes[i]
		i = child
	}
	return first
}
