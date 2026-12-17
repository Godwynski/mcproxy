package hack

import (
	"math"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// newPacketMinerEnv is a miner in packet mode with no emulator walker at all.
func newPacketMinerEnv(t *testing.T) *minerTestEnv {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, false)
	env.mod.moveMode.Value = "packet"
	env.packet = true
	env.fillBox(-6, -60, -2, 6, -54, 10, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	return env
}

// boxInSolid reports whether the player box at eye overlaps a solid cell of the env.
func (e *minerTestEnv) boxInSolid(eye mgl32.Vec3) (miner.Pos, bool) {
	f := eye.Sub(mgl32.Vec3{0, EyeHeight, 0})
	for x := int32(math.Floor(float64(f[0] - puppetHalfWidth + 1e-3))); x <= int32(math.Floor(float64(f[0]+puppetHalfWidth-1e-3))); x++ {
		for y := int32(math.Floor(float64(f[1] + 1e-3))); y <= int32(math.Floor(float64(f[1]+puppetHeight-1e-3))); y++ {
			for z := int32(math.Floor(float64(f[2] - puppetHalfWidth + 1e-3))); z <= int32(math.Floor(float64(f[2]+puppetHalfWidth-1e-3))); z++ {
				p := miner.Pos{X: x, Y: y, Z: z}
				if c := miner.Classify(e.block(p)); c != miner.Air && c != miner.Passable {
					return p, true
				}
			}
		}
	}
	return miner.Pos{}, false
}

// runPacketMiner steps until the ore is mined and the player stands in it, checking every
// forwarded position: walking speed only, never inside a block.
func runPacketMiner(t *testing.T, env *minerTestEnv, ore miner.Pos, ticks int, everyTick func(i int)) {
	t.Helper()
	if handled, err := env.mgr.Command(".miner start"); !handled || err != nil {
		t.Fatalf(".miner start: handled=%v err=%v", handled, err)
	}
	var prev mgl32.Vec3
	for i := 0; i < ticks; i++ {
		if everyTick != nil {
			everyTick(i)
		}
		env.step()
		pos := env.lastInput.Position
		if prev != (mgl32.Vec3{}) {
			d := pos.Sub(prev)
			if h := (mgl32.Vec2{d[0], d[2]}).Len(); h > 0.235 {
				t.Fatalf("tick %d: moved %.3f blocks horizontally in one tick (faster than walking)", i, h)
			}
		}
		if cell, bad := env.boxInSolid(pos); bad {
			t.Fatalf("tick %d: player box at %v overlaps solid %v (%s)", i, pos, cell, env.block(cell))
		}
		prev = pos
		if env.block(ore) == "minecraft:air" && (env.feet == ore || env.feet == (miner.Pos{X: ore.X, Y: ore.Y - 1, Z: ore.Z})) {
			return
		}
	}
	t.Fatalf("did not mine and reach %v: feet=%v state=%s ore=%s", ore, env.feet, env.mod.state, env.block(ore))
}

func TestPacketMinerTunnelsToOreWithoutEmulatorInput(t *testing.T) {
	env := newPacketMinerEnv(t)
	ore := miner.Pos{X: 0, Y: -58, Z: 6}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	_ = env.mod.lookAtMining.Set("false")
	runPacketMiner(t, env, ore, 600, nil)

	// Look At Mining off: the camera was never turned: no MovePlayer to the client while mining, only position syncs.
	for _, mp := range sentTo[*packet.MovePlayer](env.ctx.toClient) {
		t.Fatalf("camera-turning MovePlayer sent while packet-walking: %+v", mp)
	}
	syncs := sentTo[*packet.CorrectPlayerMovePrediction](env.ctx.toClient)
	if len(syncs) == 0 {
		t.Fatalf("client view never synced to the puppet")
	}
	for _, s := range syncs {
		if s.Rotation[1] != env.clientYaw {
			t.Fatalf("sync changed the camera yaw to %v (client %v)", s.Rotation[1], env.clientYaw)
		}
	}
}

func TestPacketMinerTurnsCornersAndIgnoresUserInput(t *testing.T) {
	env := newPacketMinerEnv(t)
	ore := miner.Pos{X: 4, Y: -58, Z: 5}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	// The user spins the mouse and holds sneak + W the whole time.
	env.clientFlag = []int{packet.InputFlagSneaking, packet.InputFlagUp}
	runPacketMiner(t, env, ore, 900, func(i int) { env.clientYaw = wrapYaw(float32(i*37) - 180) })

	if env.lastInput.InputData.Load(packet.InputFlagSneaking) {
		t.Fatalf("user's sneak flag reached the server")
	}
}

func TestPacketMinerStepsUpOntoALedge(t *testing.T) {
	env := newPacketMinerEnv(t)
	// Ore one level up, reachable only by stepping up: open a 1x3 room above a raised floor.
	for z := int32(1); z <= 5; z++ {
		env.setBlock(miner.Pos{X: 0, Y: -58, Z: z}, "minecraft:bedrock") // no tunnelling underneath
		env.setBlock(miner.Pos{X: 0, Y: -57, Z: z}, "minecraft:air")
		env.setBlock(miner.Pos{X: 0, Y: -56, Z: z}, "minecraft:air")
	}
	env.setBlock(miner.Pos{X: 0, Y: -56, Z: 0}, "minecraft:air")
	ore := miner.Pos{X: 0, Y: -57, Z: 6}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	runPacketMiner(t, env, ore, 900, nil)
	if env.feet.Y != -57 {
		t.Fatalf("feet %v, want up on the ledge (y=-57)", env.feet)
	}
}

func TestPacketMinerStopHandsControlBack(t *testing.T) {
	env := newPacketMinerEnv(t)
	ore := miner.Pos{X: 0, Y: -58, Z: 6}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	if handled, err := env.mgr.Command(".miner start"); !handled || err != nil {
		t.Fatalf(".miner start: %v %v", handled, err)
	}
	for i := 0; i < 10; i++ {
		env.step()
	}
	if env.mod.pup == nil || !env.mod.pup.engaged {
		t.Fatalf("puppet not engaged while mining")
	}
	puppetEye := env.mod.pup.eye()
	sent := len(env.ctx.toClient)
	if handled, err := env.mgr.Command(".miner stop"); !handled || err != nil {
		t.Fatalf(".miner stop: %v %v", handled, err)
	}
	var reset *packet.MovePlayer
	for _, pk := range env.ctx.toClient[sent:] {
		if mp, ok := pk.(*packet.MovePlayer); ok {
			reset = mp
		}
	}
	if reset == nil || reset.Position != puppetEye || reset.Yaw != env.clientYaw {
		t.Fatalf("stop sync = %+v, want a Reset to %v keeping yaw %v", reset, puppetEye, env.clientYaw)
	}
	// From now on the client's own movement goes to the server untouched.
	in := authInput(mgl32.Vec3{7, 8, 9}, 999, packet.InputFlagSneaking)
	out, _ := env.mgr.HandleClient(in)
	if p := out.(*packet.PlayerAuthInput); p.Position != (mgl32.Vec3{7, 8, 9}) || !p.InputData.Load(packet.InputFlagSneaking) {
		t.Fatalf("after stop the input was still rewritten: %+v", p)
	}
}

func TestPacketMinerAbsorbsServerCorrections(t *testing.T) {
	env := newPacketMinerEnv(t)
	ore := miner.Pos{X: 0, Y: -58, Z: 6}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	if handled, err := env.mgr.Command(".miner start"); !handled || err != nil {
		t.Fatalf(".miner start: %v %v", handled, err)
	}
	for i := 0; i < 5; i++ {
		env.step()
	}
	at := env.mod.pup.eye()
	if _, drop := env.mgr.HandleServer(&packet.CorrectPlayerMovePrediction{
		PredictionType: packet.PredictionTypePlayer, Position: at, OnGround: true, Tick: env.tick,
	}); !drop {
		t.Fatalf("server correction reached the client while the puppet owns movement")
	}
	if env.mod.pup.failed != "" || env.mod.state == minerStateHalted {
		t.Fatalf("a single correction stopped the miner: %q state=%s", env.mod.pup.failed, env.mod.state)
	}
}

// The client may report itself airborne (user jumping, view corrections); break timing must follow the
// puppet, which is standing on the floor.
func TestPacketMinerUsesPuppetGroundStateForBreakTimes(t *testing.T) {
	env := newPacketMinerEnv(t)
	ore := miner.Pos{X: 0, Y: -58, Z: 6}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	env.clientFlag = []int{packet.InputFlagJumping}
	if handled, err := env.mgr.Command(".miner start"); !handled || err != nil {
		t.Fatalf(".miner start: %v %v", handled, err)
	}
	for i := 0; i < 40 && !env.mod.breaker.active; i++ {
		env.step()
	}
	if !env.mod.breaker.active {
		t.Fatalf("never started a break")
	}
	ref := testWorld()
	ref.ItemNames = env.w.ItemNames
	grounded, _ := breakTicksFor(ref, "minecraft:deepslate", env.w.HeldItem())
	if env.mod.breaker.ticksRemaining > grounded {
		t.Fatalf("break takes %d ticks, want the grounded %d", env.mod.breaker.ticksRemaining, grounded)
	}
}

func TestPacketMinerLookAtMiningTurnsCameraTowardBlocks(t *testing.T) {
	env := newPacketMinerEnv(t)
	ore := miner.Pos{X: 0, Y: -58, Z: 6}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	if env.mod.lookAtMining.Value {
		t.Fatal("Look At Mining should default off (free look while mining)")
	}
	env.mod.lookAtMining.Value = true
	runPacketMiner(t, env, ore, 600, nil)

	turns := sentTo[*packet.MovePlayer](env.ctx.toClient)
	if len(turns) == 0 {
		t.Fatal("Look At Mining on: camera never turned toward the mined blocks")
	}
	var prev *packet.MovePlayer
	for _, mp := range turns {
		if mp.Mode != packet.MoveModeReset {
			t.Fatalf("camera turn mode %v, want reset", mp.Mode)
		}
		if prev != nil && mp.Tick == prev.Tick+1 && yawAngleDiff(mp.Yaw, prev.Yaw) > puppetCamTurnDeg+0.01 {
			t.Fatalf("camera snapped %v° in one tick", yawAngleDiff(mp.Yaw, prev.Yaw))
		}
		prev = mp
	}
}
