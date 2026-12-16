package miner

import (
	"math"
	"reflect"
	"testing"
)

func TestWeightedSearchUsesBudgetForPromisingGoal(t *testing.T) {
	g := testGrid{}
	fillTunnel(g, Pos{}, Air)
	fillTunnel(g, Pos{X: 1}, Solid)
	fillTunnel(g, Pos{X: 2}, Air)
	for x := int32(-1); x >= -3; x-- {
		fillTunnel(g, Pos{X: x}, Air)
	}
	near, far := Pos{X: 2}, Pos{X: -3}
	g[near], g[far] = Ore, Ore
	o := DefaultOptions()
	o.MinY, o.MaxY = 0, 0
	o.HeuristicWeight, o.MaxExpansions = 1, 20
	if p, ok := PlanToOres(walledGrid(g), Pos{}, Pos{}, []Pos{near, far}, o); !ok || p.Target != far || p.Cost != 18 {
		t.Fatalf("unweighted search = %+v, ok=%v, want cheaper ore with cost 18", p, ok)
	}
	o.MaxExpansions = 2
	if p, ok := PlanToOres(walledGrid(g), Pos{}, Pos{}, []Pos{near, far}, o); ok || p.Expanded != 2 {
		t.Fatalf("unweighted expansion cap = %+v, ok=%v", p, ok)
	}
	o.HeuristicWeight = 3
	if p, ok := PlanToOres(walledGrid(g), Pos{}, Pos{}, []Pos{near, far}, o); !ok || p.Target != near || p.Cost != 19 || p.Expanded != 2 {
		t.Fatalf("weighted search = %+v, ok=%v, want closer ore within cap and actual cost 19", p, ok)
	}
}

func TestWeightedSearchRejectsUnknownBesideIntermediateDig(t *testing.T) {
	g := testGrid{}
	fillTunnel(g, Pos{}, Air)
	fillTunnel(g, Pos{X: 1}, Solid)
	goal := Pos{X: 2}
	fillTunnel(g, goal, Air)
	g[Pos{X: 1, Z: 1}] = Unknown
	o := DefaultOptions()
	o.MinY, o.MaxY, o.HeuristicWeight = 0, 0, 3
	if p, ok := PlanTo(walledGrid(g), Pos{}, Pos{}, goal, o); ok {
		t.Fatalf("weighted route crossed a dig adjacent to unloaded terrain: %+v", p)
	}
	delete(g, Pos{X: 1, Z: 1})
	if p, ok := PlanTo(walledGrid(g), Pos{}, Pos{}, goal, o); !ok || p.Cost != 16 {
		t.Fatalf("known intermediate dig: plan=%+v ok=%v, want cost 16", p, ok)
	}
}

func TestHeuristicChargesOnlyRemainingGoalBreaks(t *testing.T) {
	o := DefaultOptions()
	o.HeuristicWeight = 1
	goal := Pos{X: 2, Y: 4}
	g := walledGrid{goal: Solid, goal.above(1): Ore}
	view := pathGrid{Grid: g, dug: make(map[uint64]struct{}), neighbors: make(map[uint64]neighborSafety)}
	bounds := goalBounds(&view, map[Pos]Pos{goal: goal}, o)
	if got := estimate(Pos{}, edge{}, bounds, view.dug, o); got != 26 {
		t.Fatalf("vertical approach through solid goal has estimate %v, want 4 walks + 2 breaks = 26", got)
	}
	view.dug[goal.key()] = struct{}{}
	if got := estimate(Pos{}, edge{}, bounds, view.dug, o); got != 23 {
		t.Fatalf("estimate for one remaining break = %v, want 23", got)
	}
	e := edge{dig: [3]Pos{goal.above(1)}, n: 1}
	if got := estimate(goal, e, bounds, view.dug, o); got != 0 {
		t.Fatalf("estimate on arrival counted paid-for work: %v", got)
	}
	o.HorizontalHeuristic = true
	if got := estimate(Pos{}, edge{}, bounds, view.dug, o); got != 10 {
		t.Fatalf("horizontal baseline = %v, want 2 walks = 10", got)
	}
}

func TestInvalidHeuristicWeight(t *testing.T) {
	g := testGrid{}
	fillTunnel(g, Pos{}, Air)
	o := DefaultOptions()
	for _, w := range []float64{-1, 0.5, math.NaN(), math.Inf(1)} {
		o.HeuristicWeight = w
		if p, ok := PlanTo(g, Pos{}, Pos{}, Pos{}, o); ok {
			t.Errorf("invalid weight %g accepted: %+v", w, p)
		}
	}
	o.HeuristicWeight = 0
	if _, ok := PlanTo(g, Pos{}, Pos{}, Pos{}, o); !ok {
		t.Fatal("zero-value weight did not select unweighted A*")
	}
}

func fillTunnel(g testGrid, feet Pos, body Class) {
	g[feet], g[Pos{feet.X, feet.Y + 1, feet.Z}], g[Pos{feet.X, feet.Y - 1, feet.Z}] = body, body, Solid
}

func TestPlanTunnel(t *testing.T) {
	g := testGrid{}
	fillTunnel(g, Pos{}, Air)
	fillTunnel(g, Pos{1, 0, 0}, Solid)
	fillTunnel(g, Pos{2, 0, 0}, Solid)
	g[Pos{2, 1, 0}] = Ore
	p, ok := PlanToOres(g, Pos{}, Pos{0, 0, 1}, []Pos{{2, 1, 0}}, DefaultOptions())
	want := []Step{
		{Feet: Pos{1, 0, 0}, Kind: Flat, Dig: []Pos{{1, 1, 0}, {1, 0, 0}}, Dir: Pos{1, 0, 0}},
		{Feet: Pos{2, 0, 0}, Kind: Flat, Dig: []Pos{{2, 1, 0}, {2, 0, 0}}, Dir: Pos{1, 0, 0}},
	}
	if !ok || p.Cost != 28 || p.Target != (Pos{2, 1, 0}) || !reflect.DeepEqual(p.Steps, want) {
		t.Fatalf("plan = %+v, ok = %v", p, ok)
	}
	for _, step := range p.Steps {
		for _, b := range step.Dig {
			g[b] = Air
		}
	}
	home, ok := PlanTo(g, p.Steps[1].Feet, Pos{-1, 0, 0}, Pos{}, DefaultOptions())
	if !ok || home.Cost != 10 || len(home.Steps) != 2 || len(home.Steps[0].Dig)+len(home.Steps[1].Dig) != 0 {
		t.Fatalf("return through mined tunnel = %+v, ok = %v", home, ok)
	}
}

func TestPlanVerticalMoves(t *testing.T) {
	for _, tt := range []struct {
		name string
		goal Pos
		kind StepKind
		dig  []Pos
		cost int
	}{
		{"down", Pos{1, -1, 0}, Down, []Pos{{1, 1, 0}, {1, 0, 0}, {1, -1, 0}}, 14},
		{"up", Pos{1, 1, 0}, Up, []Pos{{0, 2, 0}, {1, 2, 0}, {1, 1, 0}}, 22},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := testGrid{}
			fillTunnel(g, Pos{}, Air)
			fillTunnel(g, tt.goal, Solid)
			g[tt.dig[0]] = Solid
			o := DefaultOptions()
			p, ok := PlanTo(g, Pos{}, Pos{1, 0, 0}, tt.goal, o)
			want := []Step{{Feet: tt.goal, Kind: tt.kind, Dig: tt.dig, Dir: Pos{1, 0, 0}}}
			if !ok || p.Cost != tt.cost || !reflect.DeepEqual(p.Steps, want) {
				t.Fatalf("plan = %+v, ok = %v", p, ok)
			}
			o.AllowStepUp = false
			if p, ok := PlanTo(g, Pos{}, Pos{}, tt.goal, o); ok != (tt.kind == Down) {
				t.Fatalf("plan with step-up disabled = %+v, ok = %v", p, ok)
			}
			g[Pos{tt.goal.X, tt.goal.Y - 1, tt.goal.Z}] = Air
			if p, ok := PlanTo(g, Pos{}, Pos{}, tt.goal, DefaultOptions()); ok {
				t.Fatalf("planned a landing over air: %+v", p)
			}
		})
	}
}

// walledGrid is a testGrid whose unspecified cells are bedrock, so the only routes are the ones a
// test builds explicitly (testGrid defaults to diggable rock, which opens detours).
type walledGrid testGrid

func (g walledGrid) Class(p Pos) Class {
	if c, ok := g[p]; ok {
		return c
	}
	return Unbreakable
}
func (g walledGrid) BreakTicks(p Pos) int { return testGrid{p: g.Class(p)}.BreakTicks(p) }

func TestPlanSafety(t *testing.T) {
	for _, tt := range []struct {
		name  string
		where Pos
		class Class
	}{
		{"unknown head", Pos{1, 1, 0}, Unknown},
		{"obsidian feet", Pos{1, 0, 0}, Unbreakable},
		{"avoidable block", Pos{1, 1, 0}, Avoid},
		{"gravel column", Pos{1, 2, 0}, Falling},
		{"lava floor", Pos{1, -1, 0}, Lava},
		{"adjacent water while digging", Pos{1, 1, 1}, Water},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := testGrid{}
			fillTunnel(g, Pos{}, Air)
			fillTunnel(g, Pos{1, 0, 0}, Solid)
			g[tt.where] = tt.class
			if p, ok := PlanTo(walledGrid(g), Pos{}, Pos{}, Pos{1, 0, 0}, DefaultOptions()); ok {
				t.Fatalf("unsafe plan = %+v", p)
			}
		})
	}
	t.Run("no direct down or pillar", func(t *testing.T) {
		g := testGrid{}
		fillTunnel(g, Pos{}, Air)
		g[Pos{0, 2, 0}], g[Pos{0, 3, 0}], g[Pos{0, -2, 0}] = Solid, Solid, Solid
		for _, goal := range []Pos{{0, -1, 0}, {0, 1, 0}} {
			if p, ok := PlanTo(walledGrid(g), Pos{}, Pos{}, goal, DefaultOptions()); ok {
				t.Fatalf("vertical plan = %+v", p)
			}
		}
	})
	t.Run("lava detour through air", func(t *testing.T) {
		g := testGrid{}
		for _, p := range []Pos{{0, 0, 0}, {1, 0, 0}, {2, 0, 0}, {0, 0, 1}, {1, 0, 1}, {2, 0, 1}} {
			fillTunnel(g, p, Air)
		}
		g[Pos{1, 1, -1}] = Lava
		p, ok := PlanTo(g, Pos{}, Pos{}, Pos{2, 0, 0}, DefaultOptions())
		if !ok || len(p.Steps) != 4 || p.Steps[0].Feet != (Pos{0, 0, 1}) {
			t.Fatalf("lava detour = %+v, ok = %v", p, ok)
		}
	})
	t.Run("water walking penalty", func(t *testing.T) {
		g := testGrid{}
		fillTunnel(g, Pos{}, Air)
		fillTunnel(g, Pos{1, 0, 0}, Air)
		g[Pos{1, 1, -1}] = Water
		o := DefaultOptions()
		o.WaterPenalty = 37
		p, ok := PlanTo(g, Pos{}, Pos{}, Pos{1, 0, 0}, o)
		if !ok || p.Cost != 42 || len(p.Steps) != 1 || len(p.Steps[0].Dig) != 0 {
			t.Fatalf("plan by water = %+v, ok = %v", p, ok)
		}
	})
}

func TestPlanCannotLandOnPreviouslyDugFloor(t *testing.T) {
	g := testGrid{}
	fillTunnel(g, Pos{}, Air)
	fillTunnel(g, Pos{1, 0, 0}, Solid)
	fillTunnel(g, Pos{2, 1, 0}, Air)
	g[Pos{0, 2, 0}], g[Pos{1, 2, 0}] = Unbreakable, Solid
	if p, ok := PlanTo(walledGrid(g), Pos{}, Pos{}, Pos{2, 1, 0}, DefaultOptions()); !ok || len(p.Steps) != 2 {
		t.Fatalf("could not dig then climb: %+v, ok = %v", p, ok)
	}
	if p, ok := PlanTo(walledGrid(g), Pos{}, Pos{}, Pos{1, 1, 0}, DefaultOptions()); ok {
		t.Fatalf("plan landed on a block it previously dug: %+v", p)
	}
}

type slowGrid struct{ testGrid }

func (g slowGrid) BreakTicks(p Pos) int {
	if p == (Pos{1, 1, 0}) {
		return 99
	}
	return g.testGrid.BreakTicks(p)
}

func TestPlanCheapestOre(t *testing.T) {
	for _, barrier := range []Class{Solid, Unbreakable} {
		g := testGrid{}
		fillTunnel(g, Pos{}, Air)
		fillTunnel(g, Pos{1, 0, 0}, Solid)
		fillTunnel(g, Pos{-1, 0, 0}, Air)
		fillTunnel(g, Pos{-2, 0, 0}, Air)
		near, far := Pos{1, 0, 0}, Pos{-2, 0, 0}
		g[near], g[far], g[Pos{1, 1, 0}] = Ore, Ore, barrier
		p, ok := PlanToOres(slowGrid{g}, Pos{}, Pos{}, []Pos{near, far}, DefaultOptions())
		if !ok || p.Target != far || p.Cost != 13 {
			t.Fatalf("with barrier %v, plan = %+v, ok = %v", barrier, p, ok)
		}
	}
}

func TestPlanBoundaries(t *testing.T) {
	o := DefaultOptions()
	if o.WalkTicks != 5 || o.TurnPenalty != 6 || o.StepUpPenalty != 8 || o.MaxExpansions != 20000 ||
		o.HeuristicWeight != 1.5 || !o.AllowStepUp {
		t.Fatalf("unexpected defaults %+v", o)
	}
	g := testGrid{}
	for x := int32(0); x <= 5; x++ {
		fillTunnel(g, Pos{x, 0, 0}, Air)
	}
	o.MaxExpansions = 1
	if p, ok := PlanTo(g, Pos{}, Pos{}, Pos{5, 0, 0}, o); ok || p.Expanded != 1 {
		t.Fatalf("search did not stop at its expansion cap: %+v, ok = %v", p, ok)
	}
	o.MaxExpansions = 0
	if p, ok := PlanTo(g, Pos{}, Pos{}, Pos{}, o); !ok || p.Expanded != 0 || len(p.Steps) != 0 {
		t.Fatalf("zero-step plan = %+v, ok = %v", p, ok)
	}
	o = DefaultOptions()
	o.MinY = 1
	if p, ok := PlanTo(g, Pos{}, Pos{}, Pos{1, 0, 0}, o); ok {
		t.Fatalf("plan outside configured Y range: %+v", p)
	}
}

func TestPlanNeverDigsTowardUnloadedTerrain(t *testing.T) {
	g := testGrid{}
	fillTunnel(g, Pos{}, Air)
	fillTunnel(g, Pos{1, 0, 0}, Solid)
	g[Pos{1, 0, 1}] = Unknown // unloaded chunk edge beside the only block to dig
	if p, ok := PlanTo(walledGrid(g), Pos{}, Pos{}, Pos{1, 0, 0}, DefaultOptions()); ok {
		t.Fatalf("dug next to unloaded terrain: %+v", p)
	}
	delete(g, Pos{1, 0, 1})
	if _, ok := PlanTo(walledGrid(g), Pos{}, Pos{}, Pos{1, 0, 0}, DefaultOptions()); !ok {
		t.Fatal("control: plan should succeed once the neighbour is known")
	}
}

func TestPlanTreatsContainersAsWalls(t *testing.T) {
	g := testGrid{}
	fillTunnel(g, Pos{}, Air)
	fillTunnel(g, Pos{1, 0, 0}, Solid)
	g[Pos{1, 0, 0}] = Classify("chest")
	if p, ok := PlanTo(walledGrid(g), Pos{}, Pos{}, Pos{1, 0, 0}, DefaultOptions()); ok {
		t.Fatalf("planned through a chest: %+v", p)
	}
}

type solidGrid testGrid

func (g solidGrid) Class(p Pos) Class {
	if c, ok := g[p]; ok {
		return c
	}
	return Solid
}

func (g solidGrid) BreakTicks(p Pos) int { return testGrid{p: g.Class(p)}.BreakTicks(p) }

func TestCoveredTunnelAvoidsCaves(t *testing.T) {
	// Solid world with a cave at x=2..4, z=0..2.
	g := solidGrid{}
	fillTunnel(testGrid(g), Pos{}, Air)
	for x := int32(2); x <= 4; x++ {
		for z := int32(0); z <= 2; z++ {
			fillTunnel(testGrid(g), Pos{X: x, Z: z}, Air)
		}
	}
	goal := Pos{X: 6, Z: 0}
	g[goal] = Ore

	o := DefaultOptions()
	o.MinY, o.MaxY = 0, 0
	// Control: without CoveredTunnel, the planner walks through the open cave (z=0).
	pOpen, ok := PlanTo(g, Pos{}, Pos{X: 1}, goal, o)
	if !ok {
		t.Fatal("control plan without CoveredTunnel failed")
	}
	enteredCave := false
	for _, s := range pOpen.Steps {
		if s.Feet.X >= 2 && s.Feet.X <= 4 && s.Feet.Z >= 0 && s.Feet.Z <= 2 {
			enteredCave = true
		}
	}
	if !enteredCave {
		t.Fatalf("control plan unexpectedly avoided cave: %+v", pOpen.Steps)
	}

	// With CoveredTunnel: must detour through solid rock (z <= -2) and never open into the cave.
	o.CoveredTunnel = true
	pCov, ok := PlanTo(g, Pos{}, Pos{X: 1}, goal, o)
	if !ok {
		t.Fatal("CoveredTunnel failed to find solid detour around cave")
	}
	for _, s := range pCov.Steps {
		if s.Feet.X >= 2 && s.Feet.X <= 4 && s.Feet.Z >= -1 && s.Feet.Z <= 3 {
			t.Fatalf("CoveredTunnel step %v entered or opened into cave", s.Feet)
		}
	}
}

func TestCoveredTunnelAvoidsOverheadLava(t *testing.T) {
	g := solidGrid{}
	fillTunnel(testGrid(g), Pos{}, Air)
	// Lava 2 blocks above the ceiling at x=2, z=0 (ceiling is y=2, lava at y=4).
	g[Pos{X: 2, Y: 4, Z: 0}] = Lava
	goal := Pos{X: 4, Z: 0}

	o := DefaultOptions()
	o.MinY, o.MaxY = 0, 0
	o.CoveredTunnel = true
	p, ok := PlanTo(g, Pos{}, Pos{X: 1}, goal, o)
	if !ok {
		t.Fatal("CoveredTunnel failed to detour around overhead lava")
	}
	for _, s := range p.Steps {
		if s.Feet.X == 2 && s.Feet.Z == 0 {
			t.Fatalf("CoveredTunnel walked directly under overhead lava at %v", s.Feet)
		}
	}
}

func TestCoveredTunnelAllowsWalkedBranch(t *testing.T) {
	// Previously dug tunnel along z=0 from x=0..3; branch north at x=2 into solid rock.
	g := solidGrid{}
	walked := map[Pos]bool{}
	for x := int32(0); x <= 3; x++ {
		p := Pos{X: x}
		fillTunnel(testGrid(g), p, Air)
		walked[p] = true
		walked[p.above(1)] = true
	}
	goal := Pos{X: 2, Z: -2}
	g[goal] = Ore

	o := DefaultOptions()
	o.MinY, o.MaxY = 0, 0
	o.CoveredTunnel = true
	o.Walked = walked
	p, ok := PlanTo(g, Pos{}, Pos{X: 1}, goal, o)
	if !ok || len(p.Steps) == 0 {
		t.Fatalf("CoveredTunnel failed to reuse walked tunnel and branch: ok=%v plan=%+v", ok, p)
	}
}

func TestCoveredTunnelRejectsCaveExposedOreImmediately(t *testing.T) {
	// Cave at x=8..12, z=-2..2; diamond ore exposed on the cave wall at (8, 0, 0).
	g := solidGrid{}
	fillTunnel(testGrid(g), Pos{}, Air)
	for x := int32(9); x <= 12; x++ {
		for z := int32(-2); z <= 2; z++ {
			fillTunnel(testGrid(g), Pos{X: x, Z: z}, Air)
		}
	}
	caveOre := Pos{X: 8, Y: 0, Z: 0}
	g[caveOre] = Ore
	// Also expose its Z+1 side to the cave so it cannot be approached from a covered tunnel.
	fillTunnel(testGrid(g), Pos{X: 8, Z: 1}, Air)

	o := DefaultOptions()
	o.MinY, o.MaxY = 0, 0
	o.CoveredTunnel = true
	p, ok := PlanToOres(g, Pos{}, Pos{X: 1}, []Pos{caveOre}, o)
	if ok {
		t.Fatalf("CoveredTunnel planned to a cave-exposed ore: %+v", p)
	}
	if p.Expanded != 0 {
		t.Fatalf("expected 0 A* expansions for cave-exposed ore, got %d", p.Expanded)
	}
}

func TestBlockedFeetAreNeverEnteredOrUsedAsGoals(t *testing.T) {
	g := solidGrid{}
	fillTunnel(testGrid(g), Pos{}, Air)
	goal := Pos{X: 4}
	g[goal] = Ore
	o := DefaultOptions()
	o.MinY, o.MaxY = -2, 2
	o.CoveredTunnel = true
	// Block the straight line: the route must go around (via z or y), never stand on x=2, z=0.
	o.Blocked = func(feet Pos) bool { return feet.X == 2 && feet.Z == 0 }
	p, ok := PlanToOres(g, Pos{}, Pos{X: 1}, []Pos{goal}, o)
	if !ok {
		t.Fatalf("no route around the blocked cells: %+v", p)
	}
	for _, s := range p.Steps {
		if s.Feet.X == 2 && s.Feet.Z == 0 {
			t.Fatalf("route stood in a blocked cell %v: %+v", s.Feet, p.Steps)
		}
	}
	// A blocked goal cell is no goal at all.
	o.Blocked = func(feet Pos) bool { return feet.X == 4 }
	if p, ok := PlanToOres(g, Pos{}, Pos{X: 1}, []Pos{goal}, o); ok {
		t.Fatalf("planned to an ore whose every standing cell is blocked: %+v", p)
	}
}

func TestCheckStepReturnsRemainingDigsAndRefusesNewLava(t *testing.T) {
	g := solidGrid{}
	fillTunnel(testGrid(g), Pos{}, Air)
	o := DefaultOptions()
	o.CoveredTunnel = true
	up := Step{Feet: Pos{X: 1, Y: 1}, Kind: Up, Dir: Pos{X: 1}}
	dig, ok := CheckStep(g, Pos{}, up, o)
	if !ok || !reflect.DeepEqual(dig, []Pos{{Y: 2}, {X: 1, Y: 2}, {X: 1, Y: 1}}) {
		t.Fatalf("step up: dig=%v ok=%v, want head room then body top first", dig, ok)
	}
	g[Pos{Y: 2}] = Air // head room already dug
	if dig, ok := CheckStep(g, Pos{}, up, o); !ok || len(dig) != 2 {
		t.Fatalf("after one dig: dig=%v ok=%v", dig, ok)
	}
	g[Pos{X: 2, Y: 1}] = Lava // lava now touches the body
	if dig, ok := CheckStep(g, Pos{}, up, o); ok {
		t.Fatalf("step next to lava accepted: dig=%v", dig)
	}
}
