package hack

import (
	"strings"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func selfTestEnv(t *testing.T) *minerTestEnv {
	env := newPacketMinerEnv(t)
	for z := int32(1); z <= 3; z++ { // a 3-long walkway south
		env.setBlock(miner.Pos{X: 0, Y: -58, Z: z}, "minecraft:air")
		env.setBlock(miner.Pos{X: 0, Y: -57, Z: z}, "minecraft:air")
	}
	return env
}

func runCmd(t *testing.T, env *minerTestEnv, line string) {
	t.Helper()
	if handled, err := env.mgr.Command(line); !handled || err != nil {
		t.Fatalf("%s: handled=%v err=%v", line, handled, err)
	}
}

func TestMinerSelfTestWalksOutAndBackAndPasses(t *testing.T) {
	env := selfTestEnv(t)
	wasEnabled := env.mod.Enabled()
	runCmd(t, env, ".miner selftest")
	maxZ := float32(0)
	for i := 0; i < 400 && env.mod.selfTest != nil; i++ {
		env.step()
		maxZ = max(maxZ, env.lastInput.Position[2])
	}
	if !saidContains(env, "selftest PASS") {
		t.Fatalf("no PASS; said %q", env.ctx.said)
	}
	if maxZ < 3.4 || env.lastInput.Position[2] > 0.7 {
		t.Fatalf("walked to z=%.2f and ended at z=%.2f, want out to 3.5 and back to 0.5", maxZ, env.lastInput.Position[2])
	}
	if len(env.broken) != 0 {
		t.Fatalf("selftest broke blocks: %v", env.broken)
	}
	if env.mod.Enabled() != wasEnabled || env.mod.pup.engaged {
		t.Fatalf("after selftest enabled=%v (was %v) puppet engaged=%v", env.mod.Enabled(), wasEnabled, env.mod.pup.engaged)
	}
}

func TestMinerSelfTestFailsOnAServerCorrection(t *testing.T) {
	env := selfTestEnv(t)
	runCmd(t, env, ".miner selftest")
	for i := 0; i < 5; i++ {
		env.step()
	}
	p := env.lastInput
	env.mgr.HandleServer(&packet.CorrectPlayerMovePrediction{PredictionType: packet.PredictionTypePlayer,
		Position: p.Position.Sub(mgl32.Vec3{0, 0, 0.2}), OnGround: true, Tick: p.Tick})
	env.step()
	if env.mod.selfTest != nil || !saidContains(env, "selftest FAIL") || !saidContains(env, "use keys") {
		t.Fatalf("still running=%v; said %q, want a FAIL telling to use keys", env.mod.selfTest != nil, env.ctx.said)
	}
	if env.mod.pup.engaged {
		t.Fatalf("puppet still engaged after the failed selftest")
	}
}

func TestMinerSelfTestNeedsRoomAndPacketMode(t *testing.T) {
	env := newPacketMinerEnv(t) // a 1x2 pocket in solid rock
	runCmd(t, env, ".miner selftest")
	if env.mod.selfTest != nil || !saidContains(env, "need 3 clear") {
		t.Fatalf("started without room; said %q", env.ctx.said)
	}
	env = selfTestEnv(t)
	env.mod.moveMode.Value = "keys"
	runCmd(t, env, ".miner selftest")
	if env.mod.selfTest != nil || !saidContains(env, "set movement to packet") {
		t.Fatalf("started in keys mode; said %q", env.ctx.said)
	}
}

func TestMinerStatusShowsTheLastSelfTest(t *testing.T) {
	env := selfTestEnv(t)
	runCmd(t, env, ".miner selftest")
	for i := 0; i < 400 && env.mod.selfTest != nil; i++ {
		env.step()
	}
	runCmd(t, env, ".miner status")
	if last := env.ctx.said[len(env.ctx.said)-1]; !strings.Contains(last, "self-test PASS") {
		t.Fatalf("status %q, want self-test PASS", last)
	}
}
