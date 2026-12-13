package miner

// PlanFailure describes why a planning attempt could not produce a route.
type PlanFailure string

const (
	PlanOK              PlanFailure = ""
	PlanInvalidStart    PlanFailure = "invalid start or options"
	PlanBudgetExhausted PlanFailure = "expansion budget exhausted"
	PlanUnknownTerrain  PlanFailure = "blocked by unknown terrain"
	PlanNoSafeRoute     PlanFailure = "no safe route"
)

// PlanOutcome reports a route or its failure. Plan.Expanded counts work even
// when planning fails. Unknown terrain means the search encountered a blocker
// it could not classify, which may warrant a retry after terrain updates.
type PlanOutcome struct {
	Plan    Plan
	Failure PlanFailure
}

func terrainFailure(g *pathGrid) PlanFailure {
	if g.blockedByUnknown {
		return PlanUnknownTerrain
	}
	return PlanNoSafeRoute
}

// PlanOresBounded searches successive Chebyshev-radius bands (24, 48, then
// maxRadius). Each band receives a share of the remaining MaxExpansions.
// Unspent expansions carry forward, and the first successful band wins.
func PlanOresBounded(g Grid, start, startDir Pos, ores []Pos, maxRadius int, o Options) PlanOutcome {
	if maxRadius <= 0 || !validOptions(o) || start.Y < o.MinY || start.Y > o.MaxY || !StandableWith(g, start, o.Unsafe) {
		return PlanOutcome{Failure: PlanInvalidStart}
	}
	var bands [3][]Pos
	for _, ore := range ores {
		distance := cellDistance(ore, start)
		switch {
		case distance > maxRadius:
		case distance <= 24:
			bands[0] = append(bands[0], ore)
		case distance <= 48:
			bands[1] = append(bands[1], ore)
		default:
			bands[2] = append(bands[2], ore)
		}
	}
	remainingBands := 0
	for _, band := range bands {
		if len(band) != 0 {
			remainingBands++
		}
	}
	result := PlanOutcome{Failure: PlanNoSafeRoute}
	for _, band := range bands {
		if len(band) == 0 {
			continue
		}
		options := o
		options.MaxExpansions = (o.MaxExpansions - result.Plan.Expanded) / remainingBands
		remainingBands--
		attempt := searchOutcome(g, start, startDir, oreGoals(band, options), options, nil)
		attempt.Plan.Expanded += result.Plan.Expanded
		if attempt.Failure == PlanOK {
			return attempt
		}
		result.Plan.Expanded = attempt.Plan.Expanded
		if attempt.Failure == PlanBudgetExhausted || result.Failure == PlanNoSafeRoute {
			result.Failure = attempt.Failure
		}
	}
	return result
}

// FrontierOptions sets the minimum distance from the start (default 4) and
// extra ranking cost in ticks per recently visited nearby cell (default 20).
// RecentVisits usually contains breadcrumb positions in the current area.
type FrontierOptions struct {
	MinDistance  int
	VisitPenalty int
	RecentVisits []Pos
}

// PlanFrontier searches walkable terrain for cells bordering unknown terrain
// or safely diggable rock. It ranks candidates by walking cost plus breadcrumb
// penalties. If the budget runs out, it returns the best frontier found so far.
func PlanFrontier(g Grid, start, startDir Pos, o Options, f FrontierOptions) PlanOutcome {
	if f.MinDistance < 0 || f.VisitPenalty < 0 {
		return PlanOutcome{Failure: PlanInvalidStart}
	}
	if f.MinDistance == 0 {
		f.MinDistance = 4
	}
	if f.VisitPenalty == 0 {
		f.VisitPenalty = 20
	}
	visits := make(map[Pos]int)
	for _, visit := range f.RecentVisits {
		for x := int32(-2); x <= 2; x++ {
			for z := int32(-2); z <= 2; z++ {
				visits[visit.add(Pos{X: x, Z: z})]++
			}
		}
	}
	return searchOutcome(g, start, startDir, nil, o, func(feet Pos) (int, bool) {
		if cellDistance(feet, start) < f.MinDistance || !Standable(g, feet) {
			return 0, false
		}
		for _, dir := range cardinal {
			next := feet.add(dir)
			if g.Class(next) == Unknown || g.Class(next.above(1)) == Unknown ||
				(g.Class(next) == Solid && g.Class(next.above(1)) == Solid &&
					g.Class(next.above(-1)).supports() && SafeToDig(g, next) && SafeToDig(g, next.above(1))) {
				return visits[feet] * f.VisitPenalty, true
			}
		}
		return 0, false
	})
}

// PlanEscapeTunnel checks four straight, level headings for at least 12
// consecutive safe steps through known solid rock, extending up to 16.
// Recent visits penalize a route; ties favor the longer tunnel, then path cost.
// Plan.Expanded counts examined steps against Options.MaxExpansions.
func PlanEscapeTunnel(g Grid, start, startDir Pos, o Options, recentVisits []Pos) PlanOutcome {
	if !validOptions(o) || start.Y < o.MinY || start.Y > o.MaxY || !Standable(g, start) {
		return PlanOutcome{Failure: PlanInvalidStart}
	}
	visited := make(map[Pos]bool, len(recentVisits))
	for _, p := range recentVisits {
		visited[p] = true
	}
	view := pathGrid{Grid: g, neighbors: make(map[uint64]neighborSafety)}
	result := PlanOutcome{Failure: PlanNoSafeRoute}
	bestVisits := 0
	for _, dir := range cardinal {
		feet := start
		steps := make([]Step, 0, 16)
		cost, visits := 0, 0
		if startDir != (Pos{}) && startDir != dir {
			cost = o.TurnPenalty
		}
		for len(steps) < 16 && result.Plan.Expanded < o.MaxExpansions {
			result.Plan.Expanded++
			next := feet.add(dir)
			body, head := g.Class(next), g.Class(next.above(1))
			if body != Solid || head != Solid {
				view.blockedByUnknown = view.blockedByUnknown || body == Unknown || head == Unknown
				break
			}
			e, ticks, ok := move(&view, feet, next, Flat, o)
			if !ok {
				break
			}
			steps = append(steps, Step{Feet: next, Kind: Flat, Dig: append([]Pos(nil), e.dig[:e.n]...), Dir: dir})
			cost += ticks
			feet = next
			if visited[next] {
				visits++
			}
		}
		if len(steps) >= 12 && (result.Failure != PlanOK || visits < bestVisits ||
			(visits == bestVisits && (len(steps) > len(result.Plan.Steps) ||
				(len(steps) == len(result.Plan.Steps) && cost < result.Plan.Cost)))) {
			result.Plan.Steps, result.Plan.Target, result.Plan.Cost = steps, feet, cost
			result.Failure, bestVisits = PlanOK, visits
		}
		if result.Plan.Expanded == o.MaxExpansions {
			if result.Failure != PlanOK {
				result.Failure = PlanBudgetExhausted
			}
			return result
		}
	}
	if result.Failure != PlanOK {
		result.Failure = terrainFailure(&view)
	}
	return result
}

func cellDistance(a, b Pos) int {
	return int(max(axisDistance(a.X, b.X), axisDistance(a.Y, b.Y), axisDistance(a.Z, b.Z)))
}
