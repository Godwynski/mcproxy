package hack

import (
	"log/slog"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// What the miner does with each of the player's input packets.

// OnClientPacket executes active digging, steering, and forward-hold on PlayerAuthInput ticks.
// OnClientPacket runs the miner on each PlayerAuthInput. In packet mode the miner sees and moves the
// puppet: the client's own position and movement inputs never reach the server while it runs.
func (m *DiamondMiner) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	m.observeClientPacket(ctx, w, pk)
	p, ok := pk.(*packet.PlayerAuthInput)
	if ok && m.selfTest != nil {
		return m.stepSelfTest(ctx, w, p), false
	}
	if !ok || !m.packetMode() || m.yawTest != nil || m.walkTest != nil || m.probe != nil {
		return m.onClientInput(ctx, w, pk)
	}
	m.clientYaw, m.clientPitch = p.Yaw, p.Pitch
	if !m.Enabled() || w.Self.Dead || m.state == minerStateHalted {
		m.releasePuppet(ctx, w)
		return m.onClientInput(ctx, w, pk)
	}
	if m.handleManualInput(ctx, w, p) {
		return p, false
	}
	if m.pup == nil {
		m.pup = newPuppet()
	}
	if !m.pup.engaged {
		m.pup.engage(w, p.Position, p.Yaw)
	}
	q := *p
	q.Position = m.pup.eye()
	w.Self.Pos = q.Position
	// Break times depend on these (5x slower in the air): use the puppet's, not the client's.
	w.Self.OnGround = m.pup.body.onGround
	w.Self.InputData = m.pup.flags
	out, drop := m.onClientInput(ctx, w, &q)
	if drop {
		return out, drop
	}
	qp, ok := out.(*packet.PlayerAuthInput)
	if !ok || !m.pup.engaged {
		return out, false
	}
	var g puppetGoal
	if m.forwardHeld && m.hasMoveStep {
		var next *miner.Step
		if m.hasActiveStep() && m.stepIdx+1 < len(m.plan.Steps) {
			next = &m.plan.Steps[m.stepIdx+1]
		}
		g = routeGoal(m.pup.body.feet, m.moveStep, next)
	} else if eg, ok := m.edgeCenterGoal(); ok && !m.hasActiveStep() && !m.breaker.active {
		g = eg
	}
	if cg, ok := m.areaClimbGoal(); ok {
		g = cg
	}
	if m.breaker.active {
		bp := m.breaker.pos
		g.look = protocol.Option(mgl32.Vec3{float32(bp.X()) + 0.5, float32(bp.Y()) + 0.5, float32(bp.Z()) + 0.5})
	}
	if look, ok := m.supplyLook(); ok {
		g.look = protocol.Option(look)
	}
	if look, ok := m.sealLook(); ok {
		g.look = protocol.Option(look)
	}
	if look, ok := m.plugLook(); ok {
		g.look = protocol.Option(look)
	}
	if look, ok := m.areaFillLook(); ok {
		g.look = protocol.Option(look)
	}
	m.avoidEndermanGaze(w, &g)
	m.pup.camFollow = m.lookAtMining.Value
	qp.Position = p.Position // client eye, for the sync distance
	res := m.pup.apply(ctx, w, qp, g)
	if m.sv.edgeCenterActive && miner.StandableWith(liveWorldGrid{w: w}, standCell(w, m.pup.body.feet), m.isUnsafe()) {
		m.sv.edgeCenterActive = false
		m.sv.edgeCenterTicks = 0
		if m.sv.recoveryReason == "edge-center" {
			m.sv.recoveryReason = ""
		}
	}
	if m.pup.failed != "" {
		m.handlePacketRejection(ctx, w, m.pup.failed)
	}
	return res, false
}

func (m *DiamondMiner) packetMode() bool {
	return m.moveMode != nil && m.moveMode.Value == "packet" && !m.sv.keysFallback
}

// canWalk reports whether the miner can move the player by itself.
func (m *DiamondMiner) canWalk() bool { return m.walker != nil || m.packetMode() }

// releasePuppet hands movement back to the client where the puppet stopped.
func (m *DiamondMiner) releasePuppet(ctx Ctx, w *World) {
	if m.pup != nil && m.pup.engaged && w != nil {
		m.pup.release(ctx, w, m.clientYaw, m.clientPitch)
	}
}

func (m *DiamondMiner) onClientInput(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok {
		return pk, false
	}
	if m.yawTest != nil {
		m.stepYawTest(ctx, w, p)
		return p, false
	}
	if m.walkTest != nil {
		m.stepWalkTest(ctx, w, p)
		return p, false
	}
	m.inputYaw, m.inputTick = p.Yaw, p.Tick
	m.inputFeet = p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
	if m.keyMode() && (m.lookAtMining == nil || !m.lookAtMining.Value) {
		m.yaw.active = false
		m.yawErr = 0
		if m.forwardHeld {
			m.setForward(ctx, w, true)
		}
	} else {
		m.updateYaw(ctx, w)
	}
	busy := minerToolsBusy(w) || w.Self.isSyntheticBreak(p.Tick)
	if pr := m.probe; pr != nil {
		if !m.Enabled() || w.Self.Dead {
			m.abortProbe(ctx, w, "stopped")
			m.breaker.flushAbort(p)
			m.syncWorldState(w)
			return p, false
		}
		feet := minerInputFeet(w, p)
		if busy {
			m.abortProbe(ctx, w, "another module owns the tools")
		} else if pr.breakHasTgt && (pr.step == probeStepBreak || pr.step == probeStepWall) {
			target := pr.breakTarget
			if target == minerFloor(feet) || !safeToDigLive(w, target) ||
				blockCenterDist(p.Position, protocol.BlockPos{target.X, target.Y, target.Z}) > maxBlockReach {
				m.abortProbe(ctx, w, "break target became unsafe")
			}
		}
		m.breaker.flushAbort(p)
		if m.probe != nil {
			m.stepProbeClient(ctx, w, p)
		}
		m.syncWorldState(w)
		return p, false
	}
	if !m.Enabled() || w.Self.Dead || m.state == minerStateHalted || m.state == minerStatePaused {
		m.breaker.flushAbort(p)
		m.setForward(ctx, w, false)
		if m.Enabled() && m.state == minerStatePaused && !w.Self.Dead {
			m.supplyInput(ctx, w, p)
			m.sealInput(ctx, w, p)
		}
		m.syncWorldState(w)
		return p, false
	}

	// Yield cleanly if another module borrows the hotbar slot or owns the active block breaker.
	if busy {
		if m.breaker.active {
			m.breaker.abort()
		}
		m.breaker.flushAbort(p)
		m.setForward(ctx, w, false)
		m.lastProgressTick = m.tickCount
		m.syncWorldState(w)
		return p, false
	}

	playerStarting := false
	playerBusy := false
	if actions, ok := p.BlockActions.Value(); ok {
		for _, act := range actions {
			switch act.Action {
			case protocol.PlayerActionStartBreak:
				playerStarting = true
				playerBusy = true
			case protocol.PlayerActionCrackBreak:
				playerBusy = true
			}
		}
	}
	if m.breaker.flushAbort(p) && !m.hasActiveStep() && len(m.shellQueue) == 0 {
		m.syncWorldState(w)
		return p, false
	}
	if playerStarting {
		m.breaker.active = false
		m.breaker.hasFace = false
		m.breaker.ticksRemaining = 0
		m.setForward(ctx, w, false)
		m.lastProgressTick = m.tickCount
		m.syncWorldState(w)
		return p, false
	}

	m.ensureGrid(w)
	feet := minerInputFeet(w, p)
	m.areaCheckPending(w, feet, p.Position)
	m.breadcrumbs.Push(feet)
	m.recordWalked(feet)

	// Advance reached steps.
	for m.hasActiveStep() && feet == m.plan.Steps[m.stepIdx].Feet {
		slog.Debug("miner step reached", "feet", feet, "idx", m.stepIdx, "of", len(m.plan.Steps))
		m.lastDir = m.plan.Steps[m.stepIdx].Dir
		m.stepIdx++
		m.lastProgressTick = m.tickCount
		m.consecutiveFailures = 0
		m.saidWalkForward = false
		m.onStepReached(feet)
		if m.state == minerStateMining || m.state == minerStateExplore {
			m.enqueueShellOres(w, feet, p.Position)
		}
	}

	// Handle plan completion.
	if m.planKind != minerPlanNone && !m.hasActiveStep() {
		m.setForward(ctx, w, false)
		switch m.state {
		case minerStateRetreat:
			m.plan = miner.Plan{}
			m.planKind = minerPlanNone
			m.stepIdx = 0
			m.state = minerStatePaused
			m.pauseReason = "threat"
			m.retreatPauseTicks = minerRetreatPauseTicks
			if m.seal.wanted {
				m.beginSeal(w)
				if m.seal.skipped != "" {
					slog.Debug("miner seal skipped", "why", m.seal.skipped)
				}
			}
			m.syncWorldState(w)
			return p, false
		case minerStateReturn:
			m.plan = miner.Plan{}
			m.planKind = minerPlanNone
			m.stepIdx = 0
			if feet == m.home {
				m.halt(ctx, w, "returned home")
				return p, false
			}
		default:
			m.plan = miner.Plan{}
			m.planKind = minerPlanNone
			m.stepIdx = 0
		}
	}

	// Only dig toward the adjacent step. Terrain updates may also remove its floor.
	if m.hasActiveStep() {
		step := m.plan.Steps[m.stepIdx]
		if !(minerStepFrom(feet, step) || minerOvershotDown(feet, step)) || !minerStepSupportedWith(w, step.Feet, m.isUnsafe()) {
			m.stopPlan(ctx, w)
			m.breaker.flushAbort(p)
			m.syncWorldState(w)
			return p, false
		}
	}

	// Continue active block break if one is in progress.
	if m.breaker.active {
		pos := m.breaker.pos
		mpos := miner.Pos{X: pos.X(), Y: pos.Y(), Z: pos.Z()}
		name, ok := w.Block(pos.X(), pos.Y(), pos.Z())
		cls := miner.Classify(name)
		safe := ok && (mpos != minerFloor(feet) || m.mayDigOwnFloor(feet, mpos)) && m.safeToDig(w, mpos) &&
			(!m.breakingShell || minerShellContains(feet, mpos) || (m.area.active && m.areaShellOK(feet, mpos, name)))
		invalid := !ok || cls == miner.Air || cls == miner.Passable || !safe ||
			blockCenterDist(p.Position, pos) > maxBlockReach ||
			w.Self.HeldSlot != m.breakSlot || w.ItemName(w.HeldItem()) != m.breakTool
		finished, destroyed := m.breaker.step(p, invalid)
		if invalid {
			if cls != miner.Air && cls != miner.Passable {
				if m.breakingShell && m.area.active {
					if m.area.tries == nil {
						m.area.tries = map[miner.Pos]int{}
					}
					m.area.tries[mpos]++
					// Only discard from shellQueue if max retries reached or block is actually unreachable/unsafe;
					// transient slot-borrow aborts (e.g. KillAura) stay at the front and retry immediately.
					keepForRetry := m.area.tries[mpos] < minerAreaReachTries && safe &&
						blockCenterDist(p.Position, pos) <= maxBlockReach
					if !keepForRetry && len(m.shellQueue) > 0 && m.shellQueue[0] == mpos {
						m.shellQueue = m.shellQueue[1:]
					}
				} else {
					m.stopPlan(ctx, w)
				}
			} else {
				m.setForward(ctx, w, false)
				if ok { // the server finished the block a tick before us: it counts, and an ore still drops
					if m.breakOre && !m.area.active && m.confirmOre != nil && m.confirmOre.Value {
						m.oreConfirm = minerOreConfirm{active: true, pos: mpos}
					} else {
						m.onBlockBroken(mpos)
					}
				}
			}
			m.syncWorldState(w)
			return p, false
		}
		// Valid crack packets count as progress, even for slow tools and sparse inputs.
		m.lastProgressTick = m.tickCount
		if finished && destroyed {
			if cls == miner.Ore && !m.area.active && m.confirmOre != nil && m.confirmOre.Value {
				// Wait for the server's UpdateBlock to confirm the ore actually broke before
				// marking it mined, so lag/rejects never skip a diamond ore.
				retries := 0
				if m.oreConfirm.pos == mpos {
					retries = m.oreConfirm.retries
				}
				m.oreConfirm = minerOreConfirm{active: true, pos: mpos, waitTicks: 0, retries: retries}
				m.setForward(ctx, w, false)
			} else {
				m.areaTrackPending(mpos)
				m.onBlockBroken(mpos)
			}
		}
		if !m.breakingShell && m.hasActiveStep() {
			step := m.plan.Steps[m.stepIdx]
			if step.Kind != miner.Flat { // walking into an Up step hops: digging is 5x slower in the air
				m.steerOnly(ctx, w, step)
				m.setForward(ctx, w, false)
			} else {
				m.steerAndWalk(ctx, w, step)
			}
		}
		m.syncWorldState(w)
		return p, false
	}

	if playerBusy {
		m.setForward(ctx, w, false)
		m.syncWorldState(w)
		return p, false
	}

	// Confirm an ore break landed server-side before moving on; retry if the ore is still there.
	if m.oreConfirm.active {
		m.setForward(ctx, w, false)
		m.lastProgressTick = m.tickCount
		oc := &m.oreConfirm
		name, ok := w.Block(oc.pos.X, oc.pos.Y, oc.pos.Z)
		cls := miner.Classify(name)
		if ok && (cls == miner.Air || cls == miner.Passable) {
			pos := oc.pos
			m.oreConfirm = minerOreConfirm{}
			m.onBlockBroken(pos)
			m.orePickup = minerOrePickup{
				active:      true,
				pos:         pos,
				startPicked: w.PickedUp["minecraft:diamond"],
				startInv:    minerDiamondCount(w),
				waitTicks:   0,
			}
			m.syncWorldState(w)
			return p, false
		}
		oc.waitTicks++
		if oc.waitTicks < minerOreConfirmTicks {
			m.syncWorldState(w)
			return p, false
		}
		if ok && cls == miner.Ore && oc.retries < minerOreMaxRetries {
			oc.retries++
			oc.active = false
			oc.waitTicks = 0
			// Re-mine the unconfirmed ore on this tick (keep it in shellQueue/step).
			m.startBreakCell(ctx, w, p, oc.pos, name, cls)
			m.syncWorldState(w)
			return p, false
		}
		// Give up after retries to avoid an infinite loop.
		pos := oc.pos
		m.oreConfirm = minerOreConfirm{}
		m.onBlockBroken(pos)
	}

	// Brief pickup window after a confirmed diamond ore break so dropped diamonds are collected.
	if m.orePickup.active {
		m.setForward(ctx, w, false)
		m.lastProgressTick = m.tickCount
		op := &m.orePickup
		op.waitTicks++
		gained := w.PickedUp["minecraft:diamond"] > op.startPicked || minerDiamondCount(w) > op.startInv
		if gained || op.waitTicks >= minerOrePickupTicks {
			m.orePickup = minerOrePickup{}
		} else {
			m.syncWorldState(w)
			return p, false
		}
	}

	// Fill approved lava before breaking the block next to it.
	if m.plug.active {
		m.setForward(ctx, w, false)
		m.plugInput(ctx, w, p)
		m.syncWorldState(w)
		return p, false
	}

	if m.areaClimbInput(ctx, w, p, feet) {
		m.syncWorldState(w)
		return p, false
	}

	// Area Mine: bridge hollow floors, plug lava/water, and seal the bottom floor before digging/walking.
	if !m.area.climb.on && m.areaStepFill(ctx, w, p, feet) {
		m.syncWorldState(w)
		return p, false
	}

	// Something fell or was placed into our head cell: dig it out before it suffocates us.
	if m.tryClearHead(ctx, w, p, feet) {
		m.syncWorldState(w)
		return p, false
	}

	// Harvest queued shell ores before advancing to the next step.
	if m.tryDigShellOre(ctx, w, p, feet) {
		m.syncWorldState(w)
		return p, false
	}

	// Execute current step: dig cells in order, steer, and hold forward.
	if m.hasActiveStep() {
		step := m.plan.Steps[m.stepIdx]
		m.steerOnly(ctx, w, step)

		for _, digPos := range step.Dig {
			name, ok := w.Block(digPos.X, digPos.Y, digPos.Z)
			if !ok {
				// Unloaded/unknown cell -> unsafe, replan.
				m.stopPlan(ctx, w)
				m.syncWorldState(w)
				return p, false
			}
			cls := miner.Classify(name)
			if cls == miner.Air || cls == miner.Passable {
				continue
			}
			ownFloor := digPos == minerFloor(feet) && !m.mayDigOwnFloor(feet, digPos)
			if lava, ok := m.plugNextTo(w, digPos); ok && !ownFloor && m.plugEnabled() &&
				blockCenterDist(p.Position, protocol.BlockPos{digPos.X, digPos.Y, digPos.Z}) <= maxBlockReach {
				m.beginPlug(ctx, w, digPos, lava)
				m.syncWorldState(w)
				return p, false
			}
			if ownFloor || !m.safeToDig(w, digPos) {
				m.stopPlan(ctx, w)
				m.syncWorldState(w)
				return p, false
			}
			bpos := protocol.BlockPos{digPos.X, digPos.Y, digPos.Z}
			if blockCenterDist(p.Position, bpos) > maxBlockReach {
				m.stopPlan(ctx, w)
				m.syncWorldState(w)
				return p, false
			}
			if step.Kind != miner.Flat {
				m.setForward(ctx, w, false)
			}
			m.breakingShell = false
			m.startBreakCell(ctx, w, p, digPos, name, cls)
			if m.breaker.active && step.Kind == miner.Flat && m.canWalk() {
				m.setForward(ctx, w, true)
			}
			m.syncWorldState(w)
			return p, false
		}

		if !miner.StandableWith(liveWorldGrid{w: w}, step.Feet, m.isUnsafe()) {
			m.stopPlan(ctx, w)
		} else if m.canWalk() {
			m.setForward(ctx, w, true)
		} else {
			m.maybeSayWalkForward(ctx)
		}
	} else if m.sv.edgeCenterActive && !m.breaker.active && !m.packetMode() && m.canWalk() {
		dir := miner.Pos{
			X: clampDir(m.sv.edgeCenterTarget.X - feet.X),
			Z: clampDir(m.sv.edgeCenterTarget.Z - feet.Z),
		}
		if dir == (miner.Pos{}) {
			dir = miner.Pos{X: 1}
		}
		step := miner.Step{Feet: m.sv.edgeCenterTarget, Kind: miner.Flat, Dir: dir}
		m.moveStep, m.hasMoveStep = step, true
		m.steerAndWalk(ctx, w, step)
	} else {
		m.setForward(ctx, w, false)
	}

	m.syncWorldState(w)
	return p, false
}

func (m *DiamondMiner) maybeSayWalkForward(ctx Ctx) {
	if m.canWalk() || m.saidWalkForward || ctx == nil {
		return
	}
	m.saidWalkForward = true
	_ = ctx.Say("Diamond Miner: walk forward")
}
