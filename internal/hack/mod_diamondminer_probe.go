package hack

import (
	"fmt"
	"log/slog"
	"math"
	"strings"

	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	probeYawTimeoutTicks    = 40
	probeYawToleranceDeg    = 5.0
	probeForwardHoldTicks   = 10
	probeForwardStopTicks   = 20
	probeForwardMinDist     = 0.5
	probeForwardStopDelta   = 0.05
	probeBreakExtraTicks    = 20
	probePickupTimeoutTicks = 40
)

// ProbeResults stores the outcomes of the most recent `.miner probe` live self-test.
type ProbeResults struct {
	HasRun     bool
	Yaw        string // "PASS", "FAIL", "SKIP"
	YawLatency int
	Forward    string // "PASS", "FAIL", "SKIP"
	FwdStart   int
	FwdStop    int
	Break      string // "PASS", "FAIL", "SKIP"
	BreakTicks int
	Wall       string // "ACCEPTED", "REJECTED", "SKIP"
	Pickup     string // "PASS", "FAIL", "SKIP"
	PickupDist float32
	Mode       string // "touch", "mouse", "gamepad", "motion", "unknown"
}

type probeStep uint8

const (
	probeStepYaw probeStep = iota
	probeStepForward
	probeStepBreak
	probeStepWall
	probeStepPickup
	probeStepAutoJump
	probeStepDone
)

type minerProbe struct {
	step      probeStep
	stepTicks int
	res       ProbeResults

	// Step 1: yaw
	origYaw   float32
	origPitch float32
	targetYaw float32
	restoring bool // yaw result reported; waiting for the camera to come back to origYaw

	// Step 2: forward
	fwdStartPos   mgl32.Vec3
	fwdPrevPos    mgl32.Vec3
	fwdMoved      float32
	fwdStartLat   int
	fwdStopLat    int
	fwdReleasing  bool
	fwdReleaseTks int

	// Step 3 (break) & Step 4 (through-wall)
	breakTarget   miner.Pos
	breakBlock    string
	breakExpected int
	breakEnch     map[int16]int16
	breakStarted  bool
	breakHasTgt   bool

	// Step 5: pickup tracking across steps 3..5
	step3HasTarget bool
	step3Target    miner.Pos
	invAtBreak     int
	dropSpawned    bool
	dropUniqueID   int64
	dropRuntimeID  uint64
	dropPos        mgl32.Vec3
	dropRemoved    bool
	dropPickupDist float32
	invDeltaSeen   bool
}

func probeSay(ctx Ctx, msg string) {
	slog.Info(msg)
	if ctx != nil {
		_ = ctx.Say(msg)
	}
}

func (m *DiamondMiner) startProbe(ctx Ctx, w *World) error {
	if w == nil || w.Self.Dead {
		return ctx.Say("DiamondMiner: cannot run probe while dead or disconnected.")
	}
	if m.probe != nil {
		m.abortProbe(ctx, w, "restarted")
	}
	m.cancelPlan()
	m.shellQueue = nil
	m.setForward(ctx, w, false)
	if !m.Enabled() {
		m.setEnabled(true)
	}
	m.state = minerStateProbing
	m.probe = &minerProbe{
		step:      probeStepYaw,
		origYaw:   w.Self.Yaw,
		origPitch: w.Self.Pitch,
		res: ProbeResults{
			Yaw:     "SKIP",
			Forward: "SKIP",
			Break:   "SKIP",
			Wall:    "SKIP",
			Pickup:  "SKIP",
			Mode:    probeInputModeName(w.Self.InputMode),
		},
	}
	probeSay(ctx, "probe: starting live self-test (6 checks)...")
	m.beginProbeStep(ctx, w)
	m.syncWorldState(w)
	return nil
}

func (m *DiamondMiner) abortProbe(ctx Ctx, w *World, reason string) {
	if m.probe == nil {
		return
	}
	m.setForward(ctx, w, false)
	m.breaker.abort()
	m.yaw.stop()
	m.yawErr = 0
	m.probe = nil
	m.state = minerStateHalted
	m.syncWorldState(w)
	if reason != "" {
		probeSay(ctx, "probe: aborted ("+reason+")")
	}
}

func (m *DiamondMiner) beginProbeStep(ctx Ctx, w *World) {
	for m.probe != nil {
		pr := m.probe
		pr.stepTicks = 0
		switch pr.step {
		case probeStepYaw:
			dx, dz := cardinalForward(pr.origYaw)
			pr.targetYaw = snapCardinalYaw(cardinalYaw(dx, dz) + 90)
			m.yaw.aim(pr.targetYaw, pr.origPitch)
			m.yawErr = m.yaw.track(ctx, w, w.Self.Yaw, w.Self.Tick)
			return

		case probeStepForward:
			if m.walker == nil {
				pr.res.Forward = "SKIP"
				probeSay(ctx, "probe: forward=SKIP (no walker)")
				pr.step = probeStepBreak
				continue
			}
			if !probeForwardPathClear(w, pr.origYaw) {
				pr.res.Forward = "SKIP"
				probeSay(ctx, "probe: forward=SKIP (2 cells ahead not clear on solid floor)")
				pr.step = probeStepBreak
				continue
			}
			feetVec := w.Self.Feet()
			pr.fwdStartPos = feetVec
			pr.fwdPrevPos = feetVec
			pr.fwdMoved = 0
			pr.fwdStartLat = -1
			pr.fwdStopLat = -1
			pr.fwdReleasing = false
			pr.fwdReleaseTks = 0
			m.setForward(ctx, w, true)
			return

		case probeStepBreak:
			feet := selfFeetPos(w)
			dx, dz := cardinalForward(pr.origYaw)
			target := miner.Pos{X: feet.X + dx, Y: feet.Y, Z: feet.Z + dz}
			name, ok := w.Block(target.X, target.Y, target.Z)
			if c := miner.Classify(name); ok && (c == miner.Air || c == miner.Passable) {
				// The forward step may stop short of the wall: try the next cell along the corridor.
				target = miner.Pos{X: feet.X + 2*dx, Y: feet.Y, Z: feet.Z + 2*dz}
				name, ok = w.Block(target.X, target.Y, target.Z)
			}
			bpos := protocol.BlockPos{target.X, target.Y, target.Z}
			if !ok || miner.Classify(name) != miner.Solid || !safeToDigLive(w, target) || blockCenterDist(w.Self.Pos, bpos) > maxBlockReach {
				pr.res.Break = "SKIP"
				probeSay(ctx, "probe: break=SKIP (no safe solid block within 2 cells in front)")
				pr.step = probeStepWall
				continue
			}
			if slot, hasPick := bestPickaxe(w, false); hasPick && slot != w.Self.HeldSlot {
				equipHotbarSlot(ctx, w, slot)
			}
			held := w.HeldItem()
			ticks, known := breakTicksFor(w, name, held)
			if !known {
				pr.res.Break = "SKIP"
				probeSay(ctx, "probe: break=SKIP (unknown hardness for "+strings.TrimPrefix(name, "minecraft:")+")")
				pr.step = probeStepWall
				continue
			}
			pr.breakTarget = target
			pr.breakBlock = name
			pr.breakExpected = ticks
			pr.breakEnch = itemEnchants(held)
			pr.breakStarted = false
			pr.breakHasTgt = true
			pr.step3HasTarget = true
			pr.step3Target = target
			pr.invAtBreak = totalInventoryCount(w)
			return

		case probeStepWall:
			if slot, hasPick := bestPickaxe(w, false); hasPick && slot != w.Self.HeldSlot {
				equipHotbarSlot(ctx, w, slot)
			}
			target, name, ticks, ok := m.findThroughWallTarget(w)
			if !ok {
				pr.res.Wall = "SKIP"
				probeSay(ctx, "probe: wall=SKIP (no safe solid block behind solid occluder in reach)")
				pr.step = probeStepPickup
				continue
			}
			pr.breakTarget = target
			pr.breakBlock = name
			pr.breakExpected = ticks
			pr.breakEnch = itemEnchants(w.HeldItem())
			pr.breakStarted = false
			pr.breakHasTgt = true
			return

		case probeStepPickup:
			if !pr.dropSpawned {
				pr.res.Pickup = "SKIP"
				probeSay(ctx, "probe: pickup=SKIP (no item entity spawned by break step)")
				pr.step = probeStepAutoJump
				continue
			}
			if pr.dropRemoved && (pr.invDeltaSeen || totalInventoryCount(w) > pr.invAtBreak) {
				pr.res.Pickup = "PASS"
				pr.res.PickupDist = pr.dropPickupDist
				probeSay(ctx, fmt.Sprintf("probe: pickup=PASS (dist=%.2f)", pr.dropPickupDist))
				pr.step = probeStepAutoJump
				continue
			}
			return

		case probeStepAutoJump:
			mode := probeInputModeName(w.Self.InputMode)
			pr.res.Mode = mode
			rely := w.Self.InputMode == packet.InputModeTouch
			if rely {
				probeSay(ctx, fmt.Sprintf("probe: autojump mode=%s (Up steps will rely on touch auto-jump)", mode))
			} else {
				probeSay(ctx, fmt.Sprintf("probe: autojump mode=%s (Up steps will NOT have touch auto-jump)", mode))
			}
			pr.res.HasRun = true
			m.lastProbe = pr.res
			probeSay(ctx, fmt.Sprintf("probe: yaw=%s forward=%s break=%s wall=%s pickup=%s mode=%s",
				pr.res.Yaw, pr.res.Forward, pr.res.Break, pr.res.Wall, pr.res.Pickup, pr.res.Mode))
			m.setForward(ctx, w, false)
			m.breaker.abort()
			m.probe = nil
			m.state = minerStateHalted
			m.setEnabled(false)
			return

		default:
			m.probe = nil
			m.state = minerStateHalted
			return
		}
	}
}

func (m *DiamondMiner) stepProbeClient(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	pr := m.probe
	if pr == nil {
		return
	}
	pr.stepTicks++

	switch pr.step {
	case probeStepYaw:
		if pr.restoring {
			if yawAngleDiff(p.Yaw, pr.origYaw) <= probeYawToleranceDeg || pr.stepTicks >= probeYawTimeoutTicks {
				pr.restoring = false
				pr.step = probeStepForward
				m.beginProbeStep(ctx, w)
			}
			return
		}
		if yawAngleDiff(p.Yaw, pr.targetYaw) <= probeYawToleranceDeg {
			pr.res.Yaw = "PASS"
			pr.res.YawLatency = pr.stepTicks
			probeSay(ctx, fmt.Sprintf("probe: yaw=PASS (latency=%d ticks, target=%.0f, got=%.1f)", pr.stepTicks, pr.targetYaw, p.Yaw))
			m.probeYawDone(ctx, w, p)
			return
		}
		if pr.stepTicks >= probeYawTimeoutTicks {
			pr.res.Yaw = "FAIL"
			probeSay(ctx, fmt.Sprintf("probe: yaw=FAIL (timeout after %d ticks, target=%.0f, got=%.1f)", pr.stepTicks, pr.targetYaw, p.Yaw))
			m.probeYawDone(ctx, w, p)
			return
		}

	case probeStepForward:
		curPos := p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
		delta := curPos.Sub(pr.fwdPrevPos).Len()
		pr.fwdPrevPos = curPos
		if !pr.fwdReleasing {
			if pr.fwdStartLat < 0 && delta >= probeForwardStopDelta {
				pr.fwdStartLat = pr.stepTicks
			}
			if dist := curPos.Sub(pr.fwdStartPos).Len(); dist > pr.fwdMoved {
				pr.fwdMoved = dist
			}
			if pr.stepTicks >= probeForwardHoldTicks {
				m.setForward(ctx, w, false)
				pr.fwdReleasing = true
				pr.fwdReleaseTks = 0
			}
			return
		}
		pr.fwdReleaseTks++
		if delta < probeForwardStopDelta {
			pr.fwdStopLat = pr.fwdReleaseTks
			if pr.fwdMoved >= probeForwardMinDist {
				pr.res.Forward = "PASS"
				pr.res.FwdStart = pr.fwdStartLat
				pr.res.FwdStop = pr.fwdStopLat
				probeSay(ctx, fmt.Sprintf("probe: forward=PASS (moved=%.2f, start=%s, stop=%d ticks)", pr.fwdMoved, formatProbeTicks(pr.fwdStartLat), pr.fwdStopLat))
			} else {
				pr.res.Forward = "FAIL"
				pr.res.FwdStart = pr.fwdStartLat
				pr.res.FwdStop = pr.fwdStopLat
				probeSay(ctx, fmt.Sprintf("probe: forward=FAIL (moved=%.2f < %.2f, start=%s, stop=%d ticks)", pr.fwdMoved, probeForwardMinDist, formatProbeTicks(pr.fwdStartLat), pr.fwdStopLat))
			}
			pr.step = probeStepBreak
			m.beginProbeStep(ctx, w)
			return
		}
		if pr.fwdReleaseTks >= probeForwardStopTicks {
			pr.res.Forward = "FAIL"
			probeSay(ctx, fmt.Sprintf("probe: forward=FAIL (did not stop within %d ticks, moved=%.2f, lastDelta=%.2f)", probeForwardStopTicks, pr.fwdMoved, delta))
			pr.step = probeStepBreak
			m.beginProbeStep(ctx, w)
			return
		}

	case probeStepBreak:
		m.stepProbeBreakPacket(ctx, w, p, false)

	case probeStepWall:
		m.stepProbeBreakPacket(ctx, w, p, true)

	case probeStepPickup:
		if pr.dropRemoved && (pr.invDeltaSeen || totalInventoryCount(w) > pr.invAtBreak) {
			pr.res.Pickup = "PASS"
			pr.res.PickupDist = pr.dropPickupDist
			probeSay(ctx, fmt.Sprintf("probe: pickup=PASS (dist=%.2f)", pr.dropPickupDist))
			pr.step = probeStepAutoJump
			m.beginProbeStep(ctx, w)
			return
		}
		if pr.stepTicks >= probePickupTimeoutTicks {
			pr.res.Pickup = "FAIL"
			probeSay(ctx, fmt.Sprintf("probe: pickup=FAIL (timeout after %d ticks, removed=%v, invDelta=%v)",
				pr.stepTicks, pr.dropRemoved, pr.invDeltaSeen || totalInventoryCount(w) > pr.invAtBreak))
			pr.step = probeStepAutoJump
			m.beginProbeStep(ctx, w)
			return
		}
	}
}

func (m *DiamondMiner) stepProbeBreakPacket(ctx Ctx, w *World, p *packet.PlayerAuthInput, isWall bool) {
	pr := m.probe
	if pr == nil || !pr.breakHasTgt {
		return
	}
	bpos := protocol.BlockPos{pr.breakTarget.X, pr.breakTarget.Y, pr.breakTarget.Z}
	if !pr.breakStarted {
		pr.breakStarted = true
		face := faceToward(p.Position, bpos)
		m.breaker.start(p, bpos, pr.breakExpected, face)
	} else if m.breaker.active {
		m.breaker.step(p, false)
	}
	if pr.stepTicks >= pr.breakExpected+probeBreakExtraTicks {
		m.breaker.abort()
		pr.breakHasTgt = false
		if isWall {
			pr.res.Wall = "REJECTED"
			probeSay(ctx, fmt.Sprintf("probe: wall=REJECTED (timeout after %d ticks, expected=%d)", pr.stepTicks, pr.breakExpected))
			pr.step = probeStepPickup
		} else {
			pr.res.Break = "FAIL"
			pr.res.BreakTicks = pr.breakExpected
			probeSay(ctx, fmt.Sprintf("probe: break=FAIL (timeout after %d ticks, expected=%d, ench=%s)",
				pr.stepTicks, pr.breakExpected, formatProbeEnchants(pr.breakEnch)))
			pr.step = probeStepWall
		}
		m.beginProbeStep(ctx, w)
	}
}

func (m *DiamondMiner) onProbeServerPacket(ctx Ctx, w *World, pk packet.Packet) {
	pr := m.probe
	if pr == nil {
		return
	}
	switch p := pk.(type) {
	case *packet.UpdateBlock:
		if p.Layer != 0 {
			return
		}
		pos := miner.Pos{X: p.Position.X(), Y: p.Position.Y(), Z: p.Position.Z()}
		if !pr.breakHasTgt || !pr.breakStarted || pos != pr.breakTarget {
			return
		}
		isAir := probeUpdateIsAir(w, p)
		switch pr.step {
		case probeStepBreak:
			pr.breakHasTgt = false
			if isAir {
				m.breaker.reset()
				pr.res.Break = "PASS"
				pr.res.BreakTicks = pr.breakExpected
				probeSay(ctx, fmt.Sprintf("probe: break=PASS (ticks=%d, block=%s, ench=%s)",
					pr.breakExpected, strings.TrimPrefix(pr.breakBlock, "minecraft:"), formatProbeEnchants(pr.breakEnch)))
			} else {
				m.breaker.abort()
				pr.res.Break = "FAIL"
				pr.res.BreakTicks = pr.breakExpected
				probeSay(ctx, fmt.Sprintf("probe: break=FAIL (server rejected, ticks=%d, block=%s, ench=%s)",
					pr.breakExpected, strings.TrimPrefix(pr.breakBlock, "minecraft:"), formatProbeEnchants(pr.breakEnch)))
			}
			pr.step = probeStepWall
			m.beginProbeStep(ctx, w)

		case probeStepWall:
			pr.breakHasTgt = false
			if isAir {
				m.breaker.reset()
				pr.res.Wall = "ACCEPTED"
				probeSay(ctx, fmt.Sprintf("probe: wall=ACCEPTED (ticks=%d)", pr.breakExpected))
			} else {
				m.breaker.abort()
				pr.res.Wall = "REJECTED"
				probeSay(ctx, fmt.Sprintf("probe: wall=REJECTED (server rejected, ticks=%d)", pr.breakExpected))
			}
			pr.step = probeStepPickup
			m.beginProbeStep(ctx, w)
		}

	case *packet.AddItemActor:
		if pr.step3HasTarget && !pr.dropSpawned {
			center := mgl32.Vec3{
				float32(pr.step3Target.X) + 0.5,
				float32(pr.step3Target.Y) + 0.5,
				float32(pr.step3Target.Z) + 0.5,
			}
			if p.Position.Sub(center).Len() <= 2.5 {
				pr.dropSpawned = true
				pr.dropUniqueID = p.EntityUniqueID
				pr.dropRuntimeID = p.EntityRuntimeID
				pr.dropPos = p.Position
			}
		}

	case *packet.MoveActorAbsolute:
		if pr.dropSpawned && p.EntityRuntimeID == pr.dropRuntimeID {
			pr.dropPos = p.Position
		}

	case *packet.MoveActorDelta:
		if pr.dropSpawned && p.EntityRuntimeID == pr.dropRuntimeID {
			if e, ok := w.Entities[pr.dropRuntimeID]; ok {
				pr.dropPos = e.Pos
			}
		}

	case *packet.RemoveActor:
		if pr.dropSpawned && p.EntityUniqueID == pr.dropUniqueID && !pr.dropRemoved {
			pr.dropRemoved = true
			pr.dropPickupDist = w.Self.Feet().Sub(pr.dropPos).Len()
			m.maybeFinishProbePickup(ctx, w)
		}

	case *packet.InventorySlot, *packet.InventoryContent:
		if pr.step3HasTarget && totalInventoryCount(w) > pr.invAtBreak {
			pr.invDeltaSeen = true
			m.maybeFinishProbePickup(ctx, w)
		}
	}
}

func (m *DiamondMiner) maybeFinishProbePickup(ctx Ctx, w *World) {
	pr := m.probe
	if pr == nil || pr.step != probeStepPickup {
		return
	}
	if pr.dropRemoved && (pr.invDeltaSeen || totalInventoryCount(w) > pr.invAtBreak) {
		pr.res.Pickup = "PASS"
		pr.res.PickupDist = pr.dropPickupDist
		probeSay(ctx, fmt.Sprintf("probe: pickup=PASS (dist=%.2f)", pr.dropPickupDist))
		pr.step = probeStepAutoJump
		m.beginProbeStep(ctx, w)
	}
}

func (m *DiamondMiner) findThroughWallTarget(w *World) (miner.Pos, string, int, bool) {
	feet := selfFeetPos(w)
	fwdYaw := w.Self.Yaw
	if m.probe != nil {
		fwdYaw = m.probe.origYaw
	}
	fwdDx, fwdDz := cardinalForward(fwdYaw)
	dirs := [][2]int32{
		{fwdDx, fwdDz},
		{-fwdDz, fwdDx},
		{fwdDz, -fwdDx},
		{-fwdDx, -fwdDz},
	}
	return findThroughWallCandidate(w, feet, dirs, w.HeldItem())
}

func findThroughWallCandidate(w *World, feet miner.Pos, dirs [][2]int32, held protocol.ItemInstance) (miner.Pos, string, int, bool) {
	for _, d := range dirs {
		for _, dy := range []int32{0, 1} {
			occ := miner.Pos{X: feet.X + d[0], Y: feet.Y + dy, Z: feet.Z + d[1]}
			tgt := miner.Pos{X: feet.X + d[0]*2, Y: feet.Y + dy, Z: feet.Z + d[1]*2}
			occName, occOK := w.Block(occ.X, occ.Y, occ.Z)
			if !occOK || miner.Classify(occName) != miner.Solid {
				continue
			}
			tgtName, tgtOK := w.Block(tgt.X, tgt.Y, tgt.Z)
			if !tgtOK || miner.Classify(tgtName) != miner.Solid || !safeToDigLive(w, tgt) {
				continue
			}
			bpos := protocol.BlockPos{tgt.X, tgt.Y, tgt.Z}
			if blockCenterDist(w.Self.Pos, bpos) > maxBlockReach {
				continue
			}
			ticks, known := breakTicksFor(w, tgtName, held)
			if !known {
				continue
			}
			return tgt, tgtName, ticks, true
		}
	}
	return miner.Pos{}, "", 0, false
}

func probeForwardPathClear(w *World, yaw float32) bool {
	feet := selfFeetPos(w)
	dx, dz := cardinalForward(yaw)
	for step := int32(1); step <= 2; step++ {
		cell := miner.Pos{X: feet.X + dx*step, Y: feet.Y, Z: feet.Z + dz*step}
		head := miner.Pos{X: cell.X, Y: cell.Y + 1, Z: cell.Z}
		floor := miner.Pos{X: cell.X, Y: cell.Y - 1, Z: cell.Z}
		cName, cOK := w.Block(cell.X, cell.Y, cell.Z)
		hName, hOK := w.Block(head.X, head.Y, head.Z)
		fName, fOK := w.Block(floor.X, floor.Y, floor.Z)
		if !cOK || !hOK || !fOK {
			return false
		}
		cc, hc, fc := miner.Classify(cName), miner.Classify(hName), miner.Classify(fName)
		if (cc != miner.Air && cc != miner.Passable) || (hc != miner.Air && hc != miner.Passable) {
			return false
		}
		if fc != miner.Solid && fc != miner.Ore && fc != miner.Unbreakable {
			return false
		}
	}
	return true
}

func probeUpdateIsAir(w *World, p *packet.UpdateBlock) bool {
	if name, ok := xray.BlockName(p.NewBlockRuntimeID); ok {
		c := miner.Classify(name)
		return c == miner.Air || c == miner.Passable
	}
	if p.NewBlockRuntimeID == 0 {
		return true
	}
	if name, ok := w.Block(p.Position.X(), p.Position.Y(), p.Position.Z()); ok {
		c := miner.Classify(name)
		return c == miner.Air || c == miner.Passable
	}
	return false
}

func snapCardinalYaw(yaw float32) float32 {
	dx, dz := cardinalForward(yaw)
	return cardinalYaw(dx, dz)
}

func yawAngleDiff(a, b float32) float32 {
	d := math.Mod(float64(a-b), 360)
	if d > 180 {
		d -= 360
	} else if d < -180 {
		d += 360
	}
	if d < 0 {
		d = -d
	}
	return float32(d)
}

func totalInventoryCount(w *World) int {
	if w == nil {
		return 0
	}
	n := 0
	for _, it := range w.Inventory {
		if it.Stack.NetworkID != 0 && it.Stack.Count > 0 {
			n += int(it.Stack.Count)
		}
	}
	return n
}

func formatProbeEnchants(ench map[int16]int16) string {
	if len(ench) == 0 {
		return "none"
	}
	var parts []string
	if l := ench[enchantEfficiency]; l > 0 {
		parts = append(parts, fmt.Sprintf("eff=%d", l))
	}
	if l := ench[enchantFortune]; l > 0 {
		parts = append(parts, fmt.Sprintf("fort=%d", l))
	}
	if l := ench[enchantSilkTouch]; l > 0 {
		parts = append(parts, fmt.Sprintf("silk=%d", l))
	}
	if l := ench[enchantUnbreaking]; l > 0 {
		parts = append(parts, fmt.Sprintf("unbr=%d", l))
	}
	if len(parts) == 0 {
		return "other"
	}
	return strings.Join(parts, ",")
}

func formatProbeTicks(n int) string {
	if n < 0 {
		return "none"
	}
	return fmt.Sprintf("%d ticks", n)
}

func probeInputModeName(mode uint32) string {
	switch mode {
	case packet.InputModeTouch:
		return "touch"
	case packet.InputModeMouse:
		return "mouse"
	case packet.InputModeGamePad:
		return "gamepad"
	case packet.InputModeMotionController:
		return "motion"
	default:
		return "unknown"
	}
}

// probeYawDone turns the camera back to the original heading; the forward step starts once it is there.
func (m *DiamondMiner) probeYawDone(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	pr := m.probe
	pr.stepTicks = 0
	m.yaw.aim(pr.origYaw, pr.origPitch)
	if yawAngleDiff(p.Yaw, pr.origYaw) <= probeYawToleranceDeg {
		m.yawErr = yawAngleDiff(p.Yaw, pr.origYaw)
		pr.step = probeStepForward
		m.beginProbeStep(ctx, w)
		return
	}
	m.yawErr = m.yaw.track(ctx, w, p.Yaw, p.Tick)
	pr.restoring = true
}
