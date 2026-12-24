package hack

import (
	"strings"
	"sync"
	"testing"

	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type recordingConfiguredWalker struct {
	mu   sync.Mutex
	held bool
	reqs []WalkRequest
}

func (w *recordingConfiguredWalker) HoldForward(on bool) error {
	return w.HoldForwardWith(WalkRequest{On: on})
}

func (w *recordingConfiguredWalker) HoldForwardWith(req WalkRequest) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.held = req.On
	w.reqs = append(w.reqs, req)
	return nil
}

func (w *recordingConfiguredWalker) Held() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.held
}

func (w *recordingConfiguredWalker) LastReq() WalkRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.reqs) == 0 {
		return WalkRequest{}
	}
	return w.reqs[len(w.reqs)-1]
}

func anyBlockHash(query string) uint32 {
	for id := range xray.ResolveBlockHashes(query) {
		return id
	}
	return 999999
}

func hasSayContaining(said []string, substr string) bool {
	for _, s := range said {
		if strings.Contains(s, substr) {
			return true
		}
	}
	return false
}

func TestMinerProbeFullPassSequence(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.w.Self.InputMode = packet.InputModeTouch
	// Solid deepslate volume with a 1x2 corridor at z=0..2 (clear 2 cells ahead for forward,
	// then a solid deepslate wall at z=3 and z=4 for break + through-wall!).
	env.fillBox(-4, -60, -2, 4, -54, 7, "minecraft:deepslate")
	for z := int32(0); z <= 2; z++ {
		env.setBlock(miner.Pos{X: 0, Y: -58, Z: z}, "minecraft:air")
		env.setBlock(miner.Pos{X: 0, Y: -57, Z: z}, "minecraft:air")
	}

	if handled, err := env.mgr.Command(".miner probe"); !handled || err != nil {
		t.Fatalf(".miner probe failed: handled=%v err=%v", handled, err)
	}
	if env.mod.probe == nil || env.mod.probe.step != probeStepYaw {
		t.Fatalf("expected probe to start in yaw step, got %+v", env.mod.probe)
	}

	// Step 1 (yaw): check initial rotateClient to 90, then report yaw=91.5 on tick 3.
	moves := sentTo[*packet.MovePlayer](env.ctx.toClient)
	// Servo aims past the target (client applies only ~65% of a Reset turn): 0 + 90/0.65.
	if len(moves) != 1 || moves[0].Mode != packet.MoveModeReset || yawAngleDiff(moves[0].Yaw, 90/yawServoGain) > 0.5 {
		t.Fatalf("initial yaw command = %+v, want Yaw≈%.1f MoveModeReset", moves, 90/yawServoGain)
	}
	curFeet := mgl32.Vec3{0.5, -58, 0.5}
	sendAuth := func(feet mgl32.Vec3, yaw float32) *packet.PlayerAuthInput {
		env.tick++
		in := authInput(feet.Add(mgl32.Vec3{0, EyeHeight, 0}), env.tick, packet.InputFlagVerticalCollision)
		in.Yaw = yaw
		in.InputMode = packet.InputModeTouch
		out, _ := env.mgr.HandleClient(in)
		return out.(*packet.PlayerAuthInput)
	}

	sendAuth(curFeet, 0)    // tick 1: still 0
	sendAuth(curFeet, 45)   // tick 2: turning
	sendAuth(curFeet, 91.5) // tick 3: within 5° of 90 -> PASS, servo turns back toward 0
	if env.mod.probe == nil || env.mod.probe.step != probeStepYaw || !env.mod.probe.restoring {
		t.Fatalf("expected probe to wait for yaw restore after PASS, got %+v", env.mod.probe)
	}
	sendAuth(curFeet, 0) // tick 4: camera back at 0 -> starts forward

	if env.mod.probe == nil || env.mod.probe.step != probeStepForward {
		t.Fatalf("expected transition to forward step after yaw PASS, got %+v", env.mod.probe)
	}
	if !env.walker.Held() {
		t.Fatalf("expected forward held at start of forward step")
	}
	moves = sentTo[*packet.MovePlayer](env.ctx.toClient)
	// Back toward 0 from 91.5, aimed past 0 because the learned gain is < 1.
	if len(moves) < 2 || moves[1].Yaw >= 0 || moves[1].Yaw < -90 {
		t.Fatalf("expected servo command back past 0 after yaw step, got %+v", moves)
	}

	// Step 2 (forward): hold 10 ticks moving +0.18/tick from tick 2 -> 1.62 blocks into z=2.12,
	// then release: coast 1 tick (0.08), stop on tick 2 (0.00).
	for i := 1; i <= 10; i++ {
		if i >= 2 {
			curFeet[2] += 0.18
		}
		sendAuth(curFeet, 0)
	}
	if env.walker.Held() {
		t.Fatalf("expected forward released after 10 hold ticks")
	}
	curFeet[2] += 0.08
	sendAuth(curFeet, 0) // release tick 1: still coasting
	sendAuth(curFeet, 0) // release tick 2: delta=0 < 0.05 -> PASS, starts break at (0,-58,3)!

	if env.mod.probe == nil || env.mod.probe.step != probeStepBreak {
		t.Fatalf("expected transition to break step after forward PASS, got %+v", env.mod.probe)
	}
	if env.mod.probe.breakTarget != (miner.Pos{X: 0, Y: -58, Z: 3}) {
		t.Fatalf("break target = %+v, want (0,-58,3)", env.mod.probe.breakTarget)
	}

	// Step 3 (break): diamond pick Eff V on deepslate = 3 ticks; emit 3 auth ticks, then UpdateBlock air + AddItemActor.
	for i := 0; i < 3; i++ {
		sendAuth(curFeet, 0)
	}
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 3}, "minecraft:air")
	env.mgr.HandleServer(&packet.UpdateBlock{
		Position:          protocol.BlockPos{0, -58, 3},
		NewBlockRuntimeID: 0,
	})
	// Spawn item drop at (0.5, -58, 3.5).
	env.mgr.HandleServer(&packet.AddItemActor{
		EntityRuntimeID: 500,
		EntityUniqueID:  500,
		Position:        mgl32.Vec3{0.5, -58, 3.5},
		Item:            item(13, 1),
	})

	if env.mod.probe == nil || env.mod.probe.step != probeStepWall {
		t.Fatalf("expected transition to wall step after break PASS, got %+v", env.mod.probe)
	}

	// Step 4 (through-wall): should pick (0,-57,4) behind solid (0,-57,3); send 3 ticks then server restores it (REJECTED).
	wallTgt := env.mod.probe.breakTarget
	for i := 0; i < 3; i++ {
		sendAuth(curFeet, 0)
	}
	env.mgr.HandleServer(&packet.UpdateBlock{
		Position:          protocol.BlockPos{wallTgt.X, wallTgt.Y, wallTgt.Z},
		NewBlockRuntimeID: anyBlockHash("deepslate"),
	})

	if env.mod.probe == nil || env.mod.probe.step != probeStepPickup {
		t.Fatalf("expected transition to pickup step after wall REJECTED, got %+v", env.mod.probe)
	}

	// Step 5 (pickup): RemoveActor + InventorySlot adding cobblestone -> PASS -> Step 6 autojump + summary -> done!
	env.mgr.HandleServer(&packet.RemoveActor{EntityUniqueID: 500})
	env.mgr.HandleServer(&packet.InventorySlot{
		WindowID: protocol.WindowIDInventory,
		Slot:     5,
		NewItem:  item(13, 1),
	})

	if env.mod.probe != nil {
		t.Fatalf("expected probe to complete after pickup PASS, still at step %d", env.mod.probe.step)
	}
	if env.walker.Held() {
		t.Fatalf("forward still held after probe finished")
	}
	res := env.mod.LastProbe()
	if !res.HasRun || res.Yaw != "PASS" || res.YawLatency != 3 ||
		res.Forward != "PASS" || res.FwdStart != 2 || res.FwdStop != 2 ||
		res.Break != "PASS" || res.BreakTicks != 3 ||
		res.Wall != "REJECTED" || res.Pickup != "PASS" || res.Mode != "touch" {
		t.Fatalf("unexpected ProbeResults: %+v", res)
	}
	wantSummary := "probe: yaw=PASS forward=PASS break=PASS wall=REJECTED pickup=PASS mode=touch"
	if !hasSayContaining(env.ctx.said, wantSummary) {
		t.Fatalf("missing summary %q in %v", wantSummary, env.ctx.said)
	}
	if !hasSayContaining(env.ctx.said, "eff=5") {
		t.Fatalf("expected enchant level eff=5 reported in break step, got %v", env.ctx.said)
	}
}

func TestMinerProbeTimeoutsAndYawGate(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.w.Self.InputMode = packet.InputModeMouse
	env.fillBox(-4, -60, -2, 4, -54, 6, "minecraft:deepslate")
	for z := int32(0); z <= 2; z++ {
		env.setBlock(miner.Pos{X: 0, Y: -58, Z: z}, "minecraft:air")
		env.setBlock(miner.Pos{X: 0, Y: -57, Z: z}, "minecraft:air")
	}

	_, _ = env.mgr.Command(".miner probe")
	curFeet := mgl32.Vec3{0.5, -58, 0.5}
	sendAuth := func(feet mgl32.Vec3, yaw float32) {
		env.tick++
		in := authInput(feet.Add(mgl32.Vec3{0, EyeHeight, 0}), env.tick, packet.InputFlagVerticalCollision)
		in.Yaw = yaw
		in.InputMode = packet.InputModeMouse
		env.mgr.HandleClient(in)
	}

	// Step 1 (yaw): never turns for 40 ticks -> FAIL.
	for i := 0; i < probeYawTimeoutTicks; i++ {
		sendAuth(curFeet, 0)
	}
	if env.mod.probe == nil || env.mod.probe.step != probeStepForward {
		t.Fatalf("expected forward step after yaw timeout, got %+v", env.mod.probe)
	}

	// Step 2 (forward): hold 10 ticks with zero movement -> release -> stops tick 1 -> FAIL (moved < 0.5).
	for i := 0; i < probeForwardHoldTicks+1; i++ {
		sendAuth(curFeet, 0)
	}
	if env.walker.Held() {
		t.Fatalf("forward must be released after forward FAIL")
	}
	// At z=0, (0,-58,1) is air -> Step 3 (break) SKIPs!
	// Step 4 (wall) picks a side solid block behind solid occluder (e.g. (2,-58,0) behind (1,-58,0)) -> let it timeout!
	if env.mod.probe == nil || env.mod.probe.step != probeStepWall {
		t.Fatalf("expected wall step (break skipped because z=1 is air), got %+v", env.mod.probe)
	}
	for i := 0; i < 3+probeBreakExtraTicks; i++ {
		sendAuth(curFeet, 0)
	}
	// Step 5 (pickup) SKIPs (no break), Step 6 finishes!
	if env.mod.probe != nil {
		t.Fatalf("expected probe finished after wall timeout, got step=%d", env.mod.probe.step)
	}

	res := env.mod.LastProbe()
	if res.Yaw != "FAIL" || res.Forward != "FAIL" || res.Break != "SKIP" || res.Wall != "REJECTED" || res.Pickup != "SKIP" || res.Mode != "mouse" {
		t.Fatalf("unexpected timeout ProbeResults: %+v", res)
	}

	// Yaw FAILED -> `.miner start` must refuse without `force`.
	env.ctx.said = nil
	_, _ = env.mgr.Command(".miner start")
	if env.mod.Enabled() {
		t.Fatalf(".miner start must refuse when last probe yaw FAILED")
	}
	if !hasSayContaining(env.ctx.said, "Start anyway") {
		t.Fatalf("expected refusal naming the Start anyway button, got %v", env.ctx.said)
	}

	// `.miner start force` overrides refusal and enables mining.
	_, _ = env.mgr.Command(".miner start force")
	if !env.mod.Enabled() || env.mod.state != minerStateMining {
		t.Fatalf(".miner start force did not start miner: enabled=%v state=%s", env.mod.Enabled(), env.mod.state)
	}

	// Forward stop-timeout path: moves >=0.5 while held, then keeps sliding >0.05/tick for 20 ticks -> FAIL.
	envSlide := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	envSlide.w.Self.HeldSlot = 5 // empty slot; verifies Step 4 equips bestPickaxe when Step 3 is skipped
	envSlide.fillBox(-4, -60, -2, 4, -54, 12, "minecraft:deepslate")
	for z := int32(0); z <= 10; z++ {
		envSlide.setBlock(miner.Pos{X: 0, Y: -58, Z: z}, "minecraft:air")
		envSlide.setBlock(miner.Pos{X: 0, Y: -57, Z: z}, "minecraft:air")
	}
	_, _ = envSlide.mgr.Command(".miner probe")
	slideFeet := mgl32.Vec3{0.5, -58, 0.5}
	sendSlide := func(yaw float32) {
		envSlide.tick++
		in := authInput(slideFeet.Add(mgl32.Vec3{0, EyeHeight, 0}), envSlide.tick, packet.InputFlagVerticalCollision)
		in.Yaw = yaw
		envSlide.mgr.HandleClient(in)
	}
	sendSlide(90) // yaw PASS
	sendSlide(0)  // camera restored -> enters forward
	for i := 0; i < probeForwardHoldTicks; i++ {
		slideFeet[2] += 0.15
		sendSlide(0)
	}
	if envSlide.walker.Held() {
		t.Fatalf("forward not released after hold window")
	}
	for i := 0; i < probeForwardStopTicks; i++ {
		slideFeet[2] += 0.10 // never stops
		sendSlide(0)
	}
	// Now in Step 4 (wall) because Step 3 skipped (ahead is air); verify bestPickaxe (slot 0) was equipped!
	if envSlide.mod.probe == nil || envSlide.mod.probe.step != probeStepWall {
		t.Fatalf("expected wall step after forward stop-timeout FAIL, got %+v", envSlide.mod.probe)
	}
	if envSlide.w.Self.HeldSlot != 0 {
		t.Fatalf("expected Step 4 to equip bestPickaxe (slot 0), held=%d", envSlide.w.Self.HeldSlot)
	}
	if envSlide.mod.probe.res.Forward != "FAIL" {
		t.Fatalf("expected Forward=FAIL on stop timeout, got %s", envSlide.mod.probe.res.Forward)
	}
}

func TestMinerProbeServerRestoresBlockAndPickupTimeout(t *testing.T) {
	// Player stands directly facing solid deepslate wall at z=1 (so forward SKIPs, break tests (0,-58,1),
	// wall tests (0,-58,2) behind (0,-58,1), and pickup times out after 40 ticks!).
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.fillBox(-4, -60, -2, 4, -54, 5, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")

	_, _ = env.mgr.Command(".miner probe")
	curFeet := mgl32.Vec3{0.5, -58, 0.5}
	sendAuth := func(yaw float32) {
		env.tick++
		in := authInput(curFeet.Add(mgl32.Vec3{0, EyeHeight, 0}), env.tick, packet.InputFlagVerticalCollision)
		in.Yaw = yaw
		env.mgr.HandleClient(in)
	}

	// Step 1 (yaw) PASS -> Step 2 (forward) SKIP (wall at z=1) -> enters Step 3 (break at (0,-58,1)).
	sendAuth(90)
	sendAuth(0) // camera restored -> forward step
	if env.mod.probe == nil || env.mod.probe.step != probeStepBreak {
		t.Fatalf("expected break step after forward SKIP, got %+v", env.mod.probe)
	}

	// Step 3 (break): break for 3 ticks, server restores deepslate (non-air) -> FAIL ("server rejected").
	for i := 0; i < 3; i++ {
		sendAuth(0)
	}
	// Also simulate an uncollected drop spawning so we test pickup timeout in Step 5!
	env.mgr.HandleServer(&packet.AddItemActor{
		EntityRuntimeID: 600,
		EntityUniqueID:  600,
		Position:        mgl32.Vec3{0.5, -58, 1.5},
		Item:            item(13, 1),
	})
	env.mgr.HandleServer(&packet.UpdateBlock{
		Position:          protocol.BlockPos{0, -58, 1},
		NewBlockRuntimeID: anyBlockHash("deepslate"),
	})
	if !hasSayContaining(env.ctx.said, "server rejected") {
		t.Fatalf("expected 'server rejected' message on restored block, got %v", env.ctx.said)
	}

	// Step 4 (wall): should target (0,-58,2) behind (0,-58,1); server accepts with air -> wall=ACCEPTED!
	if env.mod.probe == nil || env.mod.probe.step != probeStepWall {
		t.Fatalf("expected wall step, got %+v", env.mod.probe)
	}
	wallTgt := env.mod.probe.breakTarget
	for i := 0; i < 3; i++ {
		sendAuth(0)
	}
	env.setBlock(wallTgt, "minecraft:air")
	env.mgr.HandleServer(&packet.UpdateBlock{
		Position:          protocol.BlockPos{wallTgt.X, wallTgt.Y, wallTgt.Z},
		NewBlockRuntimeID: 0,
	})

	// Step 5 (pickup): wait 40 ticks with no RemoveActor -> FAIL.
	if env.mod.probe == nil || env.mod.probe.step != probeStepPickup {
		t.Fatalf("expected pickup step, got %+v", env.mod.probe)
	}
	for i := 0; i < probePickupTimeoutTicks; i++ {
		sendAuth(0)
	}
	if env.mod.probe != nil {
		t.Fatalf("expected probe done after pickup timeout, got step=%d", env.mod.probe.step)
	}
	res := env.mod.LastProbe()
	if res.Break != "FAIL" || res.Wall != "ACCEPTED" || res.Pickup != "FAIL" || res.Forward != "SKIP" {
		t.Fatalf("unexpected ProbeResults: %+v", res)
	}
}

func TestMinerProbeNoWalkerSkipAndAbortReleasesForward(t *testing.T) {
	// Subtest A: No walker -> forward=SKIP, break timeout -> FAIL, finishes cleanly.
	envNoWalk := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, false)
	envNoWalk.fillBox(-4, -60, -2, 4, -54, 5, "minecraft:deepslate")
	envNoWalk.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	envNoWalk.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")

	_, _ = envNoWalk.mgr.Command(".miner probe")
	curFeet := mgl32.Vec3{0.5, -58, 0.5}
	sendNoWalk := func(yaw float32) {
		envNoWalk.tick++
		in := authInput(curFeet.Add(mgl32.Vec3{0, EyeHeight, 0}), envNoWalk.tick, packet.InputFlagVerticalCollision)
		in.Yaw = yaw
		envNoWalk.mgr.HandleClient(in)
	}
	sendNoWalk(90) // yaw PASS
	sendNoWalk(0)  // camera restored -> forward SKIP (no walker) -> enters break step
	if envNoWalk.mod.probe == nil || envNoWalk.mod.probe.step != probeStepBreak {
		t.Fatalf("expected break step after no-walker forward SKIP, got %+v", envNoWalk.mod.probe)
	}
	// Let break timeout (3 + 20 ticks), then wall timeout (3 + 20 ticks).
	for i := 0; i < 2*(3+probeBreakExtraTicks); i++ {
		sendNoWalk(0)
	}
	if envNoWalk.mod.probe != nil {
		t.Fatalf("expected no-walker probe finished, got step=%d", envNoWalk.mod.probe.step)
	}
	if res := envNoWalk.mod.LastProbe(); res.Forward != "SKIP" || res.Break != "FAIL" {
		t.Fatalf("no-walker probe results = %+v, want Forward=SKIP Break=FAIL", res)
	}

	// Subtest B: Disable mid-forward-hold MUST release forward and abort probe.
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.fillBox(-4, -60, -2, 4, -54, 6, "minecraft:deepslate")
	for z := int32(0); z <= 2; z++ {
		env.setBlock(miner.Pos{X: 0, Y: -58, Z: z}, "minecraft:air")
		env.setBlock(miner.Pos{X: 0, Y: -57, Z: z}, "minecraft:air")
	}
	_, _ = env.mgr.Command(".miner probe")
	env.tick++
	in := authInput(curFeet.Add(mgl32.Vec3{0, EyeHeight, 0}), env.tick, packet.InputFlagVerticalCollision)
	in.Yaw = 90
	env.mgr.HandleClient(in) // yaw PASS
	env.tick++
	in = authInput(curFeet.Add(mgl32.Vec3{0, EyeHeight, 0}), env.tick, packet.InputFlagVerticalCollision)
	env.mgr.HandleClient(in) // camera back at 0 -> enters forward step -> walker held!
	if !env.walker.Held() {
		t.Fatalf("expected forward held during probe forward step")
	}
	if err := env.mgr.SetEnabled("diamondminer", false); err != nil {
		t.Fatalf("SetEnabled(false) error: %v", err)
	}
	if env.walker.Held() {
		t.Fatalf("disable mid-probe did not release forward")
	}
	if env.mod.probe != nil {
		t.Fatalf("disable mid-probe did not clear probe")
	}

	// Subtest C: `.miner stop` mid-forward-hold MUST release forward and abort probe.
	_, _ = env.mgr.Command(".miner probe")
	env.tick++
	in = authInput(curFeet.Add(mgl32.Vec3{0, EyeHeight, 0}), env.tick, packet.InputFlagVerticalCollision)
	in.Yaw = 90
	env.mgr.HandleClient(in)
	env.tick++
	in = authInput(curFeet.Add(mgl32.Vec3{0, EyeHeight, 0}), env.tick, packet.InputFlagVerticalCollision)
	env.mgr.HandleClient(in)
	if !env.walker.Held() {
		t.Fatalf("expected forward held before .miner stop")
	}
	_, _ = env.mgr.Command(".miner stop")
	if env.walker.Held() {
		t.Fatalf(".miner stop mid-probe did not release forward")
	}
	if env.mod.probe != nil {
		t.Fatalf(".miner stop mid-probe did not clear probe")
	}
}

func TestMinerReusesAutoWalkSettings(t *testing.T) {
	w := testWorld()
	w.Self.InputMode = packet.InputModeTouch
	ctx := &fakeCtx{}
	aw := NewAutoWalk()
	dm := NewDiamondMiner()
	dm.setSyncForTest(true)
	cw := &recordingConfiguredWalker{}
	dm.SetWalker(cw, nil)
	mgr := NewManager(ctx, w, "", []Module{aw, dm})
	if err := mgr.Set("diamondminer", "move", "touch"); err != nil { // touch settings only apply in touch mode
		t.Fatal(err)
	}

	// Configure custom AutoWalk settings and verify DiamondMiner reuses them.
	if err := mgr.Set("autowalk", "mode", "touch"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Set("autowalk", "touch_x", "0.22"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Set("autowalk", "touch_y", "0.81"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Set("autowalk", "touch_drag", "0.19"); err != nil {
		t.Fatal(err)
	}

	dm.setForward(ctx, w, true)
	req := cw.LastReq()
	if !req.On || req.Mode != "touch" || req.TouchX != 0.22 || req.TouchY != 0.81 || req.TouchDrag != 0.19 || req.InputMode != packet.InputModeTouch {
		t.Fatalf("WalkRequest = %+v, want AutoWalk settings (touch, 0.22, 0.81, 0.19)", req)
	}
	dm.setForward(ctx, w, false)

	// AutoWalk in "packet" mode falls back to "auto" for device Walker while preserving touch coordinates.
	if err := mgr.Set("autowalk", "mode", "packet"); err != nil {
		t.Fatal(err)
	}
	dm.setForward(ctx, w, true)
	if req := cw.LastReq(); req.Mode != "auto" || req.TouchX != 0.22 {
		t.Fatalf("packet mode fallback = %+v, want Mode=auto TouchX=0.22", req)
	}
	dm.setForward(ctx, w, false)

	// Without AutoWalk in Manager, falls back to 0.15 / 0.74 / 0.14.
	dmSolo := NewDiamondMiner()
	dmSolo.setSyncForTest(true)
	cwSolo := &recordingConfiguredWalker{}
	dmSolo.SetWalker(cwSolo, nil)
	dmSolo.moveMode.Value = "touch"
	_ = NewManager(ctx, w, "", []Module{dmSolo})
	dmSolo.setForward(ctx, w, true)
	req = cwSolo.LastReq()
	// 0.3 drag: the measured minimum that walks on MuMu (live 2026-11-26).
	if req.Mode != "auto" || req.TouchX != 0.15 || req.TouchY != 0.74 || req.TouchDrag != minerMinTouchDrag {
		t.Fatalf("fallback WalkRequest = %+v, want (auto, 0.15, 0.74, %.2f)", req, minerMinTouchDrag)
	}
}

func TestMinerProbeBreakTargetsWallTwoCellsAhead(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, false) // no walker: forward SKIPs in place
	env.fillBox(-4, -60, -2, 4, -54, 6, "minecraft:deepslate")
	for z := int32(0); z <= 1; z++ { // one air cell in front, wall at z=2
		env.setBlock(miner.Pos{X: 0, Y: -58, Z: z}, "minecraft:air")
		env.setBlock(miner.Pos{X: 0, Y: -57, Z: z}, "minecraft:air")
	}
	_, _ = env.mgr.Command(".miner probe")
	feet := mgl32.Vec3{0.5, -58, 0.5}
	for _, yaw := range []float32{90, 0} { // yaw PASS, camera restored -> forward SKIP -> break
		env.tick++
		in := authInput(feet.Add(mgl32.Vec3{0, EyeHeight, 0}), env.tick, packet.InputFlagVerticalCollision)
		in.Yaw = yaw
		env.mgr.HandleClient(in)
	}
	pr := env.mod.probe
	if pr == nil || pr.step != probeStepBreak {
		t.Fatalf("expected break step, got %+v (said %v)", pr, env.ctx.said)
	}
	if want := (miner.Pos{X: 0, Y: -58, Z: 2}); !pr.breakHasTgt || pr.breakTarget != want {
		t.Fatalf("break target = %+v (has=%v), want %+v", pr.breakTarget, pr.breakHasTgt, want)
	}

	// Nothing solid within 2 cells (air at z=2 too) -> SKIP, never reaches further.
	env2 := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, false)
	env2.fillBox(-4, -60, -2, 4, -54, 6, "minecraft:deepslate")
	for z := int32(0); z <= 2; z++ {
		env2.setBlock(miner.Pos{X: 0, Y: -58, Z: z}, "minecraft:air")
		env2.setBlock(miner.Pos{X: 0, Y: -57, Z: z}, "minecraft:air")
	}
	_, _ = env2.mgr.Command(".miner probe")
	for _, yaw := range []float32{90, 0} {
		env2.tick++
		in := authInput(feet.Add(mgl32.Vec3{0, EyeHeight, 0}), env2.tick, packet.InputFlagVerticalCollision)
		in.Yaw = yaw
		env2.mgr.HandleClient(in)
	}
	if !hasSayContaining(env2.ctx.said, "break=SKIP") {
		t.Fatalf("expected break=SKIP with no wall within 2 cells, got %v", env2.ctx.said)
	}
}
