package hack

import (
	"regexp"
	"strings"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestBlockShapes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		states map[string]any
		top    float32
		even   bool
	}{
		{"minecraft:stone", nil, 1, true},
		{"minecraft:bed", nil, 0.5625, false},
		{"minecraft:farmland", nil, 0.9375, true},
		{"minecraft:soul_sand", nil, 0.875, true},
		{"minecraft:oak_stairs", nil, 1, true},
		{"minecraft:oak_slab", map[string]any{"minecraft:vertical_half": "bottom"}, 0.5, false},
		{"minecraft:oak_slab", map[string]any{"minecraft:vertical_half": "top"}, 1, true},
		{"minecraft:oak_double_slab", nil, 1, true},
		{"minecraft:white_carpet", nil, 0.0625, false},
		{"minecraft:oak_fence", nil, 1, false},
		{"minecraft:trapdoor", map[string]any{"open_bit": uint8(0), "upside_down_bit": uint8(0)}, 0.1875, false},
		{"minecraft:trapdoor", map[string]any{"open_bit": uint8(1), "upside_down_bit": uint8(0)}, 1, false},
		{"minecraft:rail", nil, 0, false},
		{"other:custom_block", nil, 1, true},
	} {
		if got := shapeOf(tc.name, tc.states); got.top != tc.top || got.even != tc.even {
			t.Errorf("%s %v = %+v, want top %v even %v", tc.name, tc.states, got, tc.top, tc.even)
		}
	}
}

// shapeWorld is a stone floor with its top at y=0 and the given blocks on it.
func shapeWorld(on map[protocol.BlockPos]string) *World {
	w := testWorld()
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if name, ok := on[protocol.BlockPos{x, y, z}]; ok {
			return name, true
		}
		if y < 0 {
			return "minecraft:stone", true
		}
		return "minecraft:air", true
	}
	return w
}

// Area Mine in a village dropped onto a bed: the walk stood 0.44 too high and the server refused every step.
func TestPuppetStandsAtTheRealHeightOfABed(t *testing.T) {
	w := shapeWorld(map[protocol.BlockPos]string{{0, 0, 0}: "minecraft:bed", {2, -1, 0}: "minecraft:farmland"})
	b := puppetBody{feet: mgl32.Vec3{0.5, 1.2, 0.5}}
	for i := 0; i < 20; i++ {
		b.step(puppetInput{}, puppetWalkSpeed, worldTops(w))
	}
	if !b.onGround || !near(b.feet[1], 0.5625, 1e-4) {
		t.Fatalf("landed at y=%v (ground %v), want the bed's 0.5625", b.feet[1], b.onGround)
	}
	// Off the bed, then onto farmland, which is a little lower than a full block.
	for i := 0; i < 60; i++ {
		b.step(b.steer(puppetGoal{active: true, stop: true, target: mgl32.Vec2{2.5, 0.5}}, puppetWalkSpeed), puppetWalkSpeed, worldTops(w))
	}
	if !b.onGround || !near(b.feet[0], 2.5, 0.05) || !near(b.feet[1], -0.0625, 1e-4) {
		t.Fatalf("ended at %v (ground %v), want farmland at (2.5, -0.0625)", b.feet, b.onGround)
	}
}

func TestPuppetStepsUpLowEdgesOnly(t *testing.T) {
	for _, tc := range []struct {
		block string
		walks bool
	}{{"minecraft:oak_slab", true}, {"minecraft:bed", true}, {"minecraft:stone", false}, {"minecraft:chest", false}} {
		w := shapeWorld(map[protocol.BlockPos]string{{1, 0, 0}: tc.block})
		b := puppetBody{feet: mgl32.Vec3{0.5, 0, 0.5}, onGround: true}
		for i := 0; i < 40; i++ {
			b.step(b.steer(puppetGoal{active: true, stop: true, target: mgl32.Vec2{2.5, 0.5}}, puppetWalkSpeed), puppetWalkSpeed, worldTops(w))
		}
		if past := near(b.feet[0], 2.5, 0.05); past != tc.walks {
			t.Errorf("%s: ended at %v, want walked over it: %v", tc.block, b.feet, tc.walks)
		}
	}
}

func TestMinerRoutesTakeSlabsButNoBedsOrFences(t *testing.T) {
	// A 1-wide corridor east; the floor block at x=2 changes.
	route := func(floor string) (miner.Plan, bool) {
		on := map[protocol.BlockPos]string{{2, -1, 0}: floor}
		for x := int32(-1); x <= 6; x++ {
			for y := int32(0); y < 4; y++ {
				on[protocol.BlockPos{x, y, -1}], on[protocol.BlockPos{x, y, 1}] = "minecraft:bedrock", "minecraft:bedrock"
			}
		}
		for y := int32(0); y < 4; y++ {
			on[protocol.BlockPos{-1, y, 0}], on[protocol.BlockPos{6, y, 0}] = "minecraft:bedrock", "minecraft:bedrock"
		}
		res := executePlanRequest(minerPlanRequest{
			kind: minerPlanReturn, start: miner.Pos{}, startDir: miner.Pos{X: 1}, goal: miner.Pos{X: 5},
			opts: miner.DefaultOptions(), blockAt: shapeWorld(on).BlockAt, floors: shapeWorld(on), snapWorld: testWorld(),
		})
		return res.plan, res.ok
	}
	for _, floor := range []string{"minecraft:stone", "minecraft:oak_slab"} {
		if p, ok := route(floor); !ok || len(p.Steps) != 5 {
			t.Fatalf("corridor over %s: ok=%v steps=%d, want 5", floor, ok, len(p.Steps))
		}
	}
	for _, floor := range []string{"minecraft:bed", "minecraft:oak_fence"} {
		p, _ := route(floor)
		for _, s := range p.Steps {
			if s.Feet == (miner.Pos{X: 2}) {
				t.Errorf("route stands on the %s at x=2", floor)
			}
		}
	}
}

// On a village path the feet are 1/16 below the cell above it, and every command took the path block
// itself for "where I stand".
func TestCommandsKnowWhereYouStandOnAVillagePath(t *testing.T) {
	path := map[protocol.BlockPos]string{}
	for x := int32(-8); x <= 8; x++ {
		for z := int32(-8); z <= 8; z++ {
			path[protocol.BlockPos{x, -1, z}] = "minecraft:grass_path"
		}
	}
	w := shapeWorld(path)
	w.Self.Pos = mgl32.Vec3{0.5, -0.0625 + EyeHeight, 0.5}
	w.Self.OnGround = true
	want := protocol.BlockPos{0, 0, 0}

	if got := placerFeetPos(w); got != want {
		t.Errorf("Auto Place stands at %v, want %v", got, want)
	}
	if got := underFeetPos(w); got != (protocol.BlockPos{0, -1, 0}) {
		t.Errorf("under the feet is %v, want the path block", got)
	}
	b := NewAutoBuilder()
	b.anchorAtPlayer(w)
	if b.origin.Y != 0 {
		t.Errorf("AutoBuild anchors at y=%d, want 0 (on the path, not in it)", b.origin.Y)
	}
	if grid := (builderWalkGrid{builder: b, world: w}); !grid.standing(selfFeetPos(w)) {
		t.Error("AutoBuild cannot start walking from a path")
	}

	mv, ctx := NewPacketMove(), &fakeCtx{}
	if handled, err := NewManager(ctx, w, "", []Module{mv}).Command(".goto 4 ~ ~"); !handled || err != nil {
		t.Fatalf(".goto: handled=%v err=%v", handled, err)
	}
	if len(mv.route) != 4 {
		t.Errorf(".goto along the path: %d steps, said %q", len(mv.route), ctx.saidCopy())
	}
	vein := NewVeinMiner()
	if err := vein.startTunnel(ctx, w, 1); err != nil {
		t.Fatal(err)
	}
	for _, p := range vein.queue {
		if p[1] < 0 {
			t.Errorf(".tunnel digs the path itself at %v", p)
		}
	}
}

func TestAutoBuildNeverWalksOntoABed(t *testing.T) {
	w := shapeWorld(map[protocol.BlockPos]string{{1, 0, 0}: "minecraft:bed", {2, 0, 0}: "minecraft:stone"})
	grid := builderWalkGrid{builder: NewAutoBuilder(), world: w}
	if grid.standing(miner.Pos{X: 1, Y: 1}) {
		t.Error("stands on a bed")
	}
	if !grid.standing(miner.Pos{X: 2, Y: 1}) {
		t.Error("cannot stand on stone")
	}
}

func stairStates(dir int32, corner string, flipped uint8) map[string]any {
	return map[string]any{"weirdo_direction": dir, "minecraft:corner": corner, "upside_down_bit": flipped}
}

func TestStairShapes(t *testing.T) {
	const lo, hi = 0.5, 1
	for _, tc := range []struct {
		states map[string]any
		want   quarterTops // west north, east north, west south, east south
	}{
		{stairStates(0, "none", 0), quarterTops{lo, hi, lo, hi}}, // up to the east
		{stairStates(1, "none", 0), quarterTops{hi, lo, hi, lo}},
		{stairStates(2, "none", 0), quarterTops{lo, lo, hi, hi}}, // up to the south
		{stairStates(3, "none", 0), quarterTops{hi, hi, lo, lo}},
		{stairStates(3, "outer_left", 0), quarterTops{hi, lo, lo, lo}},
		{stairStates(3, "outer_right", 0), quarterTops{lo, hi, lo, lo}},
		{stairStates(3, "inner_left", 0), quarterTops{hi, hi, hi, lo}},
		{stairStates(3, "inner_right", 0), quarterTops{hi, hi, lo, hi}},
		{stairStates(2, "none", 1), allQuarters(1)},
		{nil, allQuarters(1)},
	} {
		if got := stairTops(tc.states); got != tc.want {
			t.Errorf("%v = %v, want %v", tc.states, got, tc.want)
		}
	}
}

// statesWorld is shapeWorld with the states of its blocks.
func statesWorld(on map[protocol.BlockPos]string, states map[protocol.BlockPos]map[string]any) *World {
	w := shapeWorld(on)
	at := w.BlockAt
	w.BlockStateAt = func(x, y, z int32) (string, map[string]any, bool) {
		name, ok := at(x, y, z)
		return name, states[protocol.BlockPos{x, y, z}], ok
	}
	return w
}

func TestPuppetWalksUpStairsFromTheLowSideOnly(t *testing.T) {
	for dir, climbs := range map[int32]bool{0: true, 1: false, 2: false} {
		at := protocol.BlockPos{1, 0, 0}
		w := statesWorld(map[protocol.BlockPos]string{at: "minecraft:oak_stairs"}, map[protocol.BlockPos]map[string]any{at: stairStates(dir, "none", 0)})
		b := puppetBody{feet: mgl32.Vec3{0.5, 0, 0.5}, onGround: true}
		for range 40 {
			b.step(b.steer(puppetGoal{active: true, stop: true, target: mgl32.Vec2{1.5, 0.5}}, puppetWalkSpeed), puppetWalkSpeed, worldTops(w))
		}
		if up := near(b.feet[1], 1, 1e-4); up != climbs {
			t.Errorf("stairs up to side %d: ended at %v, want on top: %v", dir, b.feet, climbs)
		}
	}
}

// From a slab to the top of a block one higher is 1.5 blocks: no jump gets there.
func TestAutoBuildRoutesKnowHowHighAPlayerJumps(t *testing.T) {
	slabAt, blockAt := protocol.BlockPos{1, 0, 0}, protocol.BlockPos{2, 1, 0}
	for _, tc := range []struct {
		half string
		up   bool
	}{{"bottom", false}, {"top", true}} {
		w := statesWorld(map[protocol.BlockPos]string{slabAt: "minecraft:oak_slab", blockAt: "minecraft:stone", {2, 0, 0}: "minecraft:stone"},
			map[protocol.BlockPos]map[string]any{slabAt: {"minecraft:vertical_half": tc.half}})
		b := NewAutoBuilder()
		grid := builderWalkGrid{builder: b, world: w}
		on, top := miner.Pos{X: 1, Y: 1}, miner.Pos{X: 2, Y: 2}
		if !grid.standing(on) {
			t.Fatalf("%s slab: cannot stand on it", tc.half)
		}
		if levelFloor(w, on) != tc.up {
			t.Errorf("%s slab: level %v", tc.half, !tc.up)
		}
		o := miner.DefaultOptions()
		o.Blocked, o.Steep = noFooting(w), tooSteep(w)
		o.MinY, o.MaxY = 0, 3
		p, ok := miner.PlanTo(grid, on, miner.Pos{X: 1}, top, o)
		if ok != tc.up {
			t.Errorf("%s slab: route up %v (%d steps), want %v", tc.half, ok, len(p.Steps), tc.up)
		}
		w.Self.Pos = mgl32.Vec3{1.5, floorHeight(w, on) + EyeHeight, 0.5}
		if got := standCell(w, w.Self.Feet()); got != on {
			t.Errorf("%s slab: standing on it is cell %v, want %v", tc.half, got, on)
		}
	}
}

func TestFootCellIsTheBlockThatHoldsThePlayer(t *testing.T) {
	names := map[protocol.BlockPos]string{
		{0, 0, 0}: "minecraft:stone", {4, 0, 0}: "minecraft:mud", {8, 0, 0}: "minecraft:oak_slab",
		{12, 0, 0}: "minecraft:stone", {13, 0, 0}: "minecraft:water", {16, 0, 0}: "minecraft:stone", {17, 0, 0}: "minecraft:dirt",
	}
	w := statesWorld(names, map[protocol.BlockPos]map[string]any{{8, 0, 0}: {"minecraft:vertical_half": "bottom"}})
	for name, tc := range map[string]struct {
		feet mgl32.Vec3
		want miner.Pos
	}{
		"middle":          {mgl32.Vec3{0.5, 1, 0.5}, miner.Pos{Y: 1}},
		"edge":            {mgl32.Vec3{1.2, 1, 0.5}, miner.Pos{Y: 1}},
		"corner":          {mgl32.Vec3{-0.2, 1, -0.2}, miner.Pos{Y: 1}},
		"past the edge":   {mgl32.Vec3{1.4, 1, 0.5}, miner.Pos{X: 1, Y: 1}},
		"falling past it": {mgl32.Vec3{1.2, 1.5, 0.5}, miner.Pos{X: 1, Y: 1}},
		"mud":             {mgl32.Vec3{5.2, 0.875, 0.5}, miner.Pos{X: 4, Y: 1}},
		"slab":            {mgl32.Vec3{9.2, 0.5, 0.5}, miner.Pos{X: 9}},
		"above water":     {mgl32.Vec3{13.2, 1, 0.5}, miner.Pos{X: 12, Y: 1}},
		"between two":     {mgl32.Vec3{17.1, 1, 0.5}, miner.Pos{X: 17, Y: 1}},
	} {
		if got := footCell(w, tc.feet); got != tc.want {
			t.Errorf("%s: cell %v, want %v", name, got, tc.want)
		}
	}
}

// Every block that the game lets a player walk through is open to the walkers, except where it hurts, sets
// something off, is under water or is someone's crop.
func TestWalkersPassWhatHasNoCollision(t *testing.T) {
	wall := regexp.MustCompile("^((flowing_)?(water|lava)|bubble_column|kelp|web|(soul_)?fire|portal|sculk_vein|sweet_berry_bush|wither_rose|trip_wire|" +
		"tripwire_hook|chalkboard|sea_pickle|frog_spawn|small_dripleaf_block|nether_wart|beetroot|carrots|potatoes|wheat|torchflower_crop)$|" +
		"_pressure_plate$|coral|_stem$|sign$|banner$")
	walked := 0
	for name, shape := range blockShapes() {
		class := miner.Classify("minecraft:" + name)
		open := class == miner.Air || class == miner.Passable
		if shape.top == 0 && open == wall.MatchString(name) {
			t.Errorf("%s: open to walkers is %v", name, open)
		}
		if shape.top > 0 && open && !strings.HasSuffix(name, "carpet") {
			t.Errorf("%s stops the player, and walkers take it for open", name)
		}
		if open {
			walked++
		}
	}
	if walked < 50 {
		t.Fatalf("only %d blocks looked at", walked)
	}
}

func TestGotoWalksOverTheForestFloor(t *testing.T) {
	for name, through := range map[string]bool{"leaf_litter": true, "wildflowers": true, "oak_sapling": true, "rail": true, "sweet_berry_bush": false, "oak_planks": false} {
		e := newPacketMoveEnv(t, blockSet{}, mgl32.Vec3{0.5, 0, 0.5})
		w := statesWorld(map[protocol.BlockPos]string{{3, 0, 0}: "minecraft:" + name, {3, 1, 0}: "minecraft:air", {3, 2, 0}: "minecraft:stone"}, nil)
		e.w.BlockAt, e.w.BlockStateAt = w.BlockAt, w.BlockStateAt
		e.cmd(".goto 5 0 0")
		crossed, highest := false, float32(0)
		for range 100 {
			e.step()
			feet := e.eye.Sub(mgl32.Vec3{0, EyeHeight, 0})
			crossed, highest = crossed || posFromVec3(feet) == miner.Pos{X: 3}, max(highest, feet[1])
		}
		if at := posFromVec3(e.eye.Sub(mgl32.Vec3{0, EyeHeight, 0})); at != (miner.Pos{X: 5}) || crossed != through || highest > 0.01 {
			t.Errorf("%s: ended at %v, went through it: %v, up to %.2f, said %v", name, at, crossed, highest, e.ctx.said)
		}
	}
}
