package sim

import (
	"math"
	"math/rand/v2"
	"time"

	"mcproxy/internal/miner"
)

const (
	TicksPerMinute = 20 * 60
	actuatorTicks  = 3
	baseTurnTicks  = 6
	mobIdleTicks   = 60
)

type Strategy uint8

const (
	Planner Strategy = iota
	Greedy
	Strip
)

type Tool string

const (
	Plain Tool = "plain"
	Eff5  Tool = "eff5"
)

type Config struct {
	Tool                Tool
	Fortune             int
	MaxExpansions       int
	TurnPenalty         int
	HeuristicWeight     float64
	HorizontalHeuristic bool
}

func DefaultConfig() Config {
	o := miner.DefaultOptions()
	return Config{Tool: Plain, Fortune: 3, MaxExpansions: o.MaxExpansions, TurnPenalty: o.TurnPenalty, HeuristicWeight: o.HeuristicWeight}
}

func (c Config) Valid() bool {
	return (c.Tool == Plain || c.Tool == Eff5) && (c.Fortune == 0 || c.Fortune == 3) &&
		c.MaxExpansions > 0 && c.TurnPenalty >= 0 &&
		(c.HeuristicWeight == 0 || c.HeuristicWeight >= 1 && !math.IsInf(c.HeuristicWeight, 0))
}

type Result struct {
	Ticks, OresMined, Diamonds, BlocksMined  int
	Violations, Deaths, Plans, MobEncounters int
	PlannerTime, MaxPlanTime                 time.Duration
}

var spawn = miner.Pos{Y: -58}
var directions = [...]miner.Pos{{Z: 1}, {X: 1}, {Z: -1}, {X: -1}}
var neighbors = [...]miner.Pos{{Z: 1}, {X: 1}, {Z: -1}, {X: -1}, {Y: 1}, {Y: -1}}

func add(a, b miner.Pos) miner.Pos { return miner.Pos{X: a.X + b.X, Y: a.Y + b.Y, Z: a.Z + b.Z} }
func above(p miner.Pos, y int32) miner.Pos {
	p.Y += y
	return p
}

type runState struct {
	world    *world
	strategy Strategy
	options  miner.Options
	budget   int
	result   Result
	start    miner.Pos
	feet     miner.Pos
	heading  miner.Pos
	dead     bool
	moving   bool
	drops    map[miner.Pos]int
	now      func() time.Time
	mobRNG   *rand.Rand
	nextMob  float64

	steps     []miner.Step
	target    miner.Pos
	hasTarget bool
	rejected  map[miner.Pos]bool
	visited   map[miner.Pos]bool
}

func newRun(seed int64, strategy Strategy, budget int) *runState {
	w := newWorld(seed)
	heading := directions[0]
	start := findSpawn(w, heading)
	for _, p := range [...]miner.Pos{start, above(start, 1)} {
		w.set(p, miner.Air)
		for _, d := range neighbors {
			q := add(p, d)
			if w.Class(q) == miner.Lava {
				w.set(q, miner.Solid)
			}
		}
	}
	if !supports(w.Class(above(start, -1))) {
		w.set(above(start, -1), miner.Solid)
	}
	o := miner.DefaultOptions()
	o.MinY, o.MaxY = bottomY+1, topY
	mobs := rand.New(rand.NewPCG(uint64(seed), 4))
	return &runState{
		world: w, strategy: strategy, budget: budget, options: o, start: start, feet: start, heading: heading,
		drops: make(map[miner.Pos]int), rejected: make(map[miner.Pos]bool), visited: make(map[miner.Pos]bool),
		now: time.Now, mobRNG: mobs, nextMob: mobs.ExpFloat64() * TicksPerMinute,
	}
}

func supports(class miner.Class) bool {
	return class == miner.Solid || class == miner.Ore || class == miner.Unbreakable
}

// Pick the nearest dry starter column with a diggable forward exit. All
// strategies start at the same depth with the same terrain and heading.
func findSpawn(w *world, heading miner.Pos) miner.Pos {
	dryRock := func(feet miner.Pos) bool {
		if !supports(w.Class(above(feet, -1))) {
			return false
		}
		for _, p := range [...]miner.Pos{feet, above(feet, 1)} {
			class := w.Class(p)
			if (class != miner.Solid && class != miner.Ore) || !miner.SafeToDig(w, p) {
				return false
			}
		}
		return true
	}
	for radius := int32(0); radius <= renderRadius; radius++ {
		for x := -radius; x <= radius; x++ {
			for z := -radius; z <= radius; z++ {
				if x == -radius || x == radius || z == -radius || z == radius {
					p := add(spawn, miner.Pos{X: x, Z: z})
					if dryRock(p) && dryRock(add(p, heading)) {
						return p
					}
				}
			}
		}
	}
	return spawn
}

// Run simulates one independent trial for the given tick budget.
func Run(seed int64, strategy Strategy, ticks int) Result {
	return RunWithConfig(seed, strategy, ticks, DefaultConfig())
}

func RunWithConfig(seed int64, strategy Strategy, ticks int, config Config) Result {
	return run(seed, strategy, ticks, config, time.Now)
}

func run(seed int64, strategy Strategy, ticks int, config Config, now func() time.Time) Result {
	if ticks <= 0 || strategy > Strip || !config.Valid() {
		return Result{}
	}
	r := newRun(seed, strategy, ticks)
	r.world.tool, r.world.fortune = config.Tool, config.Fortune
	r.options.MaxExpansions, r.options.TurnPenalty = config.MaxExpansions, config.TurnPenalty
	r.options.HeuristicWeight, r.options.HorizontalHeuristic = config.HeuristicWeight, config.HorizontalHeuristic
	r.now = now
	for r.result.Ticks < ticks {
		r.harvestShell()
		if r.result.Ticks == ticks {
			break
		}
		var step miner.Step
		var ok bool
		switch strategy {
		case Planner:
			step, ok = r.plannedStep()
		case Greedy:
			step, ok = r.greedyStep()
		case Strip:
			step, ok = r.tunnelStep()
		}
		if !ok || !r.advance(step) {
			// An exhausted budget or a player boxed in by terrain idles.
			r.result.Ticks = ticks
			break
		}
		if r.dead {
			r.respawn()
		}
	}
	return r.result
}

func (r *runState) spend(ticks int) bool {
	return r.spendAction(ticks, false)
}

func (r *runState) spendAction(ticks int, walking bool) bool {
	remaining := r.budget - r.result.Ticks
	pausedUntil := float64(r.result.Ticks)
	if walking && !r.moving {
		ticks += actuatorTicks
		pausedUntil += actuatorTicks
	}
	for r.nextMob <= float64(r.result.Ticks+min(remaining, ticks)) {
		delay := mobIdleTicks
		if walking && r.nextMob >= pausedUntil {
			delay += actuatorTicks
		}
		pausedUntil = max(pausedUntil, r.nextMob) + float64(delay)
		r.nextMob += r.mobRNG.ExpFloat64() * TicksPerMinute
		r.result.MobEncounters++
		r.moving = false
		if ticks > remaining-delay {
			r.result.Ticks = r.budget
			return false
		}
		ticks += delay
	}
	r.result.Ticks += min(ticks, remaining)
	if walking {
		r.moving = ticks <= remaining
	}
	return ticks <= remaining
}

func (r *runState) breakBlock(p miner.Pos) bool {
	class := r.world.Class(p)
	switch class {
	case miner.Air, miner.Passable:
		return true
	case miner.Solid, miner.Ore, miner.Falling:
		if !r.spend(r.world.BreakTicks(p)) {
			return false
		}
	default:
		return false
	}
	for _, d := range neighbors {
		if r.world.Class(add(p, d)) == miner.Lava {
			r.result.Violations++
			break
		}
	}
	r.world.set(p, miner.Air)
	r.result.BlocksMined++
	if class == miner.Ore {
		r.result.OresMined++
		r.drops[p] = r.world.diamondYield(p)
	}
	return true
}

func (r *runState) pickup(p miner.Pos) {
	r.result.Diamonds += r.drops[p]
	delete(r.drops, p)
}

func (r *runState) harvestShell() {
	g := loadedGrid{r.world, r.feet}
	for _, p := range miner.ShellOres(g, r.feet) {
		if r.strategy == Planner && !miner.SafeToDig(g, p) {
			continue
		}
		r.moving = false
		if !r.breakBlock(p) {
			return
		}
		r.pickup(p)
		// A shell block could be a landing surface later in the route.
		r.steps = nil
	}
}

func (r *runState) pickupShell() {
	for y := int32(0); y <= 1; y++ {
		for _, d := range directions {
			r.pickup(add(above(r.feet, y), d))
		}
	}
	r.pickup(above(r.feet, 2))
}

func isClear(c miner.Class) bool { return c == miner.Air || c == miner.Passable }

func (r *runState) advance(step miner.Step) bool {
	if step.Dir != r.heading {
		// Route scoring varies in the sensitivity trials. Physical costs don't.
		if !r.spend(baseTurnTicks + actuatorTicks) {
			return false
		}
		r.heading = step.Dir
	}
	for _, p := range step.Dig {
		if !r.breakBlock(p) {
			return false
		}
	}
	for _, p := range stepCells(r.feet, step) {
		if !isClear(r.world.Class(p)) {
			return false
		}
	}
	if !r.spendAction(r.options.WalkTicks, true) {
		return false
	}
	r.feet = step.Feet
	switch r.world.Class(above(r.feet, -1)) {
	case miner.Air, miner.Passable, miner.Lava:
		r.result.Deaths++
		r.dead = true
	default:
		r.pickup(r.feet)
		r.pickup(above(r.feet, 1))
		r.pickupShell()
	}
	return true
}

func (r *runState) respawn() {
	if r.hasTarget {
		r.rejected[r.target] = true
	}
	r.spend(100)
	r.feet, r.heading, r.dead = r.start, directions[r.result.Deaths%len(directions)], false
	r.steps, r.hasTarget, r.moving = nil, false, false
	clear(r.visited)
}

func stepCells(from miner.Pos, step miner.Step) []miner.Pos {
	to := step.Feet
	switch step.Kind {
	case miner.Up:
		return []miner.Pos{above(from, 2), above(to, 1), to}
	case miner.Down:
		return []miner.Pos{above(to, 2), above(to, 1), to}
	default:
		return []miner.Pos{above(to, 1), to}
	}
}
