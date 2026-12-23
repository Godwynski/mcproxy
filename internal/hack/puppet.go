package hack

import (
	"fmt"
	"log/slog"
	"math"
	"strings"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Packet movement ("puppet"): while a bot walks, the proxy owns the player's server-side position.
// Every outgoing PlayerAuthInput is rewritten with a position computed by a small Bedrock walk
// simulation plus the matching inputs (yaw, move vector, jump/collision flags), so the server's own
// simulation agrees with it. The client is only a viewer: it is pulled to the puppet position each
// tick while its camera stays wherever the user points it. Touching the mouse, keys or screen can no
// longer steer the bot. Designed with Codex and Gemini Neon (docs/rd/packet-movement.md).

const (
	puppetHalfWidth       = 0.3
	puppetHeight          = 1.8
	puppetGravity         = 0.08
	puppetDrag            = 0.98
	puppetJumpVel         = 0.42
	puppetSlip            = 0.6
	puppetGroundFric      = puppetSlip * 0.91 // 0.546
	puppetAirFric         = 0.91
	puppetInputScale      = 0.98 // the server takes 98% of the move vector (BDS 1.26.70)
	puppetAirAccel        = 0.02 * puppetInputScale
	puppetSprintAirAccel  = 0.026 * puppetInputScale
	puppetSprintJumpBoost = 0.2
	puppetWalkSpeed       = 0.1 // minecraft:movement attribute
	puppetSprintMult      = 1.3
	puppetMinVel          = 0.003
	puppetAutoStep        = 0.5625 // edges this low are walked up without a jump
	puppetArriveDist      = 0.04   // centred on a cell when this close
	puppetHistory         = 96     // ticks of commands kept to replay after a server correction
	puppetCorrWindow      = 80     // ticks
	puppetCorrLimit       = 4      // distinct correction incidents inside the window before giving up
	puppetKnockGrace      = 15     // ticks after knockback whose corrections don't count as failures
	puppetSyncEpsilon     = 0.02   // don't re-sync the client when it is already this close
	puppetCamTurnDeg      = 15     // max camera turn per tick when camFollow is on (smooth, not a snap)
	puppetCamEpsilon      = 1      // degrees: camera this close to the client's view needs no update
)

// puppetGroundAccel is Bedrock's ground acceleration: speed * 0.16277136 / friction³ (= speed on stone),
// for a full move vector.
func puppetGroundAccel(speed float32) float32 {
	f := float32(puppetGroundFric)
	return speed * 0.16277136 / (f * f * f) * puppetInputScale
}

// puppetBody is the simulated player: feet position, velocity (blocks/tick), ground contact.
type puppetBody struct {
	feet     mgl32.Vec3
	vel      mgl32.Vec3
	onGround bool
	blocked  bool // hit a wall horizontally last tick
}

// puppetInput is one tick of movement input in world space.
type puppetInput struct {
	accel     mgl32.Vec2 // requested horizontal acceleration (x, z), clamped to the available accel
	jump      bool
	swimUp    bool
	sprint    bool
	sprintYaw float32
}

// topFunc gives the height of a cell's collision box in each quarter of the cell: 0 for none, 1 for a full
// cube. Stairs have two heights.
type topFunc func(x, y, z int32) quarterTops

// step advances the body one tick (vanilla order: jump, accelerate, collide-move, gravity/friction)
// and reports horizontal collision and whether it jumped.
func (b *puppetBody) step(in puppetInput, speed float32, top topFunc) (horizColl, jumped bool) {
	grounded := b.onGround // the ground under the start of the tick brakes, also when jumping off it
	if in.swimUp {
		b.vel[1] += 0.04
		if b.vel[1] > 0.14 {
			b.vel[1] = 0.14
		}
	} else if in.jump && b.onGround {
		b.vel[1] = puppetJumpVel
		jumped = true
		if in.sprint {
			rad := float64(in.sprintYaw) * math.Pi / 180
			b.vel[0] += float32(-math.Sin(rad) * puppetSprintJumpBoost)
			b.vel[2] += float32(math.Cos(rad) * puppetSprintJumpBoost)
		}
	}
	effSpeed := speed
	if in.sprint {
		effSpeed = speed * puppetSprintMult
	}
	maxA := float32(puppetAirAccel)
	if in.sprint {
		maxA = puppetSprintAirAccel
	}
	if b.onGround {
		maxA = puppetGroundAccel(effSpeed)
	}
	a := in.accel
	if l := a.Len(); l > maxA {
		a = a.Mul(maxA / l)
	}
	b.vel[0] += a[0]
	b.vel[2] += a[1]

	want := b.vel
	got := moveAABB(b.feet, want, top)
	if (got[0] != want[0] || got[2] != want[2]) && (b.onGround || got[1] > want[1]) {
		if up := stepAABB(b.feet, want, top); up[0]*up[0]+up[2]*up[2] > got[0]*got[0]+got[2]*got[2] {
			got = up
		}
	}
	b.feet = b.feet.Add(got)
	yColl := got[1] != want[1]
	b.onGround = yColl && want[1] < 0
	if yColl {
		b.vel[1] = 0
	}
	if got[0] != want[0] {
		b.vel[0], horizColl = 0, true
	}
	if got[2] != want[2] {
		b.vel[2], horizColl = 0, true
	}

	fric := float32(puppetAirFric)
	if in.swimUp {
		fric = 0.8
	} else if grounded {
		fric = puppetGroundFric
	}
	b.vel[0] *= fric
	b.vel[2] *= fric
	if in.swimUp {
		b.vel[1] = (b.vel[1] - 0.02) * 0.8
	} else {
		b.vel[1] = (b.vel[1] - puppetGravity) * puppetDrag
	}
	for i := 0; i < 3; i += 2 {
		if b.vel[i] > -puppetMinVel && b.vel[i] < puppetMinVel {
			b.vel[i] = 0
		}
	}
	b.blocked = horizColl
	return horizColl, jumped
}

// knock applies server-set motion; an upward push leaves the ground (no ground friction that tick).
func (b *puppetBody) knock(v mgl32.Vec3) {
	b.vel = v
	if v[1] > 0 {
		b.onGround = false
	}
}

// stepAABB is moveAABB for a player walking up a low edge (slab, bed) without jumping.
func stepAABB(feet, d mgl32.Vec3, top topFunc) mgl32.Vec3 {
	out := moveAABB(feet, mgl32.Vec3{0, puppetAutoStep, 0}, top)
	out = out.Add(moveAABB(feet.Add(out), mgl32.Vec3{d[0], 0, d[2]}, top))
	return out.Add(moveAABB(feet.Add(out), mgl32.Vec3{0, min(d[1], 0) - out[1], 0}, top))
}

// moveAABB moves the player box at feet by d against the blocks, resolving Y, then X, then Z.
func moveAABB(feet, d mgl32.Vec3, top topFunc) mgl32.Vec3 {
	minB := mgl32.Vec3{feet[0] - puppetHalfWidth, feet[1], feet[2] - puppetHalfWidth}
	maxB := mgl32.Vec3{feet[0] + puppetHalfWidth, feet[1] + puppetHeight, feet[2] + puppetHalfWidth}
	var out mgl32.Vec3
	for _, axis := range [3]int{1, 0, 2} {
		v := clipAxis(minB, maxB, axis, d[axis], top)
		out[axis] = v
		minB[axis] += v
		maxB[axis] += v
	}
	return out
}

const aabbEps = 1e-4

// clipScale makes the layers that clipAxis looks at: half a block sideways, a block up and down.
var clipScale = [3]float32{2, 1, 2}

// clipAxis returns how far the box can move along axis (signed) before touching a block.
func clipAxis(minB, maxB mgl32.Vec3, axis int, d float32, top topFunc) float32 {
	if d == 0 {
		return 0
	}
	lo := [3]int32{}
	hi := [3]int32{}
	layer := func(v float32, axis int) int32 { return int32(math.Floor(float64(v * clipScale[axis]))) }
	for i := 0; i < 3; i++ {
		lo[i] = layer(minB[i]+aabbEps, i)
		hi[i] = layer(maxB[i]-aabbEps, i)
	}
	if d > 0 {
		start := layer(maxB[axis]-aabbEps, axis) + 1
		end := layer(maxB[axis]+d-aabbEps, axis)
		for c := start; c <= end; c++ {
			if layerTop(lo, hi, axis, c, minB[1], top) > 0 {
				return float32(c)/clipScale[axis] - maxB[axis]
			}
		}
		return d
	}
	start := layer(minB[axis]+aabbEps, axis)
	end := layer(minB[axis]+d+aabbEps, axis)
	if axis == 1 {
		for c := start; c >= end; c-- { // from the feet's own cell: a bed or slab may be in it
			if t := layerTop(lo, hi, 1, c, minB[1], top); t > 0 && float32(c)+t > minB[1]+d+aabbEps {
				return float32(c) + t - minB[1]
			}
		}
		return d
	}
	for c := start - 1; c >= end; c-- {
		if layerTop(lo, hi, axis, c, minB[1], top) > 0 {
			return float32(c+1)/clipScale[axis] - minB[axis]
		}
	}
	return d
}

// layerTop returns the tallest box in layer c along axis that can stop a player whose feet are at
// feetY: moving down, those not above the feet; moving sideways, those that reach over them.
func layerTop(lo, hi [3]int32, axis int, c int32, feetY float32, top topFunc) (tallest float32) {
	l, h := lo, hi
	l[axis], h[axis] = c, c
	floor := axis == 1 && float32(c) <= feetY+aabbEps
	for x := l[0]; x <= h[0]; x++ {
		for y := l[1]; y <= h[1]; y++ {
			for z := l[2]; z <= h[2]; z++ {
				if t := top(x>>1, y, z>>1)[x&1|(z&1)<<1]; t > tallest && (float32(y)+t > feetY+aabbEps) != floor {
					tallest = t
				}
			}
		}
	}
	return tallest
}

// worldTops reads block heights from the world: plants, water and lava have none, unknown cells are full.
func worldTops(w *World) topFunc {
	return func(x, y, z int32) quarterTops {
		name, states, ok := w.BlockState(x, y, z)
		if !ok {
			return allQuarters(1)
		}
		switch miner.Classify(name) {
		case miner.Air, miner.Passable, miner.Water, miner.Lava:
			if !strings.HasSuffix(name, "carpet") {
				return quarterTops{}
			}
		}
		if strings.HasSuffix(name, "_stairs") {
			return stairTops(states)
		}
		return allQuarters(shapeOf(name, states).top)
	}
}

// puppetGoal is what the controller drives toward this tick.
type puppetGoal struct {
	active     bool
	target     mgl32.Vec2 // world x, z to reach
	stop       bool       // arrive and stop at target (else keep cruising through it)
	jump       bool       // jump when blocked / at the ledge (Up steps)
	jumpNow    bool       // jump immediately when grounded (e.g. pillaring / towering up)
	swimUp     bool       // swim upward in water
	sprint     bool       // sprint toward target
	sprintJump bool       // sprint-jump continuously when grounded
	look       protocol.Optional[mgl32.Vec3]
}

// steer turns a goal into world acceleration: aim for a velocity toward the target that can still
// brake in time, and request exactly the change needed (clamped by the body to what physics allows).
func (b *puppetBody) steer(g puppetGoal, speed float32) puppetInput {
	if !g.active {
		return puppetInput{accel: mgl32.Vec2{-b.vel[0], -b.vel[2]}, jump: g.jumpNow, swimUp: g.swimUp}
	}
	pos := mgl32.Vec2{b.feet[0], b.feet[2]}
	to := g.target.Sub(pos)
	dist := to.Len()
	sprint := g.sprint && g.active && (!g.stop || dist > 1.5) && !b.blocked
	effSpeed := speed
	if sprint {
		effSpeed = speed * puppetSprintMult
	}
	// desired is this tick's displacement (vel+accel); vanilla cruise is accel/(1-friction), ≈0.22 at walk speed.
	vmax := puppetGroundAccel(effSpeed) / (1 - puppetGroundFric)
	desired := float32(0)
	if dist > puppetArriveDist || !g.stop {
		desired = vmax
		if sprint && !g.stop && dist > 1e-6 && (!b.onGround || g.sprintJump) {
			// Keep forward momentum through sprint-jump air/re-jump ticks instead of braking down to ground cruise.
			fwd := (b.vel[0]*to[0] + b.vel[2]*to[1]) / dist
			airAccel := float32(puppetSprintAirAccel)
			if b.onGround {
				airAccel = puppetGroundAccel(effSpeed)
			}
			if air := fwd + airAccel; air > desired {
				desired = air
			}
		}
		if g.stop {
			// Braking with no input loses (1-f) of the speed per tick, covering v*f/(1-f).
			if lim := dist * (1 - puppetGroundFric) / puppetGroundFric; lim < desired {
				desired = lim
			}
		}
	}
	var dv mgl32.Vec2
	if dist > 1e-6 {
		dv = to.Mul(desired / dist)
	}
	// Displacement this tick is vel+accel; ask for the difference.
	need := dv.Sub(mgl32.Vec2{b.vel[0], b.vel[2]})
	if dist <= puppetArriveDist && g.stop {
		need = mgl32.Vec2{-b.vel[0], -b.vel[2]}
	}
	sprintYaw := float32(0)
	if dist > 1e-6 {
		sprintYaw = float32(math.Atan2(float64(-to[0]), float64(to[1])) * 180 / math.Pi)
	}
	jump := g.jumpNow || (g.jump && b.blocked) || (g.sprintJump && sprint && b.onGround && !g.stop)
	// Step-ups: walk into the block, then jump (vanilla; the server simulates the same collision).
	return puppetInput{accel: need, jump: jump, swimUp: g.swimUp, sprint: sprint, sprintYaw: sprintYaw}
}

// puppetCmd is one simulated tick, kept so the puppet can replay after a server correction.
type puppetCmd struct {
	tick   uint64
	in     puppetInput
	speed  float32
	setVel bool // server knockback (SetActorMotion) applied before this tick
	vel    mgl32.Vec3
	glide  glideCmd   // elytra flight, instead of in
	before puppetBody // where the tick started from
}

// puppet owns the server-side position while engaged.
type puppet struct {
	engaged   bool
	body      puppetBody
	speed     float32
	sync      string // "correct" (CorrectPlayerMovePrediction), "reset" (MovePlayer) or "none"
	history   []puppetCmd
	corrs     []uint64 // ticks of recent counted correction incidents
	corrTotal int      // every correction received, for diagnostics
	// With latency, one mismatch draws a correction for every input already in flight. Only a
	// correction for an input sent after the last counted one has been applied is a new incident.
	lastSent   uint64 // tick of the last input sent
	corrFence  uint64 // lastSent when the last incident was counted
	impulse    mgl32.Vec3
	hasImpulse bool
	graceUntil uint64
	failed     string // set when the server keeps correcting us: callers fall back
	yaw        float32
	lastErr    float32 // last distance between client and puppet, for status
	walked     float32 // total horizontal distance simulated
	status     string
	sprinting  bool
	flags      protocol.InputFlags // input flags last sent to the server
	// Elytra flight (glide.go): flying while a pilot owns the puppet, gliding while the elytra is open.
	flying    bool
	gliding   bool
	confirmed bool   // the server has said that the elytra is open
	openedAt  uint64 // tick of the input that opened it
	rockets   []flightRocket
	// camFollow turns the user's camera toward where the puppet looks (the block being mined).
	camFollow       bool
	camSet          bool
	camYaw          float32
	camPitch        float32
	hasClientView   bool
	lastClientYaw   float32
	lastClientPitch float32
}

func newPuppet() *puppet { return &puppet{speed: puppetWalkSpeed, sync: "correct"} }

// restingBody is a body at eye position with no motion; a grounded one carries vanilla's resting fall
// velocity so the next tick registers ground contact.
func restingBody(eye mgl32.Vec3, onGround bool) puppetBody {
	b := puppetBody{feet: eye.Sub(mgl32.Vec3{0, EyeHeight, 0}), onGround: onGround}
	if onGround {
		b.vel[1] = -puppetGravity * puppetDrag
	}
	return b
}

func (pp *puppet) eye() mgl32.Vec3 { return pp.body.feet.Add(mgl32.Vec3{0, EyeHeight, 0}) }

// engage takes ownership starting at the client's current position. Ground contact comes from the
// blocks under it, not from the client's flags (the user may be mid-jump).
func (pp *puppet) engage(w *World, clientEye mgl32.Vec3, yaw float32) {
	pp.engaged = true
	pp.sprinting = false
	pp.flying, pp.gliding = false, false
	feet := clientEye.Sub(mgl32.Vec3{0, EyeHeight, 0})
	probe := mgl32.Vec3{0, -0.05, 0}
	pp.body = restingBody(clientEye, moveAABB(feet, probe, worldTops(w)) != probe)
	pp.history = pp.history[:0]
	pp.corrs = pp.corrs[:0]
	pp.failed = ""
	pp.corrFence, pp.hasImpulse, pp.graceUntil = 0, false, 0
	pp.yaw = yaw
	pp.camSet = false
	pp.hasClientView = false
	pp.flags = protocol.NewInputFlags(packet.InputFlagCount)
	slog.Debug("puppet engage", "feet", pp.body.feet)
}

// release hands movement back to the client, leaving it where the puppet stopped.
func (pp *puppet) release(ctx Ctx, w *World, clientYaw, clientPitch float32) {
	if !pp.engaged {
		return
	}
	pp.engaged = false
	pp.sprinting = false
	if ctx != nil && pp.sync != "none" {
		_ = ctx.SendToClient(&packet.MovePlayer{
			EntityRuntimeID: w.Self.RuntimeID, Position: pp.eye(), Pitch: clientPitch, Yaw: clientYaw, HeadYaw: clientYaw,
			Mode: packet.MoveModeReset, OnGround: pp.body.onGround, Tick: w.Self.Tick,
		})
	}
	w.Self.Pos = pp.eye()
	slog.Debug("puppet release", "feet", pp.body.feet)
}

// keptFlags are client input flags forwarded unchanged; all movement flags come from the puppet.
var keptFlags = []int{
	packet.InputFlagPerformBlockActions, packet.InputFlagPerformItemInteraction,
	packet.InputFlagPerformItemStackRequest, packet.InputFlagStartUsingItem,
	packet.InputFlagBlockBreakingDelayEnabled, packet.InputFlagClientAckServerData,
	packet.InputFlagHandledTeleport, packet.InputFlagMissedSwing, packet.InputFlagIsHotbarTouchOnly,
	packet.InputFlagCameraRelativeMovementEnabled,
}

// keptInput is a fresh flag set with the client's flags that do not move the player.
func keptInput(p *packet.PlayerAuthInput) protocol.InputFlags {
	flags := protocol.NewInputFlags(packet.InputFlagCount)
	if p.InputData.Present() {
		for _, f := range keptFlags {
			if f < p.InputData.Len() && p.InputData.Load(f) {
				flags.Set(f)
			}
		}
	}
	return flags
}

// record keeps a sent tick so that it can be replayed.
func (pp *puppet) record(cmd puppetCmd) {
	pp.history = append(pp.history, cmd)
	pp.lastSent = cmd.tick
	if len(pp.history) > puppetHistory {
		pp.history = pp.history[len(pp.history)-puppetHistory:]
	}
}

// apply simulates one tick toward g and rewrites p (a copy is returned) to match.
func (pp *puppet) apply(ctx Ctx, w *World, p *packet.PlayerAuthInput, g puppetGoal) *packet.PlayerAuthInput {
	clientEye, clientYaw, clientPitch := p.Position, p.Yaw, p.Pitch
	prev := pp.body.feet
	if s := w.Self.MoveSpeed; s > 0.001 && s < 2 {
		pp.speed = s // the server's movement attribute: Speed/Slowness change it
	}
	cmd := puppetCmd{tick: p.Tick, speed: pp.speed, before: pp.body}
	if pp.hasImpulse {
		cmd.setVel, cmd.vel, pp.hasImpulse = true, pp.impulse, false
		pp.body.knock(pp.impulse)
	}
	if w != nil && w.Self.Hunger <= 6 {
		g.sprint = false
		g.sprintJump = false
	}
	if g.active {
		if look, ok := g.look.Value(); ok {
			to := g.target.Sub(mgl32.Vec2{prev[0], prev[2]})
			if to.Len() > 1e-6 {
				moveYaw := float32(math.Atan2(float64(-to[0]), float64(to[1])) * 180 / math.Pi)
				lookYaw, _ := lookAngles(pp.eye(), look)
				if yawAngleDiff(lookYaw, moveYaw) > 45 {
					g.sprint = false
					g.sprintJump = false
				}
			}
		}
	}
	cmd.in = pp.body.steer(g, pp.speed)
	in := cmd.in
	horiz, jumped := pp.body.step(in, pp.speed, worldTops(w))
	pp.record(cmd)
	moved := pp.body.feet.Sub(prev)
	pp.walked += mgl32.Vec2{moved[0], moved[2]}.Len()

	// Face where we walk (or the block being mined); the user's camera is untouched.
	yaw, pitch := pp.yaw, float32(0)
	if look, ok := g.look.Value(); ok {
		yaw, pitch = lookAngles(pp.eye(), look)
	} else if h := (mgl32.Vec2{in.accel[0], in.accel[1]}); g.active && h.Len() > 1e-4 && !g.stop {
		yaw = float32(math.Atan2(float64(-h[0]), float64(h[1])) * 180 / math.Pi)
	} else if g.active {
		to := g.target.Sub(mgl32.Vec2{prev[0], prev[2]})
		if to.Len() > 0.1 {
			yaw = float32(math.Atan2(float64(-to[0]), float64(to[1])) * 180 / math.Pi)
		}
	}
	pp.yaw = yaw

	out := *p
	out.Position = pp.eye()
	out.Delta = pp.body.vel
	out.Yaw, out.HeadYaw, out.Pitch = yaw, yaw, pitch
	out.InteractYaw, out.InteractPitch = yaw, pitch
	out.CameraOrientation = lookVector(yaw, pitch)
	mv := localMoveWith(in.accel, yaw, pp.body.onGround || in.jump, pp.speed, cmd.in.sprint)
	out.MoveVector, out.AnalogueMoveVector, out.RawMoveVector = mv, mv, mv
	flags := keptInput(p)
	if mv[1] > 0.1 {
		flags.Set(packet.InputFlagUp)
	} else if mv[1] < -0.1 {
		flags.Set(packet.InputFlagDown)
	}
	if mv[0] > 0.1 {
		flags.Set(packet.InputFlagLeft)
	} else if mv[0] < -0.1 {
		flags.Set(packet.InputFlagRight)
	}
	if jumped {
		flags.Set(packet.InputFlagStartJumping)
		flags.Set(packet.InputFlagJumping)
		flags.Set(packet.InputFlagWantUp)
		flags.Set(packet.InputFlagJumpDown)
	} else if in.swimUp {
		flags.Set(packet.InputFlagJumping)
		flags.Set(packet.InputFlagWantUp)
		flags.Set(packet.InputFlagJumpDown)
	}
	if !pp.sprinting && cmd.in.sprint {
		flags.Set(packet.InputFlagStartSprinting)
		flags.Set(packet.InputFlagSprinting)
		flags.Set(packet.InputFlagSprintDown)
		pp.sprinting = true
	} else if pp.sprinting && cmd.in.sprint {
		flags.Set(packet.InputFlagSprinting)
		flags.Set(packet.InputFlagSprintDown)
	} else if pp.sprinting && !cmd.in.sprint {
		flags.Set(packet.InputFlagStopSprinting)
		pp.sprinting = false
	}
	if pp.body.onGround {
		flags.Set(packet.InputFlagVerticalCollision)
	}
	if horiz {
		flags.Set(packet.InputFlagHorizontalCollision)
	}
	out.InputData = flags
	pp.flags = flags

	w.Self.Pos = out.Position
	w.Self.InputData = flags
	w.Self.OnGround = pp.body.onGround
	pp.lastErr = clientEye.Sub(out.Position).Len()
	clientTurning := pp.hasClientView && (yawAngleDiff(clientYaw, pp.lastClientYaw) > 0.5 || math.Abs(float64(clientPitch-pp.lastClientPitch)) > 0.5)
	pp.lastClientYaw, pp.lastClientPitch, pp.hasClientView = clientYaw, clientPitch, true
	turn := false
	if pp.camFollow {
		turn = pp.stepCamera(clientYaw, clientPitch, yaw, pitch)
		clientYaw, clientPitch = pp.camYaw, pp.camPitch
	} else {
		pp.camSet = false
	}
	if turn {
		pp.turnClient(ctx, w, p.Tick)
	} else if !clientTurning || pp.lastErr >= 0.85 {
		pp.syncClient(ctx, w, p.Tick, clientYaw, clientPitch)
	}
	return &out
}

// stepCamera moves the camera at most puppetCamTurnDeg toward (yaw, pitch), starting from the
// client's view. It reports whether the client's camera needs turning.
func (pp *puppet) stepCamera(clientYaw, clientPitch, yaw, pitch float32) bool {
	if !pp.camSet {
		pp.camYaw, pp.camPitch, pp.camSet = clientYaw, clientPitch, true
	}
	clamp := func(d float32) float32 { return max(-puppetCamTurnDeg, min(puppetCamTurnDeg, d)) }
	pp.camYaw += clamp(signedYawDiff(yaw, pp.camYaw))
	pp.camPitch += clamp(pitch - pp.camPitch)
	return yawAngleDiff(pp.camYaw, clientYaw) > puppetCamEpsilon || math.Abs(float64(pp.camPitch-clientPitch)) > puppetCamEpsilon
}

// turnClient sets the client's position and camera to the puppet's (MovePlayer reset rotates the view).
func (pp *puppet) turnClient(ctx Ctx, w *World, tick uint64) {
	if ctx == nil {
		return
	}
	_ = ctx.SendToClient(&packet.MovePlayer{
		EntityRuntimeID: w.Self.RuntimeID, Position: pp.eye(), Pitch: pp.camPitch, Yaw: pp.camYaw, HeadYaw: pp.camYaw,
		Mode: packet.MoveModeReset, OnGround: pp.body.onGround, Tick: tick,
	})
}

// signedYawDiff returns a-b wrapped to [-180, 180].
func signedYawDiff(a, b float32) float32 {
	d := float32(math.Mod(float64(a-b), 360))
	if d > 180 {
		d -= 360
	} else if d < -180 {
		d += 360
	}
	return d
}

// syncClient pulls the client's view to the puppet without touching its camera.
func (pp *puppet) syncClient(ctx Ctx, w *World, tick uint64, clientYaw, clientPitch float32) {
	if ctx == nil || pp.lastErr < puppetSyncEpsilon {
		return
	}
	switch pp.sync {
	case "correct":
		_ = ctx.SendToClient(&packet.CorrectPlayerMovePrediction{
			PredictionType: packet.PredictionTypePlayer,
			Position:       pp.eye(), Delta: pp.body.vel, Rotation: mgl32.Vec2{clientPitch, clientYaw},
			OnGround: pp.body.onGround, Tick: tick,
		})
	case "reset":
		_ = ctx.SendToClient(&packet.MovePlayer{
			EntityRuntimeID: w.Self.RuntimeID, Position: pp.eye(), Pitch: clientPitch, Yaw: clientYaw, HeadYaw: clientYaw,
			Mode: packet.MoveModeReset, OnGround: pp.body.onGround, Tick: tick,
		})
	}
}

// onServer adopts authoritative server movement. It returns drop=true for corrections it has applied
// (the client is re-synced from the puppet instead).
func (pp *puppet) onServer(w *World, pk packet.Packet) (drop bool) {
	if !pp.engaged {
		return false
	}
	switch p := pk.(type) {
	case *packet.CorrectPlayerMovePrediction:
		if p.PredictionType != packet.PredictionTypePlayer {
			return false
		}
		pp.correct(w, p.Position, p.Delta, p.OnGround, p.Tick)
		return true
	case *packet.MovePlayer:
		if p.EntityRuntimeID == w.Self.RuntimeID {
			pp.body = restingBody(p.Position, p.OnGround)
			pp.history = pp.history[:0]
			pp.hasImpulse = false
			slog.Debug("puppet server move", "feet", pp.body.feet, "mode", p.Mode)
		}
	case *packet.SetActorMotion:
		if p.EntityRuntimeID == w.Self.RuntimeID {
			// Knockback: applied before the next simulated tick and replayed after corrections.
			pp.impulse, pp.hasImpulse = p.Velocity, true
			pp.graceUntil = pp.lastSent + puppetKnockGrace
		}
	}
	return false
}

// correct rewinds to the server's state at tick and replays the commands sent since.
func (pp *puppet) correct(w *World, eye, vel mgl32.Vec3, onGround bool, tick uint64) {
	before := pp.body.feet
	pp.body = puppetBody{feet: eye.Sub(mgl32.Vec3{0, EyeHeight, 0}), vel: vel, onGround: onGround}
	top := pp.tops(w)
	if len(pp.history) > 0 && tick+1 < pp.history[0].tick && pp.failed == "" {
		// Inputs between tick and the oldest kept one are gone: the replay would be wrong.
		pp.failed = fmt.Sprintf("server correction for tick %d is older than the replay history", tick)
	}
	for i := range pp.history {
		if c := &pp.history[i]; c.tick > tick {
			c.before = pp.body
			pp.body.run(*c, top)
		}
	}
	pp.corrTotal++
	if tick > pp.corrFence && tick > pp.graceUntil {
		pp.corrs = append(pp.corrs, tick)
		pp.corrFence = pp.lastSent
	}
	for len(pp.corrs) > 0 && pp.corrs[0]+puppetCorrWindow < tick {
		pp.corrs = pp.corrs[1:]
	}
	if len(pp.corrs) >= puppetCorrLimit && pp.failed == "" {
		pp.failed = fmt.Sprintf("server corrected the puppet %d times in %d ticks", len(pp.corrs), puppetCorrWindow)
	}
	slog.Debug("puppet corrected", "tick", tick, "off", before.Sub(pp.body.feet).Len(), "feet", pp.body.feet, "recent", len(pp.corrs))
}

// localMove converts world acceleration into the move vector the server simulates at this yaw
// (Bedrock: X = left, Y = forward; yaw 0 faces +Z, so left is +X).
func localMove(accel mgl32.Vec2, yaw float32, ground bool, speed float32) mgl32.Vec2 {
	return localMoveWith(accel, yaw, ground, speed, false)
}

// localMoveWith converts world acceleration into the move vector using sprint-aware acceleration bounds.
func localMoveWith(accel mgl32.Vec2, yaw float32, ground bool, speed float32, sprint bool) mgl32.Vec2 {
	maxA := float32(puppetAirAccel)
	if sprint {
		maxA = puppetSprintAirAccel
	}
	if ground {
		effSpeed := speed
		if sprint {
			effSpeed = speed * puppetSprintMult
		}
		maxA = puppetGroundAccel(effSpeed)
	}
	r := float64(yaw) * math.Pi / 180
	fwd := mgl32.Vec2{float32(-math.Sin(r)), float32(math.Cos(r))}
	left := mgl32.Vec2{float32(math.Cos(r)), float32(math.Sin(r))}
	mv := mgl32.Vec2{accel.Dot(left) / maxA, accel.Dot(fwd) / maxA}
	if l := mv.Len(); l > 1 {
		mv = mv.Mul(1 / l)
	}
	return mv
}

func lookVector(yaw, pitch float32) mgl32.Vec3 {
	y, p := float64(yaw)*math.Pi/180, float64(pitch)*math.Pi/180
	return mgl32.Vec3{float32(-math.Sin(y) * math.Cos(p)), float32(-math.Sin(p)), float32(math.Cos(y) * math.Cos(p))}
}

// lookAngles returns the yaw/pitch from eye toward a point.
func lookAngles(eye, at mgl32.Vec3) (yaw, pitch float32) {
	d := at.Sub(eye)
	yaw = float32(math.Atan2(float64(-d[0]), float64(d[2])) * 180 / math.Pi)
	h := math.Hypot(float64(d[0]), float64(d[2]))
	pitch = float32(-math.Atan2(float64(d[1]), h) * 180 / math.Pi)
	return yaw, pitch
}

func (pp *puppet) liveStatus() string {
	if !pp.engaged {
		return pp.status
	}
	f := pp.body.feet
	return fmt.Sprintf("walking at %d %d %d", int32(math.Floor(float64(f[0]))), int32(math.Floor(float64(f[1]))), int32(math.Floor(float64(f[2]))))
}

const puppetLateralTol = 0.1 // blocks off the corridor centre line before walking on

// routeGoal steers toward a planned step: first onto the step corridor's centre line (so the 0.6-wide
// box never clips a corner), then along it. It brakes to the cell centre when the route turns or ends
// after this step, and jumps into Up steps.
func routeGoal(feet mgl32.Vec3, step miner.Step, next *miner.Step) puppetGoal {
	cx, cz := float32(step.Feet.X)+0.5, float32(step.Feet.Z)+0.5
	g := puppetGoal{active: true, target: mgl32.Vec2{cx, cz}, jump: step.Kind == miner.Up}
	g.stop = next == nil || next.Dir != step.Dir
	if step.Dir == (miner.Pos{}) {
		g.stop = true
		return g
	}
	if lat := keyLateralOffset(feet[0], feet[2], step); lat > puppetLateralTol || lat < -puppetLateralTol {
		// Slide sideways onto the centre line inside the current (already open) cell first.
		if step.Dir.X != 0 {
			g.target = mgl32.Vec2{feet[0], cz}
		} else {
			g.target = mgl32.Vec2{cx, feet[2]}
		}
		g.stop, g.jump = true, false
	}
	return g
}
