package sim

import (
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"mcproxy/internal/miner"
)

func TestOreDensity(t *testing.T) {
	w := newWorld(11)
	count := 0
	for x := int32(-10); x < 10; x++ {
		for z := int32(-5); z < 5; z++ {
			count += len(w.chunk(chunkPos{x, z}).ores)
		}
	}
	mean := float64(count) / 200
	t.Logf("mean diamond ore per chunk: %.2f", mean)
	if mean < 5 || mean > 14 {
		t.Fatalf("mean diamond ore per chunk %.2f, want [5, 14]", mean)
	}
}

func TestLargeVeinFrequency(t *testing.T) {
	w := newWorld(11)
	for x := int32(-6); x <= 6; x += 3 {
		for z := int32(-6); z <= 6; z += 3 {
			attempts := 0
			for dx := int32(0); dx < 3; dx++ {
				for dz := int32(0); dz < 3; dz++ {
					if w.largeVeinChunk(chunkPos{x + dx, z + dz}) {
						attempts++
					}
				}
			}
			if attempts != 1 {
				t.Fatalf("3×3 region at (%d, %d) has %d large attempts", x, z, attempts)
			}
		}
	}
}

func TestOreExposureAcrossChunkBoundary(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fluid  miner.Class
		buried bool
		min    int
		max    int
	}{
		{"buried beside air", miner.Air, true, 0, 0},
		{"buried beside lava", miner.Lava, true, 0, 0},
		{"small beside air", miner.Air, false, 80, 120},
		{"large beside lava", miner.Lava, false, 80, 120},
		{"fully enclosed", miner.Solid, true, 200, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(28)
			p := miner.Pos{X: 15, Y: 0, Z: 8}
			c := w.terrain(chunkPos{})
			adjacent := add(p, miner.Pos{X: 1})
			for _, dir := range neighbors {
				q := add(p, dir)
				cell := miner.Solid
				if q == adjacent {
					cell = tc.fluid
				}
				w.terrain(chunkAt(q)).blocks[blockIndex(q.X&15, q.Y, q.Z&15)] = cell
			}
			rng := rand.New(rand.NewPCG(1, 1))
			placed := 0
			for range 200 {
				c.blocks[blockIndex(p.X, p.Y, p.Z)] = miner.Solid
				c.ores = nil
				w.growVein(chunkPos{}, c, p, 1, tc.buried, rng)
				placed += len(c.ores)
			}
			if placed < tc.min || placed > tc.max {
				t.Fatalf("placed %d exposed ore, want [%d, %d]", placed, tc.min, tc.max)
			}
		})
	}
}

func TestEdgeMiningPreservesOriginalOreExposure(t *testing.T) {
	w := newWorld(28)
	p := miner.Pos{X: 15, Y: 0, Z: 8}
	edge := add(p, miner.Pos{X: 1})
	for _, dir := range neighbors {
		q := add(p, dir)
		w.terrain(chunkAt(q)).blocks[blockIndex(q.X&15, q.Y, q.Z&15)] = miner.Solid
	}
	w.set(edge, miner.Air)
	if w.Class(edge) != miner.Air || w.airExposed(p) {
		t.Fatal("mining in a loaded chunk changed the original exposure of an unloaded neighbor")
	}
}

func TestToolBreakTicks(t *testing.T) {
	w := newWorld(8)
	for _, tt := range []struct {
		y          int32
		class      miner.Class
		plain, eff int
	}{
		{-1, miner.Solid, 13, 4}, {0, miner.Solid, 7, 3},
		{-1, miner.Ore, 18, 5}, {0, miner.Ore, 13, 4},
		{0, miner.Air, 0, 0},
	} {
		p := miner.Pos{Y: tt.y}
		w.set(p, tt.class)
		for tool, want := range map[Tool]int{Plain: tt.plain, Eff5: tt.eff} {
			w.tool = tool
			if got := w.BreakTicks(p); got != want {
				t.Errorf("Y=%d class=%v tool=%s break ticks=%d, want %d", tt.y, tt.class, tool, got, want)
			}
		}
	}
}

func TestFortune(t *testing.T) {
	w := newWorld(20)
	total := 0
	for i := int32(0); i < 10000; i++ {
		p := miner.Pos{X: i, Y: -58}
		w.fortune = 0
		if got := w.diamondYield(p); got != 1 {
			t.Fatalf("unenchanted yield = %d", got)
		}
		w.fortune = 3
		got := w.diamondYield(p)
		if got < 1 || got > 4 {
			t.Fatalf("Fortune III yield = %d", got)
		}
		total += got
	}
	if mean := float64(total) / 10000; mean < 2.15 || mean > 2.25 {
		t.Fatalf("Fortune III mean = %f, want about 2.2", mean)
	}
}

func TestWorldGeneration(t *testing.T) {
	a, b := newWorld(23), newWorld(23)
	origin, other := chunkPos{}, chunkPos{3, -5}
	a.chunk(origin)
	b.chunk(other)
	if !reflect.DeepEqual(a.chunk(other), b.chunk(other)) || !reflect.DeepEqual(a.chunk(origin), b.chunk(origin)) {
		t.Fatal("chunk generation changed with access order")
	}
	counts := map[miner.Class]int{}
	deep, shallow := 0, 0
	for x := int32(-3); x <= 3; x++ {
		for z := int32(-3); z <= 3; z++ {
			c := a.chunk(chunkPos{x, z})
			for _, class := range c.blocks {
				counts[class]++
			}
			for _, p := range c.ores {
				if a.Class(p) != miner.Ore {
					t.Fatalf("ore catalog disagrees with terrain at %v", p)
				}
				if p.Y < -24 {
					deep++
				} else {
					shallow++
				}
			}
		}
	}
	for _, class := range []miner.Class{miner.Air, miner.Lava, miner.Falling, miner.Unbreakable, miner.Ore} {
		if counts[class] == 0 {
			t.Fatalf("generated world lacks class %v", class)
		}
	}
	if deep <= shallow {
		t.Fatalf("ore density did not increase with depth: %d deep, %d shallow", deep, shallow)
	}
}

func TestVisibility(t *testing.T) {
	w := newWorld(2)
	inside := miner.Pos{X: 64, Y: spawn.Y}
	outside := miner.Pos{X: 65, Y: spawn.Y}
	for _, p := range []miner.Pos{inside, outside} {
		w.set(p, miner.Ore)
		c := w.chunk(chunkAt(p))
		c.ores = append(c.ores, p)
	}
	g := loadedGrid{world: w, center: spawn}
	if g.Class(inside) != miner.Ore || g.Class(outside) != miner.Unknown {
		t.Fatal("grid did not enforce the inclusive 64-block radius")
	}
	idx := g.oreIndex()
	got := idx.Nearest(spawn, 10000, 100, func(p miner.Pos) bool { return p != inside && p != outside })
	if !reflect.DeepEqual(got, []miner.Pos{inside}) {
		t.Fatalf("visibility-filtered ore index = %v", got)
	}
	w.set(inside, miner.Air)
	idx = g.oreIndex()
	if got := idx.Nearest(inside, 1, 0, nil); len(got) != 0 {
		t.Fatalf("mined ore still visible: %v", got)
	}
}

func TestPlayableSpawn(t *testing.T) {
	for _, seed := range []int64{0, 2, 4, 7, 8, 11, 13} {
		r := newRun(seed, Planner, 100)
		to := add(r.feet, r.heading)
		plan, ok := miner.PlanTo(loadedGrid{r.world, r.feet}, r.feet, r.heading, to, r.options)
		if !ok || len(plan.Steps) != 1 || len(plan.Steps[0].Dig) == 0 {
			t.Errorf("seed %d: no supported starter dig from %v to %v (body %v/%v, floor %v): %+v",
				seed, r.feet, to, r.world.Class(to), r.world.Class(above(to, 1)), r.world.Class(above(to, -1)), plan)
		}
	}
}

func TestKinematicStep(t *testing.T) {
	for _, tt := range []struct {
		name            string
		floor, neighbor miner.Class
		budget          int
		ticks, blocks   int
		violations      int
		deaths          int
		moved           bool
	}{
		{"clear", miner.Solid, miner.Solid, 40, 17, 0, 0, 0, true},
		{"lava beside a dig", miner.Solid, miner.Lava, 40, 30, 1, 1, 0, true},
		{"air floor", miner.Air, miner.Solid, 40, 17, 0, 0, 1, true},
		{"lava floor", miner.Lava, miner.Solid, 40, 17, 0, 0, 1, true},
		{"turn exceeds budget", miner.Solid, miner.Solid, 5, 5, 0, 0, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRun(3, Greedy, tt.budget)
			r.nextMob = 1000
			right := miner.Pos{X: 1}
			dest := add(r.feet, right)
			r.world.set(dest, miner.Air)
			r.world.set(above(dest, 1), miner.Air)
			r.world.set(above(dest, -1), tt.floor)
			r.world.set(add(dest, miner.Pos{Z: 1}), tt.neighbor)
			if tt.neighbor == miner.Lava {
				r.world.set(dest, miner.Solid)
			}
			step, ok := r.rawStep(right, 0)
			if !ok || r.advance(step) != tt.moved {
				t.Fatalf("advance = %+v, accepted = %v", step, ok)
			}
			s := r.result
			if s.Ticks != tt.ticks || s.BlocksMined != tt.blocks || s.Violations != tt.violations || s.Deaths != tt.deaths {
				t.Fatalf("step stats = %+v", s)
			}
		})
	}
}

func TestHostileStopAndResume(t *testing.T) {
	r := newRun(7, Strip, 100)
	r.nextMob = 2
	r.moving = true
	dest := add(r.feet, r.heading)
	r.world.set(above(dest, -1), miner.Solid)
	r.world.set(above(dest, 1), miner.Air)
	r.world.set(dest, miner.Air)
	if !r.spend(2) || r.result.Ticks != 62 || r.result.MobEncounters != 1 || r.moving {
		t.Fatalf("encounter did not pause movement for 60 ticks: %+v", r.result)
	}
	if !r.advance(miner.Step{Feet: dest, Dir: r.heading}) || r.result.Ticks != 70 {
		t.Fatalf("same-heading resume did not spend three extra ticks: %+v", r.result)
	}
}

func TestHostileInterruptsWalk(t *testing.T) {
	r := newRun(7, Strip, 100)
	r.nextMob = 2
	r.moving = true
	dest := add(r.feet, r.heading)
	r.world.set(above(dest, -1), miner.Solid)
	r.world.set(above(dest, 1), miner.Air)
	r.world.set(dest, miner.Air)
	if !r.advance(miner.Step{Feet: dest, Dir: r.heading}) || r.result.Ticks != 68 ||
		r.result.MobEncounters != 1 || !r.moving {
		t.Fatalf("interrupted walk did not resume with the three-tick latency: %+v", r.result)
	}
}

func TestHostileSchedule(t *testing.T) {
	first, second := newRun(7, Strip, 1200000), newRun(7, Strip, 1200000)
	for _, r := range []*runState{first, second} {
		r.spend(1100000)
	}
	n := first.result.MobEncounters
	if n != second.result.MobEncounters || first.result.Ticks != 1100000+60*n || n < 850 || n > 1100 {
		t.Fatalf("seeded hostile schedule had %d and %d encounters over %d ticks", n, second.result.MobEncounters, first.result.Ticks)
	}
}

func TestPlannerTimeCharge(t *testing.T) {
	r := newRun(6, Planner, 100)
	r.nextMob = 1000
	r.moving = true
	r.recordPlan(49 * time.Millisecond)
	r.recordPlan(50 * time.Millisecond)
	if r.result.Ticks != 0 || !r.moving {
		t.Fatalf("planner pauses under or exactly one tick should be free: %+v", r.result)
	}
	r.recordPlan(50*time.Millisecond + time.Nanosecond)
	r.recordPlan(101 * time.Millisecond)
	if s := r.result; s.Ticks != 5 || s.Plans != 4 || s.MaxPlanTime != 101*time.Millisecond ||
		s.PlannerTime != 250*time.Millisecond+time.Nanosecond || r.moving {
		t.Fatalf("planner wall time charge and metrics = %+v", s)
	}
}

func TestOrePickup(t *testing.T) {
	r := newRun(4, Planner, 100)
	right := miner.Pos{X: 1}
	dest := add(r.feet, right)
	shell := add(dest, miner.Pos{X: 1})
	floor := above(dest, -1)
	for _, dir := range neighbors {
		r.world.set(add(shell, dir), miner.Solid)
	}
	for _, p := range []miner.Pos{dest, shell, floor} {
		r.world.set(p, miner.Ore)
	}
	r.world.set(above(dest, 1), miner.Air)
	if !r.advance(miner.Step{Feet: dest, Dir: right, Dig: []miner.Pos{dest}}) {
		t.Fatal("player did not walk into the mined body cell")
	}
	if r.result.Diamonds != r.world.diamondYield(dest) {
		t.Fatalf("body pickup = %d", r.result.Diamonds)
	}
	r.harvestShell()
	if want := r.world.diamondYield(dest) + r.world.diamondYield(shell); r.result.Diamonds != want || r.world.Class(floor) != miner.Ore {
		t.Fatalf("shell pickup = %d, want %d with floor intact", r.result.Diamonds, want)
	}
}

func TestShellPickupAtBudgetBoundary(t *testing.T) {
	r := newRun(4, Greedy, 18)
	r.nextMob = 1000
	for _, d := range directions {
		r.world.set(add(r.feet, d), miner.Ore)
		r.world.set(add(above(r.feet, 1), d), miner.Solid)
	}
	r.world.set(above(r.feet, 2), miner.Solid)
	first := add(r.feet, miner.Pos{X: 1})
	r.harvestShell()
	if r.result.BlocksMined != 1 || r.result.OresMined != 1 || r.result.Diamonds != r.world.diamondYield(first) {
		t.Fatalf("completed shell break lost its pickup at the time limit: %+v", r.result)
	}
}

func TestGreedyRetiresFatalTarget(t *testing.T) {
	r := newRun(6, Greedy, 300)
	r.target, r.hasTarget = miner.Pos{X: 6, Y: spawn.Y}, true
	r.result.Deaths, r.dead = 1, true
	r.respawn()
	if !r.rejected[r.target] || r.hasTarget || r.dead || r.feet != r.start || r.result.Ticks != 100 {
		t.Fatalf("greedy failed to reset after a death: %+v", r)
	}
}

func TestPlannerRechecksHazardsAsTerrainLoads(t *testing.T) {
	r := newRun(38, Planner, 100)
	right := miner.Pos{X: 1}
	dest := add(r.feet, right)
	r.world.set(dest, miner.Solid)
	r.world.set(above(dest, 1), miner.Air)
	r.world.set(above(dest, -1), miner.Solid)
	r.world.set(add(dest, miner.Pos{Z: 1}), miner.Lava)
	r.steps = []miner.Step{{Feet: dest, Dir: right, Dig: []miner.Pos{dest}}}
	if step, ok := r.plannedStep(); ok && step.Feet == dest {
		t.Fatalf("planner used an old step beside newly visible lava: %+v", step)
	}
	if r.result.Plans == 0 {
		t.Fatal("planner did not attempt to find a safe route")
	}
}

func TestPlannerBeatsStripOver20Seeds(t *testing.T) {
	const ticks = 2 * 60 * 20
	aDiamonds, cDiamonds := 0, 0
	for seed := int64(0); seed < 20; seed++ {
		a, c := RunWithConfig(seed, Planner, ticks, DefaultConfig()), RunWithConfig(seed, Strip, ticks, DefaultConfig())
		if a.Violations != 0 || a.Deaths != 0 {
			t.Errorf("seed %d: planner hazard stats = %+v", seed, a)
		}
		if a.Ticks != ticks || c.Ticks != ticks || a.Plans == 0 || a.BlocksMined == 0 || c.BlocksMined == 0 {
			t.Errorf("seed %d: incomplete trials: planner %+v, strip %+v", seed, a, c)
		}
		aDiamonds += a.Diamonds
		cDiamonds += c.Diamonds
	}
	if aDiamonds <= cDiamonds {
		t.Fatalf("planner=%d diamonds, strip=%d diamonds across equal sim minutes", aDiamonds, cDiamonds)
	}
}

func TestRunDeterministic(t *testing.T) {
	// Hold the wall clock fixed while checking seeded world and encounter reproducibility.
	now := func() time.Time { return time.Unix(0, 0) }
	for _, strategy := range []Strategy{Planner, Greedy, Strip} {
		first := run(17, strategy, 1200, DefaultConfig(), now)
		second := run(17, strategy, 1200, DefaultConfig(), now)
		if first != second || first.Ticks != 1200 || first.BlocksMined == 0 {
			t.Fatalf("%v: inconsistent repeated trial: %+v vs %+v", strategy, first, second)
		}
	}
	for _, ticks := range []int{-1, 0} {
		if got := RunWithConfig(0, Planner, ticks, DefaultConfig()); got != (Result{}) {
			t.Fatalf("invalid budget returned %+v", got)
		}
	}
}
