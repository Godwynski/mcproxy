package hack

import (
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// noRockets gives the player blocks in place of the rockets.
func (s *flightSim) noRockets(blocks uint16) *flightSim {
	s.w.ItemNames[13] = "minecraft:cobblestone"
	s.w.Inventory[3] = item(13, blocks)
	return s
}

func TestEflyBuildsATowerWhenThereIsNoRocket(t *testing.T) {
	for name, tc := range map[string]struct {
		feet mgl32.Vec3
		lag  int
		set  func(*flightSim)
	}{
		"one stack":         {feet: mgl32.Vec3{0.5, 64, 0.5}},
		"off the centre":    {feet: mgl32.Vec3{-3.1, 64, 7.8}},
		"on sand":           {feet: mgl32.Vec3{0.5, 64, 0.5}, set: func(s *flightSim) { s.name = func(int32, int32) string { return "minecraft:sand" } }},
		"a slow connection": {feet: mgl32.Vec3{0.5, 64, 0.5}, lag: 4},
		"two stacks, one of them in the main inventory": {feet: mgl32.Vec3{0.5, 64, 0.5}, set: func(s *flightSim) {
			s.w.Inventory[3], s.w.Inventory[20] = item(13, 20), item(13, 30)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newFlightSim(t, tc.feet, flat).noRockets(64)
			if tc.lag > 0 {
				s.lag = tc.lag
			}
			if tc.set != nil {
				tc.set(s)
			}
			s.cmd("3000", "400")
			if !s.said("no rocket, so it first builds a tower to jump off, 48 blocks up. The tower stays there") {
				t.Fatalf("said %v", s.ctx.saidCopy())
			}
			s.run(100)
			if line, on := s.m.liveFlight(s.w); !on || line == "" || line[:len("Building a tower to jump off, ")] != "Building a tower to jump off, " {
				t.Errorf("status %q", line)
			}
			s.fly(20 * 60 * 6)
			if s.m.pilot != nil || s.from(3000.5, 400.5) > 6 || !s.said("Elytra: landed at") {
				t.Fatalf("ended %.0f blocks away at %v, %v", s.from(3000.5, 400.5), s.body.feet, s.ctx.saidCopy())
			}
			if len(s.placed) != elytraTowerHigh {
				t.Errorf("%d blocks used", len(s.placed))
			}
			if s.w.Self.HeldSlot != 0 {
				t.Errorf("the hand stayed on slot %d", s.w.Self.HeldSlot)
			}
			if len(s.hurt) > 0 || s.lowest < 3 {
				t.Errorf("hurt %v, flew %.1f above the ground", s.hurt, s.lowest)
			}
		})
	}
}

func TestEflyTowerIsMeasuredFromTheLandAhead(t *testing.T) {
	hill := func(x, _ int32) int32 {
		if x > 90 && x < 130 {
			return 80
		}
		return 64
	}
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, hill).noRockets(64)
	s.cmd("2000", "0") // 64 blocks reach 48 above the hill
	if s.m.pilot == nil || s.m.tower.top != 80+elytraTowerHigh {
		t.Fatalf("tower to %d, %v", s.m.tower.top, s.ctx.saidCopy())
	}
	s.fly(20 * 60 * 4)
	if s.from(2000.5, 0.5) > 6 || len(s.hurt) > 0 {
		t.Fatalf("ended at %v, hurt %v, %v", s.body.feet, s.hurt, s.ctx.saidCopy())
	}
	s = newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, hill).noRockets(63)
	s.cmd("2000", "0")
	if s.m.pilot != nil || !s.said("or 64 blocks") || !s.said("(you have 63)") {
		t.Fatalf("said %v", s.ctx.saidCopy())
	}
	s.cmd("-2000", "0") // flat that way
	if s.m.pilot == nil || s.m.tower.top != 64+elytraTowerHigh {
		t.Fatalf("tower to %d, %v", s.m.tower.top, s.ctx.saidCopy())
	}
}

func TestEflyTowerFreeFlightLeavesTheWayYouLook(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat).noRockets(64)
	s.cmd()
	s.run(400)
	s.yaw = 180 // north
	s.run(20 * 90)
	if s.m.pilot == nil || !s.glide || s.body.feet[2] > -500 {
		t.Fatalf("at %v, gliding %v, %v", s.body.feet, s.glide, s.ctx.saidCopy())
	}
}

func TestEflyTowerStopsAndGoesOn(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat).noRockets(64)
	s.cmd("2000", "0")
	for s.body.feet[1] < 80 {
		if s.run(1); s.tick > 2000 {
			t.Fatalf("no tower: %v", s.body.feet)
		}
	}
	s.cmd("land") // there is nothing to land from yet
	if s.m.pilot != nil || !s.said("stopped on a tower 1") || !s.said("start again here to go on with it") {
		t.Fatalf("said %v", s.ctx.saidCopy())
	}
	s.run(60)
	if s.body.feet[1] < 79 || s.w.Self.HeldSlot != 0 {
		t.Fatalf("at %v with slot %d in hand", s.body.feet, s.w.Self.HeldSlot)
	}
	s.cmd("2000", "0")
	s.fly(20 * 60 * 4)
	if len(s.placed) != elytraTowerHigh || s.from(2000.5, 0.5) > 6 {
		t.Fatalf("%d blocks used, ended at %v, %v", len(s.placed), s.body.feet, s.ctx.saidCopy())
	}
}

func TestEflyTowerWhereBlocksAreRefused(t *testing.T) {
	above := func(y int32) func(*flightSim) {
		return func(s *flightSim) { s.noPlace = func(p miner.Pos) bool { return p.Y >= y } }
	}
	t.Run("from the start", func(t *testing.T) { // a claim, say
		s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat).noRockets(64)
		above(0)(s)
		s.cmd("2000", "0")
		s.fly(2000)
		if s.m.pilot != nil || !s.said("no block can be placed here, stopped 0 blocks up") || s.w.Self.HeldSlot != 0 {
			t.Fatalf("said %v, slot %d", s.ctx.saidCopy(), s.w.Self.HeldSlot)
		}
	})
	t.Run("high enough already", func(t *testing.T) { // the build limit
		s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat).noRockets(64)
		above(64 + 42)(s)
		s.cmd("2000", "0")
		s.fly(20 * 60 * 4)
		if s.from(2000.5, 0.5) > 6 || len(s.placed) != 42 || len(s.hurt) > 0 {
			t.Fatalf("ended at %v after %d blocks, hurt %v, %v", s.body.feet, len(s.placed), s.hurt, s.ctx.saidCopy())
		}
	})
	t.Run("blocks used up", func(t *testing.T) { // dropped or used on the way
		s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat).noRockets(64)
		s.cmd("2000", "0")
		s.run(120)
		s.w.Inventory[3] = protocol.ItemInstance{}
		s.fly(2000)
		if s.m.pilot != nil || !s.said("no block can be placed here, stopped") {
			t.Fatalf("said %v", s.ctx.saidCopy())
		}
	})
}

func TestEflyKnockedOffTheTowerOpensTheElytra(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat).noRockets(64)
	s.cmd("2000", "0")
	for s.body.feet[1] < 100 {
		if s.run(1); s.tick > 3000 {
			t.Fatalf("no tower: %v", s.body.feet)
		}
	}
	for _, b := range []*puppetBody{&s.body, &s.client.body, &s.m.pilot.pup.body} { // a phantom hits
		b.vel, b.onGround = mgl32.Vec3{0.6, 0.4, 0}, false
	}
	s.fly(20 * 60 * 4)
	if s.from(2000.5, 0.5) > 6 || len(s.hurt) > 0 {
		t.Fatalf("ended at %v, hurt %v, %v", s.body.feet, s.hurt, s.ctx.saidCopy())
	}
}

func TestEflyTowerFromTheEdgeOfABlock(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{5.2, 64, 0.5}, func(x, _ int32) int32 {
		if x >= 5 {
			return 58
		}
		return 64
	}).noRockets(64)
	s.cmd("2000", "0")
	s.fly(20 * 60 * 4)
	if len(s.placed) != elytraTowerHigh || s.from(2000.5, 0.5) > 6 || len(s.hurt) > 0 {
		t.Fatalf("%d blocks used, ended at %v, hurt %v, %v", len(s.placed), s.body.feet, s.hurt, s.ctx.saidCopy())
	}
}

// Asked for in the middle of a fall that is too short to fly from, without a rocket.
func TestEflyTowerAfterAShortFall(t *testing.T) {
	for name, tc := range map[string]struct {
		height float32
		blocks uint16
	}{"a jump": {65.2, 64}, "a hop": {64.3, 64}, "a ledge": {68, 64}, "a jump without blocks": {65.2, 10}} {
		t.Run(name, func(t *testing.T) {
			blocks := tc.blocks
			s := newFlightSim(t, mgl32.Vec3{0.5, tc.height, 0.5}, flat).noRockets(blocks)
			s.body.onGround, s.w.Self.OnGround = false, false
			s.run(1)
			s.cmd("2000", "0")
			if blocks < elytraTowerHigh {
				s.run(60)
				if s.m.pilot != nil || !s.said("or 48 blocks of stone") || !s.said("(you have 10)") {
					t.Fatalf("said %v", s.ctx.saidCopy())
				}
				return
			}
			s.fly(20 * 60 * 4)
			if len(s.placed) != elytraTowerHigh || s.from(2000.5, 0.5) > 6 || len(s.hurt) > 0 {
				t.Fatalf("%d blocks used, ended at %v, hurt %v, %v", len(s.placed), s.body.feet, s.hurt, s.ctx.saidCopy())
			}
		})
	}
}

func TestEflyTowerWaitsForTheGroundToLoad(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat).noRockets(64)
	at := s.w.BlockAt
	s.w.BlockAt = func(int32, int32, int32) (string, bool) { return "", false }
	s.cmd("2000", "0")
	if s.m.pilot != nil || !s.said("has not loaded yet") {
		t.Fatalf("said %v", s.ctx.saidCopy())
	}
	s.w.BlockAt = at
	s.cmd("2000", "0")
	if s.m.pilot == nil {
		t.Fatalf("said %v", s.ctx.saidCopy())
	}
}
