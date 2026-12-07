package hack

import (
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// partialClient models the live client: each MovePlayer(Reset) turns the camera only `gain` of the way.
type partialClient struct {
	yaw  float32
	gain float32
	seen int
}

func (c *partialClient) apply(ctx *fakeCtx) {
	for ; c.seen < len(ctx.toClient); c.seen++ {
		if mp, ok := ctx.toClient[c.seen].(*packet.MovePlayer); ok {
			c.yaw = wrapYaw(c.yaw + c.gain*wrapYaw(mp.Yaw-c.yaw))
		}
	}
}

func runServo(t *testing.T, start, want, gain float32, ticks int) (final float32, sends int, settledAt int) {
	t.Helper()
	ctx := &fakeCtx{}
	w := testWorld()
	c := &partialClient{yaw: start, gain: gain}
	var s yawServo
	s.aim(want, 0)
	settledAt = -1
	for tick := 1; tick <= ticks; tick++ {
		if err := s.track(ctx, w, c.yaw, uint64(tick)); err <= yawServoTolDeg && settledAt < 0 {
			settledAt = tick
		}
		c.apply(ctx)
	}
	return c.yaw, len(sentTo[*packet.MovePlayer](ctx.toClient)), settledAt
}

func TestYawServoConvergesDespitePartialClientTurns(t *testing.T) {
	cases := []struct {
		name              string
		start, want, gain float32
	}{
		{"quarter turn, nominal gain", 0, 90, 0.65},
		{"quarter turn, low gain", 0, 90, 0.61},
		{"quarter turn, high gain", 0, 90, 0.69},
		{"about-face across wrap", 170, -90, 0.65},
		{"half turn", 0, 180, 0.65},
		{"negative direction", 0, -90, 0.63},
		{"full gain client", 0, 90, 1.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			final, sends, settled := runServo(t, tc.start, tc.want, tc.gain, 60)
			if yawAngleDiff(final, tc.want) > yawServoTolDeg {
				t.Fatalf("final yaw %.1f, want within %d° of %.0f (sends=%d)", final, yawServoTolDeg, tc.want, sends)
			}
			if settled < 0 || settled > 25 {
				t.Fatalf("settled at tick %d, want <= 25", settled)
			}
			if sends > yawServoMaxTries {
				t.Fatalf("sent %d corrections, want <= %d", sends, yawServoMaxTries)
			}
		})
	}
}

func TestYawServoDoesNothingWhenAlignedOrInactive(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	var s yawServo
	if got := s.track(ctx, w, 45, 1); got != 0 || len(ctx.toClient) != 0 {
		t.Fatalf("inactive servo: err=%v sent=%d, want 0/0", got, len(ctx.toClient))
	}
	s.aim(90, 0)
	if got := s.track(ctx, w, 88, 2); got != 2 || len(ctx.toClient) != 0 {
		t.Fatalf("aligned servo: err=%v sent=%d, want 2/0", got, len(ctx.toClient))
	}
	s.stop()
	if s.track(ctx, w, 0, 3) != 0 || len(ctx.toClient) != 0 {
		t.Fatalf("stopped servo must not send")
	}
}

func TestYawServoRespectsGapAndBacksOffWhenIgnored(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	var s yawServo
	s.aim(90, 0)
	// Client ignores every packet: yaw stays 0.
	for tick := uint64(1); tick <= 2; tick++ {
		s.track(ctx, w, 0, tick)
	}
	if n := len(ctx.toClient); n != 1 {
		t.Fatalf("sent %d packets in 2 ticks, want 1 (waits for a response)", n)
	}
	tick := uint64(3)
	for ; len(ctx.toClient) < yawServoMaxTries; tick++ {
		s.track(ctx, w, 0, tick)
		if tick > 200 {
			t.Fatalf("never reached %d tries", yawServoMaxTries)
		}
	}
	last := tick - 1
	for ; tick < last+yawServoBackoff; tick++ {
		s.track(ctx, w, 0, tick)
	}
	if n := len(ctx.toClient); n != yawServoMaxTries {
		t.Fatalf("sent %d packets during backoff, want %d", n, yawServoMaxTries)
	}
	s.track(ctx, w, 0, last+yawServoBackoff)
	if n := len(ctx.toClient); n != yawServoMaxTries+1 {
		t.Fatalf("no retry after backoff: sent %d", n)
	}
}

func TestYawServoClampsLargeTurnsToKeepDirection(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	var s yawServo
	s.aim(-100, 0) // error from 0 is -100: wanted turn -153.8, under the clamp
	s.track(ctx, w, 0, 1)
	s2 := yawServo{}
	s2.aim(179, 0) // error +179 -> 275 requested, clamped to +170
	s2.track(ctx, w, 0, 1)
	moves := sentTo[*packet.MovePlayer](ctx.toClient)
	if len(moves) != 2 {
		t.Fatalf("sent %d, want 2", len(moves))
	}
	if yawAngleDiff(moves[0].Yaw, wrapYaw(-100/yawServoGain)) > 0.01 {
		t.Fatalf("first command %.2f, want %.2f", moves[0].Yaw, wrapYaw(-100/yawServoGain))
	}
	if moves[1].Yaw != yawServoMaxCmd {
		t.Fatalf("clamped command %.2f, want %d", moves[1].Yaw, yawServoMaxCmd)
	}
}

func TestWrapYaw(t *testing.T) {
	for _, tc := range []struct{ in, want float32 }{
		{0, 0}, {180, 180}, {-180, 180}, {190, -170}, {-190, 170}, {540, 180}, {-450, -90},
	} {
		if got := wrapYaw(tc.in); got != tc.want {
			t.Errorf("wrapYaw(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// easingClient models the observed live behaviour: a Reset starts easing toward (gain of) the requested
// turn after `latency` ticks, spread over `ease` ticks; a newer packet restarts from the current yaw.
type easingClient struct {
	yaw, gain     float32
	latency, ease int
	seen          int
	pending       []easingCmd
	from, to      float32
	start, end    int
}

type easingCmd struct {
	yaw float32
	at  int
}

func (c *easingClient) advance(ctx *fakeCtx, tick int) {
	for ; c.seen < len(ctx.toClient); c.seen++ {
		if mp, ok := ctx.toClient[c.seen].(*packet.MovePlayer); ok {
			c.pending = append(c.pending, easingCmd{mp.Yaw, tick + c.latency})
		}
	}
	for len(c.pending) > 0 && c.pending[0].at <= tick {
		cmd := c.pending[0]
		c.pending = c.pending[1:]
		c.from = c.yaw
		c.to = wrapYaw(c.yaw + c.gain*wrapYaw(cmd.yaw-c.yaw))
		c.start, c.end = tick, tick+c.ease
	}
	if c.end > c.start && tick <= c.end {
		f := float32(tick-c.start) / float32(c.end-c.start)
		c.yaw = wrapYaw(c.from + f*wrapYaw(c.to-c.from))
	}
}

func TestYawServoConvergesWithLatencyAndEasing(t *testing.T) {
	for _, tc := range []struct {
		name          string
		gain          float32
		latency, ease int
		start, want   float32
	}{
		{"full gain, 1 tick late, 3 tick ease", 1.0, 1, 3, 0, 90},
		{"0.65 gain, 2 ticks late, 4 tick ease", 0.65, 2, 4, 92.9, 0},
		{"0.97 gain, 3 ticks late, 2 tick ease", 0.97, 3, 2, 0, -90},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &fakeCtx{}
			w := testWorld()
			c := &easingClient{yaw: tc.start, gain: tc.gain, latency: tc.latency, ease: tc.ease}
			var s yawServo
			s.aim(tc.want, 0)
			for tick := 1; tick <= 80; tick++ {
				s.track(ctx, w, c.yaw, uint64(tick))
				c.advance(ctx, tick)
			}
			sends := len(sentTo[*packet.MovePlayer](ctx.toClient))
			if yawAngleDiff(c.yaw, tc.want) > yawServoTolDeg {
				t.Fatalf("final yaw %.1f, want within %d° of %.0f (sends=%d)", c.yaw, yawServoTolDeg, tc.want, sends)
			}
			if sends > 5 {
				t.Fatalf("needed %d corrections, want <= 5 (no oscillation)", sends)
			}
			if tc.gain != 1.0 && yawAngleDiff(s.currentGain(), tc.gain) > 0.15 {
				t.Fatalf("learned gain %.2f, want ≈ %.2f", s.currentGain(), tc.gain)
			}
		})
	}
}

func TestPursuitYawSteersOntoCorridorCentre(t *testing.T) {
	east := miner.Step{Feet: miner.Pos{X: 201, Y: -58, Z: 205}, Dir: miner.Pos{X: 1}}
	cases := []struct {
		name string
		feet mgl32.Vec3
		want float32
	}{
		{"centred heads straight east", mgl32.Vec3{200.5, -58, 205.5}, -90},
		// Live stuck case: z=205.70 is 0.2 south of the centre line, so aim a little north (toward -Z).
		{"south of centre aims north-east", mgl32.Vec3{200.5, -58, 205.7}, -95},
		{"north of centre aims south-east", mgl32.Vec3{200.5, -58, 205.2}, -80},
		{"far off clamps to 30°", mgl32.Vec3{201.9, -58, 207.9}, -120},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pursuitYaw(tc.feet, east); got != tc.want {
				t.Fatalf("pursuitYaw = %v, want %v", got, tc.want)
			}
		})
	}
	// Heading south (+Z, yaw 0): east of centre (larger x) must aim west (positive yaw).
	south := miner.Step{Feet: miner.Pos{X: 200, Y: -58, Z: 206}, Dir: miner.Pos{Z: 1}}
	if got := pursuitYaw(mgl32.Vec3{200.8, -58, 205.5}, south); got <= 0 || got > pursuitMaxDevDeg {
		t.Fatalf("pursuitYaw south, east of centre = %v, want small positive (toward -X)", got)
	}
	if got := pursuitYaw(mgl32.Vec3{200.5, -58, 205.5}, south); got != 0 {
		t.Fatalf("centred heading south = %v, want 0", got)
	}
}

func TestWalkYawTolIsTightForStepUps(t *testing.T) {
	m := NewDiamondMiner()
	if got := m.walkYawTol(); got != minerWalkYawTolDeg {
		t.Fatalf("no plan: tol=%v, want %v", got, minerWalkYawTolDeg)
	}
	m.plan = miner.Plan{Steps: []miner.Step{{Kind: miner.Flat}, {Kind: miner.Up}}}
	m.stepIdx = 0
	if got := m.walkYawTol(); got != minerWalkYawTolDeg {
		t.Fatalf("flat step: tol=%v, want %v", got, minerWalkYawTolDeg)
	}
	m.stepIdx = 1
	if got := m.walkYawTol(); got != minerStepUpYawTolDeg {
		t.Fatalf("up step: tol=%v, want %v", got, minerStepUpYawTolDeg)
	}
}
