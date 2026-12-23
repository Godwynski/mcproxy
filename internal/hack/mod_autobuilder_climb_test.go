package hack

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// buildSim runs a Full auto job against a small server that places, digs and counts items the way
// Bedrock does. The client itself never moves.
type buildSim struct {
	w       *World
	grid    *builderWorldGrid
	b       *AutoBuilder
	m       *Manager
	ctx     *fakeCtx
	client  mgl32.Vec3
	sent    []mgl32.Vec3
	tick    uint64
	refuse  func(mcstructure.Pos) bool // placements the server turns down
	highest float32                    // greatest feet height sent
	placed  []mcstructure.Pos          // in the order the server took them
	turned  []mcstructure.Pos          // blocks that came out facing the wrong way
	returns bool                       // dug support blocks go back into the inventory
	refused int                        // clicks out of range or with a wrong held count
	pour    bool                       // water flows, see flow
	wild    bool                       // there is water that the plan does not have
	taken   int                        // buckets filled again
	simStorage
}

func newBuildSim(t *testing.T, anchor mcstructure.Pos, edit func(*BuilderConfig), blocks ...mcstructure.Block) *buildSim {
	t.Helper()
	w, grid := builderTestWorld()
	w.BlockAt = func(x, y, z int32) (string, bool) {
		id, _ := w.BlockIDAt(x, y, z)
		return xray.BlockName(id)
	}
	for x := int32(-12); x <= 20; x++ {
		for z := int32(-12); z <= 12; z++ {
			grid.set(x, 63, z, "minecraft:stone", nil)
		}
	}
	config := DefaultBuilderConfig()
	config.Anchor, config.Mode, config.Scaffold = anchor, "automatic", "minecraft:cobblestone"
	if edit != nil {
		edit(&config)
	}
	size := [3]int32{1, 1, 1}
	blocks = slices.Clone(blocks)
	for i := range blocks {
		b := &blocks[i]
		b.Name = "minecraft:" + b.Name
		b.ItemName, b.AltItems, b.DoublePlace, _ = mcstructure.ResolveSurvivalItem(b.Name, b.States)
		if mcstructure.Fluid(b.Name) != "" {
			b.ItemName, b.NonSolid = b.Name+"_bucket", true
		}
		size = [3]int32{max(size[0], b.X+1), max(size[1], b.Y+1), max(size[2], b.Z+1)}
	}
	plan := &mcstructure.Structure{Size: size}
	for _, b := range blocks { // as the parser sorts them
		if up, _ := b.States["upper_block_bit"].(bool); up {
			plan.Linked = append(plan.Linked, b)
		} else {
			plan.Blocks = append(plan.Blocks, b)
		}
	}
	b := NewAutoBuilder()
	b.installJob(&builderJob{Config: config, State: "running"}, plan.Transform("test", anchor, 0, "none"), plan)
	b.activateJob(w)
	s := &buildSim{w: w, grid: grid, b: b, ctx: &fakeCtx{}, client: w.Self.Pos}
	s.m = NewManager(s.ctx, w, "", []Module{b})
	w.Inventory[0], w.Inventory[1], w.Inventory[2], w.Inventory[3] = item(16, 1), item(10, 32), item(11, 32), item(13, 32) // pickaxe, cobblestone, planks, stairs
	return s
}

func (s *buildSim) at(p mcstructure.Pos) string {
	id, _ := s.w.BlockIDAt(p.X, p.Y, p.Z)
	name, _ := xray.BlockName(id)
	return strings.TrimPrefix(name, "minecraft:")
}

func (s *buildSim) place(use protocol.UseItemTransactionData) {
	if use.ActionType != protocol.UseItemActionClickBlock {
		return
	}
	clicked := mcstructure.Pos{X: use.BlockPosition[0], Y: use.BlockPosition[1], Z: use.BlockPosition[2]}
	stack := &s.w.Inventory[use.HotBarSlot]
	name := s.w.ItemName(*stack)
	if s.openAt(clicked) || s.useBucket(use, clicked) {
		return
	}
	if hoe := strings.HasSuffix(name, "_hoe"); hoe || strings.HasSuffix(name, "_shovel") {
		if ground := s.at(clicked); use.BlockFace != 1 || ground != "dirt" && ground != "grass_block" {
			return
		}
		if hoe {
			s.update(clicked, "minecraft:farmland", map[string]any{"moisturized_amount": int32(0)})
		} else {
			s.update(clicked, "minecraft:grass_path", nil)
		}
		return
	}
	if strings.HasSuffix(name, "candle") && s.at(clicked) == "cake" {
		if stack.Stack.Count > 0 && use.HeldItem.Stack.Count == stack.Stack.Count {
			stack.Stack.Count--
			s.update(clicked, name+"_cake", map[string]any{"lit": false})
			s.m.HandleServer(&packet.InventoryContent{WindowID: protocol.WindowIDInventory, Content: slices.Clone(s.w.Inventory)})
		}
		return
	}
	at := clicked
	count := int32(1) // candles in the cell
	if i, ok := s.b.blueprint.ByPos[clicked]; ok && s.at(clicked) == "candle" && s.b.blueprint.Blocks[i].Name == "minecraft:candle" {
		_, got, _ := mcstructure.VanillaState(s.grid.blocks[clicked])
		count = got["candles"].(int32) + 2
	} else if s.at(at) != "air" && mcstructure.Fluid(s.at(at)) == "" {
		n := builderFaceNormal[use.BlockFace]
		at = mcstructure.Pos{X: at.X + int32(n[0]), Y: at.Y + int32(n[1]), Z: at.Z + int32(n[2])}
	}
	corner := mgl32.Vec3{float32(use.BlockPosition[0]), float32(use.BlockPosition[1]), float32(use.BlockPosition[2])}
	bad := corner.Sub(use.Position).Len() > 7.2 || use.HeldItem.Stack.Count != stack.Stack.Count
	if bad {
		s.refused++
	}
	id, _ := s.w.BlockIDAt(at.X, at.Y, at.Z)
	if (s.at(at) == "air" || mcstructure.Fluid(s.at(at)) != "" || count > 1) && stack.Stack.Count > 0 && !bad && (s.refuse == nil || !s.refuse(at)) {
		block := name
		var states map[string]any
		if i, ok := s.b.blueprint.ByPos[at]; ok {
			want := s.b.blueprint.Blocks[i]
			if want.ItemName == name && mcstructure.Tool(want.Name) == "" {
				block, states = want.Name, maps.Clone(want.States)
			} else if name == "minecraft:cake" {
				states = map[string]any{"bite_counter": int32(0)}
			}
			switch {
			case block == "minecraft:candle":
				states["candles"] = count - 1
			case states["growth"] != nil: // planted, not grown
				states["growth"] = int32(0)
			}
			if up, ok := mcstructure.Companion(want); ok && strings.HasSuffix(want.Name, "_door") {
				states["door_hinge_bit"] = false
				s.update(up, want.Name, map[string]any{"minecraft:cardinal_direction": states["minecraft:cardinal_direction"],
					"door_hinge_bit": s.hinge(at), "open_bit": false, "upper_block_bit": true})
			}
			if !mcstructure.TurnsRight(want, use.Position) {
				s.turned = append(s.turned, at)
			}
		}
		s.putDown(at, *stack)
		stack.Stack.Count--
		if name == "minecraft:powder_snow_bucket" {
			s.w.ItemNames[48] = "minecraft:bucket"
			*stack = item(48, 1)
		}
		s.placed = append(s.placed, at)
		id = s.grid.set(at.X, at.Y, at.Z, block, states)
	}
	s.m.HandleServer(&packet.UpdateBlock{Position: protocol.BlockPos{at.X, at.Y, at.Z}, NewBlockRuntimeID: id})
	s.m.HandleServer(&packet.InventoryContent{WindowID: protocol.WindowIDInventory, Content: slices.Clone(s.w.Inventory)})
}

// hinge is the game's choice for a door at p that faces east: on the right beside a door on the left, or
// beside the higher wall.
func (s *buildSim) hinge(p mcstructure.Pos) bool {
	next := func(dx, dy int32) string { return s.at(mcstructure.Pos{X: p.X + dx, Y: p.Y + dy, Z: p.Z}) }
	wall := func(dx int32) (n int) {
		for dy := range int32(2) {
			if name := next(dx, dy); name != "air" && !strings.HasSuffix(name, "_door") {
				n++
			}
		}
		return n
	}
	return next(-1, 0) == "wooden_door" && next(1, 0) != "wooden_door" || wall(1) > wall(-1)
}

func (s *buildSim) update(p mcstructure.Pos, name string, states map[string]any) {
	id := s.grid.set(p.X, p.Y, p.Z, name, states)
	s.m.HandleServer(&packet.UpdateBlock{Position: protocol.BlockPos{p.X, p.Y, p.Z}, NewBlockRuntimeID: id})
}

// run plays ticks inputs, or fewer when done says so.
func (s *buildSim) run(t *testing.T, ticks int, done func() bool) {
	t.Helper()
	for range ticks {
		if s.b.job.State != "running" && s.b.job.State != "cleanup" || done != nil && done() {
			return
		}
		s.tick++
		s.ctx.toClient, s.ctx.toServer = nil, nil
		if !s.b.navigator.pup.engaged { // the game lets the player fall
			fall := mgl32.Vec3{0, -0.5, 0}
			got := moveAABB(s.client.Sub(mgl32.Vec3{0, EyeHeight, 0}), fall, worldTops(s.w))
			s.client, s.w.Self.OnGround = s.client.Add(got), got != fall
		}
		_ = s.b.OnTick(s.ctx, s.w)
		out, _ := s.m.HandleClient(authInput(s.client, s.tick))
		s.b.sessionClose()
		p := out.(*packet.PlayerAuthInput)
		s.sent = append(s.sent, p.Position)
		s.highest = max(s.highest, p.Position.Y()-EyeHeight)
		for _, mv := range sentTo[*packet.MovePlayer](s.ctx.toClient) {
			s.client = mv.Position
		}
		if use, ok := p.ItemInteractionData.Value(); ok {
			s.place(use)
		}
		for _, use := range sentUses(s.ctx) {
			s.place(use)
		}
		s.serve(t)
		s.flow(t, p.Position)
		s.checkKick(t)
		actions, _ := p.BlockActions.Value()
		for _, a := range actions {
			if a.Action == protocol.PlayerActionPredictDestroyBlock {
				s.breakBox(mcstructure.Pos{X: a.BlockPos[0], Y: a.BlockPos[1], Z: a.BlockPos[2]})
				if at := (mcstructure.Pos{X: a.BlockPos[0], Y: a.BlockPos[1], Z: a.BlockPos[2]}); s.returns && s.at(at) == "cobblestone" { // picked up again
					s.w.Inventory[1].Stack.Count++
					s.m.HandleServer(&packet.InventoryContent{WindowID: protocol.WindowIDInventory, Content: slices.Clone(s.w.Inventory)})
				}
				id := s.grid.set(a.BlockPos[0], a.BlockPos[1], a.BlockPos[2], "minecraft:air", nil)
				s.m.HandleServer(&packet.UpdateBlock{Position: a.BlockPos, NewBlockRuntimeID: id})
			}
		}
	}
}

// checkKick fails the test for what BDS 1.26.70 answers with a kick "for exploiting": a block action in a
// packet of its own instead of on the player's input.
func (s *buildSim) checkKick(t *testing.T) {
	t.Helper()
	for _, a := range sentTo[*packet.PlayerAction](s.ctx.toServer) {
		t.Fatalf("sent PlayerAction %d on its own: the server kicks for that", a.ActionType)
	}
}

// supports counts the temporary support blocks standing in the world.
func (s *buildSim) supports() (n int) {
	for _, id := range s.grid.blocks {
		if name, _ := xray.BlockName(id); name == "minecraft:cobblestone" {
			n++
		}
	}
	return n
}

func roof(y int32) []mcstructure.Block {
	return []mcstructure.Block{{Y: y, Name: "oak_planks"}, {Y: y, Z: 1, Name: "oak_planks"}, {X: 1, Y: y, Name: "oak_planks"}}
}

// correct has the server move the walking player a little and say so often enough that the walk is given up.
func (s *buildSim) correct() {
	for range puppetCorrLimit {
		pup := s.b.navigator.pup
		if !pup.engaged || len(pup.history) == 0 {
			return
		}
		pup.corrFence = 0
		c := pup.history[len(pup.history)-1]
		s.m.HandleServer(&packet.CorrectPlayerMovePrediction{PredictionType: packet.PredictionTypePlayer,
			Position: c.before.feet.Add(mgl32.Vec3{0.01, EyeHeight, 0}), Delta: c.before.vel, OnGround: c.before.onGround, Tick: c.tick - 1})
	}
}

// Stopped by the server at any height, on the way up or down, the player comes down and the build goes on.
func TestAutoBuildRecoversWhenTheServerStopsAClimb(t *testing.T) {
	for _, tc := range []struct {
		name  string
		phase areaClimbPhase
	}{{"aiming", areaClimbAim}, {"jumping", areaClimbJump}, {"block placed", areaClimbPlaced}, {"coming down", areaClimbDown}} {
		t.Run(tc.name, func(t *testing.T) {
			blocks := roof(9)
			s := newBuildSim(t, mcstructure.Pos{X: 6, Y: 64, Z: 0}, nil, blocks...)
			s.returns = true
			for stops := range 3 { // three times in a row, twice of them on the same spot
				s.run(t, 1500, func() bool {
					c := &s.b.climb
					return c.on && c.phase == tc.phase && c.col.Y >= c.base+2 && s.b.navigator.pup.failed == "" && len(s.b.navigator.pup.history) > 1
				})
				if s.b.job.State != "running" && s.b.job.State != "cleanup" {
					break
				}
				s.correct()
				if s.b.navigator.pup.failed == "" {
					t.Fatalf("stop %d: the walk was not given up", stops)
				}
				s.run(t, 1, nil)
			}
			if !slices.Contains(s.b.events, "The climb was interrupted. Trying again.") {
				t.Fatalf("no climb was interrupted: %v", s.b.events)
			}
			s.run(t, 6000, nil)
			s.down(t, blocks, 64)
		})
		t.Run(tc.name+", teleported to the same place", func(t *testing.T) {
			blocks := roof(9)
			s := newBuildSim(t, mcstructure.Pos{X: 6, Y: 64, Z: 0}, nil, blocks...)
			s.returns = true
			for range 2 {
				s.run(t, 1500, func() bool { return s.b.climb.on && s.b.climb.phase == tc.phase && s.b.climb.col.Y >= s.b.climb.base+2 })
				s.client = s.sent[len(s.sent)-1]
				s.m.HandleServer(&packet.MovePlayer{EntityRuntimeID: s.w.Self.RuntimeID, Position: s.client, Mode: packet.MoveModeTeleport})
				s.run(t, 1, nil)
			}
			s.run(t, 6000, nil)
			s.down(t, blocks, 64)
		})
	}
}

func TestAutoBuildClimbsToARoofAndTakesThePillarDown(t *testing.T) {
	s := newBuildSim(t, mcstructure.Pos{X: 6, Y: 64, Z: 0}, nil, roof(12)...)
	s.run(t, 4000, nil)
	if s.b.job.State != "complete" || s.b.placedCount != 3 {
		t.Fatalf("state %q, placed %d, %q, events %v", s.b.job.State, s.b.placedCount, s.b.activity, s.b.events)
	}
	if n := s.supports(); n != 0 || len(s.b.job.Scaffolds) != 0 {
		t.Fatalf("%d support blocks left standing, %d on record", n, len(s.b.job.Scaffolds))
	}
	if s.highest < 68 || s.highest > 74 {
		t.Fatalf("climbed to %.1f for a roof at y 76", s.highest)
	}
	if feet := s.sent[len(s.sent)-1].Y() - EyeHeight; feet > 64.1 {
		t.Fatalf("left the player %.1f blocks up", feet-64)
	}
	if far := builderJump(s.sent); far > 0.8 {
		t.Fatalf("the server saw a jump of %.2f blocks", far)
	}
	if s.w.Self.Moving() {
		t.Fatal("still holds the player after the job")
	}
}

func TestAutoBuildStoppedWhileDiggingAbortsOnTheNextInput(t *testing.T) {
	s := newBuildSim(t, mcstructure.Pos{X: 6, Y: 64, Z: 0}, nil, roof(12)...)
	s.w.Inventory[0] = protocol.ItemInstance{} // bare hands: slow enough to stop half way
	s.run(t, 4000, func() bool { return s.b.excavation.breaker.active })
	dug := s.b.excavation.breaker.pos
	if !s.b.excavation.breaker.active {
		t.Fatalf("never dug: %q", s.b.activity)
	}
	s.ctx.toServer = nil
	if err := s.m.BuilderControl(BuilderCommand{Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	s.checkKick(t)
	for i := range 2 {
		s.tick++
		out, _ := s.m.HandleClient(authInput(s.client, s.tick))
		actions, _ := out.(*packet.PlayerAuthInput).BlockActions.Value()
		if i == 0 && (len(actions) != 1 || actions[0].Action != protocol.PlayerActionAbortBreak || actions[0].BlockPos != dug) {
			t.Fatalf("the input after Stop carries %+v, want one abort at %v", actions, dug)
		}
		if i == 1 && len(actions) != 0 {
			t.Fatalf("aborted again: %+v", actions)
		}
	}
	s.checkKick(t)
}

// stop presses Stop. The player then falls back onto what is underfoot, if that came during a jump.
func (s *buildSim) stop(t *testing.T) {
	t.Helper()
	if err := s.m.BuilderControl(BuilderCommand{Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	s.checkKick(t)
	for _, mv := range sentTo[*packet.MovePlayer](s.ctx.toClient) {
		s.client = mv.Position
	}
	for range 20 {
		s.tick++
		feet := posFromVec3(s.client.Sub(mgl32.Vec3{0, EyeHeight, 0}))
		if s.at(mcstructure.Pos{X: feet.X, Y: feet.Y - 1, Z: feet.Z}) == "air" {
			s.client[1]--
		} else {
			s.client[1] = float32(feet.Y) + EyeHeight
		}
		s.m.HandleClient(authInput(s.client, s.tick))
	}
	s.w.Self.OnGround = true
}

// slab is a flat field of planks, sx by sz, y blocks up.
func slab(sx, y, sz int32) (out []mcstructure.Block) {
	for x := range sx {
		for z := range sz {
			out = append(out, mcstructure.Block{X: x, Y: y, Z: z, Name: "oak_planks"})
		}
	}
	return out
}

func (s *buildSim) carryPlanks() {
	for i := 2; i < 9; i++ {
		s.w.Inventory[i] = item(11, 64)
	}
}

// down fails the test unless the job is complete, its supports are gone and the player is back at floor.
func (s *buildSim) down(t *testing.T, blocks []mcstructure.Block, floor float32) {
	t.Helper()
	if s.b.job.State != "complete" {
		t.Fatalf("after %d ticks: state %q, %d of %d, %q, at %v, supports %d, events %v", s.tick, s.b.job.State, s.b.placedCount, len(blocks),
			s.m.BuilderStatus().Activity, s.client, s.supports(), s.b.events)
	}
	if n := s.supports(); n != 0 || len(s.b.job.Scaffolds) != 0 {
		t.Fatalf("%d support blocks left standing, %d on record", n, len(s.b.job.Scaffolds))
	}
	if feet := s.sent[len(s.sent)-1].Y() - EyeHeight; feet > floor+0.1 {
		t.Fatalf("left the player %.1f blocks up", feet-floor)
	}
	if far := builderJump(s.sent); far > 0.8 {
		t.Fatalf("the server saw a jump of %.2f blocks", far)
	}
}

// No pillar beside these reaches their middle: it has to be built from on top.
func TestAutoBuildFinishesWideBuildsFromOnTop(t *testing.T) {
	for name, blocks := range map[string][]mcstructure.Block{
		"wide roof":        slab(17, 10, 17),
		"two layers":       append(slab(14, 8, 14), slab(14, 9, 14)...),
		"floor on ground":  slab(21, 0, 21),
		"roof and chimney": append(slab(15, 8, 15), mcstructure.Block{X: 7, Y: 17, Z: 7, Name: "oak_planks"}),
	} {
		t.Run(name, func(t *testing.T) {
			s := newBuildSim(t, mcstructure.Pos{X: -1, Y: 64, Z: -10}, nil, blocks...)
			s.carryPlanks()
			s.returns = true
			s.run(t, 12000, nil)
			floor := float32(64)
			if name == "floor on ground" {
				floor = 65
			}
			s.down(t, blocks, floor)
			t.Log("ticks", s.tick)
		})
	}
}

// The build stands on a platform over a hill, with a tree beside it. From on top AutoBuild stays up there, also
// when it starts on the very edge; from below it climbs up once instead of beside each few blocks.
func TestAutoBuildOnAPlatform(t *testing.T) {
	const top = 72
	for name, tc := range map[string]struct {
		feet  mgl32.Vec3
		ticks uint64
	}{
		"middle":       {mgl32.Vec3{4.5, top, 4.5}, 130},
		"edge":         {mgl32.Vec3{5.2, top, -1.5}, 130},
		"corner":       {mgl32.Vec3{5.2, top, 5.2}, 130},
		"below":        {mgl32.Vec3{-7.5, 64, 0.5}, 600},
		"by the tree":  {mgl32.Vec3{-10.5, 64, -3.5}, 600},
		"a walk below": {mgl32.Vec3{18.5, 64, 10.5}, 700},

		"below, long way round":       {mgl32.Vec3{-7.5, 64, 0.5}, 600},
		"by the tree, long way round": {mgl32.Vec3{-10.5, 64, -3.5}, 600},
	} {
		t.Run(name, func(t *testing.T) {
			s := newBuildSim(t, mcstructure.Pos{X: -8, Y: top, Z: -7}, func(c *BuilderConfig) { c.Reach = 5 }, append(slab(3, 0, 3), slab(3, 1, 3)...)...)
			fill := func(x1, y1, z1, x2, y2, z2 int32, block string) {
				for x := x1; x <= x2; x++ {
					for y := y1; y <= y2; y++ {
						for z := z1; z <= z2; z++ {
							s.grid.set(x, y, z, "minecraft:"+block, nil)
						}
					}
				}
			}
			fill(-10, top-1, -10, 4, top-1, 4, "stone")
			fill(-10, 64, -10, -3, top-2, -1, "stone")
			fill(-12, top, -12, -11, top+3, 4, "oak_leaves")
			for i := int32(0); i < top-65 && strings.HasSuffix(name, "round"); i++ { // a way up, too far to walk
				fill(5+i, 64, -10, 5+i, top-2-i, -10, "stone")
			}
			s.returns, s.client = true, tc.feet.Add(mgl32.Vec3{0, EyeHeight, 0})
			s.w.Self.Pos, s.w.Self.OnGround = s.client, true
			lowest := float32(top)
			for s.tick < 4000 && s.b.job.State != "complete" {
				s.run(t, 1, nil)
				lowest = min(lowest, s.sent[len(s.sent)-1].Y()-EyeHeight)
			}
			if s.b.job.State != "complete" || s.tick > tc.ticks || s.supports() != 0 {
				t.Fatalf("%s after %d ticks, %d supports left, %q, events %v", s.b.job.State, s.tick, s.supports(), s.m.BuilderStatus().Activity, s.b.events)
			}
			if tc.feet.Y() == top && lowest < top-0.01 {
				t.Fatalf("left the platform, down to %.1f", lowest)
			}
		})
	}
}

func TestAutoBuildSaysWhenTheWalkIsTooLong(t *testing.T) {
	for name, tc := range map[string]struct {
		wall  func(z int32) bool // at x = 4, two high
		limit int
		want  string
	}{
		"far away":       {nil, 8, "it is a longer walk than the Travel limit allows (now 8). Walk closer, or raise it."},
		"a detour":       {func(z int32) bool { return z < 12 }, 24, "it is a longer walk than the Travel limit allows (now 24). Walk closer, or raise it."},
		"no way at all":  {func(int32) bool { return true }, 24, "there is no way to walk there. Clear one, or walk closer yourself."},
		"the limit does": {nil, 24, ""},
	} {
		t.Run(name, func(t *testing.T) {
			s := newBuildSim(t, mcstructure.Pos{X: -8, Y: 64, Z: -9}, func(c *BuilderConfig) { c.Scaffold, c.MaxTravel = "", tc.limit }, mcstructure.Block{Name: "oak_planks"})
			for z := int32(-12); z <= 12 && tc.wall != nil; z++ {
				for y := int32(64); y < 67 && tc.wall(z); y++ {
					s.grid.set(4, y, z, "minecraft:stone", nil)
				}
			}
			s.client = mgl32.Vec3{12.5, 64 + EyeHeight, -8.5}
			s.w.Self.Pos, s.w.Self.OnGround = s.client, true
			s.run(t, 200, nil)
			if tc.want == "" {
				if s.b.job.State != "complete" {
					t.Fatalf("%s, %q", s.b.job.State, s.m.BuilderStatus().Activity)
				}
				return
			}
			if got := s.m.BuilderStatus().Activity; got != "Next is oak planks at -8 64 -9: "+tc.want {
				t.Fatalf("said %q", got)
			}
		})
	}
}

// Barrels and the like turn up or down by where the player stands, so AutoBuild has to go there.
func TestAutoBuildGoesWhereABlockTurnsRight(t *testing.T) {
	barrel := func(x, y, z, face int32) mcstructure.Block {
		return mcstructure.Block{X: x, Y: y, Z: z, Name: "barrel", States: map[string]any{"facing_direction": face, "open_bit": uint8(0)}}
	}
	var row []mcstructure.Block
	for x := range int32(5) {
		row = append(row, barrel(x, 0, 0, 1), barrel(x, 3, 0, 0))
	}
	column := func(n int32) (out []mcstructure.Block) {
		for y := range n {
			out = append(out, mcstructure.Block{Y: y, Name: "oak_planks"})
		}
		return out
	}
	for name, blocks := range map[string][]mcstructure.Block{
		"up on the ground":       {barrel(0, 0, 0, 1)},
		"down above the head":    append(column(3), barrel(1, 2, 0, 0)),
		"down, high up":          append(column(10), barrel(1, 9, 0, 0)),
		"up, high up":            append(column(10), barrel(1, 9, 0, 1)),
		"down under a ceiling":   append(slab(9, 4, 9), barrel(4, 3, 4, 0)),
		"up and down in one row": row,
		"sideways, high up":      append(column(10), barrel(1, 9, 0, 4)),
	} {
		t.Run(name, func(t *testing.T) {
			s := newBuildSim(t, mcstructure.Pos{X: -3, Y: 64, Z: -9}, nil, blocks...)
			s.w.ItemNames[30] = "minecraft:barrel"
			s.carryPlanks()
			s.w.Inventory[4] = item(30, 32)
			s.returns = true
			s.run(t, 6000, nil)
			floor := float32(64)
			if name == "up and down in one row" { // it may end on top of the lower barrels
				floor = 65
			}
			s.down(t, blocks, floor)
			if len(s.turned) > 0 {
				t.Fatalf("placed the wrong way round: %v", s.turned)
			}
			t.Log("ticks", s.tick)
		})
	}
}

// A farm as it is saved: grown crops on tilled soil, a path and candles. The player plants seeds and tills
// dirt; what grows or gets wet by itself does not count as wrong.
func farm() (blocks []mcstructure.Block) {
	soil := map[string]any{"moisturized_amount": int32(7)}
	for x := range int32(9) {
		blocks = append(blocks, mcstructure.Block{X: x, Name: "farmland", States: soil},
			mcstructure.Block{X: x, Z: 1, Name: "grass_path"})
		crop := mcstructure.Block{X: x, Y: 1, Name: "wheat", States: map[string]any{"growth": int32(7)}}
		if x%2 == 0 {
			crop = mcstructure.Block{X: x, Y: 1, Name: "carrots", States: map[string]any{"growth": int32(4)}}
		}
		blocks = append(blocks, crop)
	}
	return append(blocks, mcstructure.Block{X: 4, Z: 3, Name: "candle", States: map[string]any{"candles": int32(2), "lit": true}})
}

func newFarmSim(t *testing.T, tools ...string) *buildSim {
	s := newBuildSim(t, mcstructure.Pos{X: -4, Y: 64, Z: -9}, func(c *BuilderConfig) { c.Replace = false }, farm()...)
	for id, name := range map[int32]string{40: "dirt", 41: "wheat_seeds", 42: "carrot", 43: "candle", 44: "iron_hoe", 45: "iron_shovel"} {
		s.w.ItemNames[id] = "minecraft:" + name
	}
	s.w.Inventory[2], s.w.Inventory[3], s.w.Inventory[4], s.w.Inventory[5] = item(40, 18), item(41, 4), item(42, 5), item(43, 3)
	for i, tool := range tools {
		s.w.Inventory[6+i] = item(map[string]int32{"hoe": 44, "shovel": 45}[tool], 1)
	}
	return s
}

func TestAutoBuildTillsPlantsAndStacks(t *testing.T) {
	s := newFarmSim(t, "hoe", "shovel")
	s.run(t, 3000, nil)
	s.down(t, farm(), 65)
	if len(s.placed) != 18+9+3 || s.refused != 0 {
		t.Fatalf("took %d items for 18 dirt, 9 seeds and 3 candles, %d clicks refused", len(s.placed), s.refused)
	}
}

func TestAutoBuildNamesTheToolItMisses(t *testing.T) {
	s := newFarmSim(t, "hoe")
	s.run(t, 3000, nil)
	st := s.m.BuilderStatus()
	if s.b.job.State != "running" || !strings.HasPrefix(st.Activity, "Get a shovel to turn the dirt at ") || !strings.HasSuffix(st.Activity, " into path.") {
		t.Fatalf("state %q: %q", s.b.job.State, st.Activity)
	}
	if st.Total-st.Done != 9 {
		t.Fatalf("%d of %d done: only the 9 paths should be left", st.Done, st.Total)
	}
	s.w.Inventory[7] = item(45, 1)
	s.run(t, 3000, nil)
	s.down(t, farm(), 65)
}

// A candle cake is a cake with a candle put on it; powder snow comes out of buckets, one per block.
func cakes() (blocks []mcstructure.Block) {
	for x, name := range []string{"candle_cake", "red_candle_cake", "cake", "candle_cake"} {
		states := map[string]any{"lit": true}
		if name == "cake" {
			states = map[string]any{"bite_counter": int32(0)}
		}
		blocks = append(blocks, mcstructure.Block{X: int32(x), Name: name, States: states})
	}
	return append(blocks, mcstructure.Block{X: 0, Z: 2, Name: "powder_snow"}, mcstructure.Block{X: 1, Z: 2, Name: "powder_snow"})
}

func newCakeSim(t *testing.T) *buildSim {
	s := newBuildSim(t, mcstructure.Pos{X: 2, Y: 64, Z: -4}, func(c *BuilderConfig) { c.Replace = false }, cakes()...)
	for id, name := range map[int32]string{43: "candle", 46: "red_candle", 47: "cake", 49: "powder_snow_bucket"} {
		s.w.ItemNames[id] = "minecraft:" + name
	}
	s.w.Inventory[2], s.w.Inventory[3], s.w.Inventory[4], s.w.Inventory[5] = item(47, 1), item(43, 2), item(46, 1), item(49, 1)
	s.w.Inventory[20], s.w.Inventory[21], s.w.Inventory[22], s.w.Inventory[23] = item(47, 1), item(47, 1), item(47, 1), item(49, 1)
	return s
}

func TestAutoBuildMakesCandleCakesAndPowderSnow(t *testing.T) {
	s := newCakeSim(t)
	need := map[string]int{}
	for _, row := range s.m.BuilderStatus().Materials {
		if row.Missing != 0 {
			t.Errorf("%s: %d missing of %d", row.ItemName, row.Missing, row.Needed)
		}
		need[strings.TrimPrefix(row.ItemName, "minecraft:")] = row.Needed
	}
	if want := map[string]int{"cake": 4, "candle": 2, "red_candle": 1, "powder_snow_bucket": 2}; !maps.Equal(need, want) {
		t.Fatalf("needs %v, want %v", need, want)
	}
	s.run(t, 4000, nil)
	s.down(t, cakes(), 65)
	if s.refused != 0 || s.carried("cake")+s.carried("candle")+s.carried("red_candle")+s.carried("powder_snow_bucket") != 0 || s.carried("bucket") != 2 {
		t.Fatalf("%d refused, inventory %v", s.refused, s.w.Inventory)
	}
}

func TestAutoBuildNamesTheCandleItMisses(t *testing.T) {
	s := newCakeSim(t)
	s.w.Inventory[4] = protocol.ItemInstance{} // an ordinary candle must not end up on the red one's cake
	s.run(t, 3000, nil)
	st := s.m.BuilderStatus()
	if s.b.job.State != "running" || !strings.HasPrefix(st.Activity, "Get a red candle for the cake at ") || st.Total-st.Done != 1 {
		t.Fatalf("state %q, %d of %d: %q", s.b.job.State, st.Done, st.Total, st.Activity)
	}
	for _, row := range st.Materials {
		if row.Missing > 0 && row.ItemName != "minecraft:red_candle" {
			t.Fatalf("still asks for %d %s", row.Missing, row.ItemName)
		}
	}
	s.w.Inventory[4] = item(46, 1)
	s.run(t, 2000, nil)
	s.down(t, cakes(), 65)
}

// The game hangs a door by what stands beside it, so AutoBuild places that first.
func TestAutoBuildHangsDoorsOnThePlannedSide(t *testing.T) {
	blocks := slab(12, 0, 9)
	door := func(x, z int32, right bool) {
		for y := range int32(2) {
			blocks = append(blocks, mcstructure.Block{X: x, Y: 1 + y, Z: z, Name: "wooden_door", States: map[string]any{
				"minecraft:cardinal_direction": "east", "door_hinge_bit": right, "open_bit": false, "upper_block_bit": y == 1}})
		}
	}
	wall := func(x, z int32) {
		blocks = append(blocks, mcstructure.Block{X: x, Y: 1, Z: z, Name: "oak_planks"}, mcstructure.Block{X: x, Y: 2, Z: z, Name: "oak_planks"})
	}
	want := map[mcstructure.Pos]bool{}
	add := func(x, z int32, right bool) {
		door(x, z, right)
		want[mcstructure.Pos{X: x - 4, Y: 66, Z: z - 12}] = right
	}
	for _, z := range []int32{0, 3, 6} {
		add(0, z, false)
		add(1, z, true) // a pair
		wall(3, z)
		add(4, z, false)
		add(6, z, true)
		wall(7, z)
		wall(9, z)
		add(10, z, true) // the game never does this: it must not stop the build
	}
	s := newBuildSim(t, mcstructure.Pos{X: -4, Y: 64, Z: -12}, nil, blocks...)
	s.w.ItemNames[40] = "minecraft:wooden_door"
	s.carryPlanks()
	s.w.Inventory[3] = item(40, 15)
	s.run(t, 4000, nil)
	s.down(t, blocks, 65)
	for top, right := range want {
		_, states, _ := mcstructure.VanillaState(s.grid.blocks[top])
		if got := stateOn(states["door_hinge_bit"]); got != right && top.X != 6 {
			t.Errorf("the door at %v has its hinge on the right: %v, want %v", top, got, right)
		}
	}
	if len(s.placed) != 108+18+15 {
		t.Fatalf("placed %d blocks", len(s.placed))
	}
}

func TestAutoBuildGoesOnAfterAStopOnTheRoof(t *testing.T) {
	blocks := append(append(slab(14, 8, 14), slab(14, 9, 14)...), mcstructure.Block{X: 7, Y: 18, Z: 7, Name: "oak_planks"})
	for wait := 0; wait <= 360; wait += 20 {
		s, top := newBuildSim(t, mcstructure.Pos{X: -1, Y: 64, Z: -10}, nil, blocks...), 0
		s.carryPlanks()
		s.returns = true
		s.run(t, 12000, func() bool { // so many ticks after it first got on top
			if top > 0 || s.sent != nil && s.sent[len(s.sent)-1].Y()-EyeHeight > 73.9 {
				top++
			}
			return top > wait
		})
		if top == 0 {
			t.Fatal("never got on the roof")
		}
		if s.b.job.State != "running" {
			break
		}
		s.stop(t)
		if err := s.m.BuilderControl(BuilderCommand{Action: "start"}); err != nil {
			t.Fatal(err)
		}
		s.sent = nil
		s.run(t, 12000, nil)
		s.down(t, blocks, 64)
	}
}

// Take supports away is asked for while the player stands on the roof: the pillar is the way down.
func TestAutoBuildRemovesSupportsFromTheRoof(t *testing.T) {
	blocks := append(append(slab(14, 8, 14), slab(14, 9, 14)...), mcstructure.Block{X: 7, Y: 18, Z: 7, Name: "oak_planks"})
	s := newBuildSim(t, mcstructure.Pos{X: -1, Y: 64, Z: -10}, nil, blocks...)
	s.carryPlanks()
	s.returns = true
	s.run(t, 12000, func() bool {
		feet := posFromVec3(s.b.navigator.pup.body.feet)
		return s.b.navigator.pup.engaged && s.at(mcstructure.Pos{X: feet.X, Y: 73, Z: feet.Z}) == "oak_planks" && feet.Y == 74
	})
	if s.b.job.State != "running" {
		t.Fatal("never walked on the roof")
	}
	s.stop(t)
	if s.supports() == 0 {
		t.Fatal("the pillar that led up is gone")
	}
	if err := s.m.BuilderControl(BuilderCommand{Action: "remove_scaffolds"}); err != nil {
		t.Fatal(err)
	}
	s.sent = nil
	s.run(t, 3000, nil)
	if n := s.supports(); n != 0 || len(s.b.job.Scaffolds) != 0 {
		t.Fatalf("%d support blocks left, %d on record, state %q, %v", n, len(s.b.job.Scaffolds), s.b.job.State, s.b.events)
	}
	if feet := s.sent[len(s.sent)-1].Y() - EyeHeight; feet > 64.1 {
		t.Fatalf("left the player %.1f blocks up", feet-64)
	}
}

// Stop can come at any moment of a climb, and leaves the player on a pillar that no route leads off.
func TestAutoBuildGoesOnAfterAStopHalfWayUpAPillar(t *testing.T) {
	for _, then := range []string{"start", "remove_scaffolds"} {
		stops := 0
		for after := 1; after <= 160; after += 3 {
			s := newBuildSim(t, mcstructure.Pos{X: 6, Y: 64, Z: 0}, nil, roof(12)...)
			s.run(t, 4000, func() bool { return s.b.climb.on })
			s.run(t, after, nil)
			if s.b.job.State != "running" {
				break
			}
			stops++
			s.stop(t)
			if err := s.m.BuilderControl(BuilderCommand{Action: then}); err != nil {
				if then == "remove_scaffolds" && s.supports() == 0 {
					continue
				}
				t.Fatalf("%s after a stop at tick %d: %v", then, after, err)
			}
			s.run(t, 5000, nil)
			if s.supports() != 0 || len(s.b.job.Scaffolds) != 0 {
				t.Fatalf("%s after a stop at tick %d: %d supports stand, %d on record, %q, events %v", then, after, s.supports(), len(s.b.job.Scaffolds), s.b.activity, s.b.events)
			}
			if then == "start" && s.b.job.State != "complete" {
				t.Fatalf("start after a stop at tick %d: state %q, %q, events %v", after, s.b.job.State, s.m.BuilderStatus().Activity, s.b.events)
			}
		}
		if stops < 20 {
			t.Fatalf("only %d stops during the climb", stops)
		}
	}
}

// The player stands on a tower of their own. A pillar leads down, but nothing leads to it.
func TestAutoBuildGivesUpOnAPillarItCannotGetTo(t *testing.T) {
	s := newBuildSim(t, mcstructure.Pos{X: 6, Y: 64, Z: 0}, nil, roof(12)...)
	s.run(t, 5, nil)
	s.stop(t)
	for y := int32(64); y < 69; y++ {
		s.grid.set(-14, y, 0, "minecraft:stone", nil)
	}
	s.b.job.Scaffolds = nil
	for y := int32(64); y < 67; y++ {
		at := mcstructure.Pos{X: -5, Y: y}
		s.grid.set(at.X, at.Y, at.Z, "minecraft:cobblestone", nil)
		_, id, _ := s.b.blockInfoAt(s.w, at)
		s.b.job.Scaffolds = append(s.b.job.Scaffolds, builderScaffold{Pos: at, ID: id, Confirmed: true})
	}
	s.client = mgl32.Vec3{-13.5, 69 + EyeHeight, 0.5}
	if err := s.m.BuilderControl(BuilderCommand{Action: "remove_scaffolds"}); err != nil {
		t.Fatal(err)
	}
	s.run(t, 1500, nil)
	if s.b.job.State == "cleanup" || s.supports() != 3 || !strings.Contains(strings.Join(s.b.events, "\n"), "3 support blocks are out of reach. Stand near -5 66 0") {
		t.Fatalf("state %q, %d supports, %q, events %v", s.b.job.State, s.supports(), s.b.activity, s.b.events)
	}
}

func TestAutoBuildStoppedWithoutDiggingSendsNoAbort(t *testing.T) {
	s := newBuildSim(t, mcstructure.Pos{X: 6, Y: 64, Z: 0}, nil, roof(12)...)
	s.run(t, 5, nil)
	if err := s.m.BuilderControl(BuilderCommand{Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	s.tick++
	out, _ := s.m.HandleClient(authInput(s.client, s.tick))
	if actions, _ := out.(*packet.PlayerAuthInput).BlockActions.Value(); len(actions) != 0 {
		t.Fatalf("sent %+v", actions)
	}
	s.checkKick(t)
}

// The server measures a click to the clicked block's corner, so at Reach 7 half of the directions are out
// of its range. One such click makes it refuse the rest of the batch too.
func TestAutoBuildAtFullReachSendsNoClickTheServerRefuses(t *testing.T) {
	var floor []mcstructure.Block
	for x := range int32(13) {
		for z := range int32(11) {
			floor = append(floor, mcstructure.Block{X: x, Z: z, Name: "oak_planks"})
		}
	}
	s := newBuildSim(t, mcstructure.Pos{X: -11, Y: 64, Z: -11}, func(c *BuilderConfig) { c.Reach = builderMaxReach }, floor...)
	for i := 4; i < 9; i++ {
		s.w.Inventory[i] = item(11, 32)
	}
	s.run(t, 1500, nil)
	if s.b.job.State != "complete" || len(s.placed) != len(floor) || s.refused != 0 {
		t.Fatalf("state %q, %d of %d placed, %d clicks refused, %q, events %v", s.b.job.State, len(s.placed), len(floor), s.refused, s.m.BuilderStatus().Activity, s.b.events)
	}
}

func TestClickAllowedMeasuresToTheCorner(t *testing.T) {
	eye := mgl32.Vec3{648.5, 91.62, -400.4665}
	for _, tc := range []struct { // answers of BDS 1.26.70
		x, y, z int32
		want    bool
	}{{649, 89, -407, true}, {646, 89, -407, false}, {648, 89, -407, true}, {653, 89, -405, true}, {643, 89, -405, false}} {
		if got := clickAllowed(eye, tc.x, tc.y, tc.z); got != tc.want {
			t.Errorf("click on %d %d %d: %v, want %v", tc.x, tc.y, tc.z, got, tc.want)
		}
	}
}

func TestAutoBuildClimbsOnlyWhenItMay(t *testing.T) {
	for name, tc := range map[string]struct {
		edit  func(*BuilderConfig)
		setup func(*buildSim)
		waits string
	}{
		"no Temporary support": {edit: func(c *BuilderConfig) { c.Scaffold = "" }, waits: "too high. Pick a Temporary support block so that AutoBuild can climb"},
		"none carried":         {setup: func(s *buildSim) { s.w.Inventory[1] = protocol.ItemInstance{} }, waits: "too high, and there is no cobblestone left to climb on"},
		"more than allowed":    {edit: func(c *BuilderConfig) { c.MaxScaffold = 0 }, waits: "too high. Raise Maximum supports (now 0) so that AutoBuild can climb"},
		"no room to climb": {setup: func(s *buildSim) {
			for x := int32(-12); x <= 20; x++ {
				for z := int32(-12); z <= 12; z++ {
					s.grid.set(x, 68, z, "minecraft:stone", nil)
				}
			}
		}, waits: "no free ground close enough to climb from. Go up yourself, within 7 blocks of it."},
		"Easy place": {edit: func(c *BuilderConfig) { c.Mode = "semi" }, waits: "walk closer"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newBuildSim(t, mcstructure.Pos{X: 2, Y: 64, Z: 0}, tc.edit, roof(12)...)
			if tc.setup != nil {
				tc.setup(s)
			}
			s.run(t, 20, nil)
			if got := s.m.BuilderStatus().Activity; (got == "Looking for the next spot") != (name != "Easy place") {
				t.Fatalf("after one second: %q", got)
			}
			s.run(t, 380, nil)
			if s.b.placedCount != 0 || s.highest > 64.1 || s.supports() != 0 {
				t.Fatalf("placed %d, went up to %.1f, %d supports", s.b.placedCount, s.highest, s.supports())
			}
			if got := s.m.BuilderStatus().Activity; !strings.Contains(got, tc.waits) || !strings.Contains(got, "Next is oak planks at 2 76 0: ") {
				t.Fatalf("waits with %q, want %q", got, tc.waits)
			}
		})
	}
}

func TestAutoBuildReachesFurtherForTheLastBlocks(t *testing.T) {
	last := []mcstructure.Block{{Y: 8, Name: "oak_planks"}} // 6.9 blocks above the eyes, and no climbing
	for reach, want := range map[float64]string{0: "oak_planks", 6.5: "oak_planks", 5: "air"} {
		s := newBuildSim(t, mcstructure.Pos{X: 2, Y: 64, Z: 0}, func(c *BuilderConfig) { c.Scaffold, c.Reach = "", reach }, last...)
		s.run(t, 1500, nil)
		if got := s.at(mcstructure.Pos{X: 2, Y: 72, Z: 0}); got != want {
			t.Errorf("Reach %v: %s at the top, want %s, %q", reach, got, want, s.b.activity)
		}
		if said := slices.Contains(s.b.events, "Using Reach 7 for the last blocks."); said != (want == "oak_planks") {
			t.Errorf("Reach %v: events %v", reach, s.b.events)
		}
	}
	if s := s6(t); s.b.reach.Value != 6 {
		t.Errorf("Reach went up to %v with nothing left to place", s.b.reach.Value)
	}
}

// s6 is a build at the default Reach that lacks blocks, not reach.
func s6(t *testing.T) *buildSim {
	s := newBuildSim(t, mcstructure.Pos{X: 3, Y: 64, Z: 0}, nil, slab(10, 0, 20)...)
	s.w.Inventory[2], s.w.Inventory[3] = item(11, 5), protocol.ItemInstance{}
	s.run(t, 1500, nil)
	return s
}

func TestAutoBuildGivesUpAClimbTheServerRefuses(t *testing.T) {
	s := newBuildSim(t, mcstructure.Pos{X: 6, Y: 64, Z: 0}, nil, roof(12)...)
	s.refuse = func(mcstructure.Pos) bool { return true }
	s.run(t, 3000, nil)
	if s.b.climb.on || s.highest > 65.5 || len(s.b.job.Scaffolds) != 0 {
		t.Fatalf("climbing %v, highest %.1f, supports on record %v", s.b.climb.on, s.highest, s.b.job.Scaffolds)
	}
}

func TestAutoBuildRespectsTheSupportLimitWhileClimbing(t *testing.T) {
	s := newBuildSim(t, mcstructure.Pos{X: 6, Y: 64, Z: 0}, func(c *BuilderConfig) { c.MaxScaffold = 3 }, roof(12)...)
	most := 0
	s.run(t, 2000, func() bool { most = max(most, s.supports()); return false })
	if most > 3 || s.b.placedCount != 0 {
		t.Fatalf("%d supports with a limit of 3, placed %d", most, s.b.placedCount)
	}
}

func TestAutoBuildFinishesAnInterruptedClimb(t *testing.T) {
	s := newBuildSim(t, mcstructure.Pos{X: 6, Y: 64, Z: 0}, nil, roof(12)...)
	s.run(t, 2000, func() bool { return s.highest > 67 && s.b.climb.phase == areaClimbAim })
	if err := s.b.controlJob(s.ctx, s.w, BuilderCommand{Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	for _, mv := range sentTo[*packet.MovePlayer](s.ctx.toClient) {
		s.client = mv.Position
	}
	left := len(s.b.job.Scaffolds)
	if left == 0 || s.w.Self.Moving() {
		t.Fatalf("stopped with %d supports on record, moving %v", left, s.w.Self.Moving())
	}
	config := s.b.job.Config
	if err := s.b.controlJob(s.ctx, s.w, BuilderCommand{Action: "configure", Config: &config}); err == nil || !strings.Contains(err.Error(), "Remove scaffolding") {
		t.Fatalf("new settings over standing supports: %v", err)
	}
	if err := s.b.controlJob(s.ctx, s.w, BuilderCommand{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	s.run(t, 4000, nil)
	if s.b.job.State != "complete" || s.supports() != 0 {
		t.Fatalf("state %q with %d supports standing: %q %v", s.b.job.State, s.supports(), s.b.activity, s.b.events)
	}
}

func TestAutoBuildWalksToBlocksThatHangFree(t *testing.T) {
	top := map[string]any{"weirdo_direction": int32(3), "upside_down_bit": true}
	blocks := []mcstructure.Block{{Name: "oak_stairs", States: top}, {X: 3, Name: "oak_stairs", States: top}}
	s := newBuildSim(t, mcstructure.Pos{X: 12, Y: 65, Z: 0}, nil, blocks...)
	s.run(t, 3000, nil)
	if s.b.job.State != "complete" || s.b.placedCount != 2 || s.supports() != 0 {
		t.Fatalf("state %q, placed %d, %d supports standing: %q %v", s.b.job.State, s.b.placedCount, s.supports(), s.b.activity, s.b.events)
	}

	s = newBuildSim(t, mcstructure.Pos{X: 3, Y: 65, Z: 0}, func(c *BuilderConfig) { c.Scaffold = "" }, blocks[:1]...)
	s.b.blueprint.Blocks[0].Name, s.b.blueprint.Blocks[0].ItemName = "minecraft:oak_stairs", "minecraft:oak_stairs"
	s.run(t, 200, nil)
	if got := s.m.BuilderStatus().Activity; !strings.Contains(got, "hangs free. Pick a Temporary support block") || s.b.placedCount != 0 {
		t.Fatalf("placed %d, waits with %q", s.b.placedCount, got)
	}
}

func TestAutoBuildWalksOnSandAndAroundLowBlocks(t *testing.T) {
	for name, set := range map[string]func(*buildSim){
		"sand floor": func(s *buildSim) {
			for p := range s.grid.blocks {
				s.grid.set(p.X, p.Y, p.Z, "minecraft:sand", nil)
			}
		},
		"a row of anvils": func(s *buildSim) {
			for z := int32(-12); z < 4; z++ {
				s.grid.set(4, 64, z, "minecraft:anvil", nil)
			}
		},
		"a row of campfires": func(s *buildSim) {
			for z := int32(-12); z < 4; z++ {
				s.grid.set(4, 64, z, "minecraft:campfire", nil)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newBuildSim(t, mcstructure.Pos{X: 12, Y: 64, Z: 0}, nil, mcstructure.Block{Name: "oak_planks"})
			set(s)
			s.run(t, 1500, nil)
			if s.b.job.State != "complete" {
				t.Fatalf("state %q at %v: %q %v", s.b.job.State, s.sent[len(s.sent)-1], s.b.activity, s.b.events)
			}
		})
	}
}

func TestAutoBuildForgetsSupportsThatAreGone(t *testing.T) {
	s := newBuildSim(t, mcstructure.Pos{X: 6, Y: 64, Z: 0}, nil, roof(12)...)
	s.run(t, 2000, func() bool { return len(s.b.job.Scaffolds) >= 3 && s.b.climb.phase == areaClimbAim })
	if err := s.b.controlJob(s.ctx, s.w, BuilderCommand{Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	for i, scaffold := range s.b.job.Scaffolds {
		s.grid.set(scaffold.Pos.X, scaffold.Pos.Y, scaffold.Pos.Z, []string{"minecraft:air", "minecraft:chest"}[i%2], nil)
	}
	s.b.checkSupports(s.w)
	if len(s.b.job.Scaffolds) != 0 {
		t.Fatalf("still counts %v", s.b.job.Scaffolds)
	}
}

func TestAutoBuildSaysWhereUnreachableSupportsAre(t *testing.T) {
	s := newBuildSim(t, mcstructure.Pos{X: 6, Y: 64, Z: 0}, nil, roof(1)...)
	far := mcstructure.Pos{X: 6, Y: 90, Z: 6}
	id := s.grid.set(far.X, far.Y, far.Z, "minecraft:cobblestone", nil)
	s.b.job.Scaffolds = []builderScaffold{{Pos: far, ID: id, Confirmed: true}}
	if err := s.b.controlJob(s.ctx, s.w, BuilderCommand{Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	if err := s.b.controlJob(s.ctx, s.w, BuilderCommand{Action: "remove_scaffolds"}); err != nil {
		t.Fatal(err)
	}
	s.run(t, 600, nil)
	if s.b.job.State != "paused" || len(s.b.job.Scaffolds) != 1 {
		t.Fatalf("state %q, supports %v", s.b.job.State, s.b.job.Scaffolds)
	}
	if last := s.b.events[len(s.b.events)-1]; last != "1 support block is out of reach. Stand near 6 90 6 and press Remove scaffolding." {
		t.Fatalf("said %q", last)
	}
}

func TestAutoBuildCorrectsAWrongTurnAtOnce(t *testing.T) {
	s := newBuildSim(t, mcstructure.Pos{X: 3, Y: 64, Z: 0}, nil, mcstructure.Block{Name: "oak_stairs", States: map[string]any{"weirdo_direction": int32(3), "upside_down_bit": false}})
	s.run(t, 40, func() bool { return len(s.placed) == 1 })
	wrong := s.grid.set(3, 64, 0, "minecraft:oak_stairs", map[string]any{"weirdo_direction": int32(0), "upside_down_bit": false})
	s.b.places.send(mcstructure.Pos{X: 3, Y: 64, Z: 0}, s.tick, 3, builderPlaceMeta{block: s.b.blueprint.Blocks[0]})
	s.m.HandleServer(&packet.UpdateBlock{Position: protocol.BlockPos{3, 64, 0}, NewBlockRuntimeID: wrong})
	if len(s.b.places.inFlight) != 0 {
		t.Fatal("a block that came out turned the wrong way still counts as unanswered")
	}
	if got := s.m.BuilderStatus(); got.Wrong != 1 {
		t.Fatalf("wrong = %d, want 1", got.Wrong)
	}
}

func TestAutoBuildSaysWhatTheNextBlockNeeds(t *testing.T) {
	barrel := func(face, y int32) mcstructure.PlacedBlock {
		return mcstructure.PlacedBlock{Pos: mcstructure.Pos{X: 1, Y: y}, Name: "minecraft:barrel", ItemName: "minecraft:barrel", States: map[string]any{"facing_direction": face}}
	}
	s := newBuildSim(t, mcstructure.Pos{X: 3, Y: 64}, nil, mcstructure.Block{Name: "oak_planks"})
	for _, tc := range []struct {
		block mcstructure.PlacedBlock
		want  string
	}{
		{barrel(1, 64), "placed from above"}, {barrel(0, 64), "placed from below"}, {barrel(2, 62), "placed from the side"},
		{barrel(2, 64), "the block it goes on is missing"},
	} {
		if got := s.b.waitNeed(s.w, tc.block, true); !strings.Contains(got, tc.want) {
			t.Errorf("facing %v at y %d: %q, want %q", tc.block.States, tc.block.Pos.Y, got, tc.want)
		}
	}

	materials := s.b.computeMaterialSummaries(s.w)
	s.b.attempts[mcstructure.Pos{X: 3, Y: 64}] = s.b.maxAttempts.Value
	if got := s.b.waitReason(s.w, materials); !strings.Contains(got, "refused oak planks at 3 64 0 4 times. Press Verify") {
		t.Errorf("refused block: %q", got)
	}
	s.w.BlockIDAt = func(int32, int32, int32) (uint32, bool) { return 0, false }
	clear(s.b.attempts)
	if got := s.b.waitReason(s.w, materials); got != "The rest of the build is too far away to see. Go to 3 64 0." {
		t.Errorf("unloaded: %q", got)
	}
}

// hall is a closed box without a door, too wide to reach its middle from outside.
func hall(size, height int32) (out []mcstructure.Block) {
	for y := range height {
		for x := range size {
			for z := range size {
				if y == 0 || x == 0 || z == 0 || x == size-1 || z == size-1 {
					out = append(out, mcstructure.Block{X: x, Y: y, Z: z, Name: "oak_planks"})
				}
			}
		}
	}
	return out
}

func TestAutoBuildFinishesTheInsideBeforeTheWallsCloseIt(t *testing.T) {
	blocks := hall(14, 6)
	s := newBuildSim(t, mcstructure.Pos{X: 3, Y: 64, Z: -7}, nil, blocks...)
	for i := 9; i < 16; i++ {
		s.w.Inventory[i] = item(11, 64)
		s.w.Inventory[i].StackNetworkID = int32(300 + i)
	}
	s.run(t, 9000, nil)
	s.down(t, blocks, 71)
}

func TestAutoBuildGoesOnWhenTheInsideIsOutOfReach(t *testing.T) {
	blocks := hall(14, 5)
	s := newBuildSim(t, mcstructure.Pos{X: 3, Y: 64, Z: -7}, nil, blocks...)
	for x := int32(3); x <= 16; x++ { // the walls up to here stand already, taller than a jump
		for z := int32(-7); z <= 6; z++ {
			if x == 3 || x == 16 || z == -7 || z == 6 {
				for y := int32(64); y <= 66; y++ {
					s.grid.set(x, y, z, "minecraft:oak_planks", nil)
				}
			}
		}
	}
	for i := 9; i < 16; i++ {
		s.w.Inventory[i] = item(11, 64)
		s.w.Inventory[i].StackNetworkID = int32(300 + i)
	}
	s.w.Inventory[1] = protocol.ItemInstance{} // no support blocks, so no way over the wall
	s.run(t, 6000, nil)
	for _, p := range [][3]int32{{3, 67, -7}, {16, 67, 6}, {3, 68, 0}} {
		if got := s.at(mcstructure.Pos{X: p[0], Y: p[1], Z: p[2]}); got != "oak_planks" {
			t.Errorf("wall at %v is %q: the build waits for a floor nobody can get to", p, got)
		}
	}
}

func TestAutoBuildWalksTheWholeLengthOfALongBuild(t *testing.T) {
	blocks := []mcstructure.Block{}
	for x := range int32(60) {
		blocks = append(blocks, mcstructure.Block{X: x, Name: "oak_planks"})
	}
	chest := mcstructure.Pos{X: 1, Y: 64, Z: 3}
	s := newBuildSim(t, mcstructure.Pos{X: 3, Y: 64, Z: 5}, fromStorage(chest), blocks...)
	for x := int32(-12); x < 70; x++ {
		for z := int32(-6); z < 14; z++ {
			s.grid.set(x, 63, z, "minecraft:stone", nil)
			s.grid.set(x, 64, z, "minecraft:air", nil)
			s.grid.set(x, 65, z, "minecraft:air", nil)
		}
	}
	s.w.Inventory[2], s.w.Inventory[3] = item(11, 40), protocol.ItemInstance{} // not enough: back to the chest from the far end
	s.chest(chest, item(11, 64))
	s.run(t, 6000, nil)
	s.down(t, blocks, 65)
	if s.opened != 1 {
		t.Fatalf("opened the chest %d times", s.opened)
	}
}

// Roofs of slabs and stairs, and carpeted floors: the feet are not on top of a full block there.
func TestAutoBuildWalksOnSlabsStairsAndCarpets(t *testing.T) {
	made := func(blocks []mcstructure.Block, name string, states map[string]any) []mcstructure.Block {
		for i := range blocks {
			blocks[i].Name, blocks[i].States = name, states
		}
		return blocks
	}
	half := func(h string) map[string]any { return map[string]any{"minecraft:vertical_half": h} }
	stairs := func(dir int32, flipped bool) map[string]any {
		return map[string]any{"minecraft:corner": "none", "upside_down_bit": flipped, "weirdo_direction": dir}
	}
	var gable []mcstructure.Block // up from x 0 to a ridge of planks at x 7, and down again
	for z := range int32(15) {
		for x := range int32(7) {
			gable = append(gable, mcstructure.Block{X: x, Y: 8 + x, Z: z, Name: "oak_stairs", States: stairs(0, false)},
				mcstructure.Block{X: 14 - x, Y: 8 + x, Z: z, Name: "oak_stairs", States: stairs(1, false)})
		}
		gable = append(gable, mcstructure.Block{X: 7, Y: 14, Z: z, Name: "oak_planks"})
	}
	slices.SortStableFunc(gable, func(a, b mcstructure.Block) int { return int(a.Y - b.Y) })
	for _, tc := range []struct {
		name   string
		blocks []mcstructure.Block
		floor  float32
	}{
		{"roof of bottom slabs", made(slab(17, 10, 17), "oak_slab", half("bottom")), 64},
		{"roof of top slabs", made(slab(17, 10, 17), "oak_slab", half("top")), 64},
		{"roof of upside-down stairs", made(slab(17, 10, 17), "oak_stairs", stairs(2, true)), 64},
		{"gable of stairs", gable, 64},
		{"carpet over planks", append(slab(19, 0, 19), made(slab(19, 1, 19), "red_carpet", nil)...), 65.0625},
		{"slabs on the ground", made(slab(19, 0, 19), "oak_slab", half("bottom")), 64.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newBuildSim(t, mcstructure.Pos{X: -1, Y: 64, Z: -10}, nil, tc.blocks...)
			s.w.ItemNames[32] = "minecraft:red_carpet"
			s.w.Inventory[3] = item(13, 64)
			s.w.Inventory[2] = item(11, 64)
			for i := 9; i < 36; i++ {
				s.w.Inventory[i] = item([]int32{11, 13, 14, 32}[i%4], 64)
			}
			s.returns = true
			s.run(t, 20000, nil)
			s.down(t, tc.blocks, tc.floor)
			t.Log("ticks", s.tick)
		})
	}
}

func TestAutoBuildNamesTheMissingFloorUnderACarpet(t *testing.T) {
	for name, tc := range map[string]struct {
		planks uint16
		floor  bool
		want   string
	}{
		"no planks for the floor":  {0, false, "Get oak planks to go on. The red carpet at 9 65 0 goes on it."},
		"planks carried":           {8, false, "Next is oak planks at 9 64 0: "},
		"the floor stands already": {0, true, "Next is red carpet at 9 65 0: "},
	} {
		t.Run(name, func(t *testing.T) {
			s := newBuildSim(t, mcstructure.Pos{X: 9, Y: 64}, nil, mcstructure.Block{Name: "oak_planks"}, mcstructure.Block{Y: 1, Name: "red_carpet"})
			s.w.ItemNames[32] = "minecraft:red_carpet"
			s.w.Inventory[2], s.w.Inventory[3] = protocol.ItemInstance{}, item(32, 4)
			if tc.planks > 0 {
				s.w.Inventory[2] = item(11, tc.planks)
			}
			if tc.floor {
				s.grid.set(9, 64, 0, "minecraft:oak_planks", nil)
			}
			if got := s.b.waitReason(s.w, s.b.computeMaterialSummaries(s.w)); !strings.HasPrefix(got, tc.want) {
				t.Errorf("says %q, want %q", got, tc.want)
			}
		})
	}
}

// Live: AutoBuild placed powder snow next to itself and never moved again, as if it stood beside lava. Beside
// real lava it must still walk away.
func TestAutoBuildWalksAwayFromHazardsBesideIt(t *testing.T) {
	for _, hazard := range []string{"powder_snow", "cactus", "campfire", "lava"} {
		t.Run(hazard, func(t *testing.T) {
			s := newBuildSim(t, mcstructure.Pos{X: 12, Y: 64}, nil, mcstructure.Block{Name: "oak_planks"})
			s.grid.set(1, 64, 0, "minecraft:"+hazard, nil) // the player stands at 0 64 0
			s.run(t, 1500, nil)
			if s.b.job.State != "complete" {
				t.Fatalf("state %q: %q", s.b.job.State, s.m.BuilderStatus().Activity)
			}
			for _, eye := range s.sent {
				if at := posFromVec3(eye.Sub(mgl32.Vec3{0, EyeHeight, 0})); at.X == 1 && at.Z == 0 && at.Y == 64 {
					t.Fatal("walked through it")
				}
			}
		})
	}
}
