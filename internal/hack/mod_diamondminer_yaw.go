package hack

import (
	"log/slog"
	"math"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
)

// Closed-loop yaw servo. Live tests 2026-11-26 (BDS 1.26.66, MuMu touch client): the client ignores
// MoveModeRotation for itself; a MovePlayer(MoveModeReset) turns the local camera, but it eases in over a
// few ticks, a newer packet restarts the easing, and the applied fraction varied between runs (~0.6-1.0).
// So: send one correction, wait until the yaw the client reports in PlayerAuthInput has moved and settled,
// learn the applied fraction (gain), and correct again until the error is within tolerance.

const (
	yawServoGain        = 0.8 // initial gain estimate; learned per session afterwards
	yawServoTolDeg      = 3   // close enough: 1-wide tunnels absorb a few degrees
	yawServoStableTicks = 2   // reported yaw unchanged this many ticks = settled
	yawServoMaxWait     = 10  // ticks before correcting even if the client never responded
	yawServoMaxTries    = 8   // per target; then back off
	yawServoBackoff     = 40  // ticks to wait after MaxTries before trying again
	yawServoMaxCmd      = 170 // max commanded turn per packet (keeps wrap direction unambiguous)
	yawServoMinGain     = 0.4
	yawServoMaxGain     = 1.2
)

type yawServo struct {
	active bool
	want   float32
	pitch  float32

	sent     bool
	lastSend uint64
	sendObs  float32 // reported yaw when the last correction was sent
	sendCmd  float32 // yaw that correction asked for
	tries    int

	lastTick uint64
	lastObs  float32
	stable   int // consecutive ticks with an unchanged reported yaw

	gain float32 // learned fraction of a commanded turn the client applies; 0 = initial estimate
}

// aim sets the target yaw. Re-aiming at the same target keeps the retry state; the gain is kept.
func (s *yawServo) aim(want, pitch float32) {
	want = wrapYaw(want)
	if s.active && yawAngleDiff(s.want, want) < 0.5 {
		return
	}
	*s = yawServo{active: true, want: want, pitch: pitch, gain: s.gain}
}

func (s *yawServo) stop() { *s = yawServo{gain: s.gain} }

func (s *yawServo) currentGain() float32 {
	if s.gain == 0 {
		return yawServoGain
	}
	return s.gain
}

// track compares the client-reported yaw with the target and sends a correction when due.
// It may be called more than once per tick. Returns the absolute remaining error (0 when inactive).
func (s *yawServo) track(ctx Ctx, w *World, observed float32, tick uint64) float32 {
	if !s.active {
		return 0
	}
	if tick != s.lastTick {
		if yawAngleDiff(observed, s.lastObs) < 0.3 {
			s.stable++
		} else {
			s.stable = 0
		}
		s.lastTick, s.lastObs = tick, observed
	}
	e := wrapYaw(s.want - observed)
	abs := e
	if abs < 0 {
		abs = -abs
	}
	if abs <= yawServoTolDeg {
		s.tries = 0
		return abs
	}
	if s.sent {
		if s.tries >= yawServoMaxTries {
			if tick < s.lastSend+yawServoBackoff {
				return abs
			}
			s.tries = 0
		} else {
			responded := yawAngleDiff(observed, s.sendObs) > 0.5
			settled := responded && s.stable >= yawServoStableTicks
			if !settled && tick < s.lastSend+yawServoMaxWait {
				return abs
			}
		}
		if d := wrapYaw(s.sendCmd - s.sendObs); d > 5 || d < -5 {
			if m := wrapYaw(observed-s.sendObs) / d; m > 0.3 && m < 1.5 {
				g := 0.5*s.currentGain() + 0.5*m
				if g < yawServoMinGain {
					g = yawServoMinGain
				} else if g > yawServoMaxGain {
					g = yawServoMaxGain
				}
				s.gain = g
			}
		}
	}
	turn := e / s.currentGain()
	if turn > yawServoMaxCmd {
		turn = yawServoMaxCmd
	} else if turn < -yawServoMaxCmd {
		turn = -yawServoMaxCmd
	}
	cmd := wrapYaw(observed + turn)
	slog.Debug("yaw servo", "want", s.want, "observed", observed, "cmd", cmd, "gain", s.currentGain(), "try", s.tries+1, "tick", tick)
	_ = rotateClient(ctx, w, cmd, s.pitch)
	s.sent, s.lastSend, s.sendObs, s.sendCmd = true, tick, observed, cmd
	s.tries++
	s.stable = 0
	return abs
}

// wrapYaw maps any angle to (-180, 180].
func wrapYaw(a float32) float32 {
	for a > 180 {
		a -= 360
	}
	for a <= -180 {
		a += 360
	}
	return a
}

const (
	minerWalkYawTolDeg   = 20  // hold forward only once the heading is this close
	minerTurnSettleTicks = 6   // after releasing forward, wait for the device release before turning
	minerStepUpYawTolDeg = 6   // step-ups: walk only when nearly square to the block (auto-jump)
	minerMinTouchDrag    = 0.3 // joystick drag that actually walks on MuMu (live 2026-11-26)
)

const (
	pursuitLookahead = 1.0 // blocks beyond the next cell's centre
	pursuitMaxDevDeg = 30
	pursuitQuantDeg  = 5 // coarse steps so the servo isn't re-aimed every tick
)

// pursuitYaw aims at a point just past the centre of the next step cell instead of straight along the
// step direction. Live 2026-11-26: after walking along a tunnel the player stops off-centre (e.g. z=.70),
// and its 0.6-wide box then catches the corner of a 1-wide side opening. Aiming at the centre line makes
// Bedrock slide the player along the wall into the opening. Clamped and quantised around the cardinal.
func pursuitYaw(feet mgl32.Vec3, step miner.Step) float32 {
	card := cardinalYaw(step.Dir.X, step.Dir.Z)
	tx := float32(step.Feet.X) + 0.5 + float32(step.Dir.X)*pursuitLookahead
	tz := float32(step.Feet.Z) + 0.5 + float32(step.Dir.Z)*pursuitLookahead
	dx, dz := float64(tx-feet.X()), float64(tz-feet.Z())
	if dx*dx+dz*dz < 1e-6 {
		return card
	}
	dev := float64(wrapYaw(float32(math.Atan2(-dx, dz)*180/math.Pi) - card))
	dev = math.Max(-pursuitMaxDevDeg, math.Min(pursuitMaxDevDeg, dev))
	dev = math.Round(dev/pursuitQuantDeg) * pursuitQuantDeg
	return wrapYaw(card + float32(dev))
}
