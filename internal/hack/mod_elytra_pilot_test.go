package hack

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// groundRig is an elytra rig standing on a flat stone floor at y 63 (feet at 64), far below
// the default cruise height, everywhere within 300 blocks along +X.
func groundRig(t *testing.T) *elytraRig {
	r := newElytraRig(t)
	r.feet = mgl32.Vec3{0.5, 64, 0.5}
	base := r.w.BlockAt
	r.w.BlockAt = func(x, y, z int32) (string, bool) {
		if b, ok := r.blocks[[3]int32{x, y, z}]; ok {
			return b, true
		}
		if y == 63 {
			return "minecraft:stone", true
		}
		return base(x, y, z)
	}
	r.input(r.feet, 0, packet.InputFlagVerticalCollision)
	return r
}

func TestEflyRefusesFlightsThatCannotWork(t *testing.T) {
	for name, set := range map[string]func(*elytraRig){
		"nether":     func(r *elytraRig) { r.w.Self.Dimension = 1 },
		"no rockets": func(r *elytraRig) { r.w.Inventory[3] = protocol.ItemInstance{} },
		"no elytra":  func(r *elytraRig) { r.w.Armour[1] = protocol.ItemInstance{} },
		"dead":       func(r *elytraRig) { r.w.Self.Dead = true },
	} {
		r := groundRig(t)
		set(r)
		r.cmd("200", "0")
		if r.m.pilot != nil {
			t.Errorf("%s: a flight started", name)
		}
	}
	r := groundRig(t)
	r.w.Self.Dimension = 1
	r.cmd("up")
	if r.m.pilot == nil {
		t.Fatal(".efly up should still take off in the Nether")
	}
}

func TestEflyFliesToThePlaceAndLands(t *testing.T) {
	r := groundRig(t)
	r.m.setEnabled(false)
	r.cmd("600", "~")
	if !r.m.Enabled() || r.m.pilot == nil || !r.said("flying to 600 0") {
		t.Fatalf("flight not started: enabled %v, said %v", r.m.Enabled(), r.ctx.saidCopy())
	}
	if _, running := r.m.liveFlight(r.w); !running {
		t.Fatal("the flight should show as a running job")
	}

	// Take off: jump from the ground, open once falling.
	in := r.input(r.feet, 0, packet.InputFlagVerticalCollision)
	if !in.InputData.Load(packet.InputFlagJumping) || in.Yaw != -90 {
		t.Fatalf("on the ground it should jump facing +X (yaw -90), got jump %v yaw %v", in.InputData.Load(packet.InputFlagJumping), in.Yaw)
	}
	r.input(r.feet.Add(mgl32.Vec3{0, 0.4, 0}), 0)
	if in = r.input(r.feet.Add(mgl32.Vec3{0, -0.1, 0}), 0); !opens(in) {
		t.Fatal("past the top of the jump it should open the elytra")
	}

	// Climb on rockets toward the cruise height.
	r.serverGlide(true)
	ins := r.glide(5, mgl32.Vec3{0.3, 0.3, 0}, 0)
	if ins[0].Pitch != pilotClimbPitch || r.m.pilot.phase != pilotClimb || countRockets(ins) != 1 {
		t.Fatalf("climb: pitch %v phase %d rockets %d", ins[0].Pitch, r.m.pilot.phase, countRockets(ins))
	}
	r.input(mgl32.Vec3{20, 159, 0.5}, 0)
	if r.m.pilot.phase != pilotCruise {
		t.Fatalf("at the cruise height the phase is %d", r.m.pilot.phase)
	}

	// Cruise: nose down above the height, up below it.
	if in = r.input(mgl32.Vec3{22, 170, 0.5}, 0); in.Pitch <= 0 {
		t.Fatalf("10 above cruise height: pitch %v, want nose down", in.Pitch)
	}
	if in = r.input(mgl32.Vec3{24, 150, 0.5}, 0); in.Pitch >= 0 {
		t.Fatalf("10 below cruise height: pitch %v, want nose up", in.Pitch)
	}

	// Close enough for the height: descend toward the spot, then flare and land.
	r.input(mgl32.Vec3{480, 160, 0.5}, 0)
	if r.m.pilot.phase != pilotDescend {
		t.Fatalf("120 blocks out at 96 up the phase is %d, want descending", r.m.pilot.phase)
	}
	if in = r.input(mgl32.Vec3{482, 158, 0.5}, 0); in.Pitch < 10 || in.Pitch > 45 {
		t.Fatalf("descending pitch %v", in.Pitch)
	}
	r.input(mgl32.Vec3{596, 68, 0.5}, 0)
	if r.m.pilot.phase != pilotLand {
		t.Fatalf("4 blocks up the phase is %d, want landing", r.m.pilot.phase)
	}
	if in = r.input(mgl32.Vec3{597, 67.2, 0.5}, 0); in.Pitch != elytraFlarePitch {
		t.Fatalf("sinking fast just above the ground: pitch %v, want the flare", in.Pitch)
	}
	r.serverGlide(false)
	for range 12 {
		r.input(mgl32.Vec3{598, 64, 0.5}, 0, packet.InputFlagVerticalCollision)
	}
	if r.m.pilot != nil || !r.said("landed at 598 0 (1 rocket used)") {
		t.Fatalf("should have landed: pilot %v, said %v", r.m.pilot != nil, r.ctx.saidCopy())
	}
}

func TestEflyUpClimbsAndHandsOver(t *testing.T) {
	r := groundRig(t)
	r.cmd("up")
	r.input(r.feet, 0, packet.InputFlagVerticalCollision)
	r.input(r.feet.Add(mgl32.Vec3{0, 0.4, 0}), 0)
	r.input(r.feet.Add(mgl32.Vec3{0, -0.1, 0}), 0)
	r.serverGlide(true)
	for range 30 {
		in := r.input(r.feet.Add(mgl32.Vec3{0.5, 1, 0}), 0)
		if in.Yaw != -90 {
			t.Fatalf("take-off only must keep the player's heading, got yaw %v", in.Yaw)
		}
		if r.m.pilot == nil {
			break
		}
	}
	if r.m.pilot != nil || !r.said("up and gliding") {
		t.Fatalf("should hand over about 20 blocks up (at %.1f): said %v", r.feet.Y(), r.ctx.saidCopy())
	}
}

func TestEflyStopsWhenItGetsNowhere(t *testing.T) {
	r := groundRig(t)
	r.input(mgl32.Vec3{0.5, 160, 0.5}, 0)
	r.serverGlide(true)
	r.cmd("500", "0")
	for i := 0; i < pilotStuckTicks+40 && r.m.pilot != nil; i++ {
		r.input(mgl32.Vec3{0.5 + float32(i%2), 160, 0.5}, 0) // circling in place
	}
	if r.m.pilot != nil || !r.said("not getting closer") {
		t.Fatalf("a flight that gets nowhere should stop: said %v", r.ctx.saidCopy())
	}
}

func TestEflyStopAndTouchdownShort(t *testing.T) {
	r := groundRig(t)
	r.input(mgl32.Vec3{0.5, 160, 0.5}, 0)
	r.serverGlide(true)
	r.cmd("500", "0")
	r.cmd("stop")
	if r.m.pilot != nil || !r.said("flight stopped") {
		t.Fatal(".efly stop should end the flight")
	}

	r.cmd("500", "0")
	r.input(mgl32.Vec3{2, 160, 0.5}, 0)
	r.serverGlide(false)
	for range 12 {
		r.input(mgl32.Vec3{100, 64, 0.5}, 0, packet.InputFlagVerticalCollision)
	}
	if r.m.pilot != nil || !r.said("blocks short") {
		t.Fatalf("landing far away should say how short: %v", r.ctx.saidCopy())
	}
}

func TestEflyRocketLimit(t *testing.T) {
	r := groundRig(t)
	r.m.maxRockets.Value = 2
	r.input(mgl32.Vec3{0.5, 70, 0.5}, 0)
	r.serverGlide(true)
	r.cmd("500", "0")
	n := countRockets(r.glide(200, mgl32.Vec3{0.1, 0.05, 0}, 0))
	if n != 2 || !r.said("2-rocket limit") {
		t.Fatalf("fired %d rockets with a limit of 2", n)
	}
}

func TestCruiseHeightRisesOverTerrainAhead(t *testing.T) {
	r := groundRig(t)
	pl := &elytraPilot{}
	feet := mgl32.Vec3{0.5, 160, 0.5}
	if alt := pl.cruiseAlt(r.m, r.w, feet, -90); alt != 160 {
		t.Fatalf("flat land: cruise at %v, want the setting 160", alt)
	}
	r.blocks[[3]int32{32, 190, 0}] = "minecraft:stone" // a peak 32 blocks ahead
	pl.alt = 0
	if alt := pl.cruiseAlt(r.m, r.w, feet, -90); alt != 190+pilotClearance {
		t.Fatalf("peak at 190 ahead: cruise at %v, want %d", alt, 190+pilotClearance)
	}
}

func TestBearingYaw(t *testing.T) {
	for _, c := range []struct{ dx, dz, want float32 }{{1, 0, -90}, {-1, 0, 90}, {0, 1, 0}, {0, -1, 180}} {
		if got := bearingYaw(c.dx, c.dz); math.Abs(float64(wrapYaw(got-c.want))) > 0.01 {
			t.Errorf("bearingYaw(%v, %v) = %v, want %v", c.dx, c.dz, got, c.want)
		}
	}
}

func TestLiveStateShowsTheFlight(t *testing.T) {
	r := groundRig(t)
	mgr := NewManager(r.ctx, r.w, "", []Module{r.m})
	r.input(mgl32.Vec3{0.5, 160, 0.5}, 0)
	r.serverGlide(true)
	r.cmd("300", "0")
	s := mgr.LiveState()
	if !containsStr(s.Jobs, "elytra") || s.Elytra == "" {
		t.Fatalf("live state jobs %v, elytra %q", s.Jobs, s.Elytra)
	}
	r.cmd("stop")
	if s = mgr.LiveState(); containsStr(s.Jobs, "elytra") {
		t.Fatal("a stopped flight still shows as running")
	}
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
