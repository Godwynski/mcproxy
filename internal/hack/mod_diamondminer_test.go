package hack

import (
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type fakeMinerWalker struct {
	mu      sync.Mutex
	held    bool
	err     error // what every press returns
	history []bool
	keys    string // last Mode "keys" request ("" = released or not in key mode)
}

// HoldForwardWith records key-mode requests like the MuMu walker. Keys and held change together:
// the miner sends from a goroutine, and a half-applied release would read as "forward, no keys".
func (w *fakeMinerWalker) HoldForwardWith(req WalkRequest) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.keys = ""
	if w.err != nil {
		return w.err
	}
	if req.Mode == "keys" && req.On {
		w.keys = req.Keys
	}
	w.held = req.On
	w.history = append(w.history, req.On)
	return nil
}

// pressed reads held and keys as one press, like the game sees it.
func (w *fakeMinerWalker) pressed() (bool, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.held, w.keys
}

func (w *fakeMinerWalker) Keys() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.keys
}

func (w *fakeMinerWalker) HoldForward(on bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.held = on
	w.history = append(w.history, on)
	return nil
}

func (w *fakeMinerWalker) Held() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.held
}

func (w *fakeMinerWalker) History() []bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]bool(nil), w.history...)
}

func anyDiamondOreHash() uint32 {
	for id := range diamondOreHashes {
		return id
	}
	return 1
}

type minerTestEnv struct {
	t      *testing.T
	w      *World
	ctx    *fakeCtx
	mod    *DiamondMiner
	mgr    *Manager
	walker *fakeMinerWalker

	mu          sync.RWMutex
	blocks      map[miner.Pos]string
	feet        miner.Pos
	tick        uint64
	freezeMove  bool
	broken      []miner.Pos
	brokenTools map[miner.Pos]string
	lastInput   *packet.PlayerAuthInput

	// clientYaw models the real client camera: a MovePlayer(Reset) only turns it
	// yawServoGain of the way (measured live 2026-11-26), whatever the World was told.
	clientYaw float32
	seenSent  int

	// packet: moveMode "packet". The server-side position is whatever the miner forwards; the client
	// follows it (modelled by feeding the last forwarded position back as the client's own).
	packet     bool
	lastEye    mgl32.Vec3
	clientFlag []int // extra user input flags sent by the "client" every tick
	invRefuse  bool  // the fake server never opens the inventory screen
}

// applyClientRotation feeds new client-bound MovePlayer packets into the camera model.
func (e *minerTestEnv) applyClientRotation() {
	for ; e.seenSent < len(e.ctx.toClient); e.seenSent++ {
		if mp, ok := e.ctx.toClient[e.seenSent].(*packet.MovePlayer); ok && mp.Mode == packet.MoveModeReset {
			e.clientYaw = wrapYaw(e.clientYaw + 0.65*wrapYaw(mp.Yaw-e.clientYaw))
		}
	}
	e.w.Self.Yaw = e.clientYaw
}

func newMinerTestEnv(t *testing.T, startFeet miner.Pos, withWalker bool) *minerTestEnv {
	t.Helper()
	w := testWorld()
	w.ItemNames[60] = "minecraft:diamond_pickaxe"
	w.ItemNames[61] = "minecraft:diamond"
	w.Self.Pos = mgl32.Vec3{float32(startFeet.X) + 0.5, float32(startFeet.Y) + EyeHeight, float32(startFeet.Z) + 0.5}
	w.Self.Yaw = 0 // +Z south
	w.Self.Health = 20
	w.Self.Hunger = 20
	w.Self.HeldSlot = 0
	// Slot 0: Eff V diamond pick; Slot 1: Fortune III diamond pick.
	w.Inventory[0] = enchantedItem(60, 0, [2]int16{enchantEfficiency, 5})
	w.Inventory[1] = enchantedItem(60, 0, [2]int16{enchantFortune, 3})

	env := &minerTestEnv{
		t:           t,
		w:           w,
		ctx:         &fakeCtx{},
		blocks:      make(map[miner.Pos]string),
		feet:        startFeet,
		brokenTools: make(map[miner.Pos]string),
	}

	oreHash := anyDiamondOreHash()
	w.BlockAt = func(x, y, z int32) (string, bool) {
		env.mu.RLock()
		defer env.mu.RUnlock()
		name, ok := env.blocks[miner.Pos{X: x, Y: y, Z: z}]
		return name, ok
	}
	w.ScanBlocksNear = func(_ int32, px, py, pz, radius float32, match func(uint32) bool) []BlockHit {
		env.mu.RLock()
		defer env.mu.RUnlock()
		var hits []BlockHit
		r2 := float64(radius * radius)
		for pos, name := range env.blocks {
			if miner.Classify(name) != miner.Ore {
				continue
			}
			if match != nil && !match(oreHash) {
				continue
			}
			dx := float64(pos.X) + 0.5 - float64(px)
			dy := float64(pos.Y) + 0.5 - float64(py)
			dz := float64(pos.Z) + 0.5 - float64(pz)
			if dx*dx+dy*dy+dz*dz <= r2 {
				hits = append(hits, BlockHit{X: pos.X, Y: pos.Y, Z: pos.Z, ID: oreHash})
			}
		}
		return hits
	}

	env.mod = NewDiamondMiner()
	env.mod.moveMode.Value = "keys" // walker-driven tests; newPacketMinerEnv covers packet movement
	env.mod.setSyncForTest(true)
	if withWalker {
		env.walker = &fakeMinerWalker{}
		env.mod.SetWalker(env.walker, nil)
	}
	env.mgr = NewManager(env.ctx, env.w, "", []Module{env.mod})
	return env
}

func (e *minerTestEnv) fillBox(x0, y0, z0, x1, y1, z1 int32, block string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for x := x0; x <= x1; x++ {
		for y := y0; y <= y1; y++ {
			for z := z0; z <= z1; z++ {
				e.blocks[miner.Pos{X: x, Y: y, Z: z}] = block
			}
		}
	}
}

func (e *minerTestEnv) setBlock(p miner.Pos, block string) {
	e.mu.Lock()
	e.blocks[p] = block
	e.mu.Unlock()
}

func (e *minerTestEnv) block(p miner.Pos) string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.blocks[p]
}

func (e *minerTestEnv) isAir(p miner.Pos) bool {
	c := miner.Classify(e.block(p))
	return c == miner.Air || c == miner.Passable
}

func (e *minerTestEnv) step() {
	e.tick++
	e.w.Inv.Tick() // as Manager.tickOnce does
	if err := e.mod.OnTick(e.ctx, e.w); err != nil {
		e.t.Fatalf("OnTick error: %v", err)
	}
	e.applyClientRotation()
	eye := mgl32.Vec3{float32(e.feet.X) + 0.5, float32(e.feet.Y) + EyeHeight, float32(e.feet.Z) + 0.5}
	if e.packet && e.lastEye != (mgl32.Vec3{}) {
		eye = e.lastEye
	}
	in := authInput(eye, e.tick, append([]int{packet.InputFlagVerticalCollision}, e.clientFlag...)...)
	in.Yaw = e.clientYaw
	in.Pitch = e.w.Self.Pitch
	outPk, _ := e.mgr.HandleClient(in)
	out := outPk.(*packet.PlayerAuthInput)
	e.lastInput = out
	if e.packet {
		e.lastEye = out.Position
		f := out.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
		e.feet = miner.Pos{X: int32(math.Floor(float64(f[0]))), Y: int32(math.Floor(float64(f[1]) + 1e-3)), Z: int32(math.Floor(float64(f[2])))}
	}
	e.applyClientRotation()
	reportedYaw := in.Yaw

	// Apply breaks whenever StopBreak is emitted.
	if actions, ok := out.BlockActions.Value(); ok {
		for _, act := range actions {
			if act.Action == protocol.PlayerActionStopBreak {
				bp := miner.Pos{X: act.BlockPos.X(), Y: act.BlockPos.Y(), Z: act.BlockPos.Z()}
				e.mu.Lock()
				e.blocks[bp] = "minecraft:air"
				e.broken = append(e.broken, bp)
				e.brokenTools[bp] = e.w.ItemName(e.w.HeldItem())
				e.mu.Unlock()
			}
		}
	}

	// Gravity: drop one cell per tick while the floor is open (e.g. after digging the cell stood on).
	if e.packet {
		return // the puppet simulates its own physics
	}
	if below := (miner.Pos{X: e.feet.X, Y: e.feet.Y - 1, Z: e.feet.Z}); e.isAir(below) && e.block(below) != "" {
		e.feet = below
		e.w.Self.Pos = mgl32.Vec3{float32(e.feet.X) + 0.5, float32(e.feet.Y) + EyeHeight, float32(e.feet.Z) + 0.5}
	}

	// Kinematic driver: advance feet 1 cell along current yaw when forward is held and destination is clear.
	held, keys := false, ""
	if e.walker != nil {
		held, keys = e.walker.pressed()
	}
	if !e.freezeMove && held {
		moveYaw := reportedYaw
		if keys != "" {
			// Key mode: the player walks along the key direction relative to the camera.
			for _, c := range keyCombos {
				if strings.Trim(keys, "J") == c.keys {
					moveYaw = reportedYaw + c.offset
				}
			}
		}
		dx, dz := cardinalForward(moveYaw)
		next := miner.Pos{X: e.feet.X + dx, Y: e.feet.Y, Z: e.feet.Z + dz}
		head := miner.Pos{X: next.X, Y: next.Y + 1, Z: next.Z}
		below := miner.Pos{X: next.X, Y: next.Y - 1, Z: next.Z}
		switch {
		case e.isAir(next) && e.isAir(head) && !e.isAir(below):
			e.feet = next
		case e.isAir(next) && e.isAir(head) && e.isAir(below) && !e.isAir(miner.Pos{X: next.X, Y: next.Y - 2, Z: next.Z}):
			e.feet = below
		case !e.isAir(next) && e.isAir(head) && e.isAir(miner.Pos{X: next.X, Y: next.Y + 2, Z: next.Z}) &&
			e.isAir(miner.Pos{X: e.feet.X, Y: e.feet.Y + 2, Z: e.feet.Z}):
			e.feet = head
		}
		e.w.Self.Pos = mgl32.Vec3{float32(e.feet.X) + 0.5, float32(e.feet.Y) + EyeHeight, float32(e.feet.Z) + 0.5}
	}
}

func TestDiamondMinerStraightTunnelToOre(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.fillBox(-4, -60, -2, 4, -54, 10, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	ore := miner.Pos{X: 0, Y: -58, Z: 6}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")

	if handled, err := env.mgr.Command(".miner start"); !handled || err != nil {
		t.Fatalf(".miner start failed: handled=%v err=%v", handled, err)
	}

	var oreBrokenWithFortune bool
	for i := 0; i < 120; i++ {
		env.step()
		if env.block(ore) == "minecraft:air" {
			// Check Fortune pick (slot 1) was equipped when ore broke.
			if env.w.Self.HeldSlot == 1 {
				oreBrokenWithFortune = true
			}
			for j := 0; j < 10 && env.feet != ore; j++ {
				env.step()
			}
			env.step()
			break
		}
	}

	if env.block(ore) != "minecraft:air" {
		t.Fatalf("ore at %+v was not broken; feet=%+v state=%s", ore, env.feet, env.mod.state)
	}
	if !oreBrokenWithFortune {
		t.Fatalf("expected Fortune pick (slot 1) equipped when breaking diamond ore, held=%d", env.w.Self.HeldSlot)
	}
	if env.feet != ore {
		t.Fatalf("expected player feet to reach ore cell %+v, got %+v", ore, env.feet)
	}
	// Status command reports run stats.
	env.ctx.said = nil
	_, _ = env.mgr.Command(".miner status")
	if len(env.ctx.said) != 1 || !strings.HasPrefix(env.ctx.said[0], "Mining · ") || !strings.Contains(env.ctx.said[0], " dug") {
		t.Fatalf("unexpected status output: %v", env.ctx.said)
	}
}

func TestDiamondMinerLavaSafetyDetourAndHalt(t *testing.T) {
	// Part A: Lava wall directly blocking the straight path -> detours horizontally via turns
	// (emitting rotateClient) and never digs any block 6-adjacent to lava.
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.mod.moveMode.Value = "touch" // asserts the touch-mode turning path
	env.fillBox(-6, -60, -2, 6, -54, 10, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	var lavas []miner.Pos
	for y := int32(-58); y <= -55; y++ {
		lp := miner.Pos{X: 0, Y: y, Z: 3}
		env.setBlock(lp, "minecraft:lava")
		lavas = append(lavas, lp)
	}
	ore := miner.Pos{X: 0, Y: -58, Z: 6}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")

	_, _ = env.mgr.Command(".miner start")
	for i := 0; i < 240 && env.block(ore) != "minecraft:air"; i++ {
		env.step()
	}
	if env.block(ore) != "minecraft:air" {
		t.Fatalf("expected detour around lava to mine ore %+v; feet=%+v state=%s", ore, env.feet, env.mod.state)
	}
	// Verify no broken block was 6-adjacent to any lava cell (or lava itself).
	for _, bp := range env.broken {
		for _, lava := range lavas {
			dist := abs32(bp.X-lava.X) + abs32(bp.Y-lava.Y) + abs32(bp.Z-lava.Z)
			if dist <= 1 {
				t.Fatalf("dug cell %+v touching lava at %+v", bp, lava)
			}
		}
	}
	// Detour requires direction changes -> rotateClient must have sent MoveModeReset packets.
	moves := sentTo[*packet.MovePlayer](env.ctx.toClient)
	if len(moves) == 0 {
		t.Fatalf("expected rotateClient MovePlayer packets during detour")
	}
	for _, mp := range moves {
		if mp.Mode != packet.MoveModeReset {
			t.Fatalf("rotateClient sent mode %d, want MoveModeReset", mp.Mode)
		}
	}

	// Part B: Boxed-in by lava with ore beyond lava -> never digs lava-adjacent cell and halts.
	env2 := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env2.fillBox(-3, -60, -3, 3, -55, 5, "minecraft:bedrock")
	env2.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	env2.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	env2.setBlock(miner.Pos{X: 0, Y: -58, Z: 1}, "minecraft:deepslate")
	env2.setBlock(miner.Pos{X: 0, Y: -57, Z: 1}, "minecraft:deepslate")
	env2.setBlock(miner.Pos{X: 0, Y: -58, Z: 2}, "minecraft:lava")
	env2.setBlock(miner.Pos{X: 0, Y: -58, Z: 3}, "minecraft:deepslate_diamond_ore")

	_, _ = env2.mgr.Command(".miner start")
	// Every explore direction is tried (4 per counted failure) before the failure limit halts.
	for i := 0; i < 120 && env2.mod.state != minerStateHalted; i++ {
		env2.step()
	}
	if env2.mod.state != minerStateHalted {
		t.Fatalf("expected halt when sealed by lava, got state=%s", env2.mod.state)
	}
	if len(env2.broken) != 0 {
		t.Fatalf("broke %v despite lava sealing path", env2.broken)
	}
	if env2.walker.Held() {
		t.Fatalf("forward still held after halt")
	}
}

func TestDiamondMinerLowHealthPauseAndResume(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.fillBox(-3, -60, -2, 3, -54, 10, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	ore := miner.Pos{X: 0, Y: -58, Z: 6}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")

	_, _ = env.mgr.Command(".miner start")
	// Advance until forward is held and actively mining.
	for i := 0; i < 15 && !env.walker.Held(); i++ {
		env.step()
	}
	if !env.walker.Held() {
		t.Fatalf("expected walker forward held during mining")
	}

	// Drop health below minHealth (10) -> must pause, release forward, and abort active break.
	env.w.Self.Health = 6
	env.step()
	if env.mod.state != minerStatePaused {
		t.Fatalf("state = %s on low health, want paused", env.mod.state)
	}
	if env.walker.Held() {
		t.Fatalf("forward still held while paused on low health")
	}
	if env.mod.breaker.active {
		t.Fatalf("blockBreaker still active while paused on low health")
	}

	// Recover health -> resumes (after 10 s without further damage) and finishes mining ore.
	env.w.Self.Health = 20
	for i := 0; i < 150+minerDamageQuietTicks && env.block(ore) != "minecraft:air"; i++ {
		env.step()
	}
	if env.block(ore) != "minecraft:air" {
		t.Fatalf("did not resume and break ore after health recovery; state=%s feet=%+v", env.mod.state, env.feet)
	}
}

func TestDiamondMinerRetreatOnCreeper(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.mod.moveMode.Value = "touch" // asserts the touch-mode turning path
	env.fillBox(-3, -60, -2, 3, -54, 14, "minecraft:deepslate")
	// Pre-carve a 1x2 tunnel from z=0 to z=10 so player walks forward smoothly and records breadcrumbs.
	for z := int32(0); z <= 10; z++ {
		env.setBlock(miner.Pos{X: 0, Y: -58, Z: z}, "minecraft:air")
		env.setBlock(miner.Pos{X: 0, Y: -57, Z: z}, "minecraft:air")
	}
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 11}, "minecraft:deepslate_diamond_ore")

	_, _ = env.mgr.Command(".miner start")
	for i := 0; i < 20 && env.feet.Z < 6; i++ {
		env.step()
	}
	if env.feet.Z < 6 {
		t.Fatalf("expected player to advance to z>=6, got %+v", env.feet)
	}
	startZ := env.feet.Z

	// Spawn a creeper 4 blocks ahead (within creeper range 6).
	spawnMob(env.w, 99, "minecraft:creeper", mgl32.Vec3{0.5, -58, float32(startZ+4) + 0.5})
	env.ctx.toClient = nil

	var sawRetreat bool
	for i := 0; i < 30; i++ {
		env.step()
		if env.mod.state == minerStateRetreat {
			sawRetreat = true
		}
		if sawRetreat && env.mod.state == minerStatePaused {
			break
		}
	}
	if !sawRetreat {
		t.Fatalf("never entered retreat state on creeper; state=%s", env.mod.state)
	}
	if env.mod.state != minerStatePaused {
		t.Fatalf("expected paused after retreating, got state=%s feet=%+v", env.mod.state, env.feet)
	}
	// Creepers: retreat 6 cells (here the tunnel back to the start, z=0, is all there is).
	if want := max(startZ-int32(minerMobRules["creeper"].retreat), 0); env.feet.Z != want {
		t.Fatalf("retreated to z=%d, want %d (6 cells back from %d)", env.feet.Z, want, startZ)
	}
	if env.walker.Held() {
		t.Fatalf("forward must be released when paused after retreat")
	}
	// Verify the servo turned the camera toward -Z (beyond ±90 from south) to walk back along breadcrumbs.
	moves := sentTo[*packet.MovePlayer](env.ctx.toClient)
	foundNorth := false
	for _, mp := range moves {
		if mp.Mode == packet.MoveModeReset && yawAngleDiff(mp.Yaw, 0) > 90 {
			foundNorth = true
		}
	}
	if !foundNorth {
		t.Fatalf("expected rotateClient(180) to retreat north, got %+v", moves)
	}
}

func TestDiamondMinerWatchdogHaltAndRelease(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.fillBox(-3, -60, -2, 3, -54, 10, "minecraft:deepslate")
	// Pre-carve straight tunnel to z=6, but freeze kinematic movement so no step is ever reached and nothing to dig.
	for z := int32(0); z <= 6; z++ {
		env.setBlock(miner.Pos{X: 0, Y: -58, Z: z}, "minecraft:air")
		env.setBlock(miner.Pos{X: 0, Y: -57, Z: z}, "minecraft:air")
	}
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 7}, "minecraft:deepslate_diamond_ore")
	env.freezeMove = true

	_, _ = env.mgr.Command(".miner start")
	for i := 0; i < 600 && env.mod.state != minerStateHalted; i++ {
		env.step()
	}
	if env.mod.state != minerStateHalted {
		t.Fatalf("expected watchdog halt after repeated failures, got state=%s fails=%d", env.mod.state, env.mod.consecutiveFailures)
	}
	if env.walker.Held() {
		t.Fatalf("forward still held after watchdog halt")
	}
	saidHalt := false
	for _, msg := range env.ctx.said {
		if strings.Contains(msg, "gave up after 5 failed tries") {
			saidHalt = true
		}
	}
	if !saidHalt {
		t.Fatalf("expected halt reason in chat, got %v", env.ctx.said)
	}
}

func TestDiamondMinerShellOreHarvest(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.fillBox(-4, -60, -2, 4, -54, 10, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	targetOre := miner.Pos{X: 0, Y: -58, Z: 6}
	shellOre := miner.Pos{X: 1, Y: -58, Z: 3} // right wall beside tunnel at z=3
	env.setBlock(targetOre, "minecraft:deepslate_diamond_ore")
	// Add shellOre only to BlockAt after initial ore scan (so planner targets z=6, and shellOre is harvested on passing z=3).
	_, _ = env.mgr.Command(".miner start")
	env.step() // initial scan + plan to (0,-58,6)
	env.setBlock(shellOre, "minecraft:deepslate_diamond_ore")

	for i := 0; i < 160 && env.block(targetOre) != "minecraft:air"; i++ {
		env.step()
	}
	if env.block(shellOre) != "minecraft:air" {
		t.Fatalf("shell ore at %+v beside tunnel was not harvested", shellOre)
	}
	if env.block(targetOre) != "minecraft:air" {
		t.Fatalf("target ore at %+v was not broken", targetOre)
	}
}

func TestDiamondMinerDisableReleasesForwardAndAbortsBreak(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.fillBox(-3, -60, -2, 3, -54, 10, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 6}, "minecraft:deepslate_diamond_ore")
	// Use unenchanted diamond pick (12 ticks on deepslate) so we easily catch it mid-break.
	env.w.Inventory[0] = enchantedItem(60, 0)
	env.w.Inventory[1] = protocol.ItemInstance{}

	_, _ = env.mgr.Command(".miner start")
	for i := 0; i < 10 && (!env.mod.breaker.active || !env.walker.Held()); i++ {
		env.step()
	}
	if !env.mod.breaker.active || !env.walker.Held() {
		t.Fatalf("expected active break (%v) and held forward (%v) before disable", env.mod.breaker.active, env.walker.Held())
	}

	if err := env.mgr.SetEnabled("diamondminer", false); err != nil {
		t.Fatalf("SetEnabled(false) error: %v", err)
	}
	if env.walker.Held() {
		t.Fatalf("forward still held after disable")
	}
	if env.mod.breaker.active {
		t.Fatalf("breaker still active after disable")
	}
	if !env.mod.breaker.pendingAbort {
		t.Fatalf("expected pendingAbort set on disable to abort in-progress break")
	}
	if env.w.Self.Breaking() {
		t.Fatalf("Self.Breaking() still true after disable")
	}
}

func TestDiamondMinerWalkerlessCommandsHomeAndAsync(t *testing.T) {
	// Walkerless mode: mines reachable blocks, never fakes movement input, and says "walk forward".
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, false)
	env.fillBox(-3, -60, -2, 3, -54, 10, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 6}, "minecraft:deepslate_diamond_ore")

	_, _ = env.mgr.Command(".miner y -54")
	if env.mod.targetY.Value != -54 {
		t.Fatalf("targetY = %d, want -54", env.mod.targetY.Value)
	}
	_, _ = env.mgr.Command(".miner sethome")
	if !env.mod.hasHome || env.mod.home != (miner.Pos{X: 0, Y: -58, Z: 0}) {
		t.Fatalf("home = (%+v, %v), want (0,-58,0, true)", env.mod.home, env.mod.hasHome)
	}

	_, _ = env.mgr.Command(".miner start")
	for i := 0; i < 40; i++ {
		env.step()
		if env.lastInput.MoveVector != (mgl32.Vec2{}) || env.lastInput.InputData.Load(packet.InputFlagUp) {
			t.Fatalf("walkerless mode faked movement input: MoveVector=%v Up=%v",
				env.lastInput.MoveVector, env.lastInput.InputData.Load(packet.InputFlagUp))
		}
	}
	if len(env.broken) == 0 {
		t.Fatalf("walkerless mode should still mine blocks within reach")
	}
	saidHint := false
	for _, s := range env.ctx.said {
		if strings.Contains(strings.ToLower(s), "walk forward") {
			saidHint = true
		}
	}
	if !saidHint {
		t.Fatalf("walkerless mode did not say 'walk forward', said=%v", env.ctx.said)
	}

	// Verify real async goroutine planning + UpdateBlock invalidation + sessionClose without syncTest.
	envAsync := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	envAsync.mod.setSyncForTest(false)
	envAsync.fillBox(-3, -60, -2, 3, -54, 8, "minecraft:deepslate")
	envAsync.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	envAsync.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	ore := miner.Pos{X: 0, Y: -58, Z: 2}
	envAsync.setBlock(ore, "minecraft:deepslate_diamond_ore")

	_, _ = envAsync.mgr.Command(".miner sethome")
	_, _ = envAsync.mgr.Command(".miner start")
	// Generous: the race detector slows the background planner several times over.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && envAsync.block(ore) != "minecraft:air" {
		envAsync.step()
		time.Sleep(time.Millisecond)
	}
	if envAsync.block(ore) != "minecraft:air" {
		t.Fatalf("async planner failed to mine ore at %+v", ore)
	}
	// UpdateBlock removes an ore from index cleanly.
	envAsync.mgr.HandleServer(&packet.UpdateBlock{
		Position:          protocol.BlockPos{ore.X, ore.Y, ore.Z},
		NewBlockRuntimeID: 0,
	})
	// .miner home returns player back to (0,-58,0) and halts.
	_, _ = envAsync.mgr.Command(".miner home")
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && envAsync.mod.state != minerStateHalted {
		envAsync.step()
		time.Sleep(time.Millisecond)
	}
	if envAsync.feet != (miner.Pos{X: 0, Y: -58, Z: 0}) || envAsync.mod.state != minerStateHalted {
		t.Fatalf(".miner home ended at feet=%+v state=%s, want (0,-58,0) halted; said %q", envAsync.feet, envAsync.mod.state, envAsync.ctx.saidCopy())
	}
	// Verify stale-generation plan results are discarded.
	staleGen := envAsync.mod.planGen - 1
	envAsync.mod.applyPlanResult(envAsync.ctx, envAsync.w, minerPlanResult{
		gen:  staleGen,
		kind: minerPlanOre,
		ok:   true,
		plan: miner.Plan{Steps: []miner.Step{{Feet: miner.Pos{X: 99, Y: -58, Z: 99}}}},
	})
	if envAsync.mod.hasActiveStep() {
		t.Fatalf("stale plan generation was applied")
	}
	envAsync.mod.sessionClose()
}

// Regression (live 2026-11-26): the watchdog marks a step's dig cells as skip cells; once those cells are
// dug the player stands in them, and treating them as Avoid made every replan from there fail.
func TestPenalisedGridKeepsOpenSkipCellsWalkable(t *testing.T) {
	blocks := map[miner.Pos]string{}
	for x := int32(-3); x <= 6; x++ {
		for y := int32(-60); y <= -55; y++ {
			for z := int32(-3); z <= 3; z++ {
				blocks[miner.Pos{X: x, Y: y, Z: z}] = "minecraft:deepslate"
			}
		}
	}
	feet, head := miner.Pos{X: 0, Y: -58, Z: 0}, miner.Pos{X: 0, Y: -57, Z: 0}
	blocks[feet], blocks[head] = "minecraft:air", "minecraft:air"
	ore := miner.Pos{X: 3, Y: -57, Z: 0}
	blocks[ore] = "minecraft:deepslate_diamond_ore"
	base := miner.NewCachedGrid(func(x, y, z int32) (string, bool) {
		n, ok := blocks[miner.Pos{X: x, Y: y, Z: z}]
		return n, ok
	}, func(string) int { return 3 })
	blockedSolid := miner.Pos{X: 1, Y: -58, Z: 0}
	g := &penalisedGrid{CachedGrid: base, skip: map[miner.Pos]struct{}{feet: {}, head: {}, blockedSolid: {}}}

	if c := g.Class(feet); c != miner.Air {
		t.Fatalf("open skip cell class = %v, want Air", c)
	}
	if c := g.Class(blockedSolid); c != miner.Avoid {
		t.Fatalf("solid skip cell class = %v, want Avoid", c)
	}
	plan, ok := miner.PlanToOres(g, feet, miner.Pos{X: 1}, []miner.Pos{ore}, miner.DefaultOptions())
	if !ok {
		t.Fatalf("replan from inside open skip cells failed")
	}
	for _, st := range plan.Steps {
		for _, d := range st.Dig {
			if d == blockedSolid {
				t.Fatalf("plan digs the penalised solid cell %v: %+v", d, plan.Steps)
			}
		}
	}
}

func TestDiamondMinerWalkTestTurnsWalksAndReleases(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.fillBox(-12, -60, -12, 12, -54, 12, "minecraft:deepslate")
	env.fillBox(-10, -58, -10, 10, -57, 10, "minecraft:air") // open room
	if handled, err := env.mgr.Command(".miner walktest"); !handled || err != nil {
		t.Fatalf(".miner walktest: handled=%v err=%v", handled, err)
	}
	for i := 0; i < 400 && env.mod.walkTest != nil; i++ {
		env.step()
	}
	if env.mod.walkTest != nil {
		t.Fatalf("walktest did not finish")
	}
	var reports []string
	for _, s := range env.ctx.said {
		if strings.HasPrefix(s, "walktest yaw=") {
			reports = append(reports, s)
		}
	}
	if len(reports) != 5 {
		t.Fatalf("got %d walktest reports, want 5: %v", len(reports), env.ctx.said)
	}
	// The kinematic driver walks along the reported heading, so each leg must move the expected way.
	for i, want := range []string{"d=(0.00,1", "d=(-1", "d=(0.00,-1", "d=(1", "d=(0.00,1"} {
		if !strings.Contains(reports[i], want) {
			t.Fatalf("report %d = %q, want displacement %q", i, reports[i], want)
		}
	}
	if env.walker.Held() || env.mod.Enabled() {
		t.Fatalf("walktest must release forward and disable: held=%v enabled=%v", env.walker.Held(), env.mod.Enabled())
	}
}

// Live 2026-11-26: forward release lags, so the player walked into a step-down column after its top two
// cells were dug but before its floor was. The miner must finish that step (dig the cell it stands on,
// whose floor is known solid) instead of halting.
func TestDiamondMinerFinishesStepDownAfterOvershoot(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.fillBox(-3, -63, -2, 3, -54, 10, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	ore := miner.Pos{X: 0, Y: -60, Z: 5}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	if handled, err := env.mgr.Command(".miner start"); !handled || err != nil {
		t.Fatalf(".miner start: handled=%v err=%v", handled, err)
	}
	overshot := false
	var dropped miner.Pos
	for i := 0; i < 600 && env.block(ore) != "minecraft:air"; i++ {
		env.step()
		if overshot || !env.mod.hasActiveStep() {
			continue
		}
		st := env.mod.plan.Steps[env.mod.stepIdx]
		above := miner.Pos{X: st.Feet.X, Y: st.Feet.Y + 1, Z: st.Feet.Z}
		head := miner.Pos{X: st.Feet.X, Y: st.Feet.Y + 2, Z: st.Feet.Z}
		if st.Kind == miner.Down && env.isAir(above) && env.isAir(head) && !env.isAir(st.Feet) {
			env.feet = above // walked in early: standing on the undug floor cell
			env.w.Self.Pos = mgl32.Vec3{float32(above.X) + 0.5, float32(above.Y) + EyeHeight, float32(above.Z) + 0.5}
			overshot, dropped = true, st.Feet
		}
	}
	if !overshot {
		t.Fatalf("scenario never produced a step-down to overshoot")
	}
	if env.mod.state == minerStateHalted {
		t.Fatalf("miner halted after overshoot: said=%v feet=%+v dropped=%v", env.ctx.said, env.feet, dropped)
	}
	if env.block(dropped) != "minecraft:air" {
		t.Fatalf("overshot step-down floor %v was not dug", dropped)
	}
	if env.block(ore) != "minecraft:air" {
		t.Fatalf("ore %v not mined after recovering from overshoot (feet=%+v state=%s)", ore, env.feet, env.mod.state)
	}
	// Only the planned step cell may be dug from above: nothing under the recovered position.
	under := miner.Pos{X: dropped.X, Y: dropped.Y - 1, Z: dropped.Z}
	if env.isAir(under) {
		t.Fatalf("dug below the step-down cell (%v)", under)
	}
}

func TestWorldCountsPickupsFromTakeItemActor(t *testing.T) {
	w := testWorld()
	w.ItemNames[61] = "minecraft:diamond"
	w.ItemNames[60] = "minecraft:diamond_pickaxe"
	w.Inventory[0] = item(60, 1) // pickaxe must not count as a diamond
	start, startPicked := minerDiamondCount(w), w.PickedUp["minecraft:diamond"]

	w.ObserveServer(&packet.AddItemActor{EntityRuntimeID: 900, EntityUniqueID: 900, Item: item(61, 2)})
	w.ObserveServer(&packet.AddItemActor{EntityRuntimeID: 901, EntityUniqueID: 901, Item: item(61, 1)})
	w.ObserveServer(&packet.AddItemActor{EntityRuntimeID: 902, EntityUniqueID: 902, Item: item(60, 1)})
	w.ObserveServer(&packet.TakeItemActor{ItemEntityRuntimeID: 900, TakerEntityRuntimeID: w.Self.RuntimeID})
	w.ObserveServer(&packet.TakeItemActor{ItemEntityRuntimeID: 901, TakerEntityRuntimeID: 777}) // someone else
	w.ObserveServer(&packet.TakeItemActor{ItemEntityRuntimeID: 902, TakerEntityRuntimeID: w.Self.RuntimeID})
	w.ObserveServer(&packet.TakeItemActor{ItemEntityRuntimeID: 999, TakerEntityRuntimeID: w.Self.RuntimeID}) // unknown

	if got := w.PickedUp["minecraft:diamond"]; got != 2 {
		t.Fatalf("PickedUp diamonds = %d, want 2 (only our own take of the 2-stack)", got)
	}
	if got := minerDiamondsCollected(w, start, startPicked); got != 2 {
		t.Fatalf("diamonds collected = %d, want 2", got)
	}
	// A later inventory resync that shows more (e.g. Fortune drops seen only by the server) wins.
	w.Inventory[3] = item(61, 5)
	if got := minerDiamondsCollected(w, start, startPicked); got != 5 {
		t.Fatalf("diamonds collected after resync = %d, want 5", got)
	}
}

// Live 2026-11-26: with the joystick held the client barely applies MovePlayer turns and each Reset
// rubber-bands the player, so the miner must never send a yaw packet while forward is held, and must
// release forward a few ticks before turning.
func TestDiamondMinerNeverTurnsWhileWalking(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.mod.moveMode.Value = "touch" // asserts the touch-mode turning path
	env.fillBox(-6, -60, -2, 6, -54, 10, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	ore := miner.Pos{X: 4, Y: -58, Z: 5} // needs a straight run then a turn
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	if handled, err := env.mgr.Command(".miner start"); !handled || err != nil {
		t.Fatalf(".miner start: handled=%v err=%v", handled, err)
	}
	seen, lastHeldTick, turns := 0, -1000, 0
	for i := 0; i < 600 && env.block(ore) != "minecraft:air"; i++ {
		heldBefore := env.walker.Held()
		env.step()
		if heldBefore {
			lastHeldTick = i
		}
		moves := sentTo[*packet.MovePlayer](env.ctx.toClient)
		if len(moves) > seen {
			turns++
			if heldBefore || env.walker.Held() {
				t.Fatalf("tick %d: yaw packet sent while forward held", i)
			}
			if i-lastHeldTick < minerTurnSettleTicks && lastHeldTick >= 0 {
				t.Fatalf("tick %d: turned %d ticks after releasing forward, want >= %d", i, i-lastHeldTick, minerTurnSettleTicks)
			}
			seen = len(moves)
		}
	}
	if env.block(ore) != "minecraft:air" {
		t.Fatalf("ore not mined (feet=%+v state=%s)", env.feet, env.mod.state)
	}
	if turns == 0 {
		t.Fatalf("expected at least one turn")
	}
}
