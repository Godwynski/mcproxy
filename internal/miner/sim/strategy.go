package sim

import (
	"time"

	"mcproxy/internal/miner"
)

func (r *runState) recordPlan(elapsed time.Duration) {
	const tick = 50 * time.Millisecond
	r.result.Plans++
	r.result.PlannerTime += elapsed
	r.result.MaxPlanTime = max(r.result.MaxPlanTime, elapsed)
	if elapsed > tick {
		r.moving = false
		r.spend(int(1 + (elapsed-1)/tick))
	}
}

func (r *runState) plannedStep() (miner.Step, bool) {
	grid := loadedGrid{r.world, r.feet}
	if len(r.steps) != 0 && !safePlannedStep(grid, r.feet, r.steps[0]) {
		r.steps = nil
	}
	if len(r.steps) == 0 {
		r.moving = false
		index := grid.oreIndex()
		ores := index.Nearest(r.feet, 12, renderRadius, nil)
		if len(ores) != 0 {
			start := r.now()
			plan, ok := miner.PlanToOres(grid, r.feet, r.heading, ores, r.options)
			r.recordPlan(r.now().Sub(start))
			if ok {
				r.steps = plan.Steps
			}
		}
		if len(r.steps) == 0 && r.result.Ticks < r.budget {
			r.explore(grid)
		}
	}
	if len(r.steps) == 0 {
		return miner.Step{}, false
	}
	step := r.steps[0]
	r.steps = r.steps[1:]
	return step, true
}

// A direction planned at the edge of the old view may have more visible
// neighbors by the time the player reaches it.
func safePlannedStep(g miner.Grid, from miner.Pos, step miner.Step) bool {
	for _, p := range step.Dig {
		if !miner.SafeToDig(g, p) {
			return false
		}
	}
	for _, p := range stepCells(from, step) {
		for _, d := range neighbors {
			if g.Class(add(p, d)) == miner.Lava {
				return false
			}
		}
	}
	return true
}

func (r *runState) explore(grid loadedGrid) {
	for _, length := range [...]int32{8, 2, 1} {
		for _, dir := range orderedDirs(r.heading) {
			goal := add(r.feet, miner.Pos{X: dir.X * length, Z: dir.Z * length})
			goal.Y += max(-length, min(length, spawn.Y-r.feet.Y))
			start := r.now()
			plan, ok := miner.PlanTo(grid, r.feet, r.heading, goal, r.options)
			r.recordPlan(r.now().Sub(start))
			if r.result.Ticks == r.budget {
				return
			}
			if ok && len(plan.Steps) != 0 {
				r.steps = plan.Steps
				return
			}
		}
	}
}

func orderedDirs(heading miner.Pos) [4]miner.Pos {
	return [4]miner.Pos{heading, {X: heading.Z, Z: -heading.X}, {X: -heading.Z, Z: heading.X}, {X: -heading.X, Z: -heading.Z}}
}

func (r *runState) greedyStep() (miner.Step, bool) {
	start := r.now()
	defer func() { r.recordPlan(r.now().Sub(start)) }()
	grid := loadedGrid{r.world, r.feet}
	if r.hasTarget && grid.Class(r.target) == miner.Ore {
		if step, ok := r.approach(r.target); ok {
			return step, true
		}
		r.rejected[r.target] = true
	}
	r.hasTarget = false
	index := grid.oreIndex()
	for _, target := range index.Nearest(r.feet, 12, renderRadius, func(p miner.Pos) bool { return r.rejected[p] }) {
		clear(r.visited)
		if step, ok := r.approach(target); ok {
			r.target, r.hasTarget = target, true
			return step, true
		}
		r.rejected[target] = true
	}
	return r.tunnelStep()
}

func sign(n int32) int32 {
	switch {
	case n > 0:
		return 1
	case n < 0:
		return -1
	default:
		return 0
	}
}

func (r *runState) approach(target miner.Pos) (miner.Step, bool) {
	r.visited[r.feet] = true
	dx, dz := sign(target.X-r.feet.X), sign(target.Z-r.feet.Z)
	var dirs [4]miner.Pos
	n := 0
	if dx != 0 {
		dirs[n] = miner.Pos{X: dx}
		n++
	}
	if dz != 0 {
		dirs[n] = miner.Pos{Z: dz}
		n++
	}
	if n == 0 {
		dirs, n = orderedDirs(r.heading), len(dirs)
	}
	// Move vertically only far enough to put the ore in the body.
	dy := target.Y - r.feet.Y
	if dy > 0 {
		dy--
	}
	for _, dir := range dirs[:n] {
		if step, ok := r.rawStep(dir, sign(dy)); ok && !r.visited[step.Feet] {
			return step, true
		}
		if dy != 0 {
			if step, ok := r.rawStep(dir, 0); ok && !r.visited[step.Feet] {
				return step, true
			}
		}
	}
	return miner.Step{}, false
}

func (r *runState) tunnelStep() (miner.Step, bool) {
	for _, dir := range orderedDirs(r.heading) {
		if step, ok := r.rawStep(dir, 0); ok {
			return step, true
		}
	}
	return miner.Step{}, false
}

func (r *runState) rawStep(dir miner.Pos, dy int32) (miner.Step, bool) {
	step := miner.Step{Feet: above(add(r.feet, dir), dy), Dir: dir}
	if step.Feet.Y < r.options.MinY || step.Feet.Y > r.options.MaxY {
		return miner.Step{}, false
	}
	switch dy {
	case 1:
		step.Kind = miner.Up
	case -1:
		step.Kind = miner.Down
	}
	for _, p := range stepCells(r.feet, step) {
		switch r.world.Class(p) {
		case miner.Solid, miner.Ore, miner.Falling:
			step.Dig = append(step.Dig, p)
		case miner.Air, miner.Passable:
		default:
			return miner.Step{}, false
		}
	}
	return step, true
}
