package hack

import (
	"log/slog"
	"runtime"

	"mcproxy/internal/miner"
	"mcproxy/internal/supervise"
)

// Steering along the planned steps.

// steerOnly aims the yaw servo along the step (pure pursuit onto the corridor centre line). While
// walking the aim is only changed for a new heading: the tunnel walls keep the player straight.
func (m *DiamondMiner) steerOnly(ctx Ctx, w *World, step miner.Step) {
	if step.Dir == (miner.Pos{}) {
		return
	}
	if m.packetMode() {
		m.moveStep, m.hasMoveStep = step, true
		return
	}
	if m.keyMode() {
		m.moveStep, m.hasMoveStep = step, true
		if m.lookAtMining != nil && m.lookAtMining.Value {
			m.holdCamera()
			m.updateYaw(ctx, w)
		} else {
			m.yaw.active = false
			m.yawErr = 0
		}
		if m.forwardHeld {
			m.setForward(ctx, w, true) // refresh keys for the new step
		}
		return
	}
	card := cardinalYaw(step.Dir.X, step.Dir.Z)
	if !m.forwardHeld || !m.yaw.active || yawAngleDiff(m.yaw.want, card) > pursuitMaxDevDeg {
		m.yaw.aim(pursuitYaw(m.inputFeet, step), 0)
	}
	m.updateYaw(ctx, w)
}

// walkYawTol is how far off the heading may be while walking. Step-ups need it tight: touch auto-jump
// only fires when walking squarely into the block (live: stuck at 18° off on an Up step).
func (m *DiamondMiner) walkYawTol() float32 {
	if m.hasActiveStep() && m.plan.Steps[m.stepIdx].Kind == miner.Up {
		return minerStepUpYawTolDeg
	}
	return minerWalkYawTolDeg
}

// updateYaw runs the servo, but never while forward is held. Live 2026-11-26: with the touch joystick
// held the client applies only ~10% of a MovePlayer turn (vs ~60-100% released), and every Reset also
// snaps the player back to its last reported position. So small errors are left to the walls; a real
// turn releases forward, waits for the release to land on the device, then turns.
func (m *DiamondMiner) updateYaw(ctx Ctx, w *World) {
	if !m.yaw.active || m.packetMode() {
		m.yawErr = 0
		return
	}
	m.yawErr = yawAngleDiff(m.yaw.want, m.inputYaw)
	if m.forwardHeld {
		if m.yawErr <= m.walkYawTol() {
			return
		}
		m.setForward(ctx, w, false)
	}
	if m.walker != nil && m.tickCount-m.forwardOffTick < minerTurnSettleTicks {
		return
	}
	m.yawErr = m.yaw.track(ctx, w, m.inputYaw, m.inputTick)
}

func (m *DiamondMiner) steerAndWalk(ctx Ctx, w *World, step miner.Step) {
	m.steerOnly(ctx, w, step)
	if m.canWalk() {
		m.setForward(ctx, w, true)
	}
}

func (m *DiamondMiner) hasActiveStep() bool {
	return m.stepIdx >= 0 && m.stepIdx < len(m.plan.Steps)
}

func (m *DiamondMiner) cancelPlan() {
	m.planGen++
	m.planPending = false
	m.drainPlanCh()
	m.plan = miner.Plan{}
	m.planKind = minerPlanNone
	m.stepIdx = 0
	m.shellQueue = nil
	m.breaker.abort()
	m.breakingShell = false
	if m.grid != nil {
		m.grid.Reset()
	}
}

func (m *DiamondMiner) stopPlan(ctx Ctx, w *World) {
	if m.hasActiveStep() {
		_, _, line, _ := runtime.Caller(1)
		slog.Debug("miner stopPlan", "line", line, "step", m.plan.Steps[m.stepIdx], "feet", selfFeetPos(w))
	}
	m.cancelPlan()
	m.setForward(ctx, w, false)
}

func (m *DiamondMiner) setForward(ctx Ctx, w *World, on bool) {
	// Don't walk while the camera is still far off the target heading (we'd scrape diagonally).
	if on && m.yaw.active && m.yawErr > m.walkYawTol() {
		on = false
	}
	keys := ""
	if on && m.keyMode() {
		keys = m.moveKeys()
	}
	if m.forwardHeld == on && keys == m.keysHeld {
		return
	}
	m.forwardHeld = on
	m.keysHeld = keys
	if !on {
		m.forwardOffTick = m.tickCount
	}
	if m.walker == nil || m.packetMode() {
		return
	}
	var inputMode uint32
	if w != nil {
		inputMode = w.Self.InputMode
	}
	mode, touchX, touchY, touchDrag := "auto", 0.15, 0.74, minerMinTouchDrag
	if m.mgr != nil {
		if mod, ok := m.mgr.Module("autowalk"); ok {
			if aw, ok := mod.(*AutoWalk); ok {
				if aw.mode.Value != "" && aw.mode.Value != "packet" {
					mode = aw.mode.Value
				}
				touchX = aw.touchX.Value
				touchY = aw.touchY.Value
				touchDrag = aw.touchDrag.Value
			}
		}
	}
	req := WalkRequest{
		On:        on,
		InputMode: inputMode,
		Mode:      mode,
		TouchX:    touchX,
		TouchY:    touchY,
		TouchDrag: touchDrag,
	}
	if m.keyMode() {
		req.Mode, req.Keys = "keys", keys
	}
	if m.syncTest {
		m.sendWalk(m.walker, m.onErr, req)
		return
	}
	m.walkMu.Lock()
	m.walkRequest, m.walkQueued = req, true
	if m.lastHoldDone != nil {
		m.walkMu.Unlock()
		return
	}
	done := make(chan struct{})
	m.lastHoldDone = done
	m.walkMu.Unlock()
	go m.runWalker(m.walker, m.onErr, done)
}

func (m *DiamondMiner) runWalker(walker Walker, onErr func(error), done chan struct{}) {
	defer func() {
		m.walkMu.Lock()
		if m.lastHoldDone == done {
			m.lastHoldDone = nil
			close(done)
		}
		m.walkMu.Unlock()
	}()
	for {
		m.walkMu.Lock()
		if !m.walkQueued {
			m.lastHoldDone = nil
			close(done)
			m.walkMu.Unlock()
			return
		}
		req := m.walkRequest
		m.walkQueued = false
		m.walkMu.Unlock()
		_ = supervise.Run(slog.Default(), "diamondminer.walker", func() error {
			m.sendWalk(walker, onErr, req)
			return nil
		})
	}
}

// sendWalk presses or releases the keys and records how it went; OnTick acts on failures.
func (m *DiamondMiner) sendWalk(walker Walker, onErr func(error), req WalkRequest) {
	err := sendMinerWalk(walker, req)
	if err != nil && onErr != nil {
		onErr(err)
	}
	if !req.On {
		return
	}
	m.walkMu.Lock()
	defer m.walkMu.Unlock()
	if m.walkError = err; err == nil {
		m.walkFails = 0
	} else {
		m.walkFails++
	}
}

func sendMinerWalk(walker Walker, req WalkRequest) error {
	if cw, ok := walker.(ConfiguredWalker); ok {
		return cw.HoldForwardWith(req)
	}
	return walker.HoldForward(req.On)
}
