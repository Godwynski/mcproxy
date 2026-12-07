package miner

import "testing"

func recoveryOptions(budget int) Options {
	o := DefaultOptions()
	o.MinY, o.MaxY, o.MaxExpansions = 0, 0, budget
	return o
}

func TestBoundedOreBands(t *testing.T) {
	g := testGrid{}
	for x := int32(-52); x <= 52; x++ {
		fillTunnel(g, Pos{X: x}, Air)
	}
	near, middle, far := Pos{X: 4}, Pos{X: -30}, Pos{X: 52}
	g[near], g[middle], g[far] = Ore, Ore, Ore
	ores := []Pos{far, middle, near}
	got := PlanOresBounded(walledGrid(g), Pos{}, Pos{}, ores, 60, recoveryOptions(120))
	if got.Failure != PlanOK || got.Plan.Target != near {
		t.Fatalf("near band should win: %+v", got)
	}
	got = PlanOresBounded(walledGrid(g), Pos{}, Pos{}, ores[:2], 60, recoveryOptions(16))
	if got.Failure != PlanBudgetExhausted || got.Plan.Expanded != 16 {
		t.Fatalf("bands exceeded or lost shared budget: %+v", got)
	}
	got = PlanOresBounded(walledGrid(g), Pos{}, Pos{}, ores[:2], 24, recoveryOptions(120))
	if got.Failure != PlanNoSafeRoute || got.Plan.Expanded != 0 {
		t.Fatalf("out-of-radius ores should consume no expansions: %+v", got)
	}
}

func TestFrontierWalksAroundHazardsAndAvoidsRecentVisits(t *testing.T) {
	g := testGrid{}
	for x := int32(-5); x <= 5; x++ {
		fillTunnel(g, Pos{X: x}, Air)
	}
	fillTunnel(g, Pos{Z: 2}, Lava)
	g[Pos{X: -6}], g[Pos{X: 6}] = Unknown, Unknown
	recent := []Pos{{X: 4}, {X: 5}}
	got := PlanFrontier(walledGrid(g), Pos{}, Pos{}, recoveryOptions(50), FrontierOptions{RecentVisits: recent})
	if got.Failure != PlanOK || got.Plan.Target.X != -5 {
		t.Fatalf("expected unvisited frontier: %+v", got)
	}
	for _, step := range got.Plan.Steps {
		if len(step.Dig) != 0 || !Standable(walledGrid(g), step.Feet) {
			t.Fatalf("unsafe frontier step: %+v", step)
		}
	}
	got = PlanFrontier(walledGrid(g), Pos{}, Pos{}, recoveryOptions(0), FrontierOptions{})
	if got.Failure != PlanBudgetExhausted {
		t.Fatalf("zero budget: %+v", got)
	}
}

func TestEscapeTunnelLengthAndHazards(t *testing.T) {
	g := testGrid{}
	fillTunnel(g, Pos{}, Air)
	for x := int32(1); x <= 16; x++ {
		fillTunnel(g, Pos{X: x}, Solid)
	}
	got := PlanEscapeTunnel(walledGrid(g), Pos{}, Pos{}, recoveryOptions(64), nil)
	if got.Failure != PlanOK || len(got.Plan.Steps) != 16 || len(got.Plan.Steps[0].Dig) != 2 {
		t.Fatalf("expected full solid-rock tunnel: %+v", got)
	}
	got = PlanEscapeTunnel(walledGrid(g), Pos{}, Pos{}, recoveryOptions(11), nil)
	if got.Failure != PlanBudgetExhausted || got.Plan.Expanded != 11 {
		t.Fatalf("must not return a short tunnel: %+v", got)
	}
	for _, tc := range []struct {
		class Class
		want  PlanFailure
	}{{Lava, PlanNoSafeRoute}, {Water, PlanNoSafeRoute}, {Unknown, PlanUnknownTerrain}} {
		g[Pos{X: 6, Z: 1}] = tc.class
		got = PlanEscapeTunnel(walledGrid(g), Pos{}, Pos{}, recoveryOptions(64), nil)
		if got.Failure != tc.want {
			t.Fatalf("adjacent hazard %v: %+v", tc.class, got)
		}
	}
	got = PlanEscapeTunnel(walledGrid(g), Pos{X: 1}, Pos{}, recoveryOptions(64), nil)
	if got.Failure != PlanInvalidStart {
		t.Fatalf("start inside rock: %+v", got)
	}
}
