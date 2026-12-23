package hack

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// useBucket empties and fills buckets the way Bedrock does.
func (s *buildSim) useBucket(use protocol.UseItemTransactionData, clicked mcstructure.Pos) bool {
	stack := &s.w.Inventory[use.HotBarSlot]
	name := s.w.ItemName(*stack)
	source := func(p mcstructure.Pos) string { return mcstructure.FluidSource(s.grid.blocks[p]) }
	set := func(p mcstructure.Pos, block string, held int32) {
		s.update(p, block, nil)
		*stack = item(held, 1)
		s.m.HandleServer(&packet.InventoryContent{WindowID: protocol.WindowIDInventory, Content: slices.Clone(s.w.Inventory)})
	}
	switch name {
	case "minecraft:bucket":
		if source(clicked) == "water" {
			s.taken++
			set(clicked, "minecraft:air", 49)
		}
		return true
	case "minecraft:water_bucket", "minecraft:lava_bucket":
		fluid := strings.TrimSuffix(name, "_bucket")
		if mcstructure.Fluid(s.at(clicked)) == "" {
			n := builderFaceNormal[use.BlockFace]
			clicked = mcstructure.Pos{X: clicked.X + int32(n[0]), Y: clicked.Y + int32(n[1]), Z: clicked.Z + int32(n[2])}
		}
		if at := s.at(clicked); at == "air" || mcstructure.Fluid(at) != "" {
			set(clicked, fluid, 48)
			s.update(clicked, fluid, map[string]any{"liquid_depth": int32(0)})
			s.placed = append(s.placed, clicked)
		}
		return true
	}
	return false
}

// flow lets water spread and fall, and makes a source where two meet over a floor. It fails the test when
// water or lava leaves the plan or reaches the player.
func (s *buildSim) flow(t *testing.T, eye mgl32.Vec3) {
	t.Helper()
	if !s.pour {
		return
	}
	source := func(p mcstructure.Pos) bool {
		return mcstructure.FluidSource(s.grid.blocks[p]) == "water" || s.grid.wet[p]
	}
	next := map[mcstructure.Pos]int32{}
	spread := func(to mcstructure.Pos, depth int32) {
		if s.at(to) != "air" && mcstructure.Fluid(s.at(to)) != "water" || source(to) {
			return
		}
		sources, below := 0, beside(to, mcstructure.Pos{Y: -1})
		for _, side := range mcstructure.Sides {
			if source(beside(to, side)) {
				sources++
			}
		}
		if sources >= 2 && (source(below) || xray.StopsFluid(s.at(below), "water")) {
			depth = 0
		}
		if had, ok := next[to]; !ok || depth%8 < had%8 { // 8 is falling water, as strong as a source
			next[to] = depth
		}
	}
	for p, id := range s.grid.blocks {
		fluid := mcstructure.Fluid(s.at(p))
		if fluid != "" && !s.wild {
			if s.b.plannedFluid(s.w, p) != fluid && !(fluid == "water" && s.b.blueprint.Flows[p]) {
				t.Fatalf("tick %d: %s at %v, outside the plan", s.tick, fluid, p)
			}
			if playerIntersectsBlock(eye.Sub(mgl32.Vec3{0, EyeHeight, 0}), p) {
				t.Fatalf("tick %d: the player stands in the %s at %v", s.tick, fluid, p)
			}
		}
		if s.tick%5 != 0 || fluid != "water" && !s.grid.wet[p] {
			continue
		}
		_, states, _ := mcstructure.VanillaState(id)
		depth, _ := states["liquid_depth"].(int32)
		below := beside(p, mcstructure.Pos{Y: -1})
		spread(below, 8)
		if depth %= 8; depth < 7 && (source(p) || xray.StopsFluid(s.at(below), "water")) {
			for _, side := range mcstructure.Sides {
				spread(beside(p, side), depth+1)
			}
		}
	}
	for p, id := range s.grid.blocks { // what nothing feeds any more dries up
		_, states, _ := mcstructure.VanillaState(id)
		if had, _ := states["liquid_depth"].(int32); s.tick%5 == 0 && s.at(p) == "flowing_water" && had > 0 {
			if depth, fed := next[p]; !fed {
				s.update(p, "minecraft:air", nil)
			} else if depth%8 > had%8 {
				s.update(p, "minecraft:flowing_water", map[string]any{"liquid_depth": depth})
			}
		}
	}
	for p, depth := range next {
		name := "minecraft:flowing_water"
		if depth == 0 {
			name = "minecraft:water"
		}
		if _, states, _ := mcstructure.VanillaState(s.grid.blocks[p]); s.at(p) == "air" || depth == 0 || states["liquid_depth"].(int32)%8 > depth%8 {
			s.update(p, name, map[string]any{"liquid_depth": depth})
		}
	}
}

// basin is a pool of fluid, sx by sz cells and deep blocks deep, in planks.
func basin(sx, deep, sz int32, fluid string) (out []mcstructure.Block) {
	for x := range sx + 2 {
		for z := range sz + 2 {
			for y := range deep + 1 {
				b := mcstructure.Block{X: x, Y: y, Z: z, Name: "oak_planks"}
				if y > 0 && x > 0 && x <= sx && z > 0 && z <= sz {
					b.Name, b.States = fluid, map[string]any{"liquid_depth": int32(0)}
				}
				out = append(out, b)
			}
		}
	}
	return out
}

func newPoolSim(t *testing.T, blocks []mcstructure.Block, buckets ...int32) *buildSim {
	s := newBuildSim(t, mcstructure.Pos{X: 2, Y: 64, Z: -4}, func(c *BuilderConfig) { c.AllowWater = true }, blocks...)
	s.pour = true
	s.w.ItemNames[48], s.w.ItemNames[49], s.w.ItemNames[50] = "minecraft:bucket", "minecraft:water_bucket", "minecraft:lava_bucket"
	s.carryPlanks()
	for i, id := range buckets {
		s.w.Inventory[20+i] = item(id, 1)
	}
	return s
}

func (s *buildSim) need(name string) mcstructure.MaterialSummary {
	for _, row := range s.m.BuilderStatus().Materials {
		if row.ItemName == "minecraft:"+name {
			return row
		}
	}
	return mcstructure.MaterialSummary{}
}

func TestAutoBuildFillsPoolsWithThreeBuckets(t *testing.T) {
	for _, tc := range []struct {
		name         string
		sx, deep, sz int32
	}{{"wide", 5, 1, 4}, {"deep", 3, 2, 3}, {"canal", 1, 1, 7}} {
		t.Run(tc.name, func(t *testing.T) {
			plan := basin(tc.sx, tc.deep, tc.sz, "water")
			s := newPoolSim(t, plan, 49, 49, 49)
			if row := s.need("water_bucket"); row.Needed != 3 || row.Missing != 0 {
				t.Fatalf("asks for %+v, want 3 water buckets", row)
			}
			s.run(t, 9000, nil)
			s.down(t, plan, 65+float32(tc.deep))
			if s.carried("water_bucket")+s.carried("bucket") != 3 || s.taken == 0 {
				t.Fatalf("%d buckets filled again, inventory %v", s.taken, s.w.Inventory)
			}
		})
	}
}

func TestAutoBuildPoursLavaAndCoversIt(t *testing.T) {
	plan := append(basin(2, 1, 1, "lava"), mcstructure.Block{X: 1, Y: 2, Z: 1, Name: "oak_planks"})
	s := newPoolSim(t, plan, 50, 50)
	if row := s.need("lava_bucket"); row.Needed != 2 || row.Missing != 0 {
		t.Fatalf("asks for %+v, want 2 lava buckets", row)
	}
	s.run(t, 6000, nil)
	s.down(t, plan, 66)
	if s.carried("bucket") != 2 {
		t.Fatalf("inventory %v", s.w.Inventory)
	}
}

func TestAutoBuildSaysWhyWaterCannotGoIn(t *testing.T) {
	open := slices.DeleteFunc(basin(1, 1, 1, "water"), func(b mcstructure.Block) bool { return b.Y == 1 && b.X == 0 && b.Z == 1 })
	for _, tc := range []struct {
		name, want string
		plan       []mcstructure.Block
		buckets    []int32
	}{
		{"open side", "Next is water bucket at 3 65 -3: it would flow out. Close its pool", open, []int32{49}},
		{"no bucket", "Out of blocks. Get water bucket to go on.", basin(1, 1, 1, "water"), nil},
		{"covered", "Out of blocks. Get lava bucket to go on.", append(basin(1, 1, 1, "lava"), mcstructure.Block{X: 1, Y: 2, Z: 1, Name: "oak_planks"}), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newPoolSim(t, tc.plan, tc.buckets...)
			s.run(t, 1500, func() bool { return s.b.placedCount == len(tc.plan)-1 })
			if tc.name == "covered" {
				if s.at(mcstructure.Pos{X: 3, Y: 66, Z: -3}) != "air" {
					t.Fatal("covered the cell before the lava was in")
				}
				for i := range 9 {
					s.w.Inventory[i] = protocol.ItemInstance{}
				}
			}
			s.run(t, 200, nil)
			if got := s.b.waitReason(s.w, s.b.computeMaterialSummaries(s.w)); !strings.HasPrefix(got, tc.want) {
				t.Fatalf("says %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAutoBuildSaysTheLowerWaterComesFirst(t *testing.T) {
	plan := basin(2, 2, 2, "water")
	s := newPoolSim(t, plan)
	for _, b := range s.b.blueprint.Blocks {
		if !b.NonSolid {
			s.grid.set(b.Pos.X, b.Pos.Y, b.Pos.Z, b.Name, nil)
		}
	}
	upper := slices.IndexFunc(s.b.blueprint.Blocks, func(b mcstructure.PlacedBlock) bool { return b.NonSolid && b.Pos.Y == 66 })
	if got, want := s.b.waitNeed(s.w, s.b.blueprint.Blocks[upper], true), "the pool under it fills up first"; got != want {
		t.Fatalf("says %q, want %q", got, want)
	}
}

func TestAutoBuildNeverPoursOntoThePlayer(t *testing.T) {
	s := newPoolSim(t, basin(2, 1, 2, "water"), 49)
	for _, b := range s.b.blueprint.Blocks {
		if b.NonSolid {
			continue
		}
		s.grid.set(b.Pos.X, b.Pos.Y, b.Pos.Z, b.Name, nil)
	}
	cell := s.b.blueprint.Blocks[slices.IndexFunc(s.b.blueprint.Blocks, func(b mcstructure.PlacedBlock) bool { return b.NonSolid })]
	for _, tc := range []struct {
		feet mgl32.Vec3
		want bool
	}{
		{mgl32.Vec3{4.5, 65, -2.5}, false}, // in the pool, not in the cell itself
		{mgl32.Vec3{4.8, 65.5, -2.5}, false},
		{mgl32.Vec3{2.5, 66, -2.5}, true}, // on the rim
		{mgl32.Vec3{0.5, 64, -2.5}, true},
	} {
		if got := s.b.placementSpace(s.w, tc.feet, cell); got != tc.want {
			t.Errorf("player at %v: pours %v, want %v", tc.feet, got, tc.want)
		}
	}
}

func TestAutoBuildBuildsInWater(t *testing.T) {
	plan := []mcstructure.Block{{Name: "oak_planks"}, {X: 1, Name: "oak_planks"}, {X: 1, Y: 1, Name: "oak_planks"}}
	s := newBuildSim(t, mcstructure.Pos{X: 3, Y: 64, Z: -2}, nil, plan...)
	s.grid.set(3, 64, -2, "minecraft:water", map[string]any{"liquid_depth": int32(0)})
	s.grid.set(4, 64, -2, "minecraft:flowing_water", map[string]any{"liquid_depth": int32(1)})
	s.run(t, 2000, nil)
	s.down(t, plan, 64)
}

// dressed is a pool, one block deep, with waterlogged blocks standing in it.
func dressed(sx, sz int32, blocks map[[2]int32]string) (out []mcstructure.Block) {
	for _, b := range basin(sx, 1, sz, "water") {
		if name := blocks[[2]int32{b.X, b.Z}]; name != "" && b.Y == 1 {
			b.Name, b.States, b.Waterlogged = name, nil, true
		}
		out = append(out, b)
	}
	return out
}

func (s *buildSim) standInWater(t *testing.T, want int) {
	t.Helper()
	wet := 0
	for _, b := range s.b.blueprint.Blocks {
		if b.Waterlogged && s.grid.wet[b.Pos] {
			wet++
		}
	}
	if dry := s.m.BuilderStatus().Dry; wet != want || dry != 0 {
		t.Fatalf("%d waterlogged blocks stand in water, want %d; %d reported dry", wet, want, dry)
	}
}

func TestAutoBuildPutsWaterloggedBlocksIntoWater(t *testing.T) {
	for _, tc := range []struct {
		name    string
		plan    []mcstructure.Block
		buckets int
		wet     int
	}{
		{"one in its own hole", dressed(1, 1, map[[2]int32]string{{1, 1}: "oak_fence"}), 1, 1},
		{"in a pool", dressed(4, 3, map[[2]int32]string{{1, 1}: "oak_fence", {2, 2}: "oak_stairs", {4, 3}: "oak_fence"}), 3, 3},
		{"a row of nothing else", dressed(1, 6, map[[2]int32]string{{1, 1}: "oak_stairs", {1, 2}: "oak_stairs", {1, 3}: "oak_stairs", {1, 4}: "oak_stairs", {1, 5}: "oak_stairs", {1, 6}: "oak_stairs"}), 3, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newPoolSim(t, tc.plan, slices.Repeat([]int32{49}, tc.buckets)...)
			s.w.ItemNames[51] = "minecraft:oak_fence"
			s.w.Inventory[10], s.w.Inventory[11] = item(13, 10), item(51, 10)
			if row := s.need("water_bucket"); row.Needed != tc.buckets || row.Missing != 0 {
				t.Fatalf("asks for %+v, want %d water buckets", row, tc.buckets)
			}
			s.run(t, 6000, nil)
			s.down(t, tc.plan, 66)
			s.standInWater(t, tc.wet)
		})
	}
}

func TestAutoBuildLeavesWaterloggedBlocksDryWhereWaterRunsOut(t *testing.T) {
	plan := slices.DeleteFunc(dressed(1, 1, map[[2]int32]string{{1, 1}: "oak_stairs"}), func(b mcstructure.Block) bool { return b.X == 0 && b.Y == 1 && b.Z == 1 })
	s := newPoolSim(t, plan, 49)
	s.w.Inventory[10] = item(13, 10)
	s.run(t, 3000, nil)
	s.down(t, plan, 66)
	if st := s.m.BuilderStatus(); st.Dry != 1 || s.carried("water_bucket") != 1 {
		t.Fatalf("%d reported dry, %d water buckets left, want 1 and 1", st.Dry, s.carried("water_bucket"))
	}
}

func TestAutoBuildSaysWhatAWaterloggedBlockWaitsFor(t *testing.T) {
	s := newPoolSim(t, dressed(1, 1, map[[2]int32]string{{1, 1}: "oak_stairs"}))
	s.w.Inventory[10] = item(13, 10)
	s.run(t, 1500, nil)
	if got := s.b.waitReason(s.w, s.b.computeMaterialSummaries(s.w)); got != "Get water bucket to go on." {
		t.Fatalf("says %q", got)
	}
	s.w.Inventory[20] = item(49, 1)
	s.run(t, 1500, nil)
	s.standInWater(t, 1)
}

// newFallSim has a plan whose water stands on a ledge and falls down a shaft beside it.
func newFallSim(t *testing.T) (s *buildSim, plan []mcstructure.Block, flows []mcstructure.Pos) {
	t.Helper()
	flows = []mcstructure.Pos{{X: 2, Y: 3, Z: 1}, {X: 2, Y: 2, Z: 1}, {X: 2, Y: 1, Z: 1}}
	for x := range int32(4) {
		for y := range int32(4) {
			for z := range int32(3) {
				at := mcstructure.Pos{X: x, Y: y, Z: z}
				if at == (mcstructure.Pos{X: 1, Y: 3, Z: 1}) {
					plan = append(plan, mcstructure.Block{X: x, Y: y, Z: z, Name: "water", States: map[string]any{"liquid_depth": int32(0)}})
				} else if !slices.Contains(flows, at) {
					plan = append(plan, mcstructure.Block{X: x, Y: y, Z: z, Name: "oak_planks"})
				}
			}
		}
	}
	s = newPoolSim(t, plan, 49)
	s.b.blueprint.Flows = map[mcstructure.Pos]bool{}
	for _, at := range flows {
		s.b.blueprint.Flows[beside(at, s.b.blueprint.Origin)] = true
	}
	return s, plan, flows
}

func TestAutoBuildLetsWaterRunWhereThePlanHasIt(t *testing.T) {
	s, plan, flows := newFallSim(t)
	s.run(t, 8000, func() bool { return s.b.job.State != "running" })
	s.down(t, plan, 68)
	last := s.placed[len(s.placed)-1]
	if want := beside(mcstructure.Pos{X: 1, Y: 3, Z: 1}, s.b.blueprint.Origin); last != want {
		t.Fatalf("poured before %v was placed", last)
	}
	s.b.job.State = "running" // let the water run on
	for range 60 {
		s.tick++
		s.flow(t, s.w.Self.Pos)
	}
	for _, at := range flows {
		if got := s.at(beside(at, s.b.blueprint.Origin)); mcstructure.Fluid(got) != "water" {
			t.Fatalf("%s at %v, want running water", got, at)
		}
	}
}

func TestAutoBuildGoesOnBesideBlocksInTheWay(t *testing.T) {
	s, plan, _ := newFallSim(t)
	origin := s.b.blueprint.Origin
	for _, at := range []mcstructure.Pos{{X: 3, Y: 0, Z: 0}, {X: 3, Y: 1, Z: 0}} {
		at = beside(at, origin)
		s.update(at, "minecraft:glass", nil)
	}
	s.run(t, 6000, nil)
	if st := s.m.BuilderStatus(); st.Done != len(plan)-2 || st.Wrong != 2 {
		t.Fatalf("%d of %d stand, %d in the way: %q", st.Done, len(plan), st.Wrong, st.Activity)
	}
	reason := func() string { return s.b.waitReason(s.w, s.b.computeMaterialSummaries(s.w)) }
	if got := reason(); !strings.HasPrefix(got, "Something else stands where the build goes: glass at 5 6") || !strings.Contains(got, " and 1 more. Break it,") {
		t.Fatalf("says %q", got)
	}
	s.update(beside(mcstructure.Pos{X: 3, Y: 1, Z: 0}, origin), "minecraft:oak_planks", nil)
	if got := reason(); !strings.HasSuffix(got, "glass at 5 64 -4. Break it, or allow breaking conflicting blocks.") {
		t.Fatalf("says %q", got)
	}
}

// What stops the build because of where the player stands names the block, and stepping off it is enough.
func TestAutoBuildNamesTheBlockThePlayerMustLeave(t *testing.T) {
	for _, tc := range []struct {
		name string
		dy   int32
		want string
	}{
		{"powder_snow", 0, "You stand in powder snow. Step off it onto safe ground"},
		{"magma", -1, "You stand on magma. Step off it onto safe ground"},
	} {
		s := newBuildSim(t, mcstructure.Pos{X: 3, Y: 64, Z: 0}, nil, slab(4, 0, 4)...)
		feet := mcstructure.Pos(posFromVec3(s.client.Sub(mgl32.Vec3{0, EyeHeight, 0})))
		at := beside(feet, mcstructure.Pos{Y: tc.dy})
		was := s.at(at)
		s.update(at, "minecraft:"+tc.name, nil)
		s.run(t, 40, nil)
		if got := s.m.BuilderStatus().Activity; got != tc.want || s.b.job.State != "running" || len(s.placed) != 0 {
			t.Errorf("%s: %s, %q, %d placed", tc.name, s.b.job.State, got, len(s.placed))
		}
		s.update(at, "minecraft:"+was, nil)
		s.run(t, 3000, nil)
		s.down(t, slab(4, 0, 4), 65)
	}
}

// Water from outside the plan that runs between the player and the build is what the status names, with the
// place it comes from. The water of the plan's own pools is not.
// Water that runs over the site is stopped at its source, if the job may change the site and the source is in
// the build area. Other water is crossed on supports, and is as it was once they are gone.
func TestAutoBuildDealsWithWaterOnTheSite(t *testing.T) {
	corners := []mcstructure.Block{{Name: "oak_planks"}, {X: 12, Z: 8, Name: "oak_planks"}, {X: 12, Y: 3, Name: "oak_planks"}, {X: 12, Y: 3, Z: 8, Name: "oak_planks"}}
	allow := func(c *BuilderConfig) { c.Replace = true }
	pond := func(z0, z1 int32) (cells []mcstructure.Pos) {
		for x := int32(5); x <= 7; x++ {
			for z := z0; z <= z1; z++ {
				cells = append(cells, mcstructure.Pos{X: x, Z: z})
			}
		}
		return cells
	}
	for _, tc := range []struct {
		name    string
		edit    func(*BuilderConfig)
		blocks  []mcstructure.Block
		sources []mcstructure.Pos // offsets from the anchor
		closed  bool
		says    string // what the job waits for, if it does
	}{
		{"one source", allow, corners, []mcstructure.Pos{{X: 6, Z: 4}}, true, ""},
		{"with clear terrain", func(c *BuilderConfig) { c.Terrain = true }, corners, []mcstructure.Pos{{X: 6, Z: 4}}, true, ""},
		{"three apart", allow, corners, []mcstructure.Pos{{X: 6, Z: 4}, {X: 4, Z: 1}, {X: 8, Y: 1, Z: 7}}, true, ""},
		{"two that feed each other", allow, corners, []mcstructure.Pos{{X: 6, Z: 4}, {X: 6, Z: 6}}, true, ""},
		{"up in the air", allow, corners, []mcstructure.Pos{{X: 6, Y: 3, Z: 4}}, true, ""},
		{"where the plan has a block", allow, append([]mcstructure.Block{{X: 6, Y: 1, Z: 4, Name: "oak_planks"}}, corners...), []mcstructure.Pos{{X: 6, Y: 1, Z: 4}}, true, ""},
		{"not allowed", nil, corners, []mcstructure.Pos{{X: 6, Z: 4}}, false, ""},
		{"outside the build area", allow, corners, []mcstructure.Pos{{X: 6, Z: -1}, {X: 6, Z: 9}}, false, ""},
		{"a pond", allow, corners, pond(3, 5), false, ""},
		{"no support block", func(c *BuilderConfig) { c.Replace, c.Scaffold = true, "" }, corners, []mcstructure.Pos{{X: 6, Z: 4}}, false, "Take it away, or pick a Temporary support block and AutoBuild gets over it."},
		{"too few supports", func(c *BuilderConfig) { c.MaxScaffold = 1 }, corners, []mcstructure.Pos{{X: 6, Z: 4}}, false, "Take it away, or raise Maximum supports (now 1)."},
		{"nothing to put down", func(c *BuilderConfig) { c.Scaffold = "minecraft:dirt" }, corners, []mcstructure.Pos{{X: 6, Z: 4}}, false, "Take it away: there is no dirt left to get over it."},
		{"a pond from side to side", allow, corners, pond(-1, 9), false, "Take it away, or walk closer yourself."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newBuildSim(t, mcstructure.Pos{X: 6, Y: 64, Z: -4}, tc.edit, tc.blocks...)
			s.pour, s.wild, s.returns = true, true, true
			s.w.ItemNames[48], s.w.ItemNames[49] = "minecraft:bucket", "minecraft:water_bucket"
			s.carryPlanks()
			for x := int32(-40); x <= 40; x++ { // the site is a channel that the water fills from side to side
				for y := int32(64); y <= 90; y++ {
					s.grid.set(x, y, -6, "minecraft:stone", nil)
					s.grid.set(x, y, 6, "minecraft:stone", nil)
				}
			}
			for _, at := range tc.sources {
				s.update(beside(at, s.b.blueprint.Origin), "minecraft:water", map[string]any{"liquid_depth": int32(0)})
			}
			for range 60 { // it runs before the job starts
				s.tick++
				s.flow(t, s.client)
			}
			s.run(t, 2500, nil)
			if tc.says != "" {
				if got := s.b.waitReason(s.w, s.b.computeMaterialSummaries(s.w)); s.b.job.State != "running" || !strings.HasSuffix(got, tc.says) {
					t.Fatalf("%s, says %q, want %q", s.b.job.State, got, tc.says)
				}
			} else if s.b.job.State != "complete" || len(s.b.job.Scaffolds) != 0 {
				t.Fatalf("%s, %q, %d supports left, events %v", s.b.job.State, s.m.BuilderStatus().Activity, len(s.b.job.Scaffolds), s.b.events)
			}
			for range 100 {
				s.tick++
				s.flow(t, s.client)
			}
			for _, at := range tc.sources {
				if pos := beside(at, s.b.blueprint.Origin); !tc.closed && s.b.sourceAt(s.w, pos) != "water" {
					t.Fatalf("the source at %v is gone", pos)
				}
			}
			for at := range s.grid.blocks {
				if tc.closed && at.Y >= 64 && mcstructure.Fluid(s.at(at)) != "" { // not what fell off the edge of the test world
					t.Fatalf("water is left at %v", at)
				}
			}
		})
	}
}

// Whatever way water runs over a site, the build gets done and leaves no support behind.
func TestAutoBuildFinishesOnFloodedSites(t *testing.T) {
	// Each of these once stopped short.
	seeds := []int64{51, 345, 536, 590, 647, 843, 1039, 1233, 5984, 10131, 10489, 10518, 10630, 31019, 31210, 41186, 81043, 130222, 140404, 152070, 152083, 161183}
	for seed := range int64(20) {
		seeds = append(seeds, seed)
	}
	for _, seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewSource(seed))
			sx, sz := int32(4+r.Intn(9)), int32(4+r.Intn(7))
			var plan []mcstructure.Block
			for x := range sx + 1 { // four walls with a door, and a few blocks up in the air
				for z := range sz + 1 {
					if x != 0 && z != 0 && x != sx && z != sz {
						continue
					}
					if x != sx/2 || z != 0 {
						plan = append(plan, mcstructure.Block{X: x, Z: z, Name: "oak_planks"})
					}
					if r.Intn(3) == 0 {
						plan = append(plan, mcstructure.Block{X: x, Y: 3, Z: z, Name: "oak_planks"})
					}
				}
			}
			s := newBuildSim(t, mcstructure.Pos{X: 5, Y: 64, Z: -4}, func(c *BuilderConfig) { c.Replace = seed%2 == 0 }, plan...)
			s.pour, s.wild, s.returns = true, true, true
			s.w.ItemNames[48], s.w.ItemNames[49] = "minecraft:bucket", "minecraft:water_bucket"
			s.carryPlanks()
			var sources []mcstructure.Pos
			low, more := 1, 3
			if seed >= 10000 && seed < 140000 || seed >= 150000 { // more water
				low, more = 3, 4
			}
			for range low + r.Intn(more) {
				sources = append(sources, mcstructure.Pos{X: 3 + int32(r.Intn(16)), Y: 64 + int32(r.Intn(5)/3), Z: int32(r.Intn(20)) - 10})
				s.update(sources[len(sources)-1], "minecraft:water", map[string]any{"liquid_depth": int32(0)})
			}
			for range 60 {
				s.tick++
				s.flow(t, s.client)
			}
			s.run(t, 20000, nil)
			if s.b.job.State != "complete" || len(s.b.job.Scaffolds) > 0 {
				t.Errorf("seed %d, water from %v: %s, %q, %d supports left, events %v", seed, sources, s.b.job.State, s.m.BuilderStatus().Activity, len(s.b.job.Scaffolds), s.b.events)
			}
		})
	}
}

// A player who stands in the water when the job starts is no reason to wait: AutoBuild closes a source in reach,
// and else steps out of it. With Safe recovery off that is up to the player.
func TestAutoBuildGetsAPlayerOutOfTheWater(t *testing.T) {
	for _, tc := range []struct {
		x        int32
		recover  bool
		complete bool
	}{{0, true, true}, {2, true, true}, {2, false, false}} {
		plan := []mcstructure.Block{{Name: "oak_planks"}, {X: 8, Z: 8, Name: "oak_planks"}, {Y: 3, Name: "oak_planks"}}
		s := newBuildSim(t, mcstructure.Pos{X: 5, Y: 64, Z: -4}, func(c *BuilderConfig) { c.Replace, c.AutoRecover = true, tc.recover }, plan...)
		s.pour, s.wild, s.returns = true, true, true
		s.w.ItemNames[48], s.w.ItemNames[49] = "minecraft:bucket", "minecraft:water_bucket"
		s.carryPlanks()
		source := mcstructure.Pos{X: 5 + tc.x, Y: 64, Z: 0}
		s.update(source, "minecraft:water", map[string]any{"liquid_depth": int32(0)})
		for range 60 {
			s.tick++
			s.flow(t, s.client)
		}
		if s.at(mcstructure.Pos{Y: 64}) != "flowing_water" {
			t.Fatalf("x %d: no water where the player stands", tc.x)
		}
		s.run(t, 3000, nil)
		if (s.b.job.State == "complete") != tc.complete || !tc.complete && !slices.Contains(s.b.events, builderInWater) {
			t.Errorf("x %d: %s, %q, events %v", tc.x, s.b.job.State, s.m.BuilderStatus().Activity, s.b.events)
		}
	}
}

// The pool that the build has is on the way too, and is not what stops the player.
func TestAutoBuildSeesTheWaterBehindItsOwnPool(t *testing.T) {
	far := mcstructure.Block{X: 14, Y: 1, Z: 1, Name: "oak_planks"}
	step := mcstructure.Block{X: -1, Z: 1, Name: "oak_planks"} // up to the edge of the pool
	s := newPoolSim(t, append(basin(2, 1, 2, "water"), step, far))
	for _, block := range s.b.blueprint.Blocks {
		if block.Pos.X < s.b.blueprint.Origin.X+far.X {
			s.grid.set(block.Pos.X, block.Pos.Y, block.Pos.Z, "minecraft:"+strings.TrimPrefix(block.Name, "minecraft:"), block.States)
		}
	}
	source := mcstructure.Pos{X: 12, Y: 64, Z: 0}
	for z := int32(-12); z <= 12; z++ {
		s.grid.set(source.X, source.Y, z, "minecraft:water", map[string]any{"liquid_depth": int32(0)})
	}
	from, found := s.b.waterInTheWay(s.w, beside(s.b.blueprint.Origin, mcstructure.Pos{X: far.X, Y: far.Y, Z: far.Z}))
	if !found || from.X != source.X {
		t.Fatalf("water in the way: %v, from %v", found, from)
	}
}

func TestAutoBuildNamesTheWaterInTheWay(t *testing.T) {
	plan := []mcstructure.Block{{X: 8, Name: "oak_planks"}}
	s := newPoolSim(t, plan)
	s.b.job.Config.Scaffold = "" // nothing to cross it on
	source := mcstructure.Pos{X: 6, Y: 66, Z: 12}
	for z := int32(-12); z <= 12; z++ { // a stream across the whole ground, falling from its source
		s.update(mcstructure.Pos{X: 6, Y: 64, Z: z}, "minecraft:flowing_water", map[string]any{"liquid_depth": int32(3)})
		s.update(mcstructure.Pos{X: 5, Y: 64, Z: z}, "minecraft:flowing_water", map[string]any{"liquid_depth": int32(4)})
	}
	s.update(beside(source, mcstructure.Pos{Y: -1}), "minecraft:flowing_water", map[string]any{"liquid_depth": int32(8)})
	s.update(source, "minecraft:water", map[string]any{"liquid_depth": int32(0)})
	s.pour = false // the stream is outside the plan
	s.run(t, 1500, nil)
	reason := func() string { return s.b.waitReason(s.w, s.b.computeMaterialSummaries(s.w)) }
	if got := reason(); got != "Next is oak planks at 10 64 -4: water is in the way, coming from 6 66 12. Take it away, or pick a Temporary support block and AutoBuild gets over it." {
		t.Fatalf("says %q", got)
	}
	for at := range s.grid.blocks { // the stream dries up
		if mcstructure.Fluid(s.at(at)) != "" {
			s.update(at, "minecraft:air", nil)
		}
	}
	s.run(t, 1500, nil)
	if s.b.job.State != "complete" {
		t.Fatalf("after the water is gone: %q, %q", s.b.job.State, reason())
	}
}

func TestAutoBuildPoolsMayHaveAnyWallThatHoldsWater(t *testing.T) {
	plan := basin(2, 1, 2, "water")
	for i := range plan {
		if plan[i].Y == 1 && plan[i].Name == "oak_planks" {
			plan[i].Name, plan[i].States = "oak_slab", map[string]any{"minecraft:vertical_half": "bottom"}
		}
	}
	s := newPoolSim(t, plan, 49, 49, 49)
	s.w.Inventory[10] = item(14, 20)
	s.run(t, 5000, nil)
	s.down(t, plan, 66)
}

// From two blocks up, the ground beside the player's block is out of sight from the middle of it. They look over
// the edge, put a step there and go down and across. Keys cannot do that, so the walk goes on by packets.
func TestAutoBuildStepsDownFromAPillarInTheWater(t *testing.T) {
	for _, tc := range []struct {
		name  string
		keys  bool
		depth int32  // of the water around the pillar
		halt  string // what the user presses while the player leans, before they start again from the middle
		done  bool
	}{
		{"by packets", false, 1, "", true},
		{"with MuMu's keys", true, 1, "", true},
		{"after Stop", false, 1, "stop", true},
		{"after Pause", false, 1, "pause", true},
		{"too deep for one support", false, 2, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newBuildSim(t, mcstructure.Pos{X: 13, Y: 64, Z: 0}, nil, mcstructure.Block{Name: "oak_planks"}, mcstructure.Block{X: 1, Name: "oak_planks"})
			s.returns = true
			for y := int32(64); y <= 65; y++ {
				s.update(mcstructure.Pos{Y: y}, "minecraft:stone", nil)
			}
			for x := int32(-6); x <= 6; x++ { // a ring of running water, seven wide on every side
				for z := int32(-6); z <= 6; z++ {
					for y := int32(64); y < 64+tc.depth && (x != 0 || z != 0); y++ {
						s.update(mcstructure.Pos{X: x, Y: y, Z: z}, "minecraft:flowing_water", map[string]any{"liquid_depth": int32(3)})
					}
				}
			}
			s.client = mgl32.Vec3{0.5, 66 + EyeHeight, 0.5}
			s.w.Self.Pos = s.client
			if tc.keys {
				s.b.SetWalker(&builderTestWalker{requests: make(chan WalkRequest, 1000)})
			}
			if tc.halt != "" {
				middle := s.client
				s.run(t, 200, func() bool { return s.b.navigator.lean != mgl32.Vec2{} })
				if s.b.navigator.lean == (mgl32.Vec2{}) || len(s.b.job.Scaffolds) != 0 {
					t.Fatalf("the player never leaned: %v", s.b.events)
				}
				for _, action := range []string{tc.halt, "start"} {
					if err := s.b.controlJob(s.ctx, s.w, BuilderCommand{Action: action}); err != nil {
						t.Fatal(action, err)
					}
				}
				s.client, s.w.Self.Pos = middle, middle
			}
			s.run(t, 4000, nil)
			if done := s.b.job.State == "complete" && len(s.b.job.Scaffolds) == 0; done != tc.done {
				t.Fatalf("%s %q with %d supports left at %v: %v", s.b.job.State, s.m.BuilderStatus().Activity, len(s.b.job.Scaffolds), s.w.Self.Feet(), s.b.events)
			}
			if !tc.done && !strings.Contains(s.m.BuilderStatus().Activity, "is in the way") && !strings.Contains(s.m.BuilderStatus().Activity, "no way to walk") {
				t.Fatalf("it does not say what stops it: %q", s.m.BuilderStatus().Activity)
			}
		})
	}
}
