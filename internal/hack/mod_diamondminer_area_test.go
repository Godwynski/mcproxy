package hack

import (
	"strings"
	"testing"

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

	if !strings.Contains(env.lastSaid(), "1 blocks left") {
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
