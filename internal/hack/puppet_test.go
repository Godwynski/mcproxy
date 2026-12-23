package hack

import (
	"math"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// blockSet is a test world: listed cells are stone, everything else air.
type blockSet map[miner.Pos]bool

func (b blockSet) solid(x, y, z int32) quarterTops {
	if b[miner.Pos{X: x, Y: y, Z: z}] {
		return allQuarters(1)
	}
	return quarterTops{}
}

// floor lays stone at y over [x0,x1]x[z0,z1].
func (b blockSet) floor(y, x0, x1, z0, z1 int32) blockSet {
	for x := x0; x <= x1; x++ {
		for z := z0; z <= z1; z++ {
			b[miner.Pos{X: x, Y: y, Z: z}] = true
		}
	}
	return b
}

func (b blockSet) world() *World {
	w := testWorld()
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if b[miner.Pos{X: x, Y: y, Z: z}] {
			return "minecraft:stone", true
		}
		return "minecraft:air", true
	}
	return w
}

func near(a, b, tol float32) bool { return float32(math.Abs(float64(a-b))) <= tol }

func TestPuppetWalkReachesVanillaWalkSpeedOnFlatGround(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 60, -2, 2)
	b := puppetBody{feet: mgl32.Vec3{0.5, 0, 0.5}, onGround: true}
	for i := 0; i < 40; i++ {
		b.step(puppetInput{accel: mgl32.Vec2{1, 0}}, puppetWalkSpeed, blocks.solid)
	}
	if !b.onGround || b.feet[1] != 0 {
		t.Fatalf("left the ground: %+v", b)
	}
	// Measured on BDS 1.26.70: 0.2159 blocks per tick (4.32 blocks/s), accel 0.098/(1-0.546).
	before := b.feet[0]
	b.step(puppetInput{accel: mgl32.Vec2{1, 0}}, puppetWalkSpeed, blocks.solid)
	if d := b.feet[0] - before; !near(d, 0.2159, 0.0005) {
		t.Fatalf("cruise displacement %.4f/tick, want 0.2159", d)
	}
	if !near(b.vel[1], -puppetGravity*puppetDrag, 1e-5) {
		t.Fatalf("grounded vy = %v, want %v (vanilla resting fall velocity)", b.vel[1], -puppetGravity*puppetDrag)
	}
}

func TestPuppetStopsFlushAgainstAWall(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 10, -2, 2)
	blocks[miner.Pos{X: 3, Y: 0, Z: 0}] = true
	b := puppetBody{feet: mgl32.Vec3{0.5, 0, 0.5}, onGround: true}
	hit := false
	for i := 0; i < 30; i++ {
		if h, _ := b.step(puppetInput{accel: mgl32.Vec2{1, 0}}, puppetWalkSpeed, blocks.solid); h {
			hit = true
		}
	}
	if !hit || !near(b.feet[0], 3-puppetHalfWidth, 1e-3) || b.vel[0] != 0 {
		t.Fatalf("feet.x=%.4f vel=%v hit=%v, want flush at %.1f", b.feet[0], b.vel, hit, 3-puppetHalfWidth)
	}
}

func TestPuppetStepsUpByJumpingWhenBlocked(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 10, -2, 2).floor(0, 2, 10, -2, 2)
	b := puppetBody{feet: mgl32.Vec3{0.5, 0, 0.5}, onGround: true}
	g := puppetGoal{active: true, target: mgl32.Vec2{2.5, 0.5}, stop: true, jump: true}
	jumps := 0
	for i := 0; i < 60; i++ {
		if _, j := b.step(b.steer(g, puppetWalkSpeed), puppetWalkSpeed, blocks.solid); j {
			jumps++
		}
	}
	if jumps != 1 {
		t.Fatalf("jumped %d times, want 1", jumps)
	}
	if !b.onGround || b.feet[1] != 1 || !near(b.feet[0], 2.5, 0.06) {
		t.Fatalf("ended at %v ground=%v, want on top at x≈2.5", b.feet, b.onGround)
	}
}

func TestPuppetWalksOffALedgeAndLands(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 1, -2, 2).floor(-2, 2, 10, -2, 2)
	b := puppetBody{feet: mgl32.Vec3{0.5, 0, 0.5}, onGround: true}
	g := puppetGoal{active: true, target: mgl32.Vec2{2.5, 0.5}, stop: true}
	for i := 0; i < 60; i++ {
		b.step(b.steer(g, puppetWalkSpeed), puppetWalkSpeed, blocks.solid)
	}
	if !b.onGround || b.feet[1] != -1 || !near(b.feet[0], 2.5, 0.06) {
		t.Fatalf("ended at %v ground=%v, want landed at y=-1, x≈2.5", b.feet, b.onGround)
	}
}

func TestPuppetSteerArrivesWithoutOvershoot(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 20, -2, 2)
	b := puppetBody{feet: mgl32.Vec3{0.5, 0, 0.5}, onGround: true}
	g := puppetGoal{active: true, target: mgl32.Vec2{6.5, 0.5}, stop: true}
	maxX := float32(0)
	for i := 0; i < 80; i++ {
		b.step(b.steer(g, puppetWalkSpeed), puppetWalkSpeed, blocks.solid)
		if b.feet[0] > maxX {
			maxX = b.feet[0]
		}
	}
	if maxX > 6.5+puppetArriveDist || !near(b.feet[0], 6.5, puppetArriveDist) || b.vel[0] != 0 {
		t.Fatalf("feet.x=%.3f max=%.3f vel=%v, want stopped at 6.5 without overshoot", b.feet[0], maxX, b.vel)
	}
}

func TestRouteGoalCentresBeforeTurningAndJumpsOnUpSteps(t *testing.T) {
	east := miner.Step{Feet: miner.Pos{X: 5, Y: 0, Z: 0}, Dir: miner.Pos{X: 1}}
	north := miner.Step{Feet: miner.Pos{X: 5, Y: 0, Z: -1}, Dir: miner.Pos{Z: -1}}
	g := routeGoal(mgl32.Vec3{4.5, 0, 0.5}, east, &north)
	if !g.stop || g.target != (mgl32.Vec2{5.5, 0.5}) {
		t.Fatalf("corner ahead: %+v, want stop at the cell centre", g)
	}
	straight := miner.Step{Feet: miner.Pos{X: 6, Y: 0, Z: 0}, Dir: miner.Pos{X: 1}}
	if g := routeGoal(mgl32.Vec3{4.5, 0, 0.5}, east, &straight); g.stop {
		t.Fatalf("straight corridor should cruise: %+v", g)
	}
	// Just entered the corner cell at its west edge: slide onto the north corridor's centre line first.
	g = routeGoal(mgl32.Vec3{5.05, 0, 0.5}, north, nil)
	if g.target != (mgl32.Vec2{5.5, 0.5}) || !g.stop {
		t.Fatalf("off centre line: %+v, want lateral move to x=5.5", g)
	}
	up := miner.Step{Feet: miner.Pos{X: 6, Y: 1, Z: 0}, Dir: miner.Pos{X: 1}, Kind: miner.Up}
	if g := routeGoal(mgl32.Vec3{5.5, 0, 0.5}, up, nil); !g.jump {
		t.Fatalf("up step must jump: %+v", g)
	}
}

func TestLocalMoveMatchesBedrockAxes(t *testing.T) {
	a := puppetGroundAccel(puppetWalkSpeed)
	for _, tc := range []struct {
		name  string
		accel mgl32.Vec2
		yaw   float32
		want  mgl32.Vec2
	}{
		{"forward at yaw 0 is +Z", mgl32.Vec2{0, a}, 0, mgl32.Vec2{0, 1}},
		{"+X at yaw 0 is left (A key)", mgl32.Vec2{a, 0}, 0, mgl32.Vec2{1, 0}},
		{"+X at yaw -90 is forward", mgl32.Vec2{a, 0}, -90, mgl32.Vec2{0, 1}},
		{"half accel backward", mgl32.Vec2{0, -a / 2}, 0, mgl32.Vec2{0, -0.5}},
		{"clamped to unit length", mgl32.Vec2{0, 5 * a}, 0, mgl32.Vec2{0, 1}},
	} {
		got := localMove(tc.accel, tc.yaw, true, puppetWalkSpeed)
		if !near(got[0], tc.want[0], 1e-4) || !near(got[1], tc.want[1], 1e-4) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPuppetApplyRewritesInputAndSyncsClientCamera(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 20, -2, 2)
	w := blocks.world()
	ctx := &fakeCtx{}
	pp := newPuppet()
	pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, 0)

	userFlags := protocol.NewInputFlags(packet.InputFlagCount)
	userFlags.Set(packet.InputFlagSneaking)            // user fiddling: must not reach the server
	userFlags.Set(packet.InputFlagUp)                  // user holding W
	userFlags.Set(packet.InputFlagPerformBlockActions) // miner's break: must be kept
	in := &packet.PlayerAuthInput{Position: mgl32.Vec3{9, 9, 9}, Yaw: 137, Pitch: 12, Tick: 50,
		MoveVector: mgl32.Vec2{0.7, -0.7}, InputData: userFlags}
	g := puppetGoal{active: true, target: mgl32.Vec2{5.5, 0.5}}
	out := pp.apply(ctx, w, in, g)

	if out.Position == in.Position || !near(out.Position[1], EyeHeight, 1e-5) || out.Position[0] <= 0.5 {
		t.Fatalf("position %v: want the puppet's, moved east from 0.5", out.Position)
	}
	if !near(out.Yaw, -90, 0.5) {
		t.Fatalf("server yaw %v, want ≈-90 (facing +X)", out.Yaw)
	}
	if out.InputData.Load(packet.InputFlagSneaking) || !out.InputData.Load(packet.InputFlagPerformBlockActions) ||
		!out.InputData.Load(packet.InputFlagUp) || !out.InputData.Load(packet.InputFlagVerticalCollision) {
		t.Fatalf("flags wrong: sneak=%v blockActions=%v up=%v vcoll=%v", out.InputData.Load(packet.InputFlagSneaking),
			out.InputData.Load(packet.InputFlagPerformBlockActions), out.InputData.Load(packet.InputFlagUp),
			out.InputData.Load(packet.InputFlagVerticalCollision))
	}
	if out.MoveVector[1] <= 0 {
		t.Fatalf("move vector %v, want forward", out.MoveVector)
	}
	if in.Position != (mgl32.Vec3{9, 9, 9}) {
		t.Fatalf("input packet mutated")
	}
	if w.Self.Pos != out.Position {
		t.Fatalf("world self pos %v, want puppet %v", w.Self.Pos, out.Position)
	}
	corr := sentTo[*packet.CorrectPlayerMovePrediction](ctx.toClient)
	if len(corr) != 1 || corr[0].Position != out.Position || corr[0].Rotation != (mgl32.Vec2{12, 137}) || corr[0].Tick != 50 {
		t.Fatalf("client sync = %+v, want puppet position with the client's own camera rotation", corr)
	}
}

func TestPuppetReplaysCommandsAfterServerCorrection(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 40, -2, 2)
	w := blocks.world()
	pp := newPuppet()
	pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, 0)
	g := puppetGoal{active: true, target: mgl32.Vec2{30.5, 0.5}}
	for tick := uint64(1); tick <= 10; tick++ {
		pp.apply(nil, w, &packet.PlayerAuthInput{Tick: tick}, g)
	}
	// Server says that at tick 5 we were 0.3 blocks behind; replaying ticks 6-10 keeps that offset.
	ref := puppetBody{feet: mgl32.Vec3{0.5, 0, 0.5}, onGround: true}
	var at5 puppetBody
	for i := 1; i <= 10; i++ {
		ref.step(pp.history[i-1].in, puppetWalkSpeed, blocks.solid)
		if i == 5 {
			at5 = ref
		}
	}
	corrected := at5.feet.Sub(mgl32.Vec3{0.3, 0, 0})
	drop := pp.onServer(w, &packet.CorrectPlayerMovePrediction{PredictionType: packet.PredictionTypePlayer,
		Position: corrected.Add(mgl32.Vec3{0, EyeHeight, 0}), Delta: at5.vel, OnGround: true, Tick: 5})
	if !drop {
		t.Fatalf("correction must be absorbed by the puppet")
	}
	if !near(pp.body.feet[0], ref.feet[0]-0.3, 0.02) {
		t.Fatalf("after replay feet.x=%.3f, want ≈%.3f", pp.body.feet[0], ref.feet[0]-0.3)
	}
	if pp.failed != "" {
		t.Fatalf("one correction must not fail the puppet: %s", pp.failed)
	}
	// Each new input drawing its own correction is a separate incident.
	for i := 0; i < puppetCorrLimit; i++ {
		tick := uint64(11 + i)
		pp.apply(nil, w, &packet.PlayerAuthInput{Tick: tick}, g)
		pp.onServer(w, &packet.CorrectPlayerMovePrediction{PredictionType: packet.PredictionTypePlayer,
			Position: corrected.Add(mgl32.Vec3{0, EyeHeight, 0}), OnGround: true, Tick: tick})
	}
	if pp.failed == "" {
		t.Fatalf("repeated corrections must mark the puppet failed")
	}
}

func correctAt(pp *puppet, w *World, feet mgl32.Vec3, tick uint64) {
	pp.onServer(w, &packet.CorrectPlayerMovePrediction{PredictionType: packet.PredictionTypePlayer,
		Position: feet.Add(mgl32.Vec3{0, EyeHeight, 0}), OnGround: true, Tick: tick})
}

// At 250 ms ping, one mismatch draws a correction for every input already in flight (5+). That is one
// incident; it must not trip the failure limit the way 5 separate mismatches would.
func TestPuppetCountsInFlightCorrectionsAsOneIncident(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 60, -2, 2)
	w := blocks.world()
	pp := newPuppet()
	pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, 0)
	g := puppetGoal{active: true, target: mgl32.Vec2{50.5, 0.5}}
	tick := uint64(0)
	send := func(n int) {
		for i := 0; i < n; i++ {
			tick++
			pp.apply(nil, w, &packet.PlayerAuthInput{Tick: tick}, g)
		}
	}
	send(10)
	for k := uint64(4); k <= 10; k++ { // corrections for ticks 4..10 arrive after all were sent
		correctAt(pp, w, mgl32.Vec3{2, 0, 0.5}, k)
	}
	if len(pp.corrs) != 1 || pp.failed != "" {
		t.Fatalf("7 in-flight corrections counted as %d incidents (failed=%q), want 1", len(pp.corrs), pp.failed)
	}
	send(5) // later inputs, then two more separate incidents with their in-flight tails
	correctAt(pp, w, mgl32.Vec3{3, 0, 0.5}, 12)
	correctAt(pp, w, mgl32.Vec3{3, 0, 0.5}, 13)
	send(5)
	correctAt(pp, w, mgl32.Vec3{4, 0, 0.5}, 17)
	if len(pp.corrs) != 3 || pp.failed != "" {
		t.Fatalf("got %d incidents (failed=%q), want 3", len(pp.corrs), pp.failed)
	}
	send(2)
	correctAt(pp, w, mgl32.Vec3{5, 0, 0.5}, tick)
	if pp.failed == "" {
		t.Fatalf("%d separate incidents in %d ticks must fail the puppet", puppetCorrLimit, puppetCorrWindow)
	}
}

// Knockback (SetActorMotion) lifts the player off the ground, is replayed when an older correction
// rewinds past it, and its follow-up corrections don't count as failures.
func TestPuppetTakesKnockbackAndReplaysIt(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 60, -5, 5)
	w := blocks.world()
	pp := newPuppet()
	pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, 0)
	g := puppetGoal{active: true, target: mgl32.Vec2{0.5, 0.5}} // standing still
	for tick := uint64(1); tick <= 5; tick++ {
		pp.apply(nil, w, &packet.PlayerAuthInput{Tick: tick}, g)
	}
	push := mgl32.Vec3{0, 0.36, -0.4} // a zombie hit from +Z
	pp.onServer(w, &packet.SetActorMotion{EntityRuntimeID: w.Self.RuntimeID, Velocity: push})
	pp.apply(nil, w, &packet.PlayerAuthInput{Tick: 6}, g)
	if pp.body.onGround || pp.body.feet[1] <= 0 || pp.body.feet[2] >= 0.5 {
		t.Fatalf("after knockback feet=%v onGround=%v, want airborne and pushed toward -Z", pp.body.feet, pp.body.onGround)
	}
	for tick := uint64(7); tick <= 9; tick++ {
		pp.apply(nil, w, &packet.PlayerAuthInput{Tick: tick}, g)
	}
	want := pp.body.feet
	// The server confirms tick 4 (before the hit): replaying 5..9 must include the knockback.
	correctAt(pp, w, mgl32.Vec3{0.5, 0, 0.5}, 4)
	if pp.body.feet.Sub(want).Len() > 0.01 {
		t.Fatalf("replay ignored the knockback: feet %v, want %v", pp.body.feet, want)
	}
	for tick := uint64(10); tick <= 12; tick++ {
		pp.apply(nil, w, &packet.PlayerAuthInput{Tick: tick}, g)
		correctAt(pp, w, pp.body.feet, tick) // the server settling the landing
	}
	if len(pp.corrs) != 0 {
		t.Fatalf("corrections right after knockback counted as %d failures", len(pp.corrs))
	}
}

func TestPuppetFailsWhenACorrectionIsOlderThanItsHistory(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 200, -2, 2)
	w := blocks.world()
	pp := newPuppet()
	pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, 0)
	g := puppetGoal{active: true, target: mgl32.Vec2{150.5, 0.5}}
	for tick := uint64(1); tick <= puppetHistory+20; tick++ {
		pp.apply(nil, w, &packet.PlayerAuthInput{Tick: tick}, g)
	}
	correctAt(pp, w, mgl32.Vec3{0.5, 0, 0.5}, 2)
	if pp.failed == "" {
		t.Fatalf("a correction %d ticks old replayed over a %d-tick history without failing", puppetHistory+18, puppetHistory)
	}
}

func TestPuppetIgnoresServerPacketsWhenReleased(t *testing.T) {
	w := blockSet{}.world()
	pp := newPuppet()
	if pp.onServer(w, &packet.CorrectPlayerMovePrediction{PredictionType: packet.PredictionTypePlayer}) {
		t.Fatalf("released puppet must forward corrections to the client")
	}
	ctx := &fakeCtx{}
	pp.engage(w, mgl32.Vec3{3.5, 1 + EyeHeight, 3.5}, 0)
	pp.release(ctx, w, 45, 10)
	moves := sentTo[*packet.MovePlayer](ctx.toClient)
	if len(moves) != 1 || moves[0].Yaw != 45 || moves[0].Pitch != 10 || moves[0].Position != (mgl32.Vec3{3.5, 1 + EyeHeight, 3.5}) {
		t.Fatalf("release sync = %+v, want one Reset at the puppet with the client's camera", moves)
	}
	if pp.engaged {
		t.Fatalf("still engaged after release")
	}
}

// Speed and Slowness change the server's minecraft:movement attribute; the puppet must walk at it, and
// replay each tick at the speed it was simulated with.
func TestPuppetWalksAtTheServerMovementAttribute(t *testing.T) {
	cruise := func(speed float32) float32 {
		blocks := blockSet{}.floor(-1, -5, 80, -2, 2)
		w := blocks.world()
		w.Self.MoveSpeed = speed
		pp := newPuppet()
		pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, 0)
		g := puppetGoal{active: true, target: mgl32.Vec2{70.5, 0.5}}
		var last, prev float32
		for i := 0; i < 40; i++ {
			prev = pp.body.feet[0]
			pp.apply(&fakeCtx{}, w, &packet.PlayerAuthInput{Tick: uint64(i + 1)}, g)
			last = pp.body.feet[0] - prev
		}
		return last
	}
	walk, slow := cruise(0.1), cruise(0.05)
	if !near(walk, 0.2159, 0.001) || !near(slow, walk/2, 0.003) {
		t.Fatalf("cruise %.4f at 0.1 and %.4f at 0.05, want 0.2159 and half", walk, slow)
	}

	blocks := blockSet{}.floor(-1, -5, 80, -2, 2)
	w := blocks.world()
	pp := newPuppet()
	pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, 0)
	g := puppetGoal{active: true, target: mgl32.Vec2{70.5, 0.5}}
	for i := 1; i <= 20; i++ {
		w.Self.MoveSpeed = 0.1
		if i > 10 {
			w.Self.MoveSpeed = 0.05
		}
		pp.apply(&fakeCtx{}, w, &packet.PlayerAuthInput{Tick: uint64(i)}, g)
	}
	want := pp.body
	// A correction to the exact state at tick 0 must replay to the same place.
	pp.correct(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, mgl32.Vec3{0, -puppetGravity * puppetDrag, 0}, true, 0)
	if d := pp.body.feet.Sub(want.feet).Len(); d > 1e-4 {
		t.Fatalf("replay ended %v from the simulated position (mixed speeds not replayed)", d)
	}
}

func TestPuppetCamFollowTurnsClientCameraSmoothlyToLookTarget(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 20, -2, 2)
	w := blocks.world()
	ctx := &fakeCtx{}
	pp := newPuppet()
	pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, 0)
	pp.camFollow = true

	// Block due east (+X, yaw -90) at eye height; the user's camera faces south (yaw 0).
	g := puppetGoal{look: protocol.Option(mgl32.Vec3{3.5, EyeHeight, 0.5})}
	clientYaw := float32(0)
	var turns []*packet.MovePlayer
	for tick := uint64(1); tick <= 10; tick++ {
		ctx.toClient = nil
		out := pp.apply(ctx, w, &packet.PlayerAuthInput{Position: pp.eye(), Yaw: clientYaw, Tick: tick}, g)
		if !near(out.Yaw, -90, 0.5) {
			t.Fatalf("tick %d: server yaw %v, want -90 (server snaps to the block)", tick, out.Yaw)
		}
		mp := sentTo[*packet.MovePlayer](ctx.toClient)
		if len(mp) == 1 {
			if d := yawAngleDiff(mp[0].Yaw, clientYaw); d > puppetCamTurnDeg+0.01 {
				t.Fatalf("tick %d: camera jumped %v°, max %v", tick, d, puppetCamTurnDeg)
			}
			if mp[0].Mode != packet.MoveModeReset || mp[0].Position != pp.eye() {
				t.Fatalf("turn packet %+v: want reset at the puppet's eye", mp[0])
			}
			clientYaw = mp[0].Yaw // the client adopts the turn
			turns = append(turns, mp[0])
		}
	}
	if len(turns) != 6 || !near(clientYaw, -90, 0.5) {
		t.Fatalf("camera turns=%d final yaw %v, want 6 steps of 15° ending at -90", len(turns), clientYaw)
	}
	// Once aimed, no more turn packets.
	ctx.toClient = nil
	pp.apply(ctx, w, &packet.PlayerAuthInput{Position: pp.eye(), Yaw: clientYaw, Tick: 11}, g)
	if n := len(sentTo[*packet.MovePlayer](ctx.toClient)); n != 0 {
		t.Fatalf("aimed camera still sent %d turn packets", n)
	}
}

func TestPuppetCamFollowOffLeavesClientCameraAlone(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 20, -2, 2)
	w := blocks.world()
	ctx := &fakeCtx{}
	pp := newPuppet()
	pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, 0)

	g := puppetGoal{look: protocol.Option(mgl32.Vec3{3.5, EyeHeight, 0.5})}
	for tick := uint64(1); tick <= 5; tick++ {
		pp.apply(ctx, w, &packet.PlayerAuthInput{Position: pp.eye(), Yaw: 0, Tick: tick}, g)
	}
	if n := len(sentTo[*packet.MovePlayer](ctx.toClient)); n != 0 {
		t.Fatalf("camFollow off sent %d camera turns", n)
	}
}

func TestSignedYawDiffWrapsShortestWay(t *testing.T) {
	for _, tc := range []struct{ a, b, want float32 }{
		{-90, 0, -90}, {170, -170, -20}, {-170, 170, 20}, {0, 0, 0}, {540, 0, 180},
	} {
		if got := signedYawDiff(tc.a, tc.b); !near(got, tc.want, 1e-3) && !(near(tc.want, 180, 1e-3) && near(got, -180, 1e-3)) {
			t.Fatalf("signedYawDiff(%v,%v)=%v want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestPuppetSprintSpeedAndFlags(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 80, -2, 2)
	w := blocks.world()
	pp := newPuppet()
	pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, 0)

	g := puppetGoal{active: true, target: mgl32.Vec2{70.5, 0.5}, sprint: true}
	var lastDisp float32
	for tick := uint64(1); tick <= 40; tick++ {
		prevX := pp.body.feet[0]
		out := pp.apply(nil, w, &packet.PlayerAuthInput{Tick: tick}, g)
		lastDisp = pp.body.feet[0] - prevX

		switch tick {
		case 1:
			if !out.InputData.Load(packet.InputFlagStartSprinting) ||
				!out.InputData.Load(packet.InputFlagSprinting) ||
				!out.InputData.Load(packet.InputFlagSprintDown) ||
				out.InputData.Load(packet.InputFlagStopSprinting) {
				t.Fatalf("tick 1 sprint flags wrong: start=%v sprinting=%v down=%v stop=%v",
					out.InputData.Load(packet.InputFlagStartSprinting),
					out.InputData.Load(packet.InputFlagSprinting),
					out.InputData.Load(packet.InputFlagSprintDown),
					out.InputData.Load(packet.InputFlagStopSprinting))
			}
		default:
			if out.InputData.Load(packet.InputFlagStartSprinting) ||
				!out.InputData.Load(packet.InputFlagSprinting) ||
				!out.InputData.Load(packet.InputFlagSprintDown) ||
				out.InputData.Load(packet.InputFlagStopSprinting) {
				t.Fatalf("tick %d sprint flags wrong: start=%v sprinting=%v down=%v stop=%v", tick,
					out.InputData.Load(packet.InputFlagStartSprinting),
					out.InputData.Load(packet.InputFlagSprinting),
					out.InputData.Load(packet.InputFlagSprintDown),
					out.InputData.Load(packet.InputFlagStopSprinting))
			}
		}
		if !near(out.MoveVector[1], 1, 0.05) {
			t.Fatalf("tick %d move vector = %v, want forward ≈1", tick, out.MoveVector)
		}
	}
	// Measured on BDS 1.26.70: 0.2806 blocks per tick (5.61 blocks/s).
	if !near(lastDisp, 0.2806, 0.0005) {
		t.Fatalf("sprint cruise displacement %.4f/tick, want 0.2806", lastDisp)
	}

	// Stopping clears sprint and emits StopSprinting once.
	stopOut := pp.apply(nil, w, &packet.PlayerAuthInput{Tick: 41}, puppetGoal{active: false})
	if !stopOut.InputData.Load(packet.InputFlagStopSprinting) ||
		stopOut.InputData.Load(packet.InputFlagSprinting) ||
		stopOut.InputData.Load(packet.InputFlagSprintDown) ||
		pp.sprinting {
		t.Fatalf("stop tick flags wrong: stop=%v sprinting=%v down=%v state=%v",
			stopOut.InputData.Load(packet.InputFlagStopSprinting),
			stopOut.InputData.Load(packet.InputFlagSprinting),
			stopOut.InputData.Load(packet.InputFlagSprintDown),
			pp.sprinting)
	}
	idleOut := pp.apply(nil, w, &packet.PlayerAuthInput{Tick: 42}, puppetGoal{active: false})
	if idleOut.InputData.Load(packet.InputFlagStopSprinting) || idleOut.InputData.Load(packet.InputFlagSprinting) {
		t.Fatalf("idle tick should not emit sprint flags: stop=%v sprinting=%v",
			idleOut.InputData.Load(packet.InputFlagStopSprinting),
			idleOut.InputData.Load(packet.InputFlagSprinting))
	}
}

func TestPuppetSprintJumpAndCeilingBonk(t *testing.T) {
	// Verify exact +0.2 horizontal impulse on a sprint-jump tick.
	flat := blockSet{}.floor(-1, -5, 100, -2, 2)
	bJump := puppetBody{feet: mgl32.Vec3{0.5, 0, 0.5}, onGround: true}
	_, jumped := bJump.step(puppetInput{accel: mgl32.Vec2{0, 0}, jump: true, sprint: true, sprintYaw: -90}, puppetWalkSpeed, flat.solid)
	if !jumped {
		t.Fatalf("expected jump from ground")
	}
	// The jump tick still has the ground's friction.
	wantX := float32(0.5) + float32(puppetSprintJumpBoost)*float32(puppetGroundFric)
	if !near(bJump.feet[0], 0.5+puppetSprintJumpBoost, 1e-4) || !near(bJump.vel[0], wantX-0.5, 1e-4) {
		t.Fatalf("sprint-jump impulse mismatch: feet.x=%.4f (want %.4f) vel.x=%.4f (want %.4f)",
			bJump.feet[0], 0.5+puppetSprintJumpBoost, bJump.vel[0], wantX-0.5)
	}

	// Compare sprint-jump vs ground sprint distance over 40 ticks under a 3-tall ceiling (y=3 solid).
	ceiling := blockSet{}.floor(-1, -5, 100, -2, 2).floor(3, -5, 100, -2, 2)
	w := ceiling.world()

	groundPP := newPuppet()
	groundPP.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, -90)
	jumpPP := newPuppet()
	jumpPP.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, -90)

	groundGoal := puppetGoal{active: true, target: mgl32.Vec2{90.5, 0.5}, sprint: true}
	jumpGoal := puppetGoal{active: true, target: mgl32.Vec2{90.5, 0.5}, sprint: true, sprintJump: true}

	maxY := float32(0)
	bonked := false
	landedAfterBonk := false
	jumpCount := 0
	for tick := uint64(1); tick <= 40; tick++ {
		groundPP.apply(nil, w, &packet.PlayerAuthInput{Tick: tick}, groundGoal)
		out := jumpPP.apply(nil, w, &packet.PlayerAuthInput{Tick: tick}, jumpGoal)
		if out.InputData.Load(packet.InputFlagStartJumping) {
			jumpCount++
		}
		if jumpPP.body.feet[1] > maxY {
			maxY = jumpPP.body.feet[1]
		}
		if near(jumpPP.body.feet[1], 3-puppetHeight, 1e-4) && near(jumpPP.body.vel[1], -puppetGravity*puppetDrag, 1e-4) {
			bonked = true
		}
		if bonked && jumpPP.body.onGround {
			landedAfterBonk = true
		}
		if jumpPP.body.feet[1]+puppetHeight > 3+1e-4 {
			t.Fatalf("tick %d clipped into y=3 ceiling: feet.y=%.4f", tick, jumpPP.body.feet[1])
		}
	}
	if jumpPP.body.feet[0] <= groundPP.body.feet[0] {
		t.Fatalf("sprint-jump x=%.3f did not outpace ground sprint x=%.3f", jumpPP.body.feet[0], groundPP.body.feet[0])
	}
	if !bonked || !landedAfterBonk || jumpCount < 2 || maxY > 3-puppetHeight+1e-4 {
		t.Fatalf("3-tall ceiling bonk failed: bonked=%v landed=%v jumps=%d maxY=%.4f", bonked, landedAfterBonk, jumpCount, maxY)
	}
}

func TestPuppetSprintHungerGate(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 60, -2, 2)
	w := blocks.world()
	w.Self.Hunger = 6 // at or below 6 blocks sprinting
	pp := newPuppet()
	pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, -90)

	g := puppetGoal{active: true, target: mgl32.Vec2{50.5, 0.5}, sprint: true, sprintJump: true}
	var lastDisp float32
	for tick := uint64(1); tick <= 40; tick++ {
		prevX := pp.body.feet[0]
		out := pp.apply(nil, w, &packet.PlayerAuthInput{Tick: tick}, g)
		lastDisp = pp.body.feet[0] - prevX
		if out.InputData.Load(packet.InputFlagStartSprinting) ||
			out.InputData.Load(packet.InputFlagSprinting) ||
			out.InputData.Load(packet.InputFlagSprintDown) ||
			out.InputData.Load(packet.InputFlagStartJumping) {
			t.Fatalf("tick %d emitted sprint/sprintJump flags at hunger 6", tick)
		}
	}
	if !near(lastDisp, 0.2159, 0.0005) {
		t.Fatalf("hunger=6 cruise %.4f/tick, want walk speed 0.2159", lastDisp)
	}

	// Rising above 6 enables sprinting; dropping back to 6 emits StopSprinting.
	w.Self.Hunger = 7
	startOut := pp.apply(nil, w, &packet.PlayerAuthInput{Tick: 41}, g)
	if !startOut.InputData.Load(packet.InputFlagStartSprinting) || !startOut.InputData.Load(packet.InputFlagSprinting) {
		t.Fatalf("hunger=7 should start sprinting")
	}
	w.Self.Hunger = 6
	stopOut := pp.apply(nil, w, &packet.PlayerAuthInput{Tick: 42}, g)
	if !stopOut.InputData.Load(packet.InputFlagStopSprinting) || stopOut.InputData.Load(packet.InputFlagSprinting) {
		t.Fatalf("hunger drop to 6 should emit StopSprinting")
	}
}

func TestPuppetSprintLookGate(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 60, -5, 5)
	w := blocks.world()
	pp := newPuppet()
	pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, -90)

	// Looking 90 degrees away (+Z, yaw 0 while moving +X, yaw -90) must suppress sprint.
	sideLook := puppetGoal{
		active:     true,
		target:     mgl32.Vec2{50.5, 0.5},
		sprint:     true,
		sprintJump: true,
		look:       protocol.Option(mgl32.Vec3{0.5, EyeHeight, 10.5}),
	}
	out := pp.apply(nil, w, &packet.PlayerAuthInput{Tick: 1}, sideLook)
	if out.InputData.Load(packet.InputFlagStartSprinting) || out.InputData.Load(packet.InputFlagSprinting) || out.InputData.Load(packet.InputFlagStartJumping) {
		t.Fatalf("looking 90° off movement must suppress sprint and sprint-jump")
	}

	// Looking within 45 degrees (~26.6° off) allows sprinting.
	nearLook := sideLook
	nearLook.look = protocol.Option(mgl32.Vec3{20.5, EyeHeight, 10.5})
	out = pp.apply(nil, w, &packet.PlayerAuthInput{Tick: 2}, nearLook)
	if !out.InputData.Load(packet.InputFlagStartSprinting) || !out.InputData.Load(packet.InputFlagSprinting) {
		t.Fatalf("looking within 45° must allow sprint")
	}
}

func TestPuppetSprintDiagonal45(t *testing.T) {
	blocks := blockSet{}.floor(-1, -2, 40, -2, 40)
	w := blocks.world()
	pp := newPuppet()
	pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, -45)

	g := puppetGoal{active: true, target: mgl32.Vec2{30.5, 30.5}, sprint: true, sprintJump: true}
	jumps := 0
	for tick := uint64(1); tick <= 45; tick++ {
		out := pp.apply(nil, w, &packet.PlayerAuthInput{Tick: tick}, g)
		if yawAngleDiff(out.Yaw, -45) > 1.0 {
			t.Fatalf("tick %d yaw=%.2f deviated from -45° diagonal", tick, out.Yaw)
		}
		if out.MoveVector[1] <= 0.1 {
			t.Fatalf("tick %d moveVector=%v, want forward > 0.1 without braking oscillation", tick, out.MoveVector)
		}
		if !out.InputData.Load(packet.InputFlagUp) || out.InputData.Load(packet.InputFlagDown) {
			t.Fatalf("tick %d Up=%v Down=%v, want forward only", tick,
				out.InputData.Load(packet.InputFlagUp), out.InputData.Load(packet.InputFlagDown))
		}
		if out.InputData.Load(packet.InputFlagStartJumping) {
			jumps++
		}
	}
	if jumps < 3 {
		t.Fatalf("expected multiple diagonal sprint-jumps, got %d", jumps)
	}
	if !near(pp.body.feet[0], pp.body.feet[2], 0.05) || pp.body.feet[0] < 10 {
		t.Fatalf("diagonal drift or low speed: feet=%v", pp.body.feet)
	}
}

func TestPuppetSprintCorrectionReplay(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 60, -5, 60)
	w := blocks.world()
	pp := newPuppet()
	pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, -45)

	g := puppetGoal{active: true, target: mgl32.Vec2{40.5, 40.5}, sprint: true, sprintJump: true}
	var at5 puppetBody
	for tick := uint64(1); tick <= 15; tick++ {
		pp.apply(nil, w, &packet.PlayerAuthInput{Tick: tick}, g)
		if tick == 5 {
			at5 = pp.body
		}
	}
	want := pp.body

	// Rewind to tick 5 exact state and replay ticks 6..15 (including airborne and jump commands).
	pp.correct(w, at5.feet.Add(mgl32.Vec3{0, EyeHeight, 0}), at5.vel, at5.onGround, 5)
	if d := pp.body.feet.Sub(want.feet).Len(); d > 1e-5 {
		t.Fatalf("sprint replay feet=%v, want %v (diff %.6f)", pp.body.feet, want.feet, d)
	}
	if d := pp.body.vel.Sub(want.vel).Len(); d > 1e-5 {
		t.Fatalf("sprint replay vel=%v, want %v (diff %.6f)", pp.body.vel, want.vel, d)
	}

	// Rewind with a 0.25-block server offset at tick 5: replayed sprint-jump commands keep that offset.
	shifted := at5.feet.Sub(mgl32.Vec3{0.25, 0, 0})
	pp.correct(w, shifted.Add(mgl32.Vec3{0, EyeHeight, 0}), at5.vel, at5.onGround, 5)
	if !near(pp.body.feet[0], want.feet[0]-0.25, 0.01) || !near(pp.body.feet[2], want.feet[2], 0.01) {
		t.Fatalf("offset replay feet=%v, want ≈(%v, %v, %v)", pp.body.feet, want.feet[0]-0.25, want.feet[1], want.feet[2])
	}
}

func TestPuppetFreeLookSkipsSyncWhileClientTurnsWithinThreshold(t *testing.T) {
	blocks := blockSet{}.floor(-1, -5, 20, -2, 2)
	w := blocks.world()
	ctx := &fakeCtx{}
	pp := newPuppet()
	pp.engage(w, mgl32.Vec3{0.5, EyeHeight, 0.5}, 0)

	// Walk slightly away (drift ~0.2 < 0.85) while the user actively drags yaw each tick.
	g := puppetGoal{active: true, target: mgl32.Vec2{5.5, 0.5}}
	pp.apply(ctx, w, &packet.PlayerAuthInput{Position: mgl32.Vec3{0.5, EyeHeight, 0.5}, Yaw: 0, Tick: 1}, g)
	ctx.toClient = nil
	pp.apply(ctx, w, &packet.PlayerAuthInput{Position: mgl32.Vec3{0.5, EyeHeight, 0.5}, Yaw: 12, Tick: 2}, g)
	if n := len(sentTo[*packet.CorrectPlayerMovePrediction](ctx.toClient)); n != 0 {
		t.Fatalf("expected syncClient skipped during active camera turn (err=%.2f), got %d packets", pp.lastErr, n)
	}
	// Once the user stops turning (same yaw), position sync resumes immediately.
	pp.apply(ctx, w, &packet.PlayerAuthInput{Position: mgl32.Vec3{0.5, EyeHeight, 0.5}, Yaw: 12, Tick: 3}, g)
	if n := len(sentTo[*packet.CorrectPlayerMovePrediction](ctx.toClient)); n == 0 {
		t.Fatalf("expected syncClient to resume once camera stops turning (err=%.2f)", pp.lastErr)
	}
}

// The x positions the real server gave a player who runs (or walks) along x and jumps on tick 21
// (BDS 1.26.70, 2026-12-23), every 6 ticks from tick 19.
func TestPuppetJumpsLikeTheRealServer(t *testing.T) {
	for _, tc := range []struct {
		sprint bool
		vel    float32
		speed  float32
		x      []float32
	}{
		{true, 0.1532, puppetWalkSpeed, []float32{710.494, 712.405, 714.119, 716.029, 717.724, 719.408, 721.092}},
		{false, 0.1179, puppetWalkSpeed, []float32{709.244, 710.266, 711.308, 712.683, 713.983, 715.279, 716.574}},
	} {
		runway := func(_, y, _ int32) quarterTops {
			if y == 150 {
				return allQuarters(1)
			}
			return quarterTops{}
		}
		b := puppetBody{feet: mgl32.Vec3{tc.x[0], 151, 0.5}, vel: mgl32.Vec3{tc.vel, -puppetGravity * puppetDrag, 0}, onGround: true}
		for tick := 20; tick <= 55; tick++ {
			b.step(puppetInput{accel: mgl32.Vec2{1, 0}, sprint: tc.sprint, sprintYaw: -90, jump: tick == 21}, tc.speed, runway)
			if (tick-19)%6 == 0 && !near(b.feet[0], tc.x[(tick-19)/6], 0.004) {
				t.Errorf("sprint %v: tick %d at x %.3f, the server had %.3f", tc.sprint, tick, b.feet[0], tc.x[(tick-19)/6])
			}
		}
	}
}
