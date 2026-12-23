package hack

import (
	"fmt"
	"log/slog"
	"strings"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// What the tunnel does with each of the player's input packets.

func (m *AutoTunnel) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok {
		return pk, false
	}
	m.clientYaw, m.clientPitch = p.Yaw, p.Pitch
	if !m.Enabled() || w.Self.Dead || m.state == tunnelStateHalted {
		m.breaker.flushAbort(p)
		m.releasePuppet(ctx, w)
		m.restoreBorrowedSlot(ctx, w)
		m.syncWorldState(w)
		return p, false
	}
	if res, drop, handled := m.boreOnClientPacket(ctx, w, p); handled {
		return res, drop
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
	w.Self.OnGround = m.pup.body.onGround
	w.Self.InputData = m.pup.flags

	m.onAuthInput(ctx, w, &q)
	if m.state == tunnelStateHalted || !m.pup.engaged {
		return &q, false
	}

	g := m.buildPuppetGoal(w)
	q.Position = p.Position
	res := m.pup.apply(ctx, w, &q, g)
	if m.pup.failed != "" {
		m.halt(ctx, w, "movement rejected by server ("+m.pup.failed+")", true)
	}
	return res, false
}

func (m *AutoTunnel) buildPuppetGoal(w *World) puppetGoal {
	if m.boreMode {
		return m.borePuppetGoal(w)
	}
	var g puppetGoal
	if pg, ok := m.debrisPickupGoal(w); ok {
		g = pg
	} else if m.walking && len(m.route) > 0 {
		var next *miner.Step
		if len(m.route) > 1 {
			s := m.route[1].minerStep()
			next = &s
		}
		g = routeGoal(m.pup.body.feet, m.route[0].minerStep(), next)
	}
	if m.breaker.active {
		bp := m.breaker.pos
		g.look = protocol.Option(mgl32.Vec3{float32(bp.X()) + 0.5, float32(bp.Y()) + 0.5, float32(bp.Z()) + 0.5})
	} else if m.bridge.active {
		sup := m.bridge.support
		g.look = protocol.Option(mgl32.Vec3{
			float32(sup.X) + m.bridge.clicked.X(),
			float32(sup.Y) + m.bridge.clicked.Y(),
			float32(sup.Z) + m.bridge.clicked.Z(),
		})
	} else if m.seal.active {
		cp := m.seal.clickPos()
		g.look = protocol.Option(mgl32.Vec3{float32(cp.X) + 0.5, float32(cp.Y) + 1, float32(cp.Z) + 0.5})
	} else if m.drop.active {
		g.look = protocol.Option(m.dropLook())
	}
	return g
}

func (m *AutoTunnel) restoreBorrowedSlot(ctx Ctx, w *World) {
	if m.borrowedRestore < 0 || w == nil {
		return
	}
	restore := m.borrowedRestore
	m.borrowedRestore = -1
	if !w.Self.Dead && restore >= 0 && restore < 9 && w.Self.HeldSlot != restore && !w.Self.SlotBorrowedByOther(slotBorrowAutoTunnel) {
		equipHotbarSlot(ctx, w, restore)
	}
}

func (m *AutoTunnel) onAuthInput(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	m.restoreBorrowedSlot(ctx, w)

	feet := standCell(w, m.pup.body.feet)
	m.breadcrumbs.Push(feet)
	m.markWalked(feet) // the trail itself is recorded on step arrival: mid-jump cells are not a way home

	if m.breaker.flushAbort(p) && m.state != tunnelStateActive {
		m.syncWorldState(w)
		return
	}

	// Yield cleanly if another module owns tools/breaker/slot (except our own bridge borrow).
	if w.Self.SlotBorrowedByOther(slotBorrowAutoTunnel) || w.Self.BreakingByOther(breakOwnerAutoTunnel) || w.Self.isSyntheticBreak(p.Tick) {
		if m.breaker.active {
			m.breaker.abort()
			m.breaker.flushAbort(p)
		}
		m.walking = false
		m.lastProgressTick = m.tickCount
		m.syncWorldState(w)
		return
	}

	if m.state == tunnelStateHome {
		m.stepHome(ctx, w, p, feet)
		return
	}

	// Emergency checks on live world state (damage, fluids/fire, nearby hostiles).
	if m.state == tunnelStateActive {
		if m.checkEmergencyTick(ctx, w) {
			return
		}
		if hz := tunnelFluidHazard(w, feet); hz != "" {
			m.startEmergencyRetreat(ctx, w, hz)
			return
		}
		if mob, ok := m.nearbyHostile(w); ok {
			m.startEmergencyRetreat(ctx, w, "hostile mob nearby: "+strings.TrimPrefix(mob.Type, "minecraft:"))
			return
		}
		if !m.debrisMode && m.scanDebris(ctx, w, feet) {
			return
		}
		if m.debrisMode {
			m.rescanDebris(w, feet)
		}
	}

	// Execute emergency retreat + optional seal, then halt cleanly.
	if m.state == tunnelStateRetreat {
		m.stepRetreat(ctx, w, p, feet)
		return
	}

	// Handle manual player break actions cleanly without fighting the player.
	if actions, ok := p.BlockActions.Value(); ok {
		for _, act := range actions {
			if act.Action == protocol.PlayerActionStartBreak || act.Action == protocol.PlayerActionCrackBreak {
				m.walking = false
				m.lastProgressTick = m.tickCount
				m.syncWorldState(w)
				return
			}
		}
	}

	// Continue active break.
	if m.breaker.active {
		m.stepActiveBreak(ctx, w, p)
		return
	}

	// Advance arrived steps.
	for len(m.route) > 0 && feet == m.route[0].Feet {
		planned := m.route[0].Planned
		m.lastDir = m.route[0].Dir
		m.route = m.route[1:]
		m.pushTrail(feet)
		m.lastProgressTick = m.tickCount
		m.walking = false
		if fwd := m.forwardOffset(feet); fwd > m.advanced {
			m.advanced = fwd
		}
		// Plan again when a nearer debris showed up or the goal is gone (mined on the way, or by someone else).
		if planned && (m.replan || !isAncientDebris(w, m.goal)) {
			m.route, m.replan = nil, false
		}
		if len(m.route) == 0 {
			m.hasGoal = false
		}
		// In debris mode the length only limits targets and exploring, so a debris route is walked out.
		if m.length.Value > 0 && m.advanced >= m.length.Value && !planned {
			m.halt(ctx, w, fmt.Sprintf("completed %d-block tunnel", m.advanced), false)
			return
		}
	}

	// Active gap bridging (or lava plugging) before breaking/stepping into the next step.
	if m.bridge.active {
		m.stepBridge(ctx, w, p)
		return
	}

	if m.drop.active || (w.FreeSlots() <= 1 && m.dropCooldown == 0) {
		if m.stepDrop(ctx, w) {
			return
		}
		if w.FreeSlots() == 0 && !(m.debrisMode && tunnelHasPartialStack(w, "ancient_debris")) {
			m.halt(ctx, w, "inventory full (nothing left to drop)", true)
			return
		}
	}

	if m.stageBusy {
		m.walking = false
		m.lastProgressTick = m.tickCount
		return
	}

	// Confirm an Ancient Debris break landed server-side before moving on; retry if still there.
	if m.stepDebrisConfirm(ctx, w, p) {
		return
	}
	// Pause briefly after confirmed Ancient Debris break until the item is actually picked up.
	if m.stepDebrisPickup(ctx, w) {
		return
	}
	// Pickaxe worn down to the reserve: stop mining and walk out through our own tunnel; the reserve is
	// spent only on blocks that block the way home.
	if m.debrisMode {
		if _, why := tunnelToolFor(w, "minecraft:ancient_debris", m.pickReserve.Value); strings.Contains(why, "durability below reserve") {
			m.walkHome(ctx, w, why)
			return
		}
	}

	// Clear falling/placed block if one dropped into our current head cell.
	head := tunnelAbove(feet, 1)
	if hName, hOk := w.Block(head.X, head.Y, head.Z); hOk {
		hCls := miner.Classify(hName)
		if tunnelBreakable(hCls) {
			if m.debrisMode {
				back := tunnelAdd(feet, miner.Pos{X: -m.lastDir.X, Z: -m.lastDir.Z})
				if reason := m.coveredTunnelShell(w, feet, back); reason != "" {
					m.halt(ctx, w, reason, true)
					return
				}
			}
			if reason := m.checkDigSafety(w, head); reason != "" {
				m.halt(ctx, w, "unsafe block in head cell ("+reason+")", true)
				return
			}
			m.walking = false
			m.startBreakCell(ctx, w, p, head, hName)
			m.syncWorldState(w)
			return
		}
	}

	// Harvest any safe Ancient Debris exposed in the ceiling, floor behind us, or side walls.
	if m.debrisMode && m.tryDigShellDebris(ctx, w, p, feet) {
		return
	}

	// Need a step or detour plan? Never from mid-air: plan from the cell we land in.
	if len(m.route) == 0 && m.debrisMode && m.airborne() {
		return
	}
	if len(m.route) == 0 {
		m.planNextStep(ctx, w, feet)
		if m.state != tunnelStateActive || len(m.route) == 0 {
			return
		}
	}

	step := m.route[0]
	if step.Planned {
		m.stepPlanned(ctx, w, p, feet, step)
		return
	}
	if !adjacentHorizontal(feet, step.Feet) || step.Feet.Y != feet.Y {
		m.route = nil
		m.walking = false
		return
	}

	// 1. Check floor support or safe bridge first.
	floor := tunnelAbove(step.Feet, -1)
	fName, fOk := w.Block(floor.X, floor.Y, floor.Z)
	if !fOk {
		m.route = nil
		m.waitUnloadedOrHalt(ctx, w, "unloaded floor ahead")
		return
	}
	fCls := miner.Classify(fName)
	if !tunnelSupports(fCls) {
		if !m.debrisMode && m.bridgeGaps.Value && tunnelClear(fCls) && m.canBridgeFrom(w, feet, floor) {
			m.beginBridge(ctx, w, feet, step.Dir, floor)
			m.stepBridge(ctx, w, p)
			return
		}
		// Floor disappeared or became lava since planning: replan/detour.
		m.route = nil
		m.walking = false
		m.planNextStep(ctx, w, feet)
		return
	}

	// 2. Re-verify live safety on step column before breaking or stepping.
	if reason := m.inspectTunnelStep(w, feet, step.Feet, step.Dir, false); reason != "" {
		m.route = nil
		m.walking = false
		if m.detour.Value {
			m.planNextStep(ctx, w, feet)
			return
		}
		m.halt(ctx, w, reason, true)
		return
	}

	// 3. Dig head first (y+1), then feet (y) — top-down catches overhead hazards earliest.
	for _, digPos := range [2]miner.Pos{tunnelAbove(step.Feet, 1), step.Feet} {
		bName, bOk := w.Block(digPos.X, digPos.Y, digPos.Z)
		if !bOk {
			m.waitUnloadedOrHalt(ctx, w, "unloaded block ahead")
			return
		}
		bCls := miner.Classify(bName)
		if tunnelClear(bCls) {
			continue
		}
		if reason := m.checkDigSafety(w, digPos); reason != "" {
			m.route = nil
			m.walking = false
			if m.detour.Value {
				m.planNextStep(ctx, w, feet)
				return
			}
			m.halt(ctx, w, reason, true)
			return
		}
		if blockCenterDist(p.Position, protocol.BlockPos{digPos.X, digPos.Y, digPos.Z}) > maxBlockReach {
			m.walking = false
			m.halt(ctx, w, "target block out of reach", true)
			return
		}
		m.walking = false
		if lava, ok := m.plugNextTo(w, digPos); ok {
			m.beginPlug(ctx, w, digPos, lava)
			return
		}
		m.startBreakCell(ctx, w, p, digPos, bName)
		m.syncWorldState(w)
		return
	}

	// 4. Head, feet, and floor are clear and safe -> walk forward smoothly.
	m.walking = true
	m.chunkWaiting = false
	m.statusNote = ""
	m.syncWorldState(w)
}

func (m *AutoTunnel) forwardOffset(p miner.Pos) int {
	return int((p.X-m.origin.X)*m.dir.X + (p.Z-m.origin.Z)*m.dir.Z)
}

func (m *AutoTunnel) lateralOffset(p miner.Pos) int {
	// Perpendicular vector (-dir.Z, dir.X).
	return int((p.X-m.origin.X)*(-m.dir.Z) + (p.Z-m.origin.Z)*m.dir.X)
}

func adjacentHorizontal(a, b miner.Pos) bool {
	return a.Y == b.Y && abs32(a.X-b.X)+abs32(a.Z-b.Z) == 1
}

func (m *AutoTunnel) stepActiveBreak(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	pos := m.breaker.pos
	mpos := miner.Pos{X: pos.X(), Y: pos.Y(), Z: pos.Z()}
	name, ok := w.Block(pos.X(), pos.Y(), pos.Z())
	cls := miner.Classify(name)
	invalid := !ok || tunnelClear(cls) || m.checkDigSafety(w, mpos) != "" || lavaTouches(w, mpos) ||
		blockCenterDist(p.Position, pos) > maxBlockReach ||
		w.Self.HeldSlot != m.breakSlot || w.ItemName(w.HeldItem()) != m.breakTool
	if !invalid && m.debrisMode {
		feet := selfFeetPos(w)
		back := feet
		if m.lastDir != (miner.Pos{}) {
			back = tunnelAdd(feet, miner.Pos{X: -m.lastDir.X, Z: -m.lastDir.Z})
		}
		if m.shellDebris {
			invalid = !m.shellDigSafe(w, feet, back, mpos)
		} else if len(m.route) > 0 && m.route[0].Planned {
			live := m.liveSearch(w)
			_, ok := miner.CheckStep(live.grid(), feet, m.route[0].minerStep(), live.options())
			invalid = !ok
		} else if mpos == tunnelAbove(feet, 1) {
			invalid = m.coveredTunnelShell(w, feet, back) != ""
		} else if len(m.route) > 0 {
			invalid = m.coveredTunnelShell(w, m.route[0].Feet, feet) != ""
		}
	}
	finished, destroyed := m.breaker.step(p, invalid)
	if invalid {
		m.walking = false
		wasDebris := m.debrisMode && m.breakBlockName == "ancient_debris"
		m.shellDebris = false
		m.breakBlockName = ""
		// If the server already broke our Ancient Debris a tick before local breakTicksFor hit 0,
		// tunnelClear(cls) triggers invalid=true — we MUST still enter pickup so we never walk away!
		if ok && tunnelClear(cls) {
			m.blocksDug++
		}
		if ok && tunnelClear(cls) && wasDebris {
			m.beginDebrisPickup(ctx, w, mpos, m.breakStartPick)
			m.lastProgressTick = m.tickCount
			m.syncWorldState(w)
			return
		}
		if m.state != tunnelStateHome { // the way home is fixed; stepHome re-checks it next tick
			m.route = nil
		}
		if !ok {
			m.waitUnloadedOrHalt(ctx, w, "unloaded block mid-break")
		}
		m.syncWorldState(w)
		return
	}
	m.lastProgressTick = m.tickCount
	if finished && destroyed {
		m.blocksDug++
		wasShell := m.shellDebris
		wasDebris := m.debrisMode && (m.breakBlockName == "ancient_debris" || strings.TrimPrefix(name, "minecraft:") == "ancient_debris")
		m.shellDebris = false
		m.breakBlockName = ""
		if wasDebris {
			// Wait for server UpdateBlock confirming the debris actually broke, then wait for pickup.
			retries := 0
			if m.debrisConfirm.pos == mpos {
				retries = m.debrisConfirm.retries
			}
			m.debrisConfirm = tunnelDebrisConfirm{
				active:      true,
				pos:         mpos,
				shell:       wasShell,
				retries:     retries,
				startPicked: m.breakStartPick,
			}
			m.walking = false
		}
	}
	m.syncWorldState(w)
}

func (m *AutoTunnel) startBreakCell(ctx Ctx, w *World, p *packet.PlayerAuthInput, pos miner.Pos, blockName string) {
	if lavaTouches(w, pos) { // last line of defence: never open a block onto real lava, plug or no plug
		m.halt(ctx, w, fmt.Sprintf("lava touches %d %d %d", pos.X, pos.Y, pos.Z), true)
		return
	}
	reserve := m.pickReserve.Value
	if m.state == tunnelStateHome {
		reserve = tunnelHomePickReserve // getting out may spend the reserve kept for it
	}
	slot, status := tunnelToolFor(w, blockName, reserve)
	if status != "" {
		m.halt(ctx, w, status, true)
		return
	}
	if slot != w.Self.HeldSlot {
		equipHotbarSlot(ctx, w, slot)
	}
	held := w.HeldItem()
	ticks, known := breakTicksFor(w, blockName, held)
	if !known {
		m.halt(ctx, w, fmt.Sprintf("%s can't be broken", plainName(blockName)), true)
		return
	}
	bpos := protocol.BlockPos{pos.X, pos.Y, pos.Z}
	face := faceToward(p.Position, bpos)
	m.breakTool = w.ItemName(held)
	m.breakSlot = w.Self.HeldSlot
	m.breakBlockName = strings.TrimPrefix(blockName, "minecraft:")
	m.breakStartPick = w.PickedUp["minecraft:ancient_debris"]
	m.lastProgressTick = m.tickCount
	slog.Debug("autotunnel dig", "pos", pos, "block", blockName, "slot", slot, "tool", m.breakTool, "ticks", ticks)
	if m.walked != nil {
		m.walked[pos] = true // our own opening from now on, not a cave
	}
	if m.breaker.start(p, bpos, ticks, face) {
		m.blocksDug++
	}
}
