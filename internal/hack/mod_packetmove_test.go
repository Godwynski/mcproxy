package hack

import (
	"strings"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type packetMoveEnv struct {
	t      *testing.T
	w      *World
	ctx    *fakeCtx
	mgr    *Manager
	mod    *PacketMove
	blocks blockSet
	eye    mgl32.Vec3 // what the client reports (it follows the server-side position)
	yaw    float32
	tick   uint64
}

func newPacketMoveEnv(t *testing.T, blocks blockSet, feet mgl32.Vec3) *packetMoveEnv {
	w := blocks.world()
	e := &packetMoveEnv{t: t, w: w, ctx: &fakeCtx{}, blocks: blocks, eye: feet.Add(mgl32.Vec3{0, EyeHeight, 0})}
	w.Self.Pos = e.eye
	w.Self.OnGround = true
	e.mod = NewPacketMove()
	e.mgr = NewManager(e.ctx, w, "", []Module{e.mod, NewDiamondMiner()})
	return e
}

func (e *packetMoveEnv) step() *packet.PlayerAuthInput {
	e.tick++
	in := authInput(e.eye, e.tick, packet.InputFlagVerticalCollision)
	in.Yaw = e.yaw
	out, _ := e.mgr.HandleClient(in)
	p := out.(*packet.PlayerAuthInput)
	e.eye = p.Position
	return p
}

func (e *packetMoveEnv) cmd(line string) {
	e.t.Helper()
	if handled, err := e.mgr.Command(line); !handled || err != nil {
		e.t.Fatalf("%s: handled=%v err=%v", line, handled, err)
	}
}

func (e *packetMoveEnv) said(sub string) bool {
	for _, s := range e.ctx.said {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func TestGotoPathfindsAroundAWallAndArrives(t *testing.T) {
	// Room 0..8 x 0..8 on a floor at y=-1, walls around, and a wall at x=4 with a gap at z=7.
	b := blockSet{}.floor(-1, -1, 9, -1, 9)
	for i := int32(-1); i <= 9; i++ {
		for y := int32(0); y <= 2; y++ {
			b[miner.Pos{X: i, Y: y, Z: -1}], b[miner.Pos{X: i, Y: y, Z: 9}] = true, true
			b[miner.Pos{X: -1, Y: y, Z: i}], b[miner.Pos{X: 9, Y: y, Z: i}] = true, true
		}
	}
	for z := int32(0); z <= 8; z++ {
		if z != 7 {
			b[miner.Pos{X: 4, Y: 0, Z: z}], b[miner.Pos{X: 4, Y: 1, Z: z}] = true, true
		}
	}
	e := newPacketMoveEnv(t, b, mgl32.Vec3{1.5, 0, 1.5})
	e.cmd(".goto 7 0 1")
	for i := 0; i < 400 && e.mod.busy(); i++ {
		e.yaw = float32(i * 13 % 360) // the user looks around the whole time
		p := e.step()
		f := p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
		for _, x := range []float32{f[0] - puppetHalfWidth + 0.01, f[0] + puppetHalfWidth - 0.01} {
			for _, z := range []float32{f[2] - puppetHalfWidth + 0.01, f[2] + puppetHalfWidth - 0.01} {
				if b[miner.Pos{X: int32(x), Y: int32(f[1] + 0.01), Z: int32(z)}] {
					t.Fatalf("tick %d: walked into the wall at %v", i, f)
				}
			}
		}
	}
	if e.mod.busy() {
		t.Fatalf("still walking after 400 ticks at %v", e.mod.pup.body.feet)
	}
	f := e.mod.pup.body.feet
	if !near(f[0], 7.5, 0.1) || !near(f[2], 1.5, 0.1) || !e.said("arrived") {
		t.Fatalf("ended at %v (said %v), want arrived at 7.5,1.5", f, e.ctx.said)
	}
	// Released: the client's input passes through untouched again.
	in := authInput(mgl32.Vec3{1, 2, 3}, 9999)
	out, _ := e.mgr.HandleClient(in)
	if out.(*packet.PlayerAuthInput).Position != (mgl32.Vec3{1, 2, 3}) {
		t.Fatalf("input still rewritten after arriving")
	}
}

func TestGotoRefusesUnreachableAndNeverDigs(t *testing.T) {
	b := blockSet{}.floor(-1, -1, 9, -1, 9)
	for z := int32(-1); z <= 9; z++ {
		b[miner.Pos{X: 4, Y: 0, Z: z}], b[miner.Pos{X: 4, Y: 1, Z: z}] = true, true // sealed wall
	}
	e := newPacketMoveEnv(t, b, mgl32.Vec3{1.5, 0, 1.5})
	e.cmd(".goto 7 0 1")
	if e.mod.busy() || !e.said("no walkable path") {
		t.Fatalf("busy=%v said=%v, want refusal", e.mod.busy(), e.ctx.said)
	}
}

func TestNudgeWalksStraightRelativeToCamera(t *testing.T) {
	b := blockSet{}.floor(-1, -10, 10, -10, 10)
	e := newPacketMoveEnv(t, b, mgl32.Vec3{0.5, 0, 0.5})
	e.yaw = -90 // camera faces east (+X)
	e.step()
	e.cmd(".nudge forward 3")
	for i := 0; i < 200 && e.mod.busy(); i++ {
		e.step()
	}
	f := e.mod.pup.body.feet
	if !near(f[0], 3.5, 0.06) || !near(f[2], 0.5, 0.06) {
		t.Fatalf("forward 3 facing east ended at %v, want 3.5,0.5", f)
	}
	e.cmd(".nudge north 2")
	for i := 0; i < 200 && e.mod.busy(); i++ {
		e.step()
	}
	if f := e.mod.pup.body.feet; !near(f[2], -1.5, 0.06) {
		t.Fatalf("north 2 ended at %v, want z=-1.5", f)
	}
}

func TestNudgeStopsWhenBlockedAndGotoStopCancels(t *testing.T) {
	b := blockSet{}.floor(-1, -10, 10, -10, 10)
	b[miner.Pos{X: 2, Y: 0, Z: 0}], b[miner.Pos{X: 2, Y: 1, Z: 0}] = true, true
	e := newPacketMoveEnv(t, b, mgl32.Vec3{0.5, 0, 0.5})
	e.cmd(".nudge east 5")
	for i := 0; i < 300 && e.mod.busy(); i++ {
		e.step()
	}
	if e.mod.busy() || !e.said("stuck") {
		t.Fatalf("busy=%v said=%v, want stuck against the wall", e.mod.busy(), e.ctx.said)
	}
	e.cmd(".nudge west 5")
	e.step()
	e.cmd(".goto stop")
	if e.mod.busy() || e.mod.pup.engaged {
		t.Fatalf("stop left it walking")
	}
}

func TestPacketMoveRefusesWhileMinerRuns(t *testing.T) {
	b := blockSet{}.floor(-1, -10, 10, -10, 10)
	e := newPacketMoveEnv(t, b, mgl32.Vec3{0.5, 0, 0.5})
	dm, _ := e.mgr.Module("diamondminer")
	dm.(*DiamondMiner).setEnabled(true)
	dm.(*DiamondMiner).state = minerStateMining
	dm.(*DiamondMiner).syncWorldState(e.w)
	e.cmd(".nudge east 2")
	if e.mod.busy() || !e.said("Diamond Miner") {
		t.Fatalf("busy=%v said=%v, want refusal while the miner moves", e.mod.busy(), e.ctx.said)
	}
}

func TestParseCoordAndNudgeYaw(t *testing.T) {
	for _, tc := range []struct {
		in   string
		cur  float32
		want int32
	}{{"10", 0, 10}, {"-3", 5, -3}, {"~", 4.7, 4}, {"~2", 4.7, 6}, {"~-1", -0.5, -2}} {
		if got, err := parseCoord(tc.in, tc.cur); err != nil || got != tc.want {
			t.Errorf("parseCoord(%q,%v) = %v,%v want %v", tc.in, tc.cur, got, err, tc.want)
		}
	}
	if _, err := parseCoord("x", 0); err == nil {
		t.Errorf("bad coordinate accepted")
	}
	if y, _ := nudgeYaw("left", 0); y != -90 { // camera south: left is east (+X)
		t.Errorf("left at yaw 0 = %v, want -90", y)
	}
	if _, ok := nudgeYaw("up", 0); ok {
		t.Errorf("unknown direction accepted")
	}
}

func TestLiveStateReportsPlayerAndMovement(t *testing.T) {
	b := blockSet{}.floor(-1, -10, 10, -10, 10)
	e := newPacketMoveEnv(t, b, mgl32.Vec3{0.5, 0, 0.5})
	e.w.Self.Name, e.w.Self.Health, e.w.Self.MoveSpeed = "steve", 17, 0.13
	e.w.ItemNames[60] = "minecraft:diamond_pickaxe"
	e.w.Inventory[2] = enchantedItem(60, 0)
	e.step()
	st := e.mgr.LiveState()
	if st.Name != "steve" || st.Health != 17 || st.MoveSpeed != 0.13 || !near(st.Y, 0, 1e-4) || len(st.Items) != 1 || st.Items[0].Slot != 2 {
		t.Fatalf("live state = %+v", st)
	}
	e.cmd(".nudge east 3")
	e.step()
	if st := e.mgr.LiveState(); !strings.Contains(st.Moving, "nudge east 3") {
		t.Fatalf("moving = %q, want the nudge", st.Moving)
	}
}

// A village path: over slabs, up stairs, across a carpet. All of it used to be "no walkable path".
func TestGotoWalksOverSlabsStairsAndCarpets(t *testing.T) {
	blocks, states := map[protocol.BlockPos]string{}, map[protocol.BlockPos]map[string]any{}
	put := func(x, y int32, name string, state map[string]any) {
		at := protocol.BlockPos{x, y, 0}
		blocks[at], states[at] = "minecraft:"+name, state
	}
	for x := int32(0); x <= 3; x++ {
		put(x, 0, "oak_slab", map[string]any{"minecraft:vertical_half": "bottom"})
	}
	put(4, 0, "oak_stairs", stairStates(0, "none", 0))
	for x := int32(5); x <= 9; x++ {
		put(x, 0, "stone", nil)
	}
	put(7, 1, "red_carpet", nil)
	for x := int32(-2); x <= 11; x++ { // no way around
		for y := int32(0); y <= 4; y++ {
			for _, z := range []int32{-1, 1} {
				blocks[protocol.BlockPos{x, y, z}] = "minecraft:bedrock"
			}
		}
	}
	e := newPacketMoveEnv(t, blockSet{}, mgl32.Vec3{0.5, 0.5, 0.5})
	from := statesWorld(blocks, states)
	e.w.BlockAt, e.w.BlockStateAt = from.BlockAt, from.BlockStateAt

	for _, tc := range []struct {
		to   string
		x, y float32
	}{{"9 1 0", 9.5, 1}, {"7 1 0", 7.5, 1.0625}, {"1 0 0", 1.5, 0.5}} { // the last y is the one shown on a slab
		e.ctx.said = nil
		e.cmd(".goto " + tc.to)
		for i := 0; i < 400 && e.mod.busy(); i++ {
			e.step()
		}
		if f := e.mod.pup.body.feet; !near(f[0], tc.x, 0.1) || !near(f[1], tc.y, 0.01) || !e.said("arrived") {
			t.Fatalf(".goto %s: ended at %v, said %v", tc.to, f, e.ctx.said)
		}
	}
}

// A player can stand on the edge of a block with their middle over nothing. The way starts on that block.
func TestGotoStartsFromTheEdgeOfABlock(t *testing.T) {
	for _, tc := range []struct {
		feet mgl32.Vec3
		ok   bool
	}{
		{mgl32.Vec3{4.2, 0, 1.5}, true},  // over the edge
		{mgl32.Vec3{4.2, 0, 10.2}, true}, // over the corner
		{mgl32.Vec3{4.4, 0, 1.5}, false}, // past it, in the air
	} {
		e := newPacketMoveEnv(t, blockSet{}.floor(-1, -1, 3, -1, 9), tc.feet)
		e.cmd(".goto 0 0 5")
		if tc.ok == e.said("no walkable path") {
			t.Fatalf("from %v: said %v", tc.feet, e.ctx.said)
		}
		if !tc.ok {
			continue
		}
		for range 200 {
			e.step()
		}
		if at := e.eye.Sub(mgl32.Vec3{0, EyeHeight, 0}); posFromVec3(at) != (miner.Pos{Z: 5}) {
			t.Fatalf("from %v: ended at %v, said %v", tc.feet, at, e.ctx.said)
		}
	}
}
