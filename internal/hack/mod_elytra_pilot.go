package hack

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// elytraPilot flies the player by looking, on server-exact physics (glide.go), so the screen follows
// smoothly and the server has nothing to correct. It needs no rockets in the air: in a steep pull-up the
// server gives 3.2 blocks of upward speed for each block of forward speed it takes, so diving and pulling
// up again and again gains height and keeps about 25 blocks/s for as long as the elytra lasts. A rocket is
// only used to get up there, about 90 blocks each.
type elytraPilot struct {
	x, z     float32
	free     bool // no destination: fly where the player looks
	down     bool // land here
	pup      *puppet
	phase    pilotPhase
	ticks    int // inputs in this phase
	total    int
	used     int  // rockets
	towering bool // still on the tower that it jumps off, see mod_elytra_tower.go

	pitch, yaw float32
	jumps      int
	jumpedAt   int // total at the last jump, 0 when standing
	rising     bool
	since      int     // inputs since the pull-up began
	crest      float32 // height at the last crest
	hold       float32 // height that free flight keeps to
	sinking    bool    // free flight, looking down
	slowing    bool    // after that
	worn       bool    // told that the elytra is nearly worn out
	hard, low  float32 // clear of the land on the way; lowest height to fly at
	ahead      float32 // clear of the land straight ahead
	near       float32 // the highest land that a pull-up from here passes
	detour     bool    // gaining height for the land ahead, over the lowest land around
	leg        float32 // the direction of that
	evade      float32 // yaw to turn away to, for evading more inputs
	evading    int
	spot       mgl32.Vec2 // where it lands
	columns    map[[2]int32]flightColumn
	sky        map[[2]int32]flightSky // by chunk, see skyBase
	tower      *[2]int32              // column of the tower it jumped off
	best       float32                // closest distance so far, to notice a flight that gets nowhere
	bestAt     int
	arrived    int // total when it first looked for ground to land on and found none
	client     *packet.PlayerAuthInput
}

type pilotPhase uint8

const (
	pilotTakeoff pilotPhase = iota
	pilotClimb              // on rockets
	pilotCruise
	pilotLand
)

const (
	pilotTurn       = 10.0 // degrees the look turns per input
	pilotClimbPitch = -55
	pilotDive       = 38
	pilotTurnView   = 5  // inputs on the ground while the player's view turns to where the flight goes
	pilotOpenAfter  = 3  // inputs from the jump to opening the elytra: the server refuses it one after
	pilotJumpAgain  = 40 // inputs before another try to take off
	pilotShort      = 40 // a flight begun in the air that is down after fewer inputs has not begun
	pilotRoom       = 45 // height above the land that dives need
	pilotClearance  = 12 // blocks kept above known land
	pilotAhead      = 160
	pilotUseful     = 0.9     // blocks a tick; a pull-up from less only sinks
	pilotBrake      = 20      // inputs of flight at full speed that braking to land takes
	pilotPullUp     = 72      // blocks forward that a pull-up takes
	pilotCircle     = 12      // blocks around the spot that the way down needs without walls and cliffs
	pilotOverVoid   = 60      // what counts as the land over the void, about as high as the End islands, and over unknown land
	pilotLoadTicks  = 20 * 15 // wait for the land to load; after that it is the void, which some servers never send
	pilotWait       = 100     // blocks around the destination in which it waits for that
	pilotStuckTicks = 20 * 60 * 3
	pilotSpiral     = 45.0 // pitch of the way down in a tight circle: 13 blocks/s
	pilotLevelOut   = 14   // height above the land at which it levels out to touch down softly
	pilotSpotRange  = 24   // blocks around the destination searched for good ground
)

// pilotTurns are the ways to turn off a heading that leads into a wall, in the order they are tried.
var pilotTurns = [...]float32{0, 30, -30, 60, -60, 90, -90, 135, -135, 180}

func bearingYaw(dx, dz float32) float32 {
	return float32(math.Atan2(float64(-dx), float64(dz)) * 180 / math.Pi)
}

// Count writes n things in words: "1 rocket", "3 rockets".
func Count(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

func clampF(v, lo, hi float32) float32 { return max(lo, min(hi, v)) }

// turnToward moves an angle at most step degrees toward want, the short way round.
func turnToward(from, want, step float32) float32 {
	return from + clampF(signedYawDiff(want, from), -step, step)
}

func (pl *elytraPilot) distance() float32 {
	f := pl.pup.body.feet
	return float32(math.Hypot(float64(pl.x-f.X()), float64(pl.z-f.Z())))
}

func (pl *elytraPilot) speed() float32 {
	return mgl32.Vec2{pl.pup.body.vel[0], pl.pup.body.vel[2]}.Len()
}

func (pl *elytraPilot) status() string {
	switch {
	case pl.phase == pilotTakeoff:
		return "Taking off"
	case pl.phase == pilotLand:
		return "Landing"
	case pl.free:
		return "Flying where you look"
	}
	d := pl.distance()
	return fmt.Sprintf("Flying to %d %d, %.0f blocks left (%s)", int(floorF(pl.x)), int(floorF(pl.z)), d, flightTime(d))
}

// flightTime is how long a flight over d blocks takes, in words.
func flightTime(d float32) string {
	s := int(d/25) + 10
	if s < 100 {
		return fmt.Sprintf("about %d s", (s+4)/5*5)
	}
	return fmt.Sprintf("about %d min", (s+30)/60)
}

func (pl *elytraPilot) setPhase(ph pilotPhase) { pl.phase, pl.ticks = ph, 0 }

// survey finds how low the flight may go: clear of the land ahead, and not under the height set for it.
func (pl *elytraPilot) survey(m *Elytra, w *World) {
	reach := float32(pilotAhead)
	if !pl.free {
		reach = min(reach, pl.distance())
	}
	pl.ahead = pl.highest(w, pl.wantYaw(), reach) + pilotClearance
	pl.hard, pl.near = pl.ahead, pl.highest(w, pl.yaw, pilotPullUp)
	if pl.detour {
		pl.hard = pl.highest(w, pl.leg, pilotAhead) + pilotClearance
	}
	if pl.free {
		pl.low = max(pl.hard, pl.hold-pilotRoom)
	} else {
		pl.low = max(pl.hard, float32(m.flyAbove.Value))
	}
}

// wayUp is the heading nearest to yaw on which a climb on rockets from b hits no wall.
func (pl *elytraPilot) wayUp(w *World, b puppetBody, yaw float32) float32 {
	open := func(to float32, room int32) bool {
		at, look, heading := b, pl.pitch, pl.yaw
		if b.onGround { // it turns before it jumps
			heading = to
		}
		for range 50 {
			look += clampF(pilotClimbPitch-look, -pilotTurn, pilotTurn)
			heading = turnToward(heading, to, pilotTurn)
			at.vel = glideStep(at.vel, glideCmd{pitch: look, yaw: heading, rockets: 1})
			at.feet = at.feet.Add(at.vel)
			if top, ok := pl.landTop(w, at.feet[0], at.feet[2], room); ok && top > max(b.feet[1]+1, at.feet[1]-2) {
				return false
			}
		}
		return true
	}
	for room := int32(2); room >= 0; room-- { // less when it starts right next to a wall
		for _, off := range pilotTurns {
			if open(yaw+off, room) {
				return yaw + off
			}
		}
	}
	return yaw
}

// valley picks where to fly to gain height for the land ahead: over the lowest land around. A turn costs up
// to 10 blocks of height, so it is made at a crest only and no larger than it is worth.
func (pl *elytraPilot) valley(w *World) {
	want, best := pl.wantYaw(), float32(math.MaxFloat32)
	from := pl.yaw
	for off := float32(-180); off < 180; off += 20 {
		yaw := from + off
		cost := pl.highest(w, yaw, pilotAhead) + mgl32.Abs(off)/18 + mgl32.Abs(signedYawDiff(want, yaw))/30
		if cost < best {
			best, pl.leg = cost, yaw
		}
	}
	pl.hard = pl.highest(w, pl.leg, pilotAhead) + pilotClearance
}

func (pl *elytraPilot) wantYaw() float32 {
	if pl.free {
		return pl.client.Yaw
	}
	f := pl.pup.body.feet
	return bearingYaw(pl.x-f.X(), pl.z-f.Z())
}

// clear reports whether pulling up from b, after one input at pitch and with the look turning to yaw,
// stays clear of the known land for three seconds.
func (pl *elytraPilot) clear(w *World, b puppetBody, pitch, yaw float32, rockets int) bool {
	look, heading, since := pitch, pl.yaw, pullUpFrom(b)
	if pl.rising {
		since = pl.since
	}
	for t := range 60 {
		heading = turnToward(heading, yaw, pilotTurn)
		n := 0
		if t < rockets {
			n = 1
		}
		before := b.feet
		b.vel = glideStep(b.vel, glideCmd{pitch: look, yaw: heading, rockets: n})
		b.feet = b.feet.Add(b.vel)
		since++
		want := riseLook(since)
		if n > 0 {
			want = pilotClimbPitch
		}
		look += clampF(want-look, -pilotTurn, pilotTurn)
		for _, part := range [2]float32{0.5, 1} {
			at := before.Add(b.feet.Sub(before).Mul(part))
			if top, ok := pl.landTop(w, at[0], at[2], 1); ok && at[1] < top+3 {
				return false
			}
		}
	}
	return true
}

// riseLook is the look of a pull-up: steep first, then sinking to level as the speed runs out.
func riseLook(since int) float32 { return min(0, 0.9*float32(since)-62) }

// pullUpFrom is where in the pull-up to begin: too slow for one, it only levels out.
func pullUpFrom(b puppetBody) int {
	if (mgl32.Vec2{b.vel[0], b.vel[2]}).Len() < 0.8 {
		return 70
	}
	return 0
}

// wave is flight without rockets: dive for speed, pull up steeply, let the nose sink while the speed
// turns into height, and dive again at the crest.
func (pl *elytraPilot) wave(w *World) float32 {
	b := pl.pup.body
	floor := pl.floor()
	dive, goal, crest := float32(37), float32(2.15), float32(0.1) // gains 0.9 blocks/s
	fast := false
	switch over := pl.crest - pl.low; {
	case pl.crest-floor < pilotRoom: // little room: short dives, gains 0.25 to 0.7
		dive, goal, crest = 30, 1.8, 0
	case over > 100: // high enough: 30 blocks/s, keeps its height
		dive, goal, fast = pilotDive, 2.6, true
	}
	if pl.rising {
		pl.since++
		if b.vel[1] <= crest && pl.since > 8 {
			pl.rising, pl.crest = false, b.feet[1]
			pl.detour = pl.crest < pl.ahead+pilotClearance || pl.detour && pl.crest < pl.ahead+pilotRoom/2
			if pl.detour {
				pl.valley(w)
			}
		}
	} else if pl.speed() >= goal || pl.speed() >= pilotUseful && pl.trough(b) <= floor {
		pl.rising, pl.since = true, 0
	}
	if pl.rising {
		if fast {
			return min(0, 1.1*float32(pl.since)-75)
		}
		return riseLook(pl.since)
	}
	return dive
}

// floor is the lowest a dive may go: the height set for the flight, or just the land close ahead while the
// flight is too low to gain height above that. A dive cut short gives no speed to climb with.
func (pl *elytraPilot) floor() float32 {
	if pl.crest < pl.low+pilotRoom {
		return pl.near + pilotClearance/2
	}
	return pl.low
}

// trough is how low a pull-up that starts now gets.
func (pl *elytraPilot) trough(b puppetBody) float32 {
	look := pl.pitch
	for range 40 {
		look = max(look-pilotTurn, pilotClimbPitch)
		b.vel = glideStep(b.vel, glideCmd{pitch: look, yaw: pl.yaw})
		if b.vel[1] >= 0 {
			break
		}
		b.feet = b.feet.Add(b.vel)
	}
	return b.feet[1]
}

// steer decides this input. It returns a message when the flight is over.
func (pl *elytraPilot) steer(m *Elytra, ctx Ctx, w *World, p *packet.PlayerAuthInput) (in flyInput, done bool, msg string) {
	pl.client = p
	pl.total++
	pl.ticks++
	pup := pl.pup
	b := pup.body
	feet := b.feet
	if pl.phase > pilotTakeoff && pl.ticks > 3 {
		if name, ok := w.Block(int32(floorF(feet[0])), int32(floorF(feet[1])), int32(floorF(feet[2]))); b.onGround || ok && isLiquid(name) {
			short := pl.total < pilotShort && pl.jumps == 0 && pl.tower == nil && !pl.down && b.onGround
			if pl.phase == pilotClimb && !pup.confirmed || short { // the elytra never opened, or too close to the ground
				pl.setPhase(pilotTakeoff)
				return in, false, ""
			}
			return in, true, pl.landed()
		}
	}
	if pl.total%5 == 1 {
		pl.survey(m, w)
	}
	look, yaw := pl.pitch, pl.wantYaw()
	if pl.phase <= pilotClimb && (pup.boosts(p.Tick) > 0 || countItem(w, "firework_rocket") > 0) {
		yaw = pl.wayUp(w, b, yaw)
	}

	switch pl.phase {
	case pilotTakeoff:
		look = 0 // stays up longest, until the server confirms the open elytra
		switch {
		case b.onGround:
			if pl.jumpedAt == 0 || pl.total-pl.jumpedAt > pilotJumpAgain {
				if off := mgl32.Abs(signedYawDiff(yaw, pl.yaw)); pl.ticks <= pilotTurnView || off > pilotTurn && pl.ticks < pilotJumpAgain {
					break
				}
				if pl.jumps >= 3 {
					return in, true, "Elytra: could not take off. Is there room above you?"
				}
				pl.jumps++
				pl.jumpedAt = pl.total
				in.jump = true
			}
		case !pup.gliding && (pl.jumpedAt == 0 || pl.total-pl.jumpedAt >= pilotOpenAfter):
			in.open = elytraWorn(w)
		case pup.gliding:
			pl.crest, pl.hold = feet[1], max(pl.hold, feet[1])
			if !pl.down || !pl.beginLanding(ctx, w) {
				pl.setPhase(pilotClimb)
			}
		}

	case pilotClimb:
		if !pup.gliding {
			pl.setPhase(pilotTakeoff)
			break
		}
		look = 0
		if pup.confirmed {
			look = pilotClimbPitch
		}
		need := pl.hard + 35 // from there the waves gain height by themselves
		pushed := pup.boosts(p.Tick) > 0
		switch {
		case pushed, !pup.confirmed, pl.pitch > pilotClimbPitch+pilotTurn:
		case pl.apex(b) < need && countItem(w, "firework_rocket") > 0:
			if m.fire(ctx, w, p) {
				in.rocket = true
				pl.used++
			}
		default: // the speed carries it the rest of the way
			pl.rising, pl.since = true, 10
			pl.hold = max(pl.hold, pl.apex(b)-pilotRoom/2)
			pl.setPhase(pilotCruise)
		}

	case pilotCruise:
		if !pup.gliding {
			in.open = !b.onGround && pl.ticks > 2 && elytraWorn(w)
			break
		}
		look = 0
		level := false
		if pl.free {
			look, level = pl.follow(p.Pitch, b)
		}
		if !level {
			look = pl.wave(w)
		}
		dist := pl.distance()
		switch {
		case pl.free:
		case dist < pl.best-2:
			pl.best, pl.bestAt = dist, pl.total
		case pl.total-pl.bestAt > pilotStuckTicks:
			return in, true, fmt.Sprintf("Elytra: not getting closer, stopped %.0f blocks away. You have the controls.", dist)
		}
		if left, ok := pl.elytraLasts(w); ok && !pl.worn && left < (feet[1]-pl.hard)/13+25 {
			_ = ctx.Say("Elytra: your elytra is nearly worn out, landing here.")
			pl.down, pl.worn = true, true
		}
		if (!pl.free && dist <= pilotBrake*pl.speed()+4 || pl.down) && pl.total%5 == 0 {
			if pl.beginLanding(ctx, w) {
				break
			}
		}
		if low := pl.ahead + 5; b.vel[1] <= 0.1 && feet[1] < low && (pl.crest < low || pl.speed() < pilotUseful) && countItem(w, "firework_rocket") > 0 {
			pl.setPhase(pilotClimb) // higher land ahead
			pl.detour = false
		}
		if pl.detour {
			yaw = pl.leg
		} else if pl.arrived > 0 && dist < pilotWait {
			yaw = pl.yaw // circling over the destination would cost all speed: straight on, then back
		}
		look, yaw = pl.avoid(m, ctx, w, p, &in, b, look, yaw)

	case pilotLand:
		if top := float32(pl.column(w, int32(floorF(pl.spot[0])), int32(floorF(pl.spot[1]))).top); feet[1] < top+2 && pl.ticks%10 == 0 &&
			pl.spot.Sub(mgl32.Vec2{feet[0], feet[2]}).Len() > pilotCircle/2 {
			pl.beginLanding(ctx, w) // it is up a cliff from here
		}
		look, yaw = pl.spiral(w, b)
		if !pup.gliding {
			in.open = !b.onGround && elytraWorn(w)
		}
	}
	pl.pitch += clampF(look-pl.pitch, -pilotTurn, pilotTurn)
	pl.yaw = turnToward(pl.yaw, yaw, pilotTurn)
	in.pitch, in.yaw = pl.pitch, pl.yaw
	return in, false, ""
}

// elytraLasts is how many seconds of flight are left in the elytra, when no spare will replace it. Gliding
// takes one use a second, on average fewer with Unbreaking.
func (pl *elytraPilot) elytraLasts(w *World) (secs float32, ok bool) {
	left, _, ok := wornElytraDurability(w)
	if !ok || bestElytra(w, max(left, elytraSpareBelow)) >= 0 {
		return 0, false
	}
	return float32(left) * float32(1+itemEnchants(w.Armour[1])[enchantUnbreaking]), true
}

// follow makes free flight climb while the player looks up and sink while they look down. It sinks in one
// long dive and then flies level until the speed of that is gone: waves would turn it back into height.
func (pl *elytraPilot) follow(look float32, b puppetBody) (pitch float32, ok bool) {
	if look < -20 {
		pl.hold = b.feet[1] + pilotRoom
	}
	switch {
	case pl.sinking:
		pl.sinking = look > 25 && pl.trough(b) > pl.hard+25
		pl.slowing = !pl.sinking
	case look > 25 && b.vel[1] <= 0.1 && b.feet[1] > pl.hard+60:
		pl.sinking, pl.slowing = true, false
	case pl.slowing:
		pl.slowing = pl.speed() > 1.6 && b.feet[1] > pl.hard+8
	}
	if !pl.sinking && !pl.slowing {
		return 0, false
	}
	pl.hold, pl.crest, pl.rising = b.feet[1], b.feet[1], false
	if pl.sinking {
		return pilotDive, true
	}
	return -4, true
}

// avoid pulls up, or turns away, where the flight would come too close to the land.
func (pl *elytraPilot) avoid(m *Elytra, ctx Ctx, w *World, p *packet.PlayerAuthInput, in *flyInput, b puppetBody, look, yaw float32) (float32, float32) {
	if pl.evading > 0 {
		pl.evading--
		return look, pl.evade
	}
	boost := 0
	if pl.pup.boosts(p.Tick) > 0 {
		boost = 10
	}
	if pl.clear(w, b, pl.pitch+clampF(look-pl.pitch, -pilotTurn, pilotTurn), yaw, boost) {
		return look, yaw
	}
	if !pl.rising {
		pl.rising, pl.since = true, pullUpFrom(b)
		look = riseLook(pl.since)
	}
	next := pl.pitch + clampF(look-pl.pitch, -pilotTurn, pilotTurn)
	if pl.clear(w, b, next, yaw, boost) {
		return look, yaw
	}
	if boost == 0 && countItem(w, "firework_rocket") > 0 && m.fire(ctx, w, p) {
		in.rocket = true
		pl.used++
		boost = 20
	}
	pl.evading, pl.evade = 20, pl.yaw
	lowest := float32(math.MaxFloat32)
	for _, off := range pilotTurns {
		if pl.clear(w, b, next, pl.yaw+off, boost) {
			pl.evade = pl.yaw + off
			break
		}
		if top := pl.highest(w, pl.yaw+off, 64); top < lowest {
			lowest, pl.evade = top, pl.yaw+off
		}
	}
	return look, pl.evade
}

// apex is the height that the speed carries b to.
func (pl *elytraPilot) apex(b puppetBody) float32 {
	for t := range 120 {
		b.vel = glideStep(b.vel, glideCmd{pitch: min(0, 0.8*float32(t)+pilotClimbPitch), yaw: pl.yaw})
		if b.vel[1] <= 0 {
			break
		}
		b.feet = b.feet.Add(b.vel)
	}
	return b.feet[1]
}

func (pl *elytraPilot) landed() string {
	f := pl.pup.body.feet
	at := fmt.Sprintf("%d %d", int(floorF(f[0])), int(floorF(f[2])))
	rockets := ""
	if pl.used > 0 {
		rockets = ", " + Count(pl.used, "rocket") + " used"
	}
	if d := pl.distance(); !pl.free && !pl.down && d > 2*pilotSpotRange {
		return fmt.Sprintf("Elytra: touched down at %s, %.0f blocks short%s. It was too low to go on: start higher up, or carry rockets.", at, d, rockets)
	}
	return "Elytra: landed at " + at + rockets + "."
}
