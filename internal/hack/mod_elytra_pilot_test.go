package hack

import (
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// flightSim is a flight end to end: a client that predicts its own movement and obeys corrections, the
// Elytra module in between, and a server that simulates the inputs by the measured rules (glide_test.go
// holds the formulas against recordings of the real one).
type flightSim struct {
	t    *testing.T
	w    *World
	m    *Elytra
	ctx  *fakeCtx
	rng  *rand.Rand
	tick uint64
	land func(x, z int32) int32 // height of the ground
	name func(x, z int32) string

	pitch, yaw float32 // where the player looks
	client     *puppet
	prev, step mgl32.Vec3
	push       []int   // rockets at the last ticks
	jolt       float32 // hardest change of the client's movement from one tick to the next
	lag        int     // ticks each way

	body        puppetBody
	glide       bool
	jumped      uint64
	rockets     []flightRocket
	rid         uint64
	refuse      bool               // the server never opens the elytra
	placed      map[miner.Pos]bool // blocks put down, on the server
	seen        map[miner.Pos]bool // and those that the game and the proxy know of
	noPlace     func(miner.Pos) bool
	inbox       []*packet.PlayerAuthInput
	outbox      [][]packet.Packet
	corrections int
	corrected   uint64
	hurt        []string
	lowest      float32 // closest to the ground in full flight
	highest     float32
	path        float32
	worn        int
}

func flat(int32, int32) int32 { return 64 }

const void = -1000 // a height for land that is not there

func newFlightSim(t *testing.T, feet mgl32.Vec3, land func(x, z int32) int32) *flightSim {
	w := testWorld()
	w.ItemNames[idElElytra], w.ItemNames[idElRocket] = "minecraft:elytra", "minecraft:firework_rocket"
	w.Armour[1] = item(idElElytra, 1)
	w.Inventory[0], w.Inventory[3] = item(11, 1), item(idElRocket, 16)
	s := &flightSim{t: t, w: w, m: NewElytra(), ctx: &fakeCtx{}, rng: rand.New(rand.NewSource(1)), land: land, lag: 1, lowest: 999, rid: 100,
		name: func(int32, int32) string { return "minecraft:grass_block" }, placed: map[miner.Pos]bool{}, seen: map[miner.Pos]bool{}}
	w.BlockAt = func(x, y, z int32) (string, bool) {
		top := s.land(x, z)
		if dx, dz := float32(x)-s.body.feet[0], float32(z)-s.body.feet[2]; dx*dx+dz*dz > 200*200 {
			return "", false // not loaded
		}
		switch {
		case s.seen[miner.Pos{X: x, Y: y, Z: z}]:
			return "minecraft:cobblestone", true
		case top == void:
			return "minecraft:air", true
		case y == top-1:
			return s.name(x, z), true
		case y < top:
			return "minecraft:stone", true
		}
		return "minecraft:air", true
	}
	s.body = puppetBody{feet: feet, onGround: feet[1] <= float32(land(int32(floorF(feet[0])), int32(floorF(feet[2]))))}
	if s.body.onGround {
		s.body.vel[1] = -puppetGravity * puppetDrag
	}
	s.client = newPuppet()
	s.client.engage(w, feet.Add(mgl32.Vec3{0, EyeHeight, 0}), 0)
	s.client.flying = true
	s.prev, s.yaw = feet, -90
	s.m.setEnabled(true)
	if err := s.m.OnEnable(s.ctx, w); err != nil {
		t.Fatal(err)
	}
	s.run(3)
	return s
}

// gliding puts the player in the air with the elytra open.
func (s *flightSim) gliding(vel mgl32.Vec3) *flightSim {
	s.body.vel, s.client.body.vel, s.body.onGround, s.client.body.onGround = vel, vel, false, false
	s.glide, s.client.gliding = true, true
	s.inbox, s.outbox = nil, nil
	s.toClient(s.flag(true))
	s.run(4)
	return s
}

func (s *flightSim) cmd(args ...string) {
	if err := s.m.HandleCommand(s.ctx, s.w, ".efly", args); err != nil {
		s.t.Fatal(err)
	}
}

func (s *flightSim) flag(on bool) packet.Packet {
	md := protocol.NewEntityMetadata()
	if on {
		md.SetFlag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagGliding)
	}
	return &packet.SetActorData{EntityRuntimeID: s.w.Self.RuntimeID, EntityMetadata: md, Tick: s.tick}
}

// toClient sends a packet of the server through the proxy.
func (s *flightSim) toClient(pk packet.Packet) {
	if up, ok := pk.(*packet.UpdateBlock); ok {
		s.seen[miner.Pos{X: up.Position[0], Y: up.Position[1], Z: up.Position[2]}] = true
	}
	s.w.ObserveServer(pk)
	if _, drop := s.m.OnServerPacket(s.ctx, s.w, pk); !drop {
		s.view(pk)
	}
}

// view is what the client does with a packet.
func (s *flightSim) view(pk packet.Packet) {
	switch p := pk.(type) {
	case *packet.CorrectPlayerMovePrediction:
		s.client.correct(s.w, p.Position, p.Delta, p.OnGround, p.Tick)
	case *packet.MovePlayer:
		s.client.body.feet = p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
		s.client.body.vel = mgl32.Vec3{}
		s.client.history = nil
		s.yaw = p.Yaw
	case *packet.SetActorData:
		s.client.gliding = p.EntityMetadata.Flag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagGliding)
	}
}

func (s *flightSim) run(n int) {
	for range n {
		s.tick++
		// The client simulates its own look, then sends where it thinks it is.
		c := puppetCmd{tick: s.tick, speed: puppetWalkSpeed, before: s.client.body, glide: glideCmd{on: s.client.gliding, pitch: s.pitch, yaw: s.yaw}}
		s.client.body.run(c, flightTops(s.w))
		s.client.record(c)
		at := s.client.body.feet
		step := at.Sub(s.prev)
		if pl := s.m.pilot; pl != nil && pl.total > 30 {
			if s.push = append(s.push, pl.pup.boosts(s.tick)); len(s.push) > 4 {
				s.push = s.push[1:]
			}
			if slices.Max(s.push) == slices.Min(s.push) { // a rocket that starts or burns out is felt
				s.jolt = max(s.jolt, step.Sub(s.step).Len())
			}
		}
		s.step, s.prev = step, at
		in := authInput(s.client.eye(), s.tick)
		in.Delta, in.Pitch, in.Yaw, in.HeadYaw = s.client.body.vel, s.pitch, s.yaw, s.yaw
		if s.client.body.onGround {
			in.InputData.Set(packet.InputFlagVerticalCollision)
		}
		s.w.ObserveClient(in)
		out, drop := s.m.OnClientPacket(s.ctx, s.w, in)
		if drop {
			s.t.Fatal("Elytra must never drop the player's input")
		}
		if err := s.m.OnTick(s.ctx, s.w); err != nil {
			s.t.Fatal(err)
		}
		for _, pk := range s.ctx.toClient {
			s.view(pk)
		}
		s.ctx.toClient = nil

		s.inbox = append(s.inbox, out.(*packet.PlayerAuthInput))
		var answer []packet.Packet
		if len(s.inbox) > s.lag {
			answer = s.server(s.inbox[0])
			s.inbox = s.inbox[1:]
		}
		s.outbox = append(s.outbox, answer)
		if len(s.outbox) > s.lag {
			for _, pk := range s.outbox[0] {
				s.toClient(pk)
			}
			s.outbox = s.outbox[1:]
		}
	}
}

// server simulates one input and returns what it sends.
func (s *flightSim) server(p *packet.PlayerAuthInput) (out []packet.Packet) {
	say := func(on bool) {
		pk := s.flag(on).(*packet.SetActorData)
		pk.Tick = p.Tick
		out = append(out, pk)
	}
	if s.glide && s.body.onGround {
		s.glide = false
		say(false)
	}
	c := puppetCmd{speed: puppetWalkSpeed}
	if inputHas(p, packet.InputFlagStartJumping) && s.body.onGround {
		c.in.jump, s.jumped = true, p.Tick
	}
	if inputHas(p, packet.InputFlagStartGliding) && !s.refuse {
		switch {
		case s.glide:
			s.glide = false // asking again closes it
			say(false)
		case !s.body.onGround && p.Tick >= s.jumped+2:
			s.glide = true
			say(true)
		}
	}
	if use, ok := p.ItemInteractionData.Value(); ok && strings.Contains(s.w.ItemName(use.HeldItem), "firework") && s.glide {
		s.rid++
		life := uint64(20 + s.rng.Intn(6) + s.rng.Intn(7))
		s.rockets = append(s.rockets, flightRocket{from: p.Tick, until: p.Tick + life, rid: s.rid})
		out = append(out, &packet.AddActor{EntityRuntimeID: s.rid, EntityUniqueID: int64(s.rid), EntityType: "minecraft:fireworks_rocket", Position: s.body.feet})
		left := s.w.Inventory[use.HotBarSlot]
		if left.Stack.Count--; left.Stack.Count == 0 {
			left = protocol.ItemInstance{}
		}
		out = append(out, &packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(use.HotBarSlot), NewItem: left})
	}
	if use, ok := p.ItemInteractionData.Value(); ok && use.ActionType == protocol.UseItemActionClickBlock {
		at := miner.Pos{X: use.BlockPosition[0], Y: use.BlockPosition[1] + 1, Z: use.BlockPosition[2]}
		held := s.w.Inventory[use.HotBarSlot]
		if use.HeldItem.Stack.Count == held.Stack.Count && s.body.feet[1] >= float32(at.Y+1) && (s.noPlace == nil || !s.noPlace(at)) {
			s.placed[at] = true
			if held.Stack.Count--; held.Stack.Count == 0 {
				held = protocol.ItemInstance{}
			}
			out = append(out, &packet.UpdateBlock{Position: protocol.BlockPos{at.X, at.Y, at.Z}},
				&packet.InventorySlot{WindowID: protocol.WindowIDInventory, Slot: uint32(use.HotBarSlot), NewItem: held})
		}
	}
	if mv := p.MoveVector; mv != (mgl32.Vec2{}) {
		reach := float32(puppetAirAccel)
		if s.body.onGround {
			reach = puppetGroundAccel(puppetWalkSpeed)
		}
		ahead, left := lookVector(p.Yaw, 0), lookVector(p.Yaw-90, 0)
		way := ahead.Mul(mv[1]).Add(left.Mul(mv[0])).Mul(reach)
		c.in.accel = mgl32.Vec2{way[0], way[2]}
	}
	_, slow := s.w.Effect(packet.EffectSlowFalling)
	c.glide = glideCmd{on: s.glide, pitch: p.Pitch, yaw: p.Yaw, slowFall: slow}
	for _, r := range s.rockets {
		if p.Tick < r.until {
			c.glide.rockets++
		} else if p.Tick == r.until {
			out = append(out, &packet.ActorEvent{EntityRuntimeID: r.rid, EventType: packet.ActorEventFireworksExplode})
		}
	}
	before := s.body
	tops := flightTops(s.w)
	hit, _ := s.body.run(c, func(x, y, z int32) quarterTops {
		if s.placed[miner.Pos{X: x, Y: y, Z: z}] {
			return allQuarters(1)
		}
		return tops(x, y, z)
	})
	if s.glide {
		chest := s.w.Armour[1]
		if s.worn++; s.worn%(20*(1+int(itemEnchants(chest)[enchantUnbreaking]))) == 0 { // a use every second
			damage, _ := chest.Stack.NBTData["Damage"].(int32)
			out = append(out, &packet.PlayerArmourDamage{List: []protocol.PlayerArmourDamageEntry{{ArmourSlot: 1, Damage: int16(damage) + 1}}})
		}
		s.path += s.body.feet.Sub(before.feet).Len()
		s.highest = max(s.highest, s.body.feet[1])
		if hit && before.vel.Len() > 0.5 {
			s.hurt = append(s.hurt, "flew into a wall")
		}
		if s.body.onGround && before.vel[1] < -0.5 {
			s.hurt = append(s.hurt, "hard landing")
		}
		if pl := s.m.pilot; pl != nil && pl.phase == pilotCruise {
			f := s.body.feet
			s.lowest = min(s.lowest, f[1]-float32(s.land(int32(floorF(f[0])), int32(floorF(f[2])))))
		}
	}
	if eye := s.body.feet.Add(mgl32.Vec3{0, EyeHeight, 0}); eye.Sub(p.Position).Len() > 0.5 && p.Tick >= s.corrected+6 {
		s.corrections++
		s.corrected = p.Tick
		out = append(out, &packet.CorrectPlayerMovePrediction{Position: eye, Delta: s.body.vel, OnGround: s.body.onGround, Tick: p.Tick})
	}
	return out
}

// fly runs until the flight is over, at most n ticks.
func (s *flightSim) fly(n int) {
	s.t.Helper()
	for i := 0; i < n && s.m.pilot != nil; i++ {
		s.run(1)
	}
}

func (s *flightSim) said(sub string) bool {
	return slices.ContainsFunc(s.ctx.saidCopy(), func(l string) bool { return strings.Contains(l, sub) })
}

func (s *flightSim) from(x, z float32) float32 {
	return float32(math.Hypot(float64(s.body.feet[0]-x), float64(s.body.feet[2]-z)))
}

// smooth fails the test when the flight hurt, glitched or came too low.
func (s *flightSim) smooth(corrections int, jolt float32) {
	s.t.Helper()
	if len(s.hurt) > 0 {
		s.t.Errorf("the flight hurt: %v", s.hurt)
	}
	if s.corrections > corrections {
		s.t.Errorf("the server corrected the flight %d times, want at most %d", s.corrections, corrections)
	}
	if s.jolt > jolt {
		s.t.Errorf("the client's screen jumped by %.2f blocks between two ticks", s.jolt)
	}
	if s.lowest < 3 {
		s.t.Errorf("flew %.1f above the ground", s.lowest)
	}
}

func TestEflyCrossesTheMapOnOneRocketAndLands(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat)
	s.m.setEnabled(false)
	s.cmd("5000", "-1000")
	if !s.m.Enabled() || !s.said("flying to 5000 -1000, 5099 blocks, about 4 min") {
		t.Fatalf("flight not started: %v", s.ctx.saidCopy())
	}
	s.fly(20 * 60 * 6)
	if s.m.pilot != nil || s.from(5000.5, -999.5) > 6 || !s.said("Elytra: landed at") {
		t.Fatalf("ended %.0f blocks away at %v, %v", s.from(5000.5, -999.5), s.body.feet, s.ctx.saidCopy())
	}
	if used := 16 - int(s.w.Inventory[3].Stack.Count); used > 2 {
		t.Errorf("used %d rockets", used)
	}
	if secs := float32(s.tick) / 20; 5099/secs < 20 {
		t.Errorf("took %.0f s: %.1f blocks/s", secs, 5099/secs)
	}
	s.smooth(3, 0.6)
	s.run(10)
	if s.w.Self.HeldSlot != 0 {
		t.Errorf("the hand stayed on slot %d", s.w.Self.HeldSlot)
	}
}

func TestEflyJustSwitchedOnStartsWhereThePlayerIs(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{700.5, 64, -300.5}, flat)
	s.m.setEnabled(false)
	s.jolt = 0
	s.run(1)
	s.toClient(&packet.MovePlayer{EntityRuntimeID: 1, Position: s.client.eye(), Mode: packet.MoveModeTeleport}) // the same after a teleport
	s.cmd()
	for range 60 {
		before := s.client.body.feet
		s.run(1)
		if d := s.client.body.feet.Sub(before).Len(); d > 3 {
			t.Fatalf("the client's screen jumped %.0f blocks", d)
		}
	}
	if !s.glide || s.corrections > 2 {
		t.Fatalf("gliding %v after %d corrections", s.glide, s.corrections)
	}
}

func TestEflyLookingDownNeedsNoRocketToLevelOut(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 200, 0.5}, flat).gliding(mgl32.Vec3{0.5, -0.2, 0})
	s.pitch = 50
	s.cmd()
	s.run(20 * 60)
	if left := s.w.Inventory[3].Stack.Count; left != 16 || s.m.pilot == nil {
		t.Fatalf("%d rockets left of 16, at %v", left, s.body.feet)
	}
	s.smooth(0, 0.6)
}

func TestEflyNeedsNoRocketFromAHighPlace(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 110, 0.5}, flat).gliding(mgl32.Vec3{0.3, -0.3, 0})
	s.w.Inventory[3] = protocol.ItemInstance{}
	s.cmd("4000", "0")
	s.fly(20 * 60 * 6)
	if s.m.pilot != nil || s.from(4000.5, 0.5) > 6 {
		t.Fatalf("ended %.0f blocks away at %v, %v", s.from(4000.5, 0.5), s.body.feet, s.ctx.saidCopy())
	}
	s.smooth(0, 0.6)
}

func TestEflyKeepsUpWithADelayedServer(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat)
	s.lag = 6 // 600 ms there and back
	s.cmd("1500", "600")
	s.fly(20 * 60 * 3)
	if s.m.pilot != nil || s.from(1500.5, 600.5) > 6 {
		t.Fatalf("ended at %v, %v", s.body.feet, s.ctx.saidCopy())
	}
	s.smooth(6, 2.5) // the end of a rocket is only known 600 ms later
}

func TestEflyFliesOverMountainsItSeesLate(t *testing.T) {
	for name, rockets := range map[string]uint16{"with rockets": 16, "without": 0} {
		ridge := func(x, z int32) int32 { // peaks up to Y 230
			h := 64 + 80*(1-math.Cos(float64(x)/150))*(0.8+0.2*math.Sin(float64(z)/40))
			return int32(h) + (x*7+z*13)%4
		}
		s := newFlightSim(t, mgl32.Vec3{0.5, 125, 0.5}, ridge).gliding(mgl32.Vec3{0.3, -0.3, 0})
		s.w.Inventory[3] = item(idElRocket, rockets)
		if rockets == 0 {
			s.w.Inventory[3] = protocol.ItemInstance{}
		}
		s.w.Armour[1].Stack.NBTData = map[string]any{"ench": []any{map[string]any{"id": int16(17), "lvl": int16(3)}}}
		s.cmd("2820", "0")
		s.fly(20 * 60 * 20)
		if s.m.pilot != nil || s.from(2820.5, 0.5) > pilotSpotRange+6 || s.said("worn out") {
			t.Errorf("%s: ended at %v, %v", name, s.body.feet, s.ctx.saidCopy())
		}
		s.smooth(20, 0.6)
	}
}

func TestEflyLandsOnDryGround(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 140, 0.5}, flat).gliding(mgl32.Vec3{0.5, -0.2, 0})
	s.name = func(x, z int32) string {
		if x < 515 { // a lake reaches past the destination
			return "minecraft:water"
		}
		return "minecraft:sand"
	}
	s.cmd("500", "0")
	s.fly(20 * 90)
	if f := s.body.feet; s.m.pilot != nil || f[0] < 514 || s.from(500.5, 0.5) > 30 {
		t.Fatalf("landed at %v, %v", f, s.ctx.saidCopy())
	}
	s.smooth(0, 0.6)
}

func TestEflyDoesNotLandInTheVoidOrInLava(t *testing.T) {
	islands := func(x, z int32) int32 {
		if x > 400 && x < 900 {
			return void
		}
		return 60
	}
	s := newFlightSim(t, mgl32.Vec3{0.5, 140, 0.5}, islands).gliding(mgl32.Vec3{0.5, -0.2, 0})
	s.w.Self.Dimension = 2
	s.cmd("600", "0")
	s.run(20 * 40)
	if s.m.pilot == nil || !s.m.pilot.free || !s.said("no ground to land on") || s.body.feet[1] < pilotOverVoid {
		t.Fatalf("over the void: at %v, %v", s.body.feet, s.ctx.saidCopy())
	}
	s.pitch = 60 // looking down over the void sinks, but not into it
	for i := 0; i < 20*60 && s.m.pilot != nil; i++ {
		s.run(1)
		if s.body.feet[1] < pilotOverVoid {
			t.Fatalf("sank to %v", s.body.feet)
		}
	}
	if left := s.w.Inventory[3].Stack.Count; left != 16 {
		t.Errorf("looking down cost %d rockets", 16-left)
	}
	s.cmd("land")
	s.fly(20 * 60)
	s.run(5)
	if s.m.pilot != nil || !s.body.onGround || s.body.feet[0] < 900 {
		t.Fatalf("the next island: at %v, %v", s.body.feet, s.ctx.saidCopy())
	}

	s = newFlightSim(t, mgl32.Vec3{0.5, 140, 0.5}, flat).gliding(mgl32.Vec3{0.5, -0.2, 0})
	s.name = func(x, _ int32) string {
		if x > 300 {
			return "minecraft:lava"
		}
		return "minecraft:stone"
	}
	s.cmd("800", "0")
	s.run(20 * 60)
	if s.m.pilot == nil || s.body.feet[1] < 70 || !s.said("no ground to land on") {
		t.Fatalf("over lava: at %v, %v", s.body.feet, s.ctx.saidCopy())
	}
}

func TestEflyWaitsForTheLandToLoadBeforeItLands(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 140, 0.5}, flat).gliding(mgl32.Vec3{0.5, -0.2, 0})
	loaded, all := false, s.w.BlockAt
	s.w.BlockAt = func(x, y, z int32) (string, bool) {
		if !loaded && x > 100 {
			return "", false
		}
		return all(x, y, z)
	}
	s.cmd("600", "0")
	for s.from(600.5, 0.5) > 5 && s.tick < 20*60 {
		s.run(1)
	}
	s.run(20 * 8)
	if s.m.pilot == nil || s.m.pilot.free || s.body.feet[1] < 70 || s.from(600.5, 0.5) > 200 {
		t.Fatalf("nothing loaded: at %v, %v", s.body.feet, s.ctx.saidCopy())
	}
	loaded = true
	s.fly(20 * 120)
	if s.m.pilot != nil || s.from(600.5, 0.5) > 6 {
		t.Fatalf("at %v, %v", s.body.feet, s.ctx.saidCopy())
	}
	s.smooth(16-int(s.w.Inventory[3].Stack.Count), 0.6) // the end of each rocket is news from the server
}

func TestEflyFliesOnWhereNothingEverLoads(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 140, 0.5}, flat).gliding(mgl32.Vec3{0.5, -0.2, 0})
	all := s.w.BlockAt
	s.w.BlockAt = func(x, y, z int32) (string, bool) { // the End's void as Bedrock servers send it: not at all
		if x > 100 {
			return "", false
		}
		return all(x, y, z)
	}
	s.cmd("600", "0")
	s.run(20 * 75)
	if s.m.pilot == nil || !s.m.pilot.free || !s.said("no ground to land on") || s.body.feet[1] < pilotOverVoid {
		t.Fatalf("at %v, %v", s.body.feet, s.ctx.saidCopy())
	}
}

func TestEflyLandsInWaterWhenThereIsNothingElse(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 140, 0.5}, flat).gliding(mgl32.Vec3{0.5, -0.2, 0})
	s.name = func(int32, int32) string { return "minecraft:water" }
	s.cmd("800", "0")
	s.fly(20 * 90)
	if s.m.pilot != nil || s.from(800.5, 0.5) > 6 {
		t.Fatalf("at %v, %v", s.body.feet, s.ctx.saidCopy())
	}
	s.smooth(0, 0.6)
}

func TestEflyFreeFlightFollowsTheLook(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat)
	s.yaw = 0 // +Z
	s.cmd()
	s.run(20 * 20)
	if s.m.pilot == nil || !s.m.pilot.free || s.body.feet[2] < 200 || math.Abs(float64(s.body.feet[0])) > 5 {
		t.Fatalf("looking along +Z it is at %v, %v", s.body.feet, s.ctx.saidCopy())
	}
	z := s.body.feet[2]
	s.yaw = 90 // -X
	s.run(20 * 20)
	if s.body.feet[0] > -300 || s.body.feet[2] > z+60 {
		t.Fatalf("after turning to -X it is at %v", s.body.feet)
	}

	crest := func(secs int) float32 {
		s.highest = 0
		s.run(20 * secs)
		return s.highest
	}
	level := crest(30)
	if level > 260 {
		t.Fatalf("looking level it climbed to %.0f", level)
	}
	s.pitch = -40
	s.run(20 * 90)
	if up := crest(20); up < level+50 {
		t.Errorf("looking up for 90 s took it from %.0f to %.0f", level, up)
	}
	s.pitch = 50
	s.run(20 * 40)
	s.pitch = 0
	if down := crest(20); down > level {
		t.Errorf("looking down took it to %.0f only", down)
	}

	s.cmd("land")
	s.fly(20 * 60)
	if s.m.pilot != nil || !s.body.onGround || !s.said("Elytra: landed at") {
		t.Fatalf("land: at %v, %v", s.body.feet, s.ctx.saidCopy())
	}
	s.smooth(3, 0.6)
}

func TestEflyStopHandsOverWithoutAJump(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat)
	s.cmd("3000", "0")
	s.run(20 * 20)
	s.yaw, s.pitch = -90, 5
	n := s.corrections
	s.cmd("stop")
	if s.m.pilot != nil || !s.said("You have the controls") {
		t.Fatalf("not stopped: %v", s.ctx.saidCopy())
	}
	s.jolt = 0
	s.run(60)
	if s.corrections > n || !s.glide {
		t.Fatalf("after the handover: %d corrections, gliding %v", s.corrections-n, s.glide)
	}
	s.cmd()
	if s.m.pilot == nil {
		t.Fatal(".efly should take over in the air")
	}
	s.run(40)
	s.cmd()
	if s.m.pilot != nil {
		t.Fatal(".efly again should hand over")
	}
	s.smooth(3, 0.6)
}

func TestEflyChangesItsMindInTheAir(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat)
	s.cmd("3000", "0")
	s.run(20 * 20)
	x := s.body.feet[0]
	s.cmd("0", "800")
	s.fly(20 * 120)
	if s.from(0.5, 800.5) > 6 || x < 200 {
		t.Fatalf("ended at %v, %v", s.body.feet, s.ctx.saidCopy())
	}
	s.smooth(3, 0.6)
}

func TestEflyOpensTheElytraAgain(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat)
	s.cmd("2000", "0")
	s.run(20 * 20)
	s.glide = false // a spare elytra went on
	s.outbox[len(s.outbox)-1] = append(s.outbox[len(s.outbox)-1], s.flag(false))
	s.run(20)
	if !s.glide || s.m.pilot == nil {
		t.Fatal("the elytra stayed closed in the air")
	}
	s.fly(20 * 120)
	if s.from(2000.5, 0.5) > 6 || len(s.hurt) > 0 {
		t.Fatalf("ended at %v, hurt %v", s.body.feet, s.hurt)
	}
}

func TestEflyGivesUpWhenTheElytraNeverOpens(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat)
	s.refuse = true
	s.cmd("2000", "0")
	s.fly(20 * 30)
	if s.m.pilot != nil || !s.said("could not take off") || s.w.Inventory[3].Stack.Count != 16 {
		t.Fatalf("pilot %v, %d rockets left, %v", s.m.pilot != nil, s.w.Inventory[3].Stack.Count, s.ctx.saidCopy())
	}
}

func TestEflyLandsBeforeTheElytraWearsOut(t *testing.T) {
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat)
	worn := item(idElElytra, 1)
	worn.Stack.NBTData = map[string]any{"Damage": int32(432 - 40)}
	s.w.Armour[1] = worn
	s.cmd("9000", "0")
	s.run(20)
	s.fly(20 * 60)
	if s.m.pilot != nil || !s.said("nearly worn out") || !s.body.onGround {
		t.Fatalf("at %v, %v", s.body.feet, s.ctx.saidCopy())
	}
	s.smooth(3, 0.6)
}

func TestEflyRefusesFlightsThatCannotWork(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(*flightSim)
		says string
	}{
		"nether":                {func(s *flightSim) { s.w.Self.Dimension = 1 }, "Nether"},
		"no rockets, no blocks": {func(s *flightSim) { s.w.Inventory[3] = protocol.ItemInstance{} }, "or 48 blocks of stone, cobblestone, dirt or netherrack for a tower to jump off (you have 0)"},
		"too few blocks":        {func(s *flightSim) { s.w.Inventory[3] = item(13, 47) }, "(you have 47)"},
		"under water": {func(s *flightSim) {
			sky := s.w.BlockAt
			s.w.BlockAt = func(x, y, z int32) (string, bool) {
				if y == 64 || y == 65 {
					return "minecraft:flowing_water", true
				}
				return sky(x, y, z)
			}
		}, "you are in water. Get out first"},
		"a tower on a workbench": {func(s *flightSim) {
			s.w.Inventory[3] = item(13, 64)
			s.name = func(int32, int32) string { return "minecraft:crafting_table" }
		}, "Stand on a full block"},
		"no elytra": {func(s *flightSim) { s.w.Armour[1] = protocol.ItemInstance{} }, "no elytra"},
		"slow falling": {func(s *flightSim) {
			s.toClient(&packet.MobEffect{EntityRuntimeID: 1, Operation: packet.MobEffectAdd, EffectType: packet.EffectSlowFalling, Duration: 2000})
		}, "Slow Falling"},
		"dead": {func(s *flightSim) { s.w.Self.Dead = true }, "you are dead"},
		"a roof": {func(s *flightSim) {
			sky := s.w.BlockAt
			s.w.BlockAt = func(x, y, z int32) (string, bool) {
				if y == 90 {
					return "minecraft:stone", true
				}
				return sky(x, y, z)
			}
		}, "roof above you"},
		"walking": {func(s *flightSim) { s.w.Self.setMoveOwner(moveOwnerPacketMove, true) }, "stop it first"},
	} {
		s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat)
		tc.set(s)
		s.cmd("200", "0")
		if s.m.pilot != nil || !s.said(tc.says) {
			t.Errorf("%s: pilot %v, said %v", name, s.m.pilot != nil, s.ctx.saidCopy())
		}
	}
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat)
	for _, args := range [][]string{{"stop"}, {"land"}, {"here", "there"}, {"1", "2", "3"}} {
		s.cmd(args...)
	}
	if s.m.pilot != nil || !s.said("bad coordinates") || !s.said("Usage:") || !s.said("not flying") {
		t.Fatalf("said %v", s.ctx.saidCopy())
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
	s := newFlightSim(t, mgl32.Vec3{0.5, 64, 0.5}, flat)
	mgr := NewManager(s.ctx, s.w, "", []Module{s.m})
	s.cmd("3000", "0")
	s.run(200)
	st := mgr.LiveState()
	if !slices.Contains(st.Jobs, "elytra") || !strings.Contains(st.Elytra, "Flying to 3000 0") || !strings.Contains(st.Elytra, "blocks/s") {
		t.Fatalf("live state jobs %v, elytra %q", st.Jobs, st.Elytra)
	}
	s.cmd("stop")
	if st = mgr.LiveState(); slices.Contains(st.Jobs, "elytra") {
		t.Fatal("a stopped flight still shows as running")
	}
}
