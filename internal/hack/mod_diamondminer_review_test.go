package hack

import (
	"runtime"
	"sync"
	"testing"
	"time"

	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func minerReviewFixture(t *testing.T, walker bool) *minerTestEnv {
	e := newMinerTestEnv(t, miner.Pos{Y: -58}, walker)
	e.fillBox(-4, -62, -2, 4, -54, 8, "minecraft:deepslate")
	e.setBlock(e.feet, "minecraft:air")
	e.setBlock(miner.Pos{Y: -57}, "minecraft:air")
	if _, err := e.mgr.Command(".miner start"); err != nil {
		t.Fatal(err)
	}
	return e
}

func minerReviewStep(e *minerTestEnv, step miner.Step) {
	e.mod.plan = miner.Plan{Target: step.Feet, Steps: []miner.Step{step}}
	e.mod.planKind = minerPlanOre
}

func minerReviewInput(e *minerTestEnv) *packet.PlayerAuthInput {
	e.tick++
	p := e.feet
	return authInput(mgl32.Vec3{float32(p.X) + .5, float32(p.Y) + EyeHeight, float32(p.Z) + .5},
		e.tick, packet.InputFlagVerticalCollision)
}

func minerReviewHasAction(p *packet.PlayerAuthInput, want int32) bool {
	actions, _ := p.BlockActions.Value()
	for _, action := range actions {
		if action.Action == want {
			return true
		}
	}
	return false
}

func TestDiamondMinerReleasesForwardOnReplan(t *testing.T) {
	for _, reason := range []string{"watchdog", "restart", "retarget", "home", "failed plan", "death", "dimension", "disconnect", "panic"} {
		t.Run(reason, func(t *testing.T) {
			e := minerReviewFixture(t, true)
			m := e.mod
			next := miner.Pos{Y: -58, Z: 1}
			minerReviewStep(e, miner.Step{Feet: next, Dir: miner.Pos{Z: 1}})
			m.setForward(e.ctx, e.w, true)
			switch reason {
			case "watchdog":
				m.tickCount = minerWatchdogTicks
				m.checkWatchdog(e.ctx, e.w)
			case "restart":
				_, _ = e.mgr.Command(".miner start")
			case "retarget":
				m.state = minerStateExplore
				_, _ = e.mgr.Command(".miner y -54")
			case "home":
				_, _ = e.mgr.Command(".miner sethome")
				_, _ = e.mgr.Command(".miner home")
			case "failed plan":
				m.applyPlanResult(e.ctx, e.w, minerPlanResult{gen: m.planGen, kind: minerPlanOre})
			case "death":
				m.OnServerPacket(e.ctx, e.w, &packet.SetHealth{Health: 0})
			case "dimension":
				m.OnServerPacket(e.ctx, e.w, &packet.ChangeDimension{Dimension: 1})
			case "disconnect":
				e.mgr.Stop()
			case "panic":
				m.halt(e.ctx, e.w, "panic")
			}
			if e.walker.Held() {
				t.Fatal("forward remained held after route interruption")
			}
		})
	}
}

func TestDiamondMinerRefusesSupportDig(t *testing.T) {
	e := minerReviewFixture(t, true)
	under := miner.Pos{Y: -59}
	minerReviewStep(e, miner.Step{Feet: miner.Pos{Y: -59, Z: 1}, Kind: miner.Down, Dir: miner.Pos{Z: 1}, Dig: []miner.Pos{under}})
	p := minerReviewInput(e)
	e.mod.OnClientPacket(e.ctx, e.w, p)
	if minerReviewHasAction(p, protocol.PlayerActionStartBreak) || e.walker.Held() {
		t.Fatal("miner attempted to break its own floor")
	}
}

func TestDiamondMinerAbortsUnsafeBreakAndMove(t *testing.T) {
	for _, hazard := range []string{"lava beside dig", "missing floor"} {
		t.Run(hazard, func(t *testing.T) {
			e := minerReviewFixture(t, true)
			dest := miner.Pos{Y: -58, Z: 1}
			head := miner.Pos{Y: -57, Z: 1}
			minerReviewStep(e, miner.Step{Feet: dest, Dir: miner.Pos{Z: 1}, Dig: []miner.Pos{head}})
			e.mod.OnClientPacket(e.ctx, e.w, minerReviewInput(e))
			if !e.mod.breaker.active {
				t.Fatal("fixture failed to start a break")
			}
			if hazard == "lava beside dig" {
				e.setBlock(miner.Pos{X: 1, Y: -57, Z: 1}, "minecraft:lava")
			} else {
				e.setBlock(miner.Pos{Y: -59, Z: 1}, "minecraft:air")
			}
			p := minerReviewInput(e)
			e.mod.OnClientPacket(e.ctx, e.w, p)
			if !minerReviewHasAction(p, protocol.PlayerActionAbortBreak) || e.mod.breaker.active || e.walker.Held() {
				t.Fatal("miner failed to abort digging and release forward after the world changed")
			}
		})
	}
}

func TestDiamondMinerProbeRechecksBreakSafety(t *testing.T) {
	for _, reason := range []string{"lava after selection", "slot borrowed"} {
		t.Run(reason, func(t *testing.T) {
			e := minerReviewFixture(t, true)
			e.mod.state = minerStateProbing
			dest := miner.Pos{Y: -58, Z: 1}
			e.mod.probe = &minerProbe{step: probeStepBreak, breakTarget: dest, breakHasTgt: true, breakExpected: 12}
			if reason == "lava after selection" {
				e.setBlock(miner.Pos{X: 1, Y: -58, Z: 1}, "minecraft:lava")
			} else {
				e.w.Self.setSlotBorrow(slotBorrowAutoEat, true)
			}
			p := minerReviewInput(e)
			e.mod.OnClientPacket(e.ctx, e.w, p)
			if minerReviewHasAction(p, protocol.PlayerActionStartBreak) || e.mod.breaker.active {
				t.Fatal("probe tried an unsafe or contested break")
			}
		})
	}
}

func TestDiamondMinerWaitsForPickupStance(t *testing.T) {
	for _, mode := range []string{"walkerless lookahead", "stale shell"} {
		t.Run(mode, func(t *testing.T) {
			e := minerReviewFixture(t, false)
			ore := miner.Pos{Y: -58, Z: 3}
			e.setBlock(ore, "minecraft:deepslate_diamond_ore")
			if mode == "stale shell" {
				e.mod.shellQueue = []miner.Pos{ore}
			} else {
				e.setBlock(miner.Pos{Y: -58, Z: 1}, "minecraft:air")
				e.setBlock(miner.Pos{Y: -57, Z: 1}, "minecraft:air")
				minerReviewStep(e, miner.Step{Feet: miner.Pos{Y: -58, Z: 1}, Dir: miner.Pos{Z: 1}})
				e.mod.plan.Steps = append(e.mod.plan.Steps,
					miner.Step{Feet: miner.Pos{Y: -58, Z: 2}, Dir: miner.Pos{Z: 1}},
					miner.Step{Feet: ore, Dir: miner.Pos{Z: 1}, Dig: []miner.Pos{ore}})
			}
			p := minerReviewInput(e)
			e.mod.OnClientPacket(e.ctx, e.w, p)
			if minerReviewHasAction(p, protocol.PlayerActionStartBreak) {
				t.Fatal("miner started breaking ore several cells outside pickup range")
			}
		})
	}
}

func TestDiamondMinerYieldsSyntheticBreak(t *testing.T) {
	e := minerReviewFixture(t, true)
	dest := miner.Pos{Y: -58, Z: 1}
	minerReviewStep(e, miner.Step{Feet: dest, Dir: miner.Pos{Z: 1}, Dig: []miner.Pos{dest}})
	p := minerReviewInput(e)
	other := protocol.BlockPos{1, -58, 0}
	e.w.Self.markSyntheticBreak(p.Tick)
	injectBlockActions(p, protocol.PlayerBlockAction{Action: protocol.PlayerActionStartBreak, BlockPos: other})
	e.mod.OnClientPacket(e.ctx, e.w, p)
	actions, _ := p.BlockActions.Value()
	if len(actions) != 1 || actions[0].BlockPos != other || e.walker.Held() {
		t.Fatalf("miner interfered with another module's synthetic break: %v", actions)
	}
}

func TestDiamondMinerAbortsOnSameToolSlotChange(t *testing.T) {
	e := minerReviewFixture(t, true)
	dest := miner.Pos{Y: -58, Z: 1}
	minerReviewStep(e, miner.Step{Feet: dest, Dir: miner.Pos{Z: 1}, Dig: []miner.Pos{dest}})
	e.mod.OnClientPacket(e.ctx, e.w, minerReviewInput(e))
	if !e.mod.breaker.active || e.w.Self.HeldSlot != 0 {
		t.Fatal("fixture did not start with the efficiency pick")
	}
	e.w.Self.HeldSlot = 1
	p := minerReviewInput(e)
	e.mod.OnClientPacket(e.ctx, e.w, p)
	if !minerReviewHasAction(p, protocol.PlayerActionAbortBreak) || e.walker.Held() {
		t.Fatal("miner kept breaking with a different pick of the same type")
	}
}

func TestDiamondMinerAsyncFailureHaltsWithoutReplan(t *testing.T) {
	e := minerReviewFixture(t, true)
	m := e.mod
	m.consecutiveFailures = minerMaxConsecutiveFails - 1
	m.exploreTurns = 3 // the last untried explore direction
	m.planCh = make(chan minerPlanResult, 1)
	m.planCh <- minerPlanResult{gen: m.planGen, start: e.feet, dimension: e.w.Self.Dimension, kind: minerPlanExplore}
	if err := m.OnTick(e.ctx, e.w); err != nil {
		t.Fatal(err)
	}
	if m.state != minerStateHalted || !m.canPlan() || m.consecutiveFailures != minerMaxConsecutiveFails {
		t.Fatal("miner dispatched more work after the asynchronous failure limit")
	}
}

// Unreachable ores are blacklisted, not counted toward the halt limit (live 2026-11-26: the miner halted
// with only unreachable ores known instead of exploring).
func TestDiamondMinerOrePlanFailureBlacklistsWithoutHalting(t *testing.T) {
	e := minerReviewFixture(t, true)
	m := e.mod
	m.consecutiveFailures = minerMaxConsecutiveFails - 1
	ore := miner.Pos{X: 9, Y: -58, Z: 9}
	for i := 0; i < 3; i++ {
		m.planCh = make(chan minerPlanResult, 1)
		m.planCh <- minerPlanResult{gen: m.planGen, start: e.feet, dimension: e.w.Self.Dimension, kind: minerPlanOre, ores: []miner.Pos{ore}}
		m.pollPlanResult(e.ctx, e.w)
	}
	if m.state == minerStateHalted || m.consecutiveFailures != minerMaxConsecutiveFails-1 {
		t.Fatalf("ore plan failures changed halt state: state=%s failures=%d", m.state, m.consecutiveFailures)
	}
	if f := m.targetFails[ore]; f.count < 3 {
		t.Fatalf("ore failure count = %d, want >= 3 (blacklisted)", f.count)
	}
}

func TestDiamondMinerPlannerReadsBulkBlocksWithFallback(t *testing.T) {
	e := minerReviewFixture(t, false)
	e.w.Self.Dimension = 1
	var ids [4096]uint32
	var oreID uint32
	for hash := range xray.ResolveBlockHashes("deepslate_diamond_ore") {
		oreID = hash
		break
	}
	const sx, sy, sz = -1, -4, 0
	ids[15<<8|3<<4|6] = oreID
	calls := map[[4]int32]int{}
	e.w.BlockIDsSub = func(dim, x, y, z int32) (*[4096]uint32, bool) {
		calls[[4]int32{dim, x, y, z}]++
		return &ids, dim == e.w.Self.Dimension && x == sx && y == sy && z == sz
	}
	e.w.BlockAt = func(x, y, z int32) (string, bool) { return "minecraft:stone", true }
	req := e.mod.buildPlanRequest(e.w, minerPlanOre, e.feet, nil, miner.Pos{})
	for range 2 {
		got, ok := req.blockAt(-1, -58, 3)
		if !ok || miner.Classify(got) != miner.Ore {
			t.Fatal("planner missed ore at the bulk lookup's signed coordinates")
		}
		if fallback, ok := req.blockAt(16, -58, 3); !ok || fallback != "minecraft:stone" {
			t.Fatal("missing bulk sub-chunk did not fall back to cell lookup")
		}
	}
	if len(calls) != 2 || calls[[4]int32{1, sx, sy, sz}] != 1 || calls[[4]int32{1, 1, sy, sz}] != 1 {
		t.Fatalf("planner did not memoize one lookup per sub-chunk: %v", calls)
	}
}

func TestDiamondMinerWatchdogAllowsLongBreak(t *testing.T) {
	e := minerReviewFixture(t, true)
	dest := miner.Pos{Y: -58, Z: 1}
	ore := miner.Pos{Y: -57, Z: 1}
	e.setBlock(ore, "minecraft:deepslate_diamond_ore")
	minerReviewStep(e, miner.Step{Feet: dest, Dir: miner.Pos{Z: 1}, Dig: []miner.Pos{ore}})
	m := e.mod
	m.breakTool = e.w.ItemName(e.w.HeldItem())
	m.breaker.start(minerReviewInput(e), protocol.BlockPos{ore.X, ore.Y, ore.Z}, 100)
	for tick := 0; tick < 300 && m.blocksBroken == 0; tick++ {
		if err := m.OnTick(e.ctx, e.w); err != nil {
			t.Fatal(err)
		}
		if tick%3 == 0 {
			p := minerReviewInput(e)
			m.OnClientPacket(e.ctx, e.w, p)
			if minerReviewHasAction(p, protocol.PlayerActionAbortBreak) {
				t.Fatalf("watchdog aborted the original break at tick %d", tick)
			}
		}
	}
	if m.blocksBroken != 1 || m.consecutiveFailures != 0 {
		t.Fatalf("watchdog canceled the advancing break: blocks=%d, failures=%d", m.blocksBroken, m.consecutiveFailures)
	}
}

func TestDiamondMinerRejectsPlanAfterPlayerMoved(t *testing.T) {
	e := minerReviewFixture(t, true)
	m := e.mod
	m.setSyncForTest(false)
	ore := miner.Pos{Y: -58, Z: 3}
	e.setBlock(ore, "minecraft:deepslate_diamond_ore")
	req := m.buildPlanRequest(e.w, minerPlanOre, e.feet, []miner.Pos{ore}, miner.Pos{})
	blockAt := req.blockAt
	entered, unblock := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer func() { once.Do(func() { close(unblock) }) }()
	var enterOnce sync.Once
	req.blockAt = func(x, y, z int32) (string, bool) {
		enterOnce.Do(func() { close(entered) })
		<-unblock
		return blockAt(x, y, z)
	}
	m.dispatchPlan(e.ctx, e.w, req)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("planner worker never started")
	}
	e.w.Self.Pos[0] += 1
	once.Do(func() { close(unblock) })
	deadline := time.Now().Add(2 * time.Second)
	for m.planPending && time.Now().Before(deadline) {
		m.pollPlanResult(e.ctx, e.w)
		time.Sleep(time.Millisecond)
	}
	if m.planPending || m.hasActiveStep() {
		t.Fatal("an async plan computed from old player feet was applied")
	}
}

func TestDiamondMinerSerializesPlannerAcrossCancellation(t *testing.T) {
	e := minerReviewFixture(t, false)
	m := e.mod
	m.setSyncForTest(false)
	entered, unblock := make(chan struct{}), make(chan struct{})
	defer close(unblock)
	first := m.buildPlanRequest(e.w, minerPlanReturn, e.feet, nil, miner.Pos{Y: -58, Z: 1})
	blockAt := first.blockAt
	var once sync.Once
	first.blockAt = func(x, y, z int32) (string, bool) {
		once.Do(func() { close(entered) })
		<-unblock
		return blockAt(x, y, z)
	}
	m.dispatchPlan(e.ctx, e.w, first)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first planner did not start")
	}
	m.cancelPlan()
	second := m.buildPlanRequest(e.w, minerPlanReturn, e.feet, nil, miner.Pos{Y: -58, Z: 1})
	m.dispatchPlan(e.ctx, e.w, second)
	if m.planPending {
		t.Fatal("started a second planner before the canceled worker returned")
	}
}

func TestDiamondMinerBoundsAndExpiresFailedTargets(t *testing.T) {
	e := minerReviewFixture(t, false)
	m := e.mod
	for x := int32(0); x < 1000; x++ {
		m.recordTargetFailure(miner.Pos{X: x})
	}
	if n := len(m.targetFails); n > 512 {
		t.Errorf("retained %d failed targets", n)
	}
	ore := miner.Pos{Y: -58, Z: 1}
	e.setBlock(ore, "minecraft:deepslate_diamond_ore")
	m.ores.Add(ore)
	for range minerMaxTargetFails {
		m.recordTargetFailure(ore)
	}
	if len(m.candidateOres(e.w, e.feet)) != 0 {
		t.Fatal("recently blacklisted ore was selected")
	}
	m.tickCount += minerSkipTTL
	if len(m.candidateOres(e.w, e.feet)) != 1 {
		t.Fatal("blacklist did not expire")
	}
}

type minerBlockedWalker struct {
	entered chan struct{}
	unblock chan struct{}
	fakeMinerWalker
}

func (w *minerBlockedWalker) HoldForward(on bool) error {
	if on {
		close(w.entered)
		<-w.unblock
	}
	return w.fakeMinerWalker.HoldForward(on)
}

// HoldForwardWith routes through the blocking HoldForward (the embedded one would bypass it).
func (w *minerBlockedWalker) HoldForwardWith(req WalkRequest) error { return w.HoldForward(req.On) }

func TestDiamondMinerCoalescesPendingWalkerCalls(t *testing.T) {
	e := minerReviewFixture(t, true)
	m := e.mod
	m.setSyncForTest(false)
	w := &minerBlockedWalker{entered: make(chan struct{}), unblock: make(chan struct{})}
	m.SetWalker(w, nil)
	before := runtime.NumGoroutine()
	m.setForward(e.ctx, e.w, true)
	select {
	case <-w.entered:
	case <-time.After(2 * time.Second):
		close(w.unblock)
		t.Fatal("walker never received forward hold")
	}
	for i := 0; i < 200; i++ {
		m.setForward(e.ctx, e.w, i%2 != 0)
	}
	m.setForward(e.ctx, e.w, false)
	pending := runtime.NumGoroutine() - before
	close(w.unblock)
	m.sessionClose()
	if pending > 10 || w.Held() {
		t.Fatalf("blocked walker accumulated %d goroutines or missed the final release", pending)
	}
}

// Realm chunks load as the player moves: an explore plan blocked by unknown terrain waits for them a few
// times (same direction, no failure counted) before turning.
func TestDiamondMinerExploreWaitsForUnloadedChunks(t *testing.T) {
	e := minerReviewFixture(t, true)
	m := e.mod
	m.exploreDir = miner.Pos{Z: 1}
	fail := func(f miner.PlanFailure) {
		m.planCh = make(chan minerPlanResult, 1)
		m.planCh <- minerPlanResult{gen: m.planGen, start: e.feet, dimension: e.w.Self.Dimension, kind: minerPlanExplore, failure: f}
		m.pollPlanResult(e.ctx, e.w)
	}
	for i := 0; i < minerChunkWaitTries; i++ {
		fail(miner.PlanUnknownTerrain)
		if m.exploreDir != (miner.Pos{Z: 1}) || m.exploreTurns != 0 || m.consecutiveFailures != 0 {
			t.Fatalf("wait %d: dir=%v turns=%d failures=%d, want to keep waiting the same way", i, m.exploreDir, m.exploreTurns, m.consecutiveFailures)
		}
		if m.chunkWaitTil != m.tickCount+minerChunkWaitTicks {
			t.Fatalf("wait %d: next explore at tick %d, want %d", i, m.chunkWaitTil, m.tickCount+minerChunkWaitTicks)
		}
	}
	fail(miner.PlanUnknownTerrain)
	if m.exploreDir == (miner.Pos{Z: 1}) || m.exploreTurns != 1 {
		t.Fatalf("after %d waits: dir=%v turns=%d, want a 90° turn", minerChunkWaitTries, m.exploreDir, m.exploreTurns)
	}
	dir := m.exploreDir
	fail(miner.PlanNoSafeRoute) // a real dead end turns right away
	if m.exploreDir == dir || m.exploreTurns != 2 {
		t.Fatalf("no-safe-route: dir=%v turns=%d, want an immediate turn", m.exploreDir, m.exploreTurns)
	}
}
