package hack

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// toolSim is the build simulator with the Builder in front of AutoBuild and a library of its own.
type toolSim struct {
	*buildSim
	t    *testing.T
	tool *BuildTool
	lib  mcstructure.Library
	path string
}

func newToolSim(t *testing.T) *toolSim {
	t.Helper()
	w, grid := builderTestWorld()
	w.BlockAt = func(x, y, z int32) (string, bool) {
		id, _ := w.BlockIDAt(x, y, z)
		return xray.BlockName(id)
	}
	for x := int32(-12); x <= 20; x++ {
		for z := int32(-12); z <= 12; z++ {
			for y := int32(61); y <= 63; y++ {
				grid.set(x, y, z, "minecraft:stone", nil)
			}
		}
	}
	dir := t.TempDir()
	s := &toolSim{t: t, tool: NewBuildTool(), lib: mcstructure.Library{Dir: filepath.Join(dir, "structures")}, path: filepath.Join(dir, "jobs", "world.json")}
	s.buildSim = &buildSim{w: w, grid: grid, b: NewAutoBuilder(), ctx: &fakeCtx{}, client: w.Self.Pos}
	s.m = NewManager(s.ctx, w, "", []Module{s.b, s.tool})
	if err := s.m.BindBuilderJob(s.lib, s.path); err != nil {
		t.Fatal(err)
	}
	w.Inventory[0], w.Inventory[1], w.Inventory[2], w.Inventory[3] = item(16, 1), item(10, 64), item(11, 64), item(13, 64) // pickaxe, cobblestone, planks, stairs
	w.Self.HeldSlot, w.Self.OnGround = 2, true
	s.do(BuildToolCommand{Action: "on"})
	return s
}

func (s *toolSim) do(cmd BuildToolCommand) {
	s.t.Helper()
	if err := s.m.BuildToolControl(cmd); err != nil {
		s.t.Fatalf("%+v: %v", cmd, err)
	}
}

func (s *toolSim) fails(cmd BuildToolCommand, want string) {
	s.t.Helper()
	if err := s.m.BuildToolControl(cmd); err == nil || !strings.Contains(err.Error(), want) {
		s.t.Fatalf("%+v: got %v, want an error with %q", cmd, err, want)
	}
}

func (s *toolSim) options(edit func(*BuildToolOptions)) {
	s.t.Helper()
	o := s.m.BuildToolStatus().Options
	edit(&o)
	s.do(BuildToolCommand{Action: "options", Options: &o})
}

func cell(x, y, z int32) *mcstructure.Pos { return &mcstructure.Pos{X: x, Y: y, Z: z} }

func (s *toolSim) points(ps ...*mcstructure.Pos) {
	s.t.Helper()
	for i, p := range ps {
		s.do(BuildToolCommand{Action: "point", Point: i + 1, From: "at", Pos: p})
	}
}

// send plays one input and returns what the server gets.
func (s *toolSim) send(edit func(*packet.PlayerAuthInput)) *packet.PlayerAuthInput {
	s.tick++
	p := authInput(s.client, s.tick)
	if edit != nil {
		edit(p)
	}
	out, _ := s.m.HandleClient(p)
	_ = s.tool.OnTick(s.ctx, s.w)
	return out.(*packet.PlayerAuthInput)
}

func press(action int32, x, y, z, face int32) func(*packet.PlayerAuthInput) {
	return func(p *packet.PlayerAuthInput) {
		p.InputData.Set(packet.InputFlagPerformBlockActions)
		p.BlockActions = protocol.Option([]protocol.PlayerBlockAction{{Action: action, BlockPos: protocol.BlockPos{x, y, z}, Face: face}})
	}
}

// tapOn touches a block and lets go again.
func (s *toolSim) tapOn(x, y, z, face int32) {
	s.t.Helper()
	out := s.send(press(protocol.PlayerActionStartBreak, x, y, z, face))
	if actions, _ := out.BlockActions.Value(); len(actions) != 0 || out.InputData.Load(packet.InputFlagPerformBlockActions) {
		s.t.Fatalf("the server hears of the tap: %+v", actions)
	}
	for range 6 {
		s.send(nil)
	}
}

func (s *toolSim) finish() {
	s.t.Helper()
	s.run(s.t, 4000, nil)
	if s.b.job.State != "complete" {
		s.t.Fatalf("state %q after %d ticks: %q, terrain %+v, events %v", s.b.job.State, s.tick, s.m.BuilderStatus().Activity, s.b.terrainReport, s.b.events)
	}
}

func (s *toolSim) expect(name string, ps ...*mcstructure.Pos) {
	s.t.Helper()
	for _, p := range ps {
		if got := s.at(*p); got != name {
			s.t.Fatalf("%v holds %s, want %s", *p, got, name)
		}
	}
}

func box(a, b *mcstructure.Pos) (out []*mcstructure.Pos) {
	for x := a.X; x <= b.X; x++ {
		for y := a.Y; y <= b.Y; y++ {
			for z := a.Z; z <= b.Z; z++ {
				out = append(out, cell(x, y, z))
			}
		}
	}
	return out
}

func TestBuildToolTwoTapsToAFinishedWall(t *testing.T) {
	s := newToolSim(t)
	s.options(func(o *BuildToolOptions) { o.Height = 2 })
	s.tapOn(2, 63, -1, 1)
	st := s.m.BuildToolStatus()
	if st.A == nil || *st.A != *cell(2, 64, -1) || st.B != nil || st.Plan == nil || !st.Plan.Following {
		t.Fatalf("after one tap: %+v, plan %+v", st, st.Plan)
	}
	s.tapOn(2, 63, 1, 1)
	st = s.m.BuildToolStatus()
	if st.B == nil || st.Plan.Size != [3]int32{1, 2, 3} || st.Plan.Blocks != 6 || len(st.Plan.Materials) != 1 {
		t.Fatalf("plan: %+v", st.Plan)
	}
	if row := st.Plan.Materials[0]; row.ItemName != "minecraft:oak_planks" || row.Needed != 6 || row.Have != 64 || row.Missing != 0 {
		t.Fatalf("material: %+v", row)
	}
	if len(sentTo[*packet.PrimitiveShapes](s.ctx.toClient)) == 0 {
		t.Fatal("the plan is not shown")
	}
	s.do(BuildToolCommand{Action: "build"})
	if c := s.b.job.Config; c.Replace || c.Terrain || c.Mode != "semi" {
		t.Fatalf("a plain wall needs no breaking: %+v", c)
	}
	s.finish()
	s.expect("oak_planks", box(cell(2, 64, -1), cell(2, 65, 1))...)
	if st = s.m.BuildToolStatus(); st.A != nil || len(st.Undo) != 1 || st.Undo[0].Blocks != 6 || !strings.HasPrefix(st.Undo[0].Name, "Wall 1 x 2 x 3") {
		t.Fatalf("after the build: %+v", st)
	}
	if list, _ := s.lib.List(); len(list) != 0 {
		t.Fatalf("the draft shows in the library: %+v", list)
	}
}

func TestBuildToolSwallowsTapsOnlyWhileOn(t *testing.T) {
	s := newToolSim(t)
	// A held press goes through start, crack and the break the game expects.
	s.send(press(protocol.PlayerActionStartBreak, 2, 63, 0, 1))
	s.ctx.toClient = nil
	for _, action := range []int32{protocol.PlayerActionCrackBreak, protocol.PlayerActionPredictDestroyBlock} {
		if out := s.send(press(action, 2, 63, 0, 1)); out.InputData.Load(packet.InputFlagPerformBlockActions) {
			t.Fatalf("action %d of a held tap reaches the server", action)
		}
	}
	back := sentTo[*packet.UpdateBlock](s.ctx.toClient)
	if len(back) != 1 || back[0].Position != (protocol.BlockPos{2, 63, 0}) || back[0].NewBlockRuntimeID != s.grid.blocks[*cell(2, 63, 0)] {
		t.Fatalf("the game did not get its block back: %+v", back)
	}
	if st := s.m.BuildToolStatus(); st.A == nil || st.B != nil {
		t.Fatalf("one held press is one point: %+v", st)
	}
	for range 6 {
		s.send(nil)
	}

	// A click with a block in hand: no block appears, and the stack is whole again.
	s.ctx.toClient = nil
	click := &packet.InventoryTransaction{TransactionData: &protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickBlock,
		TriggerType: protocol.TriggerTypePlayerInput, BlockPosition: protocol.BlockPos{4, 63, 0}, BlockFace: 1, HotBarSlot: 2, HeldItem: s.w.Inventory[2]}}
	if _, drop := s.m.HandleClient(click); !drop {
		t.Fatal("the click reaches the server")
	}
	if st := s.m.BuildToolStatus(); st.B == nil || *st.B != *cell(4, 64, 0) {
		t.Fatalf("the click did not set point 2: %+v", st)
	}
	ghost := slices.ContainsFunc(sentTo[*packet.UpdateBlock](s.ctx.toClient), func(u *packet.UpdateBlock) bool {
		return u.Position == protocol.BlockPos{4, 64, 0} && u.NewBlockRuntimeID == builderAirHash
	})
	slots := sentTo[*packet.InventorySlot](s.ctx.toClient)
	if !ghost || len(slots) != 1 || slots[0].Slot != 2 || slots[0].NewItem.Stack.Count != 64 {
		t.Fatalf("ghost block taken back: %v, slots %+v", ghost, slots)
	}

	// The repeats of a held button set no more points.
	click.TransactionData.(*protocol.UseItemTransactionData).TriggerType = protocol.TriggerTypeSimulationTick
	click.TransactionData.(*protocol.UseItemTransactionData).BlockPosition = protocol.BlockPos{6, 63, 0}
	if _, drop := s.m.HandleClient(click); !drop || *s.m.BuildToolStatus().B != *cell(4, 64, 0) {
		t.Fatal("a held button changed the points or got through")
	}

	s.do(BuildToolCommand{Action: "off"})
	if out := s.send(press(protocol.PlayerActionStartBreak, 2, 63, 0, 1)); !out.InputData.Load(packet.InputFlagPerformBlockActions) {
		t.Fatal("the tool is off and still swallows taps")
	}
	if _, drop := s.m.HandleClient(click); drop {
		t.Fatal("the tool is off and still swallows clicks")
	}
}

func TestBuildToolLeavesABreakThatBeganBefore(t *testing.T) {
	s := newToolSim(t)
	s.do(BuildToolCommand{Action: "off"})
	s.send(press(protocol.PlayerActionStartBreak, 2, 63, 0, 1))
	s.do(BuildToolCommand{Action: "on"})
	out := s.send(press(protocol.PlayerActionPredictDestroyBlock, 2, 63, 0, 1))
	if actions, _ := out.BlockActions.Value(); len(actions) != 1 || s.m.BuildToolStatus().A != nil {
		t.Fatalf("the end of an earlier break is lost: %+v", actions)
	}
}

func TestBuildToolTapInTheAirAndOnFood(t *testing.T) {
	s := newToolSim(t)
	s.do(BuildToolCommand{Action: "tool", Tool: "line"})
	swing := func(p *packet.PlayerAuthInput) { p.InputData.Set(packet.InputFlagMissedSwing) }
	s.w.Self.HeldSlot = 0 // a pickaxe: just a swing
	s.send(swing)
	if s.m.BuildToolStatus().A != nil {
		t.Fatal("a swing without a block set a point")
	}
	s.w.Self.HeldSlot = 2
	s.send(swing) // yaw 0 looks along +z, 5 blocks from the eye
	if st := s.m.BuildToolStatus(); st.A == nil || *st.A != *cell(0, 65, 5) {
		t.Fatalf("point in the air: %+v", st.A)
	}
	eat := &packet.InventoryTransaction{TransactionData: &protocol.UseItemTransactionData{ActionType: protocol.UseItemActionClickAir, HeldItem: item(17, 1)}}
	if _, drop := s.m.HandleClient(eat); drop {
		t.Fatal("eating is swallowed")
	}
}

func TestBuildToolMirrorTurnAndRepeat(t *testing.T) {
	s := newToolSim(t)
	s.w.Self.HeldSlot = 3 // stairs
	s.send(nil)
	s.do(BuildToolCommand{Action: "tool", Tool: "stairs"})
	s.points(cell(2, 64, 5), cell(4, 64, 5))
	plan := func() map[mcstructure.Pos]map[string]any {
		s.send(nil)
		if s.tool.plan.err != nil {
			t.Fatal(s.tool.plan.err)
		}
		out := map[mcstructure.Pos]map[string]any{}
		for _, c := range s.tool.plan.job {
			out[c.Pos] = c.States
		}
		return out
	}
	if got := plan(); len(got) == 0 || got[*cell(2, 64, 5)]["weirdo_direction"] != int32(0) {
		t.Fatalf("stairs that climb east: %v", got)
	}
	n := len(plan())
	s.do(BuildToolCommand{Action: "turn"})
	if got := plan(); got[*cell(2, 65, 6)]["weirdo_direction"] != int32(2) { // a quarter turn: they climb south now
		t.Fatalf("turned: %v", got)
	}
	s.options(func(o *BuildToolOptions) {
		o.Rotation, o.Symmetry, o.Middle = 0, "x", cell(0, 64, 0)
		o.RepeatTimes, o.RepeatStep = 3, mcstructure.Pos{Z: -2}
	})
	got := plan()
	if len(got) != n*2*3 {
		t.Fatalf("%d blocks, want %d mirrored and three times", len(got), n*2*3)
	}
	if got[*cell(-2, 64, 1)]["weirdo_direction"] != int32(1) {
		t.Fatalf("the mirror image climbs the wrong way: %v", got[*cell(-2, 64, 1)])
	}
	s.do(BuildToolCommand{Action: "nudge", Direction: "up", Count: 3})
	if _, ok := plan()[*cell(2, 67, 5)]; !ok {
		t.Fatal("nudged up, the plan stayed")
	}
}

func TestBuildToolLimits(t *testing.T) {
	s := newToolSim(t)
	s.fails(BuildToolCommand{Action: "build"}, "set a point")
	s.fails(BuildToolCommand{Action: "tool", Tool: "castle"}, "no tool")
	s.fails(BuildToolCommand{Action: "nudge", Direction: "up"}, "point first")
	s.fails(BuildToolCommand{Action: "dance"}, "no action")
	s.fails(BuildToolCommand{Action: "undo"}, "nothing to undo")
	s.fails(BuildToolCommand{Action: "stop"}, "nothing is being built")
	s.fails(BuildToolCommand{Action: "point", From: "at", Pos: cell(0, 5000, 0)}, "outside the world")
	good := s.m.BuildToolStatus().Options
	for want, edit := range map[string]func(*BuildToolOptions){
		"thickness":         func(o *BuildToolOptions) { o.Thickness = 40 },
		"turn it by":        func(o *BuildToolOptions) { o.Rotation = 45 },
		"how far apart":     func(o *BuildToolOptions) { o.RepeatTimes = 2 },
		"no block called":   func(o *BuildToolOptions) { o.Mix = []mcstructure.MixPart{{Name: "cheese wall", Weight: 1}} },
		"cannot be used":    func(o *BuildToolOptions) { o.Mix = []mcstructure.MixPart{{Name: "water", Weight: 1}} },
		"share of a block":  func(o *BuildToolOptions) { o.Mix = []mcstructure.MixPart{{Name: "stone"}} },
		"symmetry is none,": func(o *BuildToolOptions) { o.Symmetry = "sideways" },
	} {
		o := good
		edit(&o)
		s.fails(BuildToolCommand{Action: "options", Options: &o}, want)
	}
	if got := s.m.BuildToolStatus().Options; got.Thickness != good.Thickness || got.Rotation != 0 || len(got.Mix) != 0 {
		t.Fatalf("a refused change stuck: %+v", got)
	}
	s.do(BuildToolCommand{Action: "tool", Tool: "box"})
	s.points(cell(0, 0, 0), cell(90, 90, 90))
	s.fails(BuildToolCommand{Action: "build"}, "too big")
	s.points(cell(0, 0, 0), cell(5000, 0, 0))
	s.fails(BuildToolCommand{Action: "build"}, "too big")
	if s.b.job != nil {
		t.Fatal("a refused plan became a job")
	}
	s.w.Self.GameMode = packet.GameTypeCreative
	s.points(cell(2, 64, 0), cell(3, 64, 0))
	s.fails(BuildToolCommand{Action: "build"}, "Survival")
}

func TestBuildToolMixAndGradient(t *testing.T) {
	s := newToolSim(t)
	s.options(func(o *BuildToolOptions) {
		o.Height, o.Seed = 8, 7
		o.Mix = []mcstructure.MixPart{{Name: "Oak Planks", Weight: 1}, {Name: "cobblestone", Weight: 1}}
	})
	s.points(cell(2, 64, 2), cell(11, 64, 2))
	count := func(low, high int32) (planks int) {
		s.send(nil)
		for _, c := range s.tool.plan.job {
			if c.Name == "minecraft:oak_planks" && c.Pos.Y >= low && c.Pos.Y <= high {
				planks++
			}
		}
		return planks
	}
	if n := count(64, 71); n < 20 || n > 60 {
		t.Fatalf("%d of 80 blocks are planks, want about half", n)
	}
	s.options(func(o *BuildToolOptions) { o.Gradient = true })
	if below, above := count(64, 65), count(70, 71); below != 20 || above != 0 {
		t.Fatalf("a gradient has %d planks below and %d above, want 20 and 0", below, above)
	}
}

func TestBuildToolKeysAndPreviewCleanUp(t *testing.T) {
	s := newToolSim(t)
	run := func(line string) string {
		t.Helper()
		s.ctx.said = nil
		if handled, err := s.m.Command(line); !handled || err != nil {
			t.Fatalf("%s: %v, %v", line, handled, err)
		}
		return strings.Join(s.ctx.said, " ")
	}
	if said := run(".shape next"); s.tool.tool != "floor" || strings.Contains(said, ".shape") {
		t.Fatalf("next tool: %s, said %q", s.tool.tool, said)
	}
	run(".shape tool wall")
	s.w.Self.Pitch = 90 // straight down: the block under the feet
	run(".shape point")
	run(".shape point 2 3 64 0")
	if st := s.m.BuildToolStatus(); st.A == nil || *st.A != *cell(0, 64, 0) || st.B == nil || *st.B != *cell(3, 64, 0) {
		t.Fatalf("points from keys: %+v", st)
	}
	run(".shape point 1 feet")
	run(".shape nudge east 2")
	run(".shape turn")
	run(".shape mirror")
	if st := s.m.BuildToolStatus(); *st.A != *cell(2, 64, 0) || *st.B != *cell(5, 64, 0) || st.Options.Rotation != 90 || st.Options.Mirror != "x" {
		t.Fatalf("after nudge, turn and mirror: %+v", st)
	}
	if said := run(".shape point 1 2"); !strings.Contains(said, "X, Y") && !strings.Contains(said, "your aim") {
		t.Fatalf("a broken place says %q", said)
	}

	s.send(nil)
	shown := map[uint64]bool{}
	for _, pk := range sentTo[*packet.PrimitiveShapes](s.ctx.toClient) {
		for _, shape := range pk.Shapes {
			shown[shape.NetworkID] = true
		}
	}
	if len(shown) == 0 || len(shown) > toolMaxBoxes+4 {
		t.Fatalf("%d outlines", len(shown))
	}
	s.ctx.toClient = nil
	run(".shape off")
	gone := sentTo[*packet.PrimitiveShapes](s.ctx.toClient)
	if len(gone) == 0 || len(gone[0].Shapes) != len(shown) {
		t.Fatalf("outlines left in the game: showed %d, removed %+v", len(shown), gone)
	}
	run(".shape point feet") // a point turns the tool on again
	s.w.Self.Dimension = packet.DimensionNether
	s.send(nil)
	if st := s.m.BuildToolStatus(); !st.Enabled || st.A != nil {
		t.Fatalf("points of another dimension stay: %+v", st)
	}
}

func TestBuildToolRefusesBesideAnotherJob(t *testing.T) {
	s := newToolSim(t)
	mine := NewAutoMine()
	mine.marks[autoMineKey{0, miner.Pos{X: 1, Y: 63}}] = &autoMineMark{kind: "stone"}
	mine.setEnabled(true)
	s.m.byID["automine"] = mine
	s.points(cell(2, 64, 0), cell(2, 64, 1))
	s.fails(BuildToolCommand{Action: "build"}, "Auto Mine is still running")
}

func TestBuildToolBigPlansShowTheirEdgesWhileAiming(t *testing.T) {
	s := newToolSim(t)
	s.do(BuildToolCommand{Action: "tool", Tool: "box"})
	s.options(func(o *BuildToolOptions) { o.Height = 200 })
	s.points(cell(-20, 64, -20))
	s.w.Self.Pitch = 45
	s.send(nil)
	if p := s.m.BuildToolStatus().Plan; p == nil || !p.Rough || !p.Following || p.Size[1] != 200 || p.Blocks != 0 {
		t.Fatalf("a plan too big to follow: %+v", p)
	}
}
