package hack

import (
	"log/slog"
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Elytra flight as the server simulates it. The puppet uses it to fly the player: position, speed and look
// all come from here, so the server finds nothing to correct, and the look needs no help from the client's
// camera. Measured on BDS 1.26.70 (docs/rd/elytra-flight.md): the formulas give the server's position
// and speed to four decimals through dives, climbs, turns and rockets.

const (
	glideGravity  = 0.08
	glideSlowFall = 0.01 // with Slow Falling, also while rising
	glideFlapWait = 30   // inputs without an answer after which opening the elytra has failed
)

// glideCmd is one tick of gliding: where the player looks and how many rockets push.
type glideCmd struct {
	on         bool
	pitch, yaw float32
	rockets    int
	slowFall   bool
}

// flightRocket is a firework that pushes the player from tick from up to, not including, until.
type flightRocket struct {
	from, until uint64
	rid         uint64 // its entity, 0 until the server shows it
	seen        uint64 // tick of the last input when it appeared
}

// flyInput is what a pilot wants from one tick.
type flyInput struct {
	pitch, yaw         float32
	jump, open, rocket bool
}

// glideStep is the server's speed (blocks per tick) after one tick of elytra flight.
func glideStep(v mgl32.Vec3, c glideCmd) mgl32.Vec3 {
	pitch := float64(c.pitch) * math.Pi / 180
	look := lookVector(c.yaw, c.pitch)
	cos := float32(math.Cos(pitch))
	lift := cos * cos
	speed := mgl32.Vec2{v[0], v[2]}.Len()
	gravity := float32(glideGravity)
	if c.slowFall {
		gravity = glideSlowFall
	}
	v[1] += gravity * (lift*0.75 - 1)
	if cos > 1e-4 {
		ahead := mgl32.Vec2{look[0] / cos, look[2] / cos}
		if v[1] < 0 { // sinking turns into speed
			d := v[1] * -0.1 * lift
			v = v.Add(mgl32.Vec3{ahead[0] * d, d, ahead[1] * d})
		}
		if c.pitch < 0 { // nose up: speed turns into height, 3.2 for 1
			d := speed * look[1] * 0.04
			v = v.Add(mgl32.Vec3{-ahead[0] * d, d * 3.2, -ahead[1] * d})
		}
		v[0] += (ahead[0]*speed - v[0]) * 0.1
		v[2] += (ahead[1]*speed - v[2]) * 0.1
	}
	for range c.rockets {
		v = v.Mul(0.5).Add(look.Mul(0.85))
	}
	return mgl32.Vec3{v[0] * 0.99, v[1] * 0.98, v[2] * 0.99}
}

// glide advances the body one tick of elytra flight and reports whether it hit something sideways.
func (b *puppetBody) glide(c glideCmd, top topFunc) (hit bool) {
	want := glideStep(b.vel, c)
	got := moveAABB(b.feet, want, top)
	b.feet = b.feet.Add(got)
	b.onGround = want[1] < 0 && got[1] != want[1]
	for i := range want {
		if got[i] != want[i] {
			want[i] = 0
			hit = hit || i != 1
		}
	}
	b.vel, b.blocked = want, hit
	return hit
}

// run replays one recorded tick.
func (b *puppetBody) run(c puppetCmd, top topFunc) (horizColl, jumped bool) {
	if c.setVel {
		b.knock(c.vel)
	}
	if c.glide.on {
		return b.glide(c.glide, top), false
	}
	return b.step(c.in, c.speed, top)
}

// flightTops is worldTops for flying: land that is not loaded yet is open sky, not a wall.
func flightTops(w *World) topFunc {
	tops := worldTops(w)
	return func(x, y, z int32) quarterTops {
		if _, ok := w.Block(x, y, z); !ok {
			return quarterTops{}
		}
		return tops(x, y, z)
	}
}

func (pp *puppet) tops(w *World) topFunc {
	if pp.flying {
		return flightTops(w)
	}
	return worldTops(w)
}

// takeWing makes the puppet a flyer that goes on from where the player was after the input before this
// one, with that speed.
func (pp *puppet) takeWing(w *World, eye, vel mgl32.Vec3, yaw float32) {
	pp.engage(w, eye, yaw)
	pp.flying, pp.gliding, pp.confirmed, pp.rockets = true, w.Self.Gliding, w.Self.Gliding, nil
	if !pp.body.onGround {
		pp.body.vel = vel
	}
}

// boosts counts the rockets that push at tick.
func (pp *puppet) boosts(tick uint64) (n int) {
	for _, r := range pp.rockets {
		if r.from <= tick && tick < r.until {
			n++
		}
	}
	return n
}

// fly simulates one tick of flight and rewrites p (a copy is returned) to match.
func (pp *puppet) fly(ctx Ctx, w *World, p *packet.PlayerAuthInput, in flyInput) *packet.PlayerAuthInput {
	clientEye, clientYaw, clientPitch := p.Position, p.Yaw, p.Pitch
	if s := w.Self.MoveSpeed; s > 0.001 && s < 2 {
		pp.speed = s
	}
	if pp.gliding && !pp.confirmed && p.Tick > pp.openedAt+glideFlapWait {
		pp.closeWings(w, pp.openedAt) // the server never opened the elytra
	}
	if in.open && !pp.gliding {
		pp.gliding, pp.confirmed, pp.openedAt = true, false, p.Tick
	} else {
		in.open = false
	}
	if in.rocket {
		pp.rockets = append(pp.rockets, flightRocket{from: p.Tick, until: p.Tick + rocketTicks(p)})
		if len(pp.rockets) > 8 {
			pp.rockets = pp.rockets[1:]
		}
	}
	_, slow := w.Effect(packet.EffectSlowFalling)
	cmd := puppetCmd{tick: p.Tick, speed: pp.speed, before: pp.body,
		glide: glideCmd{on: pp.gliding, pitch: in.pitch, yaw: in.yaw, rockets: pp.boosts(p.Tick), slowFall: slow}}
	if pp.hasImpulse {
		cmd.setVel, cmd.vel, pp.hasImpulse = true, pp.impulse, false
	}
	if !pp.gliding {
		cmd.in = pp.body.steer(puppetGoal{jumpNow: in.jump}, pp.speed)
	}
	horiz, jumped := pp.body.run(cmd, pp.tops(w))
	pp.record(cmd)

	out := *p
	out.Position, out.Delta = pp.eye(), pp.body.vel
	out.Yaw, out.HeadYaw, out.InteractYaw = in.yaw, in.yaw, in.yaw
	out.Pitch, out.InteractPitch = in.pitch, in.pitch
	out.CameraOrientation = lookVector(in.yaw, in.pitch)
	out.MoveVector, out.AnalogueMoveVector, out.RawMoveVector = mgl32.Vec2{}, mgl32.Vec2{}, mgl32.Vec2{}
	if use, ok := out.ItemInteractionData.Value(); ok {
		use.Position = out.Position
		out.ItemInteractionData = protocol.Option(use)
	}
	flags := keptInput(p)
	if jumped || in.open {
		flags.Set(packet.InputFlagStartJumping)
		flags.Set(packet.InputFlagJumping)
		flags.Set(packet.InputFlagWantUp)
		flags.Set(packet.InputFlagJumpDown)
	}
	if in.open {
		flags.Set(packet.InputFlagStartGliding)
	}
	if pp.body.onGround {
		flags.Set(packet.InputFlagVerticalCollision)
	}
	if horiz {
		flags.Set(packet.InputFlagHorizontalCollision)
	}
	out.InputData, pp.flags, pp.yaw = flags, flags, in.yaw

	w.Self.Pos, w.Self.InputData, w.Self.OnGround = out.Position, flags, pp.body.onGround
	pp.lastErr = clientEye.Sub(out.Position).Len()
	pp.syncClient(ctx, w, p.Tick, clientYaw, clientPitch)
	return &out
}

// rocketTicks is the longest the rocket used by p can push: ten ticks for each step of its flight
// duration and ten more, and up to eleven at random. The server says when it really burns out.
func rocketTicks(p *packet.PlayerAuthInput) uint64 {
	flight := uint64(1)
	if use, ok := p.ItemInteractionData.Value(); ok {
		if fw, ok := use.HeldItem.Stack.NBTData["Fireworks"].(map[string]any); ok {
			if n, ok := fw["Flight"].(uint8); ok && n >= 1 && n <= 3 {
				flight = uint64(n)
			}
		}
	}
	return 10*(flight+1) + 12
}

// amend changes what was simulated from tick on, and simulates it again: the server told something about
// inputs that are already sent.
func (pp *puppet) amend(w *World, tick uint64, change func(*puppetCmd)) {
	top, started := pp.tops(w), false
	for i := range pp.history {
		c := &pp.history[i]
		if c.tick < tick {
			continue
		}
		if !started {
			pp.body, started = c.before, true
		}
		c.before = pp.body
		change(c)
		pp.body.run(*c, top)
	}
}

// closeWings notes that the glide ended at tick.
func (pp *puppet) closeWings(w *World, tick uint64) {
	pp.gliding, pp.confirmed = false, false
	pp.amend(w, tick, func(c *puppetCmd) { c.glide.on = false })
}

// onFlight follows what the server says about the glide and the rockets.
func (pp *puppet) onFlight(w *World, pk packet.Packet) {
	if !pp.engaged || !pp.flying {
		return
	}
	switch p := pk.(type) {
	case *packet.SetActorData:
		if p.EntityRuntimeID != w.Self.RuntimeID {
			return
		}
		if _, ok := p.EntityMetadata[protocol.EntityDataKeyFlags]; !ok {
			return
		}
		switch on := p.EntityMetadata.Flag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagGliding); {
		case on:
			pp.confirmed = pp.gliding
		case pp.gliding && p.Tick > pp.openedAt:
			slog.Debug("flight: the server closed the elytra", "tick", p.Tick, "feet", pp.body.feet)
			pp.closeWings(w, p.Tick+1)
		}
	case *packet.AddActor:
		if !strings.Contains(p.EntityType, "firework") {
			return
		}
		if owner, ok := p.EntityMetadata[protocol.EntityDataKeyCustomDisplay].(int64); ok && w.Self.UniqueID != 0 && owner != w.Self.UniqueID {
			return // someone else's
		}
		for i := range pp.rockets {
			if r := &pp.rockets[i]; r.rid == 0 {
				r.rid, r.seen = p.EntityRuntimeID, pp.lastSent
				return
			}
		}
	case *packet.ActorEvent:
		if p.EventType != packet.ActorEventFireworksExplode {
			return
		}
		for i := range pp.rockets {
			if r := &pp.rockets[i]; r.rid == p.EntityRuntimeID && r.rid != 0 {
				r.until = min(r.until, r.from+pp.lastSent-r.seen)
				pp.amend(w, r.until, func(c *puppetCmd) { c.glide.rockets = pp.boosts(c.tick) })
				return
			}
		}
	}
}
