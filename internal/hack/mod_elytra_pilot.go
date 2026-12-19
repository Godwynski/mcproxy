package hack

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// elytraPilot flies the player to a place (.efly x z) or just up into a glide (.efly up). It
// only chooses inputs the server simulates: the glide flag, where the player looks, and rockets.
// Phases: take off (jump, open), climb to cruise height on rockets, cruise there holding speed,
// descend toward the target, then flare and land.
//
// Overriding the look in PlayerAuthInput without turning the client's camera makes client and
// server disagree (~1.4 corrections/s). CameraInstruction (minecraft:first_person + Rotation) does
// not turn the client's PlayerAuthInput look on Bedrock 1.26.70 (live BDS: 32 corrections in 10 s,
// look froze), and MovePlayer(MoveModeReset) snaps position mid-glide, so .efly does not try to
// rotate the client camera.
type elytraPilot struct {
	x, z        float32
	takeoffOnly bool
	phase       pilotPhase
	ticks       int // inputs in this phase
	total       int // inputs this flight
	jumps       int
	rockets     int
	startY      float32
	started     bool
	best        float32 // closest distance so far, to notice a flight that gets nowhere
	bestAt      int
	alt         float32 // cruise height, refreshed every few inputs
}

type pilotPhase uint8

const (
	pilotTakeoff pilotPhase = iota
	pilotClimb
	pilotCruise
	pilotDescend
	pilotLand
)

var pilotPhaseNames = [...]string{"Taking off", "Climbing", "Cruising", "Descending", "Landing"}

const (
	pilotTakeoffPitch = -30
	pilotClimbPitch   = -40
	pilotClimbSpeed   = 25           // blocks/s: below this while climbing, fire a rocket
	pilotTakeoffRise  = 20           // .efly up climbs this many blocks, then hands over
	pilotMaxTicks     = 20 * 60 * 15 // 15 minutes
	pilotStuckTicks   = 20 * 30      // no progress for this long ends the flight
	pilotArrived      = 16           // touching down this close counts as arrived
	pilotClearance    = 12           // blocks kept above known terrain ahead
	pilotLookAhead    = 4            // terrain columns checked ahead, 16 blocks apart
	pilotFlareSink    = -0.4         // blocks per input of sink that make the landing flare
)

func (pl *elytraPilot) distance(feet mgl32.Vec3) float32 {
	return float32(math.Hypot(float64(pl.x-feet.X()), float64(pl.z-feet.Z())))
}

func (pl *elytraPilot) status(feet mgl32.Vec3) string {
	if pl.takeoffOnly {
		return "Taking off"
	}
	return fmt.Sprintf("%s to %d %d, %.0f blocks left", pilotPhaseNames[pl.phase], int(floorF(pl.x)), int(floorF(pl.z)), pl.distance(feet))
}

func (pl *elytraPilot) setPhase(ph pilotPhase) { pl.phase, pl.ticks = ph, 0 }

// bearingYaw is the Bedrock yaw that faces along (dx, dz): 0 = +Z, -90 = +X.
func bearingYaw(dx, dz float32) float32 {
	return float32(math.Atan2(float64(-dx), float64(dz)) * 180 / math.Pi)
}

// rocketsWord is "1 rocket" or "n rockets".
func rocketsWord(n int) string {
	if n == 1 {
		return "1 rocket"
	}
	return fmt.Sprintf("%d rockets", n)
}

func clampF(v, lo, hi float32) float32 { return max(lo, min(hi, v)) }

// steer sets this input's look, glide and rocket. It returns done and a message when the flight
// is over.
func (pl *elytraPilot) steer(m *Elytra, ctx Ctx, w *World, p *packet.PlayerAuthInput) (bool, string) {
	pl.total++
	pl.ticks++
	feet := m.feet(w)
	if !pl.started {
		pl.started, pl.startY, pl.best = true, feet.Y(), pl.distance(feet)
	}
	if pl.total > pilotMaxTicks {
		return true, "Elytra: gave up after 15 minutes in the air."
	}
	gliding := w.Self.Gliding
	dist := pl.distance(feet)
	yaw := p.Yaw
	if !pl.takeoffOnly {
		yaw = bearingYaw(pl.x-feet.X(), pl.z-feet.Z())
	}
	if pl.phase > pilotTakeoff && w.Self.OnGround && pl.ticks > 10 {
		if pl.takeoffOnly || dist <= pilotArrived {
			return true, fmt.Sprintf("Elytra: landed at %d %d (%s used).", int(floorF(feet.X())), int(floorF(feet.Z())), rocketsWord(pl.rockets))
		}
		return true, fmt.Sprintf("Elytra: touched down at %d %d, %.0f blocks short. .efly %d %d to go on.",
			int(floorF(feet.X())), int(floorF(feet.Z())), dist, int(floorF(pl.x)), int(floorF(pl.z)))
	}
	// The glide closed in the air (a swap, a hit): open it again.
	if pl.phase > pilotTakeoff && !gliding && !w.Self.OnGround && m.step().Y() < 0 {
		m.requestOpen(w, p)
	}

	if pl.phase == pilotTakeoff && gliding {
		pl.setPhase(pilotClimb)
	}
	switch pl.phase {
	case pilotTakeoff:
		setLook(p, pilotTakeoffPitch, yaw)
		switch {
		case w.Self.OnGround:
			if pl.ticks%20 == 1 {
				if pl.jumps >= 3 {
					return true, "Elytra: couldn't take off. Is there room above you, and are you wearing the elytra?"
				}
				pl.jumps++
				p.InputData.Set(packet.InputFlagStartJumping)
				p.InputData.Set(packet.InputFlagJumping)
			}
		case m.step().Y() < 0: // past the top of the jump, or already falling
			m.requestOpen(w, p)
		}

	case pilotClimb:
		target := pl.cruiseAlt(m, w, feet, yaw)
		if pl.takeoffOnly {
			target = pl.startY + pilotTakeoffRise
		}
		setLook(p, pilotClimbPitch, yaw)
		if gliding && m.speed(w) < pilotClimbSpeed {
			pl.fire(m, ctx, w, p)
		}
		if feet.Y() >= target-2 {
			if pl.takeoffOnly {
				return true, "Elytra: up and gliding. You have the controls."
			}
			pl.setPhase(pilotCruise)
		}

	case pilotCruise:
		alt := pl.cruiseAlt(m, w, feet, yaw)
		pitch := clampF((feet.Y()-alt)*2, -30, 20) // above the height: nose down; below: nose up
		if countItem(w, "firework_rocket") == 0 {
			pitch = max(pitch, elytraGlidePitch) // no thrust left: glide for distance
			pl.tellOnce(m, ctx, "dry", "Elytra: out of rockets, gliding the rest of the way.")
		}
		setLook(p, pitch, yaw)
		if gliding && pitch < 10 && m.speed(w) < float32(m.minSpeed.Value) {
			pl.fire(m, ctx, w, p)
		}
		if dist < pl.best-2 {
			pl.best, pl.bestAt = dist, pl.total
		} else if pl.total-pl.bestAt > pilotStuckTicks {
			return true, fmt.Sprintf("Elytra: not getting closer for 30 s, stopped %.0f blocks away. You have the controls.", dist)
		}
		if h, ok := heightAboveGround(w, feet, 128); dist < descentStart(h, ok) {
			pl.setPhase(pilotDescend)
		}

	case pilotDescend:
		h, ok := heightAboveGround(w, feet, 128)
		switch {
		case dist < 8 && (!ok || h > 12): // above the spot and still high: circle down
			setLook(p, 25, yaw+90)
		case !ok:
			setLook(p, 20, yaw)
		default:
			setLook(p, clampF(float32(math.Atan2(float64(h), float64(dist))*180/math.Pi), 10, 45), yaw)
		}
		if ok && h <= 6 {
			pl.setPhase(pilotLand)
		}

	case pilotLand:
		pitch := float32(5)
		if m.velocity().Y() < pilotFlareSink {
			pitch = elytraFlarePitch
		}
		setLook(p, pitch, yaw)
	}
	return false, ""
}

// descentStart is the distance from the target at which to start down: farther when higher.
func descentStart(height float32, known bool) float32 {
	if !known {
		height = 64
	}
	return height*1.5 + 24
}

// cruiseAlt is the cruise height: the setting, or higher where known terrain ahead rises toward
// it. Recomputed every few inputs; terrain in chunks not loaded yet counts as nothing.
func (pl *elytraPilot) cruiseAlt(m *Elytra, w *World, feet mgl32.Vec3, yaw float32) float32 {
	if pl.alt != 0 && pl.total%5 != 0 {
		return pl.alt
	}
	alt := float32(m.cruiseY.Value)
	rad := float64(yaw) * math.Pi / 180
	dx, dz := float32(-math.Sin(rad)), float32(math.Cos(rad))
	for i := 1; i <= pilotLookAhead; i++ {
		x, z := feet.X()+dx*float32(16*i), feet.Z()+dz*float32(16*i)
		if top, ok := topSolid(w, int32(floorF(x)), int32(floorF(z)), int32(floorF(max(alt, feet.Y())))+48, 160); ok {
			alt = max(alt, float32(top)+pilotClearance)
		}
	}
	pl.alt = alt
	return alt
}

// topSolid is the highest known solid block in the column at or below fromY, looking down depth
// blocks.
func topSolid(w *World, x, z, fromY int32, depth int) (int32, bool) {
	for y := fromY; y > fromY-int32(depth); y-- {
		if name, ok := w.Block(x, y, z); ok && isSolidGround(name) {
			return y, true
		}
	}
	return 0, false
}

// fire uses a rocket within the flight's rocket limit.
func (pl *elytraPilot) fire(m *Elytra, ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	if pl.rockets >= m.maxRockets.Value {
		pl.tellOnce(m, ctx, "limit", fmt.Sprintf("Elytra: used the %d-rocket limit, gliding from here.", m.maxRockets.Value))
		return
	}
	if m.fire(ctx, w, p) {
		pl.rockets++
	}
}

func (pl *elytraPilot) tellOnce(m *Elytra, ctx Ctx, key, msg string) {
	if !m.told[key] {
		m.told[key] = true
		_ = ctx.Say(msg)
	}
}
