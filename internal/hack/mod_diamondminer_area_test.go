package hack

import (
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// tapBlock sends one client tick that starts breaking pos, as a quick tap does.
func (e *minerTestEnv) tapBlock(pos miner.Pos) {
	e.tick++
	eye := mgl32.Vec3{float32(e.feet.X) + 0.5, float32(e.feet.Y) + EyeHeight, float32(e.feet.Z) + 0.5}
	in := authInput(eye, e.tick, packet.InputFlagVerticalCollision)
	in.BlockActions = protocol.Option([]protocol.PlayerBlockAction{{Action: protocol.PlayerActionStartBreak, BlockPos: protocol.BlockPos{pos.X, pos.Y, pos.Z}, Face: 1}})
	e.mgr.HandleClient(in)
}

func (e *minerTestEnv) lastSaid() string {
	if len(e.ctx.said) == 0 {
		return ""
	}
	return e.ctx.said[len(e.ctx.said)-1]
}

func (e *minerTestEnv) runArea(t *testing.T, maxSteps int) {
	t.Helper()
	for i := 0; i < maxSteps && e.mod.state != minerStateHalted; i++ {
		e.step()
	}
	if e.mod.state != minerStateHalted {
		t.Fatalf("area run did not finish in %d steps: state=%s feet=%+v left=%d", maxSteps, e.mod.state, e.feet, e.mod.ores.Len())
	}
}

func TestMinerAreaSelectByTappingWhileDisabled(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 1, Z: 0}, true)
	env.fillBox(-10, -3, -10, 10, 0, 10, "minecraft:stone")
	_, _ = env.mgr.Command(".miner area select")
	if env.mod.Enabled() {
		t.Fatal("selecting must not start the miner")
	}
	env.tapBlock(miner.Pos{X: 5, Y: 0, Z: -2})
	if !strings.Contains(env.lastSaid(), "corner 1: 5 0 -2") {
		t.Fatalf("first tap not confirmed: %q", env.lastSaid())
	}
	env.tapBlock(miner.Pos{X: 5, Y: 0, Z: -2}) // same block again: ignored
	if env.mod.area.set {
		t.Fatal("tapping the first corner twice must not close the selection")
	}
	env.tapBlock(miner.Pos{X: 2, Y: -3, Z: 1})
	a := env.mod.area
	if !a.set || a.min != (miner.Pos{X: 2, Y: -3, Z: -2}) || a.max != (miner.Pos{X: 5, Y: 0, Z: 1}) || a.selecting != 0 {
		t.Fatalf("area = %+v, want min (2,-3,-2) max (5,0,1)", a)
	}
	if got := env.lastSaid(); !strings.Contains(got, "4×4×4") || !strings.Contains(got, "64 blocks to mine") {
		t.Fatalf("selection summary = %q", got)
	}
	// Further taps (normal mining) leave the finished selection alone.
	env.tapBlock(miner.Pos{X: 9, Y: 0, Z: 9})
	if env.mod.area.max != (miner.Pos{X: 5, Y: 0, Z: 1}) {
		t.Fatalf("a tap after selection changed the area: %+v", env.mod.area)
	}
}

func TestMinerAreaCommandsValidate(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 1, Z: 0}, true)
	env.fillBox(-3, -1, -3, 3, 0, 3, "minecraft:stone")
	_, _ = env.mgr.Command(".miner area start")
	if !strings.Contains(env.lastSaid(), "no area selected") || env.mod.Enabled() {
		t.Fatalf("start without an area: %q enabled=%v", env.lastSaid(), env.mod.Enabled())
	}
	_, _ = env.mgr.Command(".miner area pos2 1 2 3")
	if !strings.Contains(env.lastSaid(), "pos1 first") {
		t.Fatalf("pos2 before pos1: %q", env.lastSaid())
	}
	_, _ = env.mgr.Command(".miner area pos1 1 x 3")
	if !strings.Contains(env.lastSaid(), "whole numbers") {
		t.Fatalf("bad coordinate: %q", env.lastSaid())
	}
	_, _ = env.mgr.Command(".miner area pos1 0 0 0")
	_, _ = env.mgr.Command(".miner area pos2 100 50 100")
	if !strings.Contains(env.lastSaid(), "the limit is") {
		t.Fatalf("oversized area accepted: %q", env.lastSaid())
	}
	_, _ = env.mgr.Command(".miner area start")
	if env.mod.Enabled() || !strings.Contains(env.lastSaid(), "the limit is") {
		t.Fatalf("oversized area started: %q", env.lastSaid())
	}
	_, _ = env.mgr.Command(".miner area pos1 -1 0 -1")
	_, _ = env.mgr.Command(".miner area pos2 1 -1 1")
	env.w.Self.Dimension = 1
	_, _ = env.mgr.Command(".miner area start")
	if env.mod.Enabled() || !strings.Contains(env.lastSaid(), "different dimension") {
		t.Fatalf("start from another dimension: %q", env.lastSaid())
	}
	env.w.Self.Dimension = 0
	_, _ = env.mgr.Command(".miner area clear")
	if env.mod.area.set {
		t.Fatal("clear kept the area")
	}
}

func TestMinerAreaClearsSurfacePileTopFirst(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	env.fillBox(-6, -4, -6, 10, -1, 10, "minecraft:stone") // ground
	env.fillBox(-6, 0, -6, 10, 8, 10, "minecraft:air")
	env.fillBox(2, 0, 0, 4, 2, 2, "minecraft:dirt") // a 3×3×3 pile next to the player
	_, _ = env.mgr.Command(".miner area pos1 2 0 0")
	_, _ = env.mgr.Command(".miner area pos2 4 2 2")
	_, _ = env.mgr.Command(".miner area start")
	env.runArea(t, 2000)

	if got := env.lastSaid(); !strings.Contains(got, "area cleared (27 blocks mined)") {
		t.Fatalf("finish message = %q", got)
	}
	for x := int32(2); x <= 4; x++ {
		for y := int32(0); y <= 2; y++ {
			for z := int32(0); z <= 2; z++ {
				if p := (miner.Pos{X: x, Y: y, Z: z}); !env.isAir(p) {
					t.Fatalf("cell %+v still %s", p, env.block(p))
				}
			}
		}
	}
	for _, p := range env.broken {
		if !env.mod.area.contains(p) {
			t.Fatalf("broke %+v outside the area", p)
		}
	}
	if len(env.broken) == 0 || env.broken[0].Y != 2 {
		t.Fatalf("first break %+v, want the top layer (y=2)", env.broken)
	}
}

func TestMinerAreaDigsOutABoxBelowThePlayer(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 1, Z: 0}, true)
	env.fillBox(-8, -8, -8, 8, 0, 8, "minecraft:stone")
	env.fillBox(-8, 1, -8, 8, 8, 8, "minecraft:air")
	_, _ = env.mgr.Command(".miner area pos1 0 0 0")
	_, _ = env.mgr.Command(".miner area pos2 3 -2 3")
	_, _ = env.mgr.Command(".miner area start")
	env.runArea(t, 6000)

	if got := env.lastSaid(); !strings.Contains(got, "area cleared") {
		t.Fatalf("finish message = %q (left=%d)", got, env.mod.ores.Len())
	}
	for x := int32(0); x <= 3; x++ {
		for y := int32(-2); y <= 0; y++ {
			for z := int32(0); z <= 3; z++ {
				if p := (miner.Pos{X: x, Y: y, Z: z}); !env.isAir(p) {
					t.Fatalf("cell %+v still %s", p, env.block(p))
				}
			}
		}
	}
	// Every block below the area's floor is untouched.
	for _, p := range env.broken {
		if p.Y < -2 {
			t.Fatalf("dug below the area floor at %+v", p)
		}
	}
}

func TestMinerAreaLeavesBlocksNextToLavaAndReportsThem(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	env.fillBox(-6, -4, -6, 10, -1, 10, "minecraft:stone")
	env.fillBox(-6, 0, -6, 10, 8, 10, "minecraft:air")
	env.fillBox(2, 0, 0, 3, 0, 1, "minecraft:cobblestone") // 2×1×2 pile
	env.setBlock(miner.Pos{X: 4, Y: 0, Z: 1}, "minecraft:lava")
	_, _ = env.mgr.Command(".miner area pos1 2 0 0")
	_, _ = env.mgr.Command(".miner area pos2 3 0 1")
	_, _ = env.mgr.Command(".miner area start")
	env.runArea(t, 2000)

	if !strings.Contains(env.lastSaid(), "1 block left") {
		t.Fatalf("finish message = %q", env.lastSaid())
	}
	if got := env.block(miner.Pos{X: 3, Y: 0, Z: 1}); got != "minecraft:cobblestone" {
		t.Fatalf("block next to lava was dug (now %q)", got)
	}
	for _, p := range []miner.Pos{{X: 2, Y: 0, Z: 0}, {X: 3, Y: 0, Z: 0}, {X: 2, Y: 0, Z: 1}} {
		if !env.isAir(p) {
			t.Fatalf("safe cell %+v not mined", p)
		}
	}
}

func TestMinerStartAfterAreaMinesDiamondsAgain(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 1, Z: 0}, true)
	env.fillBox(-3, -1, -3, 3, 0, 3, "minecraft:stone")
	_, _ = env.mgr.Command(".miner area pos1 0 0 0")
	_, _ = env.mgr.Command(".miner area pos2 1 0 1")
	_, _ = env.mgr.Command(".miner area start")
	if !env.mod.area.active {
		t.Fatal("area start did not switch to area mining")
	}
	_, _ = env.mgr.Command(".miner start")
	if env.mod.area.active || !env.mod.area.set {
		t.Fatalf("plain start should mine diamonds and keep the selection: %+v", env.mod.area)
	}
}

// Packet movement is the live default: the puppet walks and falls by itself.
func TestMinerAreaPacketMovementDigsOutABox(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 1, Z: 0}, false)
	env.mod.moveMode.Value = "packet"
	env.packet = true
	env.fillBox(-8, -8, -8, 8, 0, 8, "minecraft:stone")
	env.fillBox(-8, 1, -8, 8, 8, 8, "minecraft:air")
	_, _ = env.mgr.Command(".miner area pos1 1 0 1")
	_, _ = env.mgr.Command(".miner area pos2 5 -2 4")
	_, _ = env.mgr.Command(".miner area start")
	steps := 0
	for ; steps < 12000 && env.mod.state != minerStateHalted; steps++ {
		env.step()
		if p, stuck := env.boxInSolid(env.lastEye); stuck && env.lastEye != (mgl32.Vec3{}) {
			t.Fatalf("puppet inside solid %+v at step %d", p, steps)
		}
	}
	if got := env.lastSaid(); !strings.Contains(got, "area cleared (60 blocks mined)") {
		t.Fatalf("after %d steps: %q (left=%d feet=%+v)", steps, got, env.mod.ores.Len(), env.feet)
	}
	t.Logf("cleared 5×3×4 in %d ticks (%.0f s)", steps, float64(steps)/20)
}

func TestPosFromVec3KeepsFeetOnWholeBlocks(t *testing.T) {
	for _, y := range []float32{-58, -1, 0, 1, 2, 63, 64, 100, 255, 318} {
		eye := mgl32.Vec3{0.5, y + EyeHeight, 0.5}
		if got := posFromVec3(eye.Sub(mgl32.Vec3{0, EyeHeight, 0})); got.Y != int32(y) {
			t.Errorf("feet at y=%v resolved to %d", y, got.Y)
		}
	}
	if got := posFromVec3(mgl32.Vec3{0, 4.5, 0}); got.Y != 4 { // on a slab
		t.Errorf("half-block feet resolved to %d, want 4", got.Y)
	}
	if got := posFromVec3(mgl32.Vec3{-0.2, -3.2, -1.7}); got != (miner.Pos{X: -1, Y: -4, Z: -2}) {
		t.Errorf("negative coordinates floor to %+v", got)
	}
}

func TestMinerAreaModeNearest(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	env.fillBox(-6, -4, -6, 10, -1, 10, "minecraft:stone")
	env.fillBox(-6, 0, -6, 10, 8, 10, "minecraft:air")
	env.fillBox(2, 0, 0, 4, 2, 2, "minecraft:dirt") // 3×3×3 pile next to player at (0,0,0), eye y=1.62
	_, _ = env.mgr.Command(".miner area pos1 2 0 0")
	_, _ = env.mgr.Command(".miner area pos2 4 2 2")
	_, _ = env.mgr.Command(".miner area start nearest")
	env.runArea(t, 2500)

	if got := env.lastSaid(); !strings.Contains(got, "area cleared (27 blocks mined)") {
		t.Fatalf("finish message = %q", got)
	}
	// Eye is at (0.5, 1.62, 0.5); closest block in [2..4, 0..2, 0..2] is (2, 1, 0) (not y=2 like top mode).
	if len(env.broken) == 0 || env.broken[0] != (miner.Pos{X: 2, Y: 1, Z: 0}) {
		t.Fatalf("first break = %+v, want nearest block (2,1,0)", env.broken[0])
	}
}

func TestMinerAreaModeSideAndSkipsLavaSlice(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	env.fillBox(-6, -4, -6, 12, -1, 12, "minecraft:stone")
	env.fillBox(-6, 0, -6, 12, 8, 12, "minecraft:air")
	// 5×2×3 box wider along X; player stands on the min-X side so sweep goes X=2 -> X=6.
	env.fillBox(2, 0, 0, 6, 1, 2, "minecraft:dirt")
	env.setBlock(miner.Pos{X: 2, Y: 0, Z: 3}, "minecraft:lava") // makes (2,0,2) unsafe in slice 0
	_, _ = env.mgr.Command(".miner area pos1 2 0 0")
	_, _ = env.mgr.Command(".miner area pos2 6 1 2")
	_, _ = env.mgr.Command(".miner area start side")
	env.runArea(t, 5000)

	if got := env.lastSaid(); !strings.Contains(got, "1 block left") {
		t.Fatalf("finish message = %q", got)
	}
	if len(env.broken) == 0 || env.broken[0].X != 2 {
		t.Fatalf("first break = %+v, want near side slice X=2", env.broken[0])
	}
	// Far slice (X=6) must not be mined before the first slice (X=2) starts clearing.
	for i := 0; i < min(4, len(env.broken)); i++ {
		if env.broken[i].X >= 5 {
			t.Fatalf("broke far slice %+v at index %d before clearing near slices", env.broken[i], i)
		}
	}
	// Unsafe cell left untouched; all 29 other cells cleared.
	if env.isAir(miner.Pos{X: 2, Y: 0, Z: 2}) {
		t.Fatal("block next to lava was mined")
	}
	for x := int32(2); x <= 6; x++ {
		for y := int32(0); y <= 1; y++ {
			for z := int32(0); z <= 2; z++ {
				p := miner.Pos{X: x, Y: y, Z: z}
				if p == (miner.Pos{X: 2, Y: 0, Z: 2}) {
					continue
				}
				if !env.isAir(p) {
					t.Fatalf("safe cell %+v still %s", p, env.block(p))
				}
			}
		}
	}
}

func TestMinerAreaModeBottom(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	env.fillBox(-6, -4, -6, 10, -1, 10, "minecraft:stone")
	env.fillBox(-6, 0, -6, 10, 8, 10, "minecraft:air")
	env.fillBox(2, 0, 0, 4, 2, 2, "minecraft:dirt")
	_, _ = env.mgr.Command(".miner area pos1 2 0 0")
	_, _ = env.mgr.Command(".miner area pos2 4 2 2")
	_, _ = env.mgr.Command(".miner area start bottom")
	env.runArea(t, 2500)

	if got := env.lastSaid(); !strings.Contains(got, "area cleared (27 blocks mined)") {
		t.Fatalf("finish message = %q", got)
	}
	if len(env.broken) == 0 || env.broken[0].Y != 0 {
		t.Fatalf("first break = %+v, want bottom layer Y=0", env.broken[0])
	}
}

func TestMinerAreaModePerimeter(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	env.fillBox(-6, -4, -6, 12, -1, 12, "minecraft:stone")
	env.fillBox(-6, 0, -6, 12, 8, 12, "minecraft:air")
	env.fillBox(2, 0, 0, 6, 1, 4, "minecraft:dirt") // 5×2×5 box; core is (4,*,2) with ringDepth=2
	_, _ = env.mgr.Command(".miner area pos1 2 0 0")
	_, _ = env.mgr.Command(".miner area pos2 6 1 4")
	_, _ = env.mgr.Command(".miner area start perimeter")
	env.runArea(t, 6000)

	if got := env.lastSaid(); !strings.Contains(got, "area cleared (50 blocks mined)") {
		t.Fatalf("finish message = %q", got)
	}
	// First broken block must lie on the outer ring (ringDepth == 0).
	if got := env.mod.area.ringDepth(env.broken[0]); got != 0 {
		t.Fatalf("first break %+v had ringDepth=%d, want 0 (outer perimeter)", env.broken[0], got)
	}
	// Core (4,*,2) must be broken after outer-ring blocks have started clearing.
	coreIdx := -1
	for i, p := range env.broken {
		if p.X == 4 && p.Z == 2 {
			coreIdx = i
			break
		}
	}
	if coreIdx < 8 {
		t.Fatalf("core block broken too early at index %d (first 10: %+v)", coreIdx, env.broken[:min(10, len(env.broken))])
	}
}

func (e *minerTestEnv) setFeet(p miner.Pos) {
	e.feet = p
	e.w.Self.Pos = mgl32.Vec3{float32(p.X) + 0.5, float32(p.Y) + EyeHeight, float32(p.Z) + 0.5}
}

func TestMinerAreaShortcutsModesAndLiveState(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: -3, Y: 20, Z: 17}, true)
	env.fillBox(-20, 0, 10, 5, 25, 35, "minecraft:stone")

	// pos1 / pos2 with no args use feet position.
	_, _ = env.mgr.Command(".miner area pos1")
	if st := env.mgr.LiveState(); !strings.Contains(st.Area, "Corner 1 (-3 20 17)") || st.AreaActive {
		t.Fatalf("LiveState after pos1 = %+v", st)
	}
	env.setFeet(miner.Pos{X: 0, Y: 18, Z: 19})
	_, _ = env.mgr.Command(".miner area pos2")
	if !env.mod.area.set || env.mod.area.min != (miner.Pos{X: -3, Y: 18, Z: 17}) || env.mod.area.max != (miner.Pos{X: 0, Y: 20, Z: 19}) {
		t.Fatalf("pos1/pos2 here box = %+v", env.mod.area)
	}

	// chunk selection aligns negative X and positive Z to exact 16×16 chunk boundaries.
	env.setFeet(miner.Pos{X: -3, Y: 20, Z: 17})
	_, _ = env.mgr.Command(".miner area chunk")
	if env.mod.area.min != (miner.Pos{X: -16, Y: 5, Z: 16}) || env.mod.area.max != (miner.Pos{X: -1, Y: 23, Z: 31}) {
		t.Fatalf("default chunk box = min %+v max %+v", env.mod.area.min, env.mod.area.max)
	}
	_, _ = env.mgr.Command(".miner area chunk -58 64")
	if env.mod.area.min.Y != -58 || env.mod.area.max.Y != 64 || env.mod.area.volume() != 16*123*16 {
		t.Fatalf("custom Y chunk box = min %+v max %+v vol=%d", env.mod.area.min, env.mod.area.max, env.mod.area.volume())
	}

	// mode aliases and validation.
	for in, want := range map[string]string{
		"side-to-side": "side",
		"closest":      "nearest",
		"bottom-up":    "bottom",
		"outside-in":   "perimeter",
		"top-down":     "top",
	} {
		_, _ = env.mgr.Command(".miner area mode " + in)
		if got := env.mod.currentAreaMode(); got != want {
			t.Fatalf("mode %q -> %q, want %q", in, got, want)
		}
	}
	_, _ = env.mgr.Command(".miner area mode bogus")
	if !strings.Contains(env.lastSaid(), "unknown method") {
		t.Fatalf("bogus mode response = %q", env.lastSaid())
	}

	// start + LiveState AreaActive + stop keeps selection.
	_, _ = env.mgr.Command(".miner area pos1 -3 20 17")
	_, _ = env.mgr.Command(".miner area pos2 -2 20 18")
	_, _ = env.mgr.Command(".miner area start side")
	if st := env.mgr.LiveState(); !st.AreaActive || !strings.Contains(st.Area, "side to side") || !slices.Equal(st.Jobs, []string{"area"}) {
		t.Fatalf("LiveState while active = %+v", st)
	}
	_, _ = env.mgr.Command(".miner area stop")
	if env.mod.Enabled() || env.mod.area.active || !env.mod.area.set {
		t.Fatalf("stop should disable miner and keep selection: enabled=%v area=%+v", env.mod.Enabled(), env.mod.area)
	}
	if st := env.mgr.LiveState(); st.AreaActive || !strings.Contains(st.Area, "Selected 2×1×2") {
		t.Fatalf("LiveState after stop = %+v", st)
	}
}

func TestMinerAreaIgnoresFullInventoryAndUsesShovel(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	env.w.ItemNames[70] = "minecraft:diamond_shovel"
	env.w.ItemNames[71] = "minecraft:emerald"
	env.w.Inventory[2] = item(70, 1) // diamond_shovel on hotbar
	// Fill every remaining slot (0..35) with non-junk emeralds so FreeSlots() == 0.
	for i := 0; i < 36; i++ {
		if env.w.Inventory[i].Stack.Count == 0 {
			env.w.Inventory[i] = item(71, 64)
		}
	}
	if free := env.w.FreeSlots(); free != 0 {
		t.Fatalf("FreeSlots = %d, want 0", free)
	}

	env.fillBox(-6, -4, -6, 10, -1, 10, "minecraft:stone")
	env.fillBox(-6, 0, -6, 10, 8, 10, "minecraft:air")
	env.fillBox(2, 0, 0, 3, 1, 1, "minecraft:dirt") // 2×2×2 dirt pile
	_, _ = env.mgr.Command(".miner area pos1 2 0 0")
	_, _ = env.mgr.Command(".miner area pos2 3 1 1")
	_, _ = env.mgr.Command(".miner area start")
	env.runArea(t, 1500)

	if got := env.lastSaid(); !strings.Contains(got, "area cleared (8 blocks mined)") {
		t.Fatalf("finish message = %q (should ignore full inventory)", got)
	}
	if env.w.Self.HeldSlot != 2 {
		t.Fatalf("expected Area Mine to equip shovel (slot 2) for dirt, got HeldSlot=%d", env.w.Self.HeldSlot)
	}
}

func TestMinerAreaUnsafeClearsLavaWaterAndGravel(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	env.fillBox(-6, -4, -6, 10, -1, 10, "minecraft:stone")
	env.fillBox(-6, 0, -6, 10, 8, 10, "minecraft:air")
	// 3×2×2 box with lava next to one side, water on another, and gravel on top.
	env.fillBox(2, 0, 0, 4, 0, 1, "minecraft:stone")
	env.fillBox(2, 1, 0, 4, 1, 1, "minecraft:gravel")
	env.setBlock(miner.Pos{X: 5, Y: 0, Z: 0}, "minecraft:lava")
	env.setBlock(miner.Pos{X: 5, Y: 0, Z: 1}, "minecraft:water")

	_, _ = env.mgr.Command(".miner area pos1 2 0 0")
	_, _ = env.mgr.Command(".miner area pos2 4 1 1")
	_, _ = env.mgr.Command(".miner area unsafe on")
	_, _ = env.mgr.Command(".miner area start nearest")
	env.runArea(t, 3000)

	if got := env.lastSaid(); !strings.Contains(got, "area cleared (12 blocks mined)") {
		t.Fatalf("unsafe area finish = %q, want 12 blocks mined", got)
	}
}

func TestMinerAreaClearsFloatingCeilingBlocksAndWalksOnGravel(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	env.fillBox(-4, -4, -4, 12, -2, 8, "minecraft:stone")
	env.fillBox(-4, -1, -4, 12, -1, 8, "minecraft:gravel") // grounded gravel floor!
	env.fillBox(-4, 0, -4, 12, 8, 8, "minecraft:air")
	// Floating ceiling blocks at Y=4, far away at X=6..8 (with pure air beneath at Y=0..3).
	env.fillBox(6, 4, 0, 8, 4, 2, "minecraft:stone")

	_, _ = env.mgr.Command(".miner area pos1 6 0 0")
	_, _ = env.mgr.Command(".miner area pos2 8 4 2")
	_, _ = env.mgr.Command(".miner area start top")
	env.runArea(t, 4000)

	if got := env.lastSaid(); !strings.Contains(got, "area cleared (9 blocks mined)") {
		t.Fatalf("floating ceiling finish = %q, want all 9 ceiling blocks cleared", got)
	}
}

func TestMinerAreaSkipsBuriedBlocksAndRequeuesRejectedBreaks(t *testing.T) {
	t.Run("buried block is skipped until exposed", func(t *testing.T) {
		env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
		env.fillBox(-4, -2, -4, 6, -1, 6, "minecraft:stone")
		env.fillBox(-4, 0, -4, 6, 6, 6, "minecraft:air")
		// Solid 3x3x3 cube at X=2..4, Y=0..2, Z=-1..1; center (3,1,0) has 6 solid neighbors.
		env.fillBox(2, 0, -1, 4, 2, 1, "minecraft:stone")
		env.mod.area.setCorners(miner.Pos{X: 2, Y: 0, Z: -1}, miner.Pos{X: 4, Y: 2, Z: 1}, 0)
		env.mod.area.active = true
		eye := mgl32.Vec3{0.5, EyeHeight, 0.5}

		env.mod.enqueueAreaReach(env.w, miner.Pos{X: 0, Y: 0, Z: 0}, eye)
		buried := miner.Pos{X: 3, Y: 1, Z: 0}
		for _, p := range env.mod.shellQueue {
			if p == buried {
				t.Fatalf("enqueueAreaReach queued buried block %v with no exposed face", buried)
			}
		}
		if len(env.mod.shellQueue) == 0 {
			t.Fatal("expected exposed front blocks to be queued")
		}
		// Once front block (2,1,0) is cleared, (3,1,0) has exposed face 4 (-X, facing player).
		env.setBlock(miner.Pos{X: 2, Y: 1, Z: 0}, "minecraft:air")
		face, exposed := areaExposedFace(env.w, eye, buried)
		if !exposed || face != 4 {
			t.Fatalf("areaExposedFace(%v) = (%d, %v), want (4, true)", buried, face, exposed)
		}
	})

	t.Run("rejected area break is re-queued immediately after confirm window", func(t *testing.T) {
		env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
		env.fillBox(-4, -2, -4, 6, -1, 6, "minecraft:stone")
		env.fillBox(-4, 0, -4, 6, 6, 6, "minecraft:air")
		target := miner.Pos{X: 2, Y: 1, Z: 0}
		env.setBlock(target, "minecraft:stone")
		env.mod.area.setCorners(target, target, 0)
		env.mod.area.active = true
		env.mod.tickCount = 100
		env.mod.areaTrackPending(target)

		eye := mgl32.Vec3{0.5, EyeHeight, 0.5}
		feet := miner.Pos{X: 0, Y: 0, Z: 0}
		// Before confirm window expires, still pending (not yet re-queued).
		env.mod.tickCount = 100 + minerAreaConfirmTicks - 1
		env.mod.areaCheckPending(env.w, feet, eye)
		if len(env.mod.shellQueue) != 0 {
			t.Fatalf("re-queued too early: %v", env.mod.shellQueue)
		}
		// After confirm window expires while block is still solid, re-queued at front of shellQueue + m.ores.
		env.mod.tickCount = 100 + minerAreaConfirmTicks
		env.mod.areaCheckPending(env.w, feet, eye)
		if len(env.mod.shellQueue) != 1 || env.mod.shellQueue[0] != target {
			t.Fatalf("expected rejected block %v re-queued at front, got %v", target, env.mod.shellQueue)
		}
		if env.mod.ores.Len() != 1 {
			t.Fatalf("expected rejected block restored to ores index, len=%d", env.mod.ores.Len())
		}
	})
}

func TestMinerAreaSaysWhatItLeftStanding(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	env.fillBox(-6, -4, -6, 10, -1, 10, "minecraft:stone")
	env.fillBox(-6, 0, -6, 10, 8, 10, "minecraft:air")
	env.fillBox(2, 0, 0, 4, 1, 2, "minecraft:oak_planks")
	env.fillBox(3, 1, 0, 3, 1, 0, "minecraft:oak_stairs")
	env.fillBox(3, 0, 2, 4, 0, 2, "minecraft:chest")
	_, _ = env.mgr.Command(".miner area pos1 2 0 0")
	_, _ = env.mgr.Command(".miner area pos2 4 1 2")
	_, _ = env.mgr.Command(".miner area start")
	env.runArea(t, 2000)

	if got := env.lastSaid(); !strings.Contains(got, "area cleared (16 blocks mined); left standing: 2 chests, beds, doors, glass and the like") {
		t.Fatalf("finish message = %q", got)
	}
	if env.block(miner.Pos{X: 4, Y: 0, Z: 2}) != "minecraft:chest" {
		t.Fatal("the chest is gone")
	}
}

// Digging each ring, slice or floor to the bottom of a tall box left a lump floating out of reach.
func TestMinerAreaClearsTallBoxesInEveryLayeredMode(t *testing.T) {
	for _, mode := range []string{"top", "side", "bottom", "perimeter"} {
		t.Run(mode, func(t *testing.T) {
			env := newMinerTestEnv(t, miner.Pos{X: 5, Y: 12, Z: 3}, true)
			env.fillBox(-6, -4, -6, 14, -1, 14, "minecraft:stone")
			env.fillBox(-6, 0, -6, 14, 18, 14, "minecraft:air")
			env.fillBox(2, 0, 0, 8, 11, 6, "minecraft:dirt") // 7×12×7, the player on top
			_, _ = env.mgr.Command(".miner area pos1 2 0 0")
			_, _ = env.mgr.Command(".miner area pos2 8 11 6")
			_, _ = env.mgr.Command(".miner area start " + mode)
			env.runArea(t, 60000)
			if got := env.lastSaid(); !strings.Contains(got, "area cleared (") {
				t.Fatalf("finish message = %q", got)
			}
		})
	}
}

func TestMinerAreaWaitsForTheChunkBeforeGivingUp(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	_, _ = env.mgr.Command(".miner area pos1 2 0 0")
	_, _ = env.mgr.Command(".miner area pos2 4 1 2")
	_, _ = env.mgr.Command(".miner area start")
	for i := 0; i < 60; i++ {
		env.step()
	}
	if env.mod.state == minerStateHalted {
		t.Fatalf("gave up while the chunk was still loading: %q", env.lastSaid())
	}
	env.fillBox(-6, -4, -6, 10, -1, 10, "minecraft:stone")
	env.fillBox(-6, 0, -6, 10, 8, 10, "minecraft:air")
	env.fillBox(2, 0, 0, 4, 1, 2, "minecraft:dirt")
	env.runArea(t, 3000)
	if got := env.lastSaid(); !strings.Contains(got, "area cleared (18 blocks mined)") {
		t.Fatalf("finish message = %q", got)
	}
}

func TestMinerAreaStopsWhenTheChunkNeverLoads(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	_, _ = env.mgr.Command(".miner area pos1 2 0 0")
	_, _ = env.mgr.Command(".miner area pos2 4 1 2")
	_, _ = env.mgr.Command(".miner area start")
	env.runArea(t, 500)
	if got := env.lastSaid(); !strings.Contains(got, "18 cells were not loaded") {
		t.Fatalf("finish message = %q", got)
	}
}

func TestMinerAreaSaysWhereTheLeftoversAre(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	env.fillBox(-6, -4, -6, 10, -1, 10, "minecraft:stone")
	env.fillBox(-6, 0, -6, 10, 12, 10, "minecraft:air")
	env.setBlock(miner.Pos{X: 3, Y: 9, Z: 2}, "minecraft:dirt") // floats far overhead
	_, _ = env.mgr.Command(".miner area pos1 2 0 0")
	_, _ = env.mgr.Command(".miner area pos2 4 10 2")
	_, _ = env.mgr.Command(".miner area start")
	env.runArea(t, 3000)
	if got := env.lastSaid(); !strings.Contains(got, "area done: 1 block left (dirt at 3 9 2)") {
		t.Fatalf("finish message = %q", got)
	}
}

// The count in the panel is the number of blocks still to dig, so a server block update may only change it when
// the block really comes or goes.
func TestMinerAreaCountFollowsBlockUpdates(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	env.fillBox(2, 0, 0, 4, 0, 0, "minecraft:stone")
	m := env.mod
	m.area.setCorners(miner.Pos{X: 2, Y: 0, Z: 0}, miner.Pos{X: 4, Y: 0, Z: 0}, 0)
	m.area.active = true
	m.scanArea(env.w)
	update := func(p miner.Pos, name string) {
		t.Helper()
		env.setBlock(p, name)
		m.OnServerPacket(env.ctx, env.w, &packet.UpdateBlock{Position: protocol.BlockPos{p.X, p.Y, p.Z}, NewBlockRuntimeID: mcstructure.HashBlockState(name, nil)})
	}
	want := func(when string, n int) {
		t.Helper()
		if m.ores.Len() != n || m.area.left != n {
			t.Fatalf("%s: %d on the list, %d shown, want %d", when, m.ores.Len(), m.area.left, n)
		}
	}
	want("scanned", 3)
	update(miner.Pos{X: 3}, "minecraft:gravel") // changed, still to dig
	want("stone became gravel", 3)
	update(miner.Pos{X: 3}, "minecraft:air")
	want("one gone", 2)
	update(miner.Pos{X: 3}, "minecraft:gravel") // fell in from above
	want("gravel fell in", 3)
	update(miner.Pos{X: 9}, "minecraft:diamond_ore")
	want("ore outside the area", 3)
	m.ores.Remove(miner.Pos{X: 2})
	m.areaTrackPending(miner.Pos{X: 2})
	update(miner.Pos{X: 2}, "minecraft:stone") // the break is still on its way
	want("break not answered yet", 2)

	m.area.active = false
	update(miner.Pos{X: 9}, "minecraft:diamond_ore")
	update(miner.Pos{X: 8}, "minecraft:stone")
	if near := m.ores.Nearest(miner.Pos{X: 9}, 1, 1, nil); len(near) != 1 || near[0] != (miner.Pos{X: 9}) {
		t.Fatalf("a diamond run must pick up new ore: %v", near)
	}
	if near := m.ores.Nearest(miner.Pos{X: 8}, 5, 0, nil); len(near) != 0 {
		t.Fatalf("a diamond run must not want stone: %v", near)
	}
}
