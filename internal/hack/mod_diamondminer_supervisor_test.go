package hack

import (
	"errors"
	"strings"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func startSupervisorTestMiner(t *testing.T, env *minerTestEnv) {
	t.Helper()
	if handled, err := env.mgr.Command(".miner start"); !handled || err != nil {
		t.Fatalf(".miner start: handled=%v err=%v", handled, err)
	}
}

func TestSupervisorTemporaryPacketToKeysRecoveryAndReengage(t *testing.T) {
	env := newPacketMinerEnv(t)
	walker := &fakeMinerWalker{}
	env.mod.SetWalker(walker, nil)

	ore := miner.Pos{X: 0, Y: -58, Z: 10}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	startSupervisorTestMiner(t, env)

	// Run a few ticks so puppet engages.
	for i := 0; i < 5; i++ {
		env.step()
	}
	if !env.mod.packetMode() {
		t.Fatalf("expected packet mode initially, got %q", env.mod.moveMode.Value)
	}

	// Simulate a server correction burst (6 corrections in <40 ticks) -> temporary keys fallback.
	for i := 0; i < 6; i++ {
		env.mod.OnServerPacket(env.ctx, env.w, &packet.CorrectPlayerMovePrediction{
			Position: mgl32.Vec3{0.5, -58 + EyeHeight, 0.5},
			OnGround: true,
			Tick:     env.tick,
		})
		env.step()
	}
	if !env.mod.keyMode() || env.mod.packetMode() || !env.mod.sv.packetRecovering {
		t.Fatalf("expected temporary keys recovery after correction burst, move=%q recovering=%v reason=%q",
			env.mod.moveMode.Value, env.mod.sv.packetRecovering, env.mod.sv.recoveryReason)
	}
	if !strings.Contains(env.mod.statusLine(env.w), "getting unstuck") {
		t.Fatalf("statusLine missing recovery telemetry: %s", env.mod.statusLine(env.w))
	}

	// After settling in temporary keys mode, supervisor should re-engage packet mode automatically.
	for i := 0; i < minerPacketKeysStepTicks+minerPacketSettleTicks+5; i++ {
		env.step()
		if env.mod.packetMode() && !env.mod.sv.packetRecovering {
			break
		}
	}
	if !env.mod.packetMode() || env.mod.sv.packetRecovering {
		t.Fatalf("did not re-engage packet mode after temporary keys recovery: move=%q recovering=%v",
			env.mod.moveMode.Value, env.mod.sv.packetRecovering)
	}
}

func TestSupervisorRepeatedCorrectionsExhaustRetries(t *testing.T) {
	env := newPacketMinerEnv(t)
	walker := &fakeMinerWalker{}
	env.mod.SetWalker(walker, nil)

	startSupervisorTestMiner(t, env)
	env.step()

	// Exhaust all 3 temporary recoveries + 1 more -> stays permanently in keys.
	for attempt := 0; attempt <= minerMaxPacketRecoveries; attempt++ {
		env.mod.handlePacketRejection(env.ctx, env.w, "repeated lag")
		if attempt < minerMaxPacketRecoveries {
			if !env.mod.sv.packetRecovering {
				t.Fatalf("attempt %d: expected packetRecovering=true", attempt+1)
			}
			env.mod.sv.keysFallback = false
			env.mod.sv.packetRecovering = false
		}
	}
	if env.mod.sv.packetRecovering {
		t.Fatalf("expected packetRecovering=false once retries exhausted")
	}
	if !env.mod.keyMode() || env.mod.packetMode() {
		t.Fatalf("expected permanent keys fallback, got %q", env.mod.moveMode.Value)
	}
	if env.mod.sv.recoveryReason != "keys-fallback(retries-exhausted)" {
		t.Fatalf("recoveryReason = %q, want keys-fallback(retries-exhausted)", env.mod.sv.recoveryReason)
	}
}

// Falling back to keys is for this run only: it must never reach hacks.json as the user's choice.
func TestKeysFallbackLeavesTheMovementSettingAlone(t *testing.T) {
	env := newPacketMinerEnv(t)
	env.mod.SetWalker(&fakeMinerWalker{}, nil)
	for attempt := 0; attempt <= minerMaxPacketRecoveries; attempt++ { // temporary, then for good
		startSupervisorTestMiner(t, env)
		env.step()
		env.mod.sv.packetRecoverCount = attempt
		env.mod.handlePacketRejection(env.ctx, env.w, "repeated lag")
		if got := env.mod.moveMode.String(); got != "packet" || !env.mod.keyMode() {
			t.Fatalf("attempt %d: setting = %q keyMode = %v, want packet and true", attempt, got, env.mod.keyMode())
		}
		if _, err := env.mgr.Command(".miner stop"); err != nil {
			t.Fatal(err)
		}
	}
	startSupervisorTestMiner(t, env)
	if !env.mod.packetMode() {
		t.Fatal("the next run must start with packets again")
	}
}

func TestMinerStopsWhenMuMuTakesNoKeys(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 0, Z: 0}, true)
	env.fillBox(-8, -4, -8, 8, 6, 24, "minecraft:stone")
	env.fillBox(0, 0, 0, 0, 1, 0, "minecraft:air")
	if _, err := env.mgr.Command(".miner area pos1 -3 0 17"); err != nil {
		t.Fatal(err)
	}
	_, _ = env.mgr.Command(".miner area pos2 -2 0 18")
	_, _ = env.mgr.Command(".miner area start side")
	press := func(err error) {
		env.walker.mu.Lock()
		env.walker.err = err
		env.walker.mu.Unlock()
		env.mod.yaw.stop()
		env.mod.forwardHeld = false
		env.mod.setForward(env.ctx, env.w, true)
		_ = env.mod.OnTick(env.ctx, env.w)
	}
	gone := errors.New("Start MuMu, then try again.")
	press(gone)
	if env.mod.state == minerStateHalted {
		t.Fatalf("one refused press must not stop the miner: %q", env.lastSaid())
	}
	press(nil)
	if env.mod.walkFails != 0 {
		t.Fatalf("an accepted press must start the count again, got %d", env.mod.walkFails)
	}
	for range minerMaxWalkFails {
		press(gone)
	}
	if env.mod.state != minerStateHalted {
		t.Fatal("kept mining although MuMu takes no keys")
	}
	want := "Diamond Miner: area mining stopped: cannot press keys in MuMu. Start MuMu, then try again. Or set Move with to Packets."
	if got := env.lastSaid(); got != want {
		t.Fatalf("said %q, want %q", got, want)
	}
}

// With packet movement the keys are only the way round a spot the server refuses, so "use Packets" is no advice.
func TestMinerStopNamesTheServerWhenPacketsWereRefused(t *testing.T) {
	env := newPacketMinerEnv(t)
	startSupervisorTestMiner(t, env)
	env.mod.walkMu.Lock()
	env.mod.walkError, env.mod.walkFails = errors.New("Start MuMu, then try again."), minerMaxWalkFails
	env.mod.walkMu.Unlock()
	_ = env.mod.OnTick(env.ctx, env.w)
	got := env.lastSaid()
	if env.mod.state != minerStateHalted || !strings.Contains(got, "the server keeps moving you back here") || strings.Contains(got, "to Packets") {
		t.Fatalf("state=%s, said %q", env.mod.state, got)
	}
}

func TestSupervisorManualTakeoverYieldsAndOptInAutoResumes(t *testing.T) {
	env := newPacketMinerEnv(t)
	env.mod.autoYield.Value = true
	env.mod.autoResume.Value = true

	ore := miner.Pos{X: 0, Y: -58, Z: 8}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	startSupervisorTestMiner(t, env)

	for i := 0; i < 5; i++ {
		env.step()
	}

	// Player presses W (InputFlagUp) -> must immediately yield and release puppet.
	env.tick++
	pk := &packet.PlayerAuthInput{
		Position:  mgl32.Vec3{0.5, -58 + EyeHeight, 0.5},
		Tick:      env.tick,
		InputData: protocol.NewInputFlags(packet.InputFlagCount),
	}
	pk.InputData.Set(packet.InputFlagUp)
	env.mod.OnClientPacket(env.ctx, env.w, pk)

	if !env.mod.sv.manualYielded || env.mod.state != minerStatePaused || env.mod.pauseReason != "manual" {
		t.Fatalf("expected manual yield pause, yielded=%v state=%s reason=%q",
			env.mod.sv.manualYielded, env.mod.state, env.mod.pauseReason)
	}
	if env.mod.pup != nil && env.mod.pup.engaged {
		t.Fatalf("puppet still engaged after manual takeover")
	}

	// Send minerManualIdleTicks ticks with no manual movement -> should auto-resume.
	for i := 0; i < minerManualIdleTicks+2; i++ {
		env.tick++
		idle := &packet.PlayerAuthInput{
			Position:  mgl32.Vec3{0.5, -58 + EyeHeight, 0.5},
			Tick:      env.tick,
			InputData: protocol.NewInputFlags(packet.InputFlagCount),
		}
		env.mod.OnClientPacket(env.ctx, env.w, idle)
		_ = env.mod.OnTick(env.ctx, env.w)
	}
	if env.mod.sv.manualYielded || env.mod.state == minerStatePaused {
		t.Fatalf("expected auto-resume after idle, yielded=%v state=%s", env.mod.sv.manualYielded, env.mod.state)
	}
}

func TestSupervisorConsolidatesSplitStacksBeforeDropping(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, false)
	env.w.ItemNames[101] = "minecraft:diamond"
	env.w.ItemNames[102] = "minecraft:cobbled_deepslate"
	env.w.ItemNames[103] = "minecraft:obsidian"

	// Fill all 36 slots: 2 split diamond stacks + 2 cobbled_deepslate stacks + filler obsidian.
	pick := env.w.Inventory[0]
	for i := 0; i < 36; i++ {
		env.w.Inventory[i] = protocol.ItemInstance{
			StackNetworkID: int32(500 + i),
			Stack:          protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 103}, Count: 1},
		}
	}
	env.w.Inventory[0] = pick
	env.w.Self.HeldSlot = 0
	env.w.Inventory[10] = protocol.ItemInstance{StackNetworkID: 601, Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 101}, Count: 8}}
	env.w.Inventory[11] = protocol.ItemInstance{StackNetworkID: 602, Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 101}, Count: 16}}
	env.w.Inventory[12] = protocol.ItemInstance{StackNetworkID: 603, Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 102}, Count: 64}}
	env.w.Inventory[13] = protocol.ItemInstance{StackNetworkID: 604, Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 102}, Count: 64}}

	src, dst, count, ok := minerConsolidatePair(env.w)
	if !ok {
		t.Fatalf("expected minerConsolidatePair to find split diamond stacks")
	}
	if !((src == 10 && dst == 11 && count == 8) || (src == 11 && dst == 10 && count == 16)) {
		t.Fatalf("unexpected consolidate pair: src=%d dst=%d count=%d", src, dst, count)
	}
}

func TestSupervisorOptInMobPlantJunkAllowlist(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, false)
	env.w.ItemNames[201] = "minecraft:rotten_flesh"
	env.w.ItemNames[202] = "minecraft:diamond"

	for i := 0; i < 36; i++ {
		env.w.Inventory[i] = protocol.ItemInstance{
			StackNetworkID: int32(700 + i),
			Stack:          protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 202}, Count: 64},
		}
	}
	env.w.Inventory[15] = protocol.ItemInstance{
		StackNetworkID: 715,
		Stack:          protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 201}, Count: 13},
	}

	if _, ok := minerJunkSlotWith(env.w, false); ok {
		t.Fatalf("rotten_flesh must not be dropped when dropMobJunk=false")
	}
	slot, ok := minerJunkSlotWith(env.w, true)
	if !ok || slot != 15 {
		t.Fatalf("expected rotten_flesh in slot 15 when dropMobJunk=true, got slot=%d ok=%v", slot, ok)
	}
}

func TestSupervisorHaltOnLowHealthAtHalfHearts(t *testing.T) {
	env := newPacketMinerEnv(t)
	env.mod.haltOnLowHealth.Value = true
	env.mod.minHealth.Value = 10

	startSupervisorTestMiner(t, env)
	env.w.Self.Health = 10 // exact half hearts
	env.step()

	if env.mod.state != minerStateHalted {
		t.Fatalf("expected immediate halt at 10 HP with haltOnLowHealth=true, got state=%s", env.mod.state)
	}
	if env.mod.sv.recoveryReason != "low-health" {
		t.Fatalf("recoveryReason = %q, want low-health", env.mod.sv.recoveryReason)
	}
}

func TestSupervisorBlockedCavernFallsBackToFrontierOrEscapeTunnel(t *testing.T) {
	env := newPacketMinerEnv(t)
	env.fillBox(-20, -60, -20, 20, -55, 20, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	// Seal off -X, +Z, and -Z with full lava walls so only a straight +X tunnel is safe.
	env.fillBox(-2, -60, -20, -2, -55, 20, "minecraft:lava")
	env.fillBox(-20, -60, 2, 20, -55, 2, "minecraft:lava")
	env.fillBox(-20, -60, -2, 20, -55, -2, "minecraft:lava")

	req := env.mod.buildPlanRequest(env.w, minerPlanExplore, miner.Pos{X: 0, Y: -58, Z: 0}, nil, miner.Pos{X: 0, Y: -58, Z: 16})
	res := executePlanRequest(req)
	if !res.ok || len(res.plan.Steps) == 0 {
		t.Fatalf("expected frontier/escape-tunnel fallback to succeed in 3-side-blocked cavern, got failure=%q", res.failure)
	}
	if res.via != "frontier" && res.via != "escape-tunnel" {
		t.Fatalf("expected via=frontier or escape-tunnel, got %q", res.via)
	}
	if res.plan.Steps[0].Dir != (miner.Pos{X: 1, Z: 0}) {
		t.Fatalf("expected escape along +X, got first step dir=%+v", res.plan.Steps[0].Dir)
	}
}

func TestSupervisorExploreReservesBudgetForEscapeTunnel(t *testing.T) {
	env := newPacketMinerEnv(t)
	env.fillBox(-20, -60, -20, 20, -55, 20, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	// Leave a large open/walkable maze in -X/+Z/-Z that exhausts a tight PlanTo budget,
	// while sealing off direct +Z access with a lava barrier at z=12 and keeping +X solid rock.
	env.fillBox(-12, -58, -12, -1, -57, 11, "minecraft:air")
	env.fillBox(-1, -58, 1, 0, -57, 11, "minecraft:air")
	env.fillBox(-20, -60, 12, 20, -55, 12, "minecraft:lava")

	req := env.mod.buildPlanRequest(env.w, minerPlanExplore, miner.Pos{X: 0, Y: -58, Z: 0}, nil, miner.Pos{X: 0, Y: -58, Z: 16})
	req.opts.MaxExpansions = 400
	res := executePlanRequest(req)
	if !res.ok || len(res.plan.Steps) == 0 {
		t.Fatalf("expected reserved budget to find frontier or escape-tunnel route, got ok=%v failure=%q", res.ok, res.failure)
	}
	if res.via != "frontier" && res.via != "escape-tunnel" {
		t.Fatalf("expected via=frontier or escape-tunnel, got %q", res.via)
	}
	if res.via == "escape-tunnel" && res.plan.Steps[0].Dir != (miner.Pos{X: 1, Z: 0}) {
		t.Fatalf("expected escape along +X, got first step dir=%+v", res.plan.Steps[0].Dir)
	}
}

func TestSupervisorEdgeOverhangCentersAndMines(t *testing.T) {
	env := newPacketMinerEnv(t)
	env.fillBox(-2, -60, -2, 4, -55, 8, "minecraft:deepslate")
	env.fillBox(0, -58, 0, 1, -57, 1, "minecraft:air")
	// Air directly under x=0, z=0 so (0,-58,0) is NOT Standable, while x=1, z=0..6 IS Standable.
	env.setBlock(miner.Pos{X: 0, Y: -59, Z: 0}, "minecraft:air")
	ore := miner.Pos{X: 1, Y: -58, Z: 3}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")

	// Position player 0.01 blocks over the x=0/x=1 edge, matching the live (257.99, -30, -2488.3) bug.
	env.lastEye = mgl32.Vec3{0.99, -58 + EyeHeight, 0.5}
	env.w.Self.Pos = env.lastEye

	startSupervisorTestMiner(t, env)
	for i := 0; i < 120; i++ {
		env.step()
		if env.block(ore) == "minecraft:air" {
			break
		}
	}
	if env.mod.state == minerStateHalted {
		t.Fatalf("miner halted on overhanging edge: reason=%q said=%v", env.mod.sv.recoveryReason, env.ctx.said)
	}
	if env.block(ore) != "minecraft:air" {
		t.Fatalf("did not center off edge and mine ore at %+v; feet=%+v state=%s reason=%q",
			ore, env.w.Self.Feet(), env.mod.state, env.mod.sv.recoveryReason)
	}
}

func TestSupervisorEdgeCenterTimeoutDoesNotLoopForever(t *testing.T) {
	env := newPacketMinerEnv(t)
	// Remove floor everywhere around (0,-58,0) so no standable cell exists at baseY or baseY-1.
	env.fillBox(-3, -60, -3, 3, -56, 3, "minecraft:air")
	env.lastEye = mgl32.Vec3{0.5, -58 + EyeHeight, 0.5}
	env.w.Self.Pos = env.lastEye

	if env.mod.updateEdgeCenter(env.w) {
		t.Fatalf("expected updateEdgeCenter=false when no standable footprint exists")
	}
	// Force active state and verify timeout clears it cleanly.
	env.mod.sv.edgeCenterActive = true
	env.mod.sv.edgeCenterTarget = miner.Pos{X: 1, Y: -58, Z: 0}
	for i := 0; i < minerEdgeCenterMaxTicks; i++ {
		env.mod.updateEdgeCenter(env.w)
	}
	if env.mod.sv.edgeCenterActive {
		t.Fatalf("expected edgeCenterActive to clear after minerEdgeCenterMaxTicks")
	}
}
