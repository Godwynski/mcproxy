package hack

import (
	"fmt"
	"math"
	"strings"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	minerMaxPacketRecoveries  = 3   // bounded temporary packet->keys recoveries before staying in keys
	minerPacketSettleTicks    = 20  // ticks to wait for a stable server position before re-engaging packet
	minerPacketKeysStepTicks  = 40  // max ticks in temporary keys fallback before re-engaging packet
	minerPacketCleanReset     = 4   // clean packet steps required to reset the recovery retry counter
	minerMaxWalkFails         = 3   // key presses in a row MuMu may refuse before the miner stops
	minerManualIdleTicks      = 100 // 5s of zero manual input before opt-in auto-resume
	minerNoTargetRecoverTicks = 120 // 6s with no active target/plan/break triggers transient skip reset + rotate
	minerEdgeCenterMaxTicks   = 40  // max ticks nudging off a non-standable block edge before failing normally
)

// minerSupervisor owns realtime recovery policy, bounded packet->keys recovery, manual takeover
// auto-yield, and progress telemetry for DiamondMiner.
type minerSupervisor struct {
	recoveryReason string

	// keysFallback presses keys although Movement says packet. The setting itself stays as the user
	// saved it, so the next run starts with packets again.
	keysFallback bool

	// Temporary packet -> keys recovery state.
	packetRecovering   bool
	packetRecoverCount int
	packetRecoverStart uint64
	packetRecoverSteps int
	packetCleanSteps   int
	lastFeet           miner.Pos
	hasLastFeet        bool
	stableTicks        int

	// Manual takeover auto-yield state.
	manualYielded   bool
	manualIdleTicks uint64

	// Independent progress counters (not skewed by eating, healing, or slow picks).
	confirmedBlocks int
	anchorFeet      miner.Pos
	hasAnchor       bool
	lastDispTick    uint64
	noTargetTicks   uint64

	// Post-drop free slot verification.
	dropVerifyPending bool
	dropFreeBefore    int

	// Edge-overhang auto-centering when the player's 0.6-wide hitbox rests on an adjacent cell.
	edgeCenterActive bool
	edgeCenterTarget miner.Pos
	edgeCenterTicks  uint64
}

func (s *minerSupervisor) reset() {
	*s = minerSupervisor{}
}

// hasManualMoveInput reports whether the raw client PlayerAuthInput contains deliberate
// movement keys (WASD or jump). Only meaningful in packet mode where the proxy does not
// inject emulator key events.
func hasManualMoveInput(p *packet.PlayerAuthInput) bool {
	if p == nil || !p.InputData.Present() {
		return false
	}
	for _, flag := range [...]int{
		packet.InputFlagUp,
		packet.InputFlagDown,
		packet.InputFlagLeft,
		packet.InputFlagRight,
		packet.InputFlagJumping,
	} {
		if p.InputData.Load(flag) {
			return true
		}
	}
	return false
}

// handlePacketRejection handles a puppet correction burst by releasing packet control and
// attempting a bounded temporary fallback to keys mode before re-engaging packet mode.
func (m *DiamondMiner) handlePacketRejection(ctx Ctx, w *World, reason string) {
	m.breaker.abort()
	m.stopPlan(ctx, w)
	m.releasePuppet(ctx, w)
	m.pup = nil

	if m.walker == nil {
		m.sv.recoveryReason = "packet-rejected"
		m.halt(ctx, w, "packet movement rejected: "+reason)
		return
	}

	if m.sv.packetRecoverCount < minerMaxPacketRecoveries {
		m.sv.packetRecoverCount++
		m.sv.packetRecovering = true
		m.sv.packetRecoverStart = m.tickCount
		m.sv.packetRecoverSteps = 0
		m.sv.packetCleanSteps = 0
		m.sv.stableTicks = 0
		m.sv.hasLastFeet = false
		m.sv.recoveryReason = fmt.Sprintf("packet-resync(%d/%d)", m.sv.packetRecoverCount, minerMaxPacketRecoveries)
		m.sv.keysFallback = true
		if ctx != nil {
			_ = ctx.Say(fmt.Sprintf("Diamond Miner: packet movement rejected (%s), temporary keys recovery (%d/%d)",
				reason, m.sv.packetRecoverCount, minerMaxPacketRecoveries))
		}
		return
	}

	m.sv.packetRecovering = false
	m.sv.recoveryReason = "keys-fallback(retries-exhausted)"
	m.sv.keysFallback = true
	if ctx != nil {
		_ = ctx.Say("Diamond Miner: packet movement rejected (" + reason + "), retries exhausted; pressing keys instead until you stop")
	}
}

// onStepReached updates supervisor progress and temporary recovery counters.
func (m *DiamondMiner) onStepReached(feet miner.Pos) {
	m.sv.anchorFeet = feet
	m.sv.hasAnchor = true
	m.sv.lastDispTick = m.tickCount
	m.sv.noTargetTicks = 0
	if m.sv.packetRecovering {
		m.sv.packetRecoverSteps++
		return
	}
	if m.packetMode() {
		m.sv.packetCleanSteps++
		if m.sv.packetCleanSteps >= minerPacketCleanReset && m.sv.packetRecoverCount > 0 {
			m.sv.packetRecoverCount = 0
		}
		if strings.HasPrefix(m.sv.recoveryReason, "packet-resync") ||
			m.sv.recoveryReason == "no-target-rotate" || m.sv.recoveryReason == "drop-unverified" {
			m.sv.recoveryReason = ""
		}
	}
}

// supervisorTick runs once per server tick in OnTick to manage bounded packet re-engagement,
// displacement/no-target recovery, and post-drop slot verification.
func (m *DiamondMiner) supervisorTick(ctx Ctx, w *World) {
	if w == nil || !m.Enabled() || m.state == minerStateHalted {
		return
	}
	feet := selfFeetPos(w)
	if !m.sv.hasAnchor || feet != m.sv.anchorFeet {
		m.sv.anchorFeet = feet
		m.sv.hasAnchor = true
		m.sv.lastDispTick = m.tickCount
	}

	// Verify whether a junk drop actually freed a slot once inventory is idle.
	if m.sv.dropVerifyPending && !m.sup.dropping && !m.sup.invBusy() {
		m.sv.dropVerifyPending = false
		if w.FreeSlots() > m.sv.dropFreeBefore {
			if m.sv.recoveryReason == "drop-junk" || m.sv.recoveryReason == "consolidate-inv" {
				m.sv.recoveryReason = ""
			}
		} else {
			m.sv.recoveryReason = "drop-unverified"
		}
	} else if m.sv.recoveryReason == "drop-junk" && !m.sup.dropping && !m.sup.invBusy() {
		m.sv.recoveryReason = ""
	}

	// Temporary packet -> keys recovery: wait for a step or stable server position, then re-engage packet.
	if m.sv.packetRecovering {
		if m.sv.hasLastFeet && feet == m.sv.lastFeet {
			m.sv.stableTicks++
		} else {
			m.sv.lastFeet = feet
			m.sv.hasLastFeet = true
			m.sv.stableTicks = 0
		}
		elapsed := m.tickCount - m.sv.packetRecoverStart
		if m.sv.packetRecoverSteps >= 1 || (elapsed >= minerPacketKeysStepTicks && m.sv.stableTicks >= minerPacketSettleTicks/2) || elapsed >= minerPacketKeysStepTicks*2 {
			m.setForward(ctx, w, false)
			m.stopPlan(ctx, w)
			m.pup = nil
			m.sv.keysFallback = false
			m.sv.packetRecovering = false
			m.sv.recoveryReason = ""
			m.lastProgressTick = m.tickCount
			if ctx != nil {
				_ = ctx.Say("Diamond Miner: re-engaging packet movement")
			}
		}
		return
	}

	// Don't count no-target ticks while paused (eating, sorting, healing, manual yield), retreating, or planning.
	if m.state == minerStatePaused || m.state == minerStateRetreat || m.hasActiveStep() || len(m.shellQueue) > 0 || m.breaker.active || m.planPending {
		m.sv.noTargetTicks = 0
		return
	}

	m.sv.noTargetTicks++
	if m.sv.noTargetTicks >= minerNoTargetRecoverTicks {
		m.sv.noTargetTicks = 0
		clear(m.skipCells)
		m.exploreDir = miner.Pos{X: -m.exploreDir.Z, Z: m.exploreDir.X}
		m.sv.recoveryReason = "no-target-rotate"
	}
}

// handleManualInput checks for deliberate player movement in packet mode and yields control
// cleanly. Returns true if the packet should pass straight through to the server untouched.
func (m *DiamondMiner) handleManualInput(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if !m.autoYield.Value {
		return false
	}
	manual := hasManualMoveInput(p)
	if manual {
		if !m.sv.manualYielded {
			m.breaker.abort()
			m.stopPlan(ctx, w)
			m.setForward(ctx, w, false)
			m.releasePuppet(ctx, w)
			m.sv.manualYielded = true
			m.sv.manualIdleTicks = 0
			m.sv.recoveryReason = "manual-yield"
			m.pauseFor(ctx, w, "manual")
			if ctx != nil {
				_ = ctx.Say("Diamond Miner: yielded to manual movement")
			}
		} else {
			m.sv.manualIdleTicks = 0
		}
		m.breaker.flushAbort(p)
		m.syncWorldState(w)
		return true
	}
	if !m.sv.manualYielded {
		return false
	}
	if m.autoResume.Value {
		m.sv.manualIdleTicks++
		if m.sv.manualIdleTicks >= minerManualIdleTicks {
			m.sv.manualYielded = false
			m.sv.manualIdleTicks = 0
			m.sv.recoveryReason = ""
			m.pauseReason = ""
			m.pup = nil
			m.state = minerStateMining
			m.lastProgressTick = m.tickCount
			if ctx != nil {
				_ = ctx.Say("Diamond Miner: resuming after manual idle")
			}
			return false
		}
	}
	m.breaker.flushAbort(p)
	m.syncWorldState(w)
	return true
}

// findStandableFootprintWith returns a standable cell overlapping the player's 0.6-wide hitbox
// (or an adjacent cardinal cell if the player is standing on a non-standable block like sculk).
func findStandableFootprintWith(w *World, feet mgl32.Vec3, unsafe bool) (miner.Pos, bool) {
	if w == nil {
		return miner.Pos{}, false
	}
	g := liveWorldGrid{w: w}
	center := standCell(w, feet)
	if miner.StandableWith(g, center, unsafe) {
		return center, true
	}

	minX := int32(math.Floor(float64(feet.X() - puppetHalfWidth - 0.05)))
	maxX := int32(math.Floor(float64(feet.X() + puppetHalfWidth + 0.05)))
	minZ := int32(math.Floor(float64(feet.Z() - puppetHalfWidth - 0.05)))
	maxZ := int32(math.Floor(float64(feet.Z() + puppetHalfWidth + 0.05)))
	baseY := int32(math.Floor(float64(feet.Y()) + 0.05))

	best := miner.Pos{}
	bestDist := math.Inf(1)
	found := false
	consider := func(c miner.Pos) {
		if !miner.StandableWith(g, c, unsafe) {
			return
		}
		dx := float64(c.X) + 0.5 - float64(feet.X())
		dz := float64(c.Z) + 0.5 - float64(feet.Z())
		d := dx*dx + dz*dz
		if !found || d < bestDist {
			best, bestDist, found = c, d, true
		}
	}

	for x := minX; x <= maxX; x++ {
		for z := minZ; z <= maxZ; z++ {
			consider(miner.Pos{X: x, Y: baseY, Z: z})
		}
	}
	if !found {
		for x := minX; x <= maxX; x++ {
			for z := minZ; z <= maxZ; z++ {
				consider(miner.Pos{X: x, Y: baseY - 1, Z: z})
			}
		}
	}
	if !found {
		for _, d := range [4]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}} {
			consider(miner.Pos{X: center.X + d.X, Y: baseY, Z: center.Z + d.Z})
		}
	}
	return best, found
}

func (m *DiamondMiner) liveFeetVec(w *World) mgl32.Vec3 {
	if m.packetMode() && m.pup != nil && m.pup.engaged {
		return m.pup.body.feet
	}
	return w.Self.Feet()
}

// updateEdgeCenter detects when the floored feet cell is not Standable (e.g., player overhanging
// an edge by 0.01m) and steers onto the nearest standable cell within the hitbox footprint.
func (m *DiamondMiner) updateEdgeCenter(w *World) bool {
	if w == nil {
		return false
	}
	f := m.liveFeetVec(w)
	cur := standCell(w, f)
	g := liveWorldGrid{w: w}
	unsafe := m.isUnsafe()
	if miner.StandableWith(g, cur, unsafe) {
		if m.sv.edgeCenterActive {
			m.sv.edgeCenterActive = false
			m.sv.edgeCenterTicks = 0
			if m.sv.recoveryReason == "edge-center" {
				m.sv.recoveryReason = ""
			}
		}
		return false
	}
	if m.sv.edgeCenterActive {
		m.sv.edgeCenterTicks++
		if m.sv.edgeCenterTicks >= minerEdgeCenterMaxTicks {
			m.sv.edgeCenterActive = false
			m.sv.edgeCenterTicks = 0
			return false
		}
		if miner.StandableWith(g, m.sv.edgeCenterTarget, unsafe) {
			return true
		}
	}
	target, ok := findStandableFootprintWith(w, f, unsafe)
	if !ok {
		m.sv.edgeCenterActive = false
		m.sv.edgeCenterTicks = 0
		return false
	}
	m.sv.edgeCenterActive = true
	m.sv.edgeCenterTarget = target
	m.sv.edgeCenterTicks = 0
	m.sv.recoveryReason = "edge-center"
	return true
}

func clampDir(d int32) int32 {
	switch {
	case d > 0:
		return 1
	case d < 0:
		return -1
	default:
		return 0
	}
}

func (m *DiamondMiner) edgeCenterGoal() (puppetGoal, bool) {
	if !m.sv.edgeCenterActive {
		return puppetGoal{}, false
	}
	return puppetGoal{
		active: true,
		target: mgl32.Vec2{float32(m.sv.edgeCenterTarget.X) + 0.5, float32(m.sv.edgeCenterTarget.Z) + 0.5},
		stop:   true,
	}, true
}
