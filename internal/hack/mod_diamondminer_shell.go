package hack

import (
	"log/slog"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Digging: ores beside the way, the cell over the head, and the break that is under way.

// wants reports whether the run is after block name at pos: diamond ore, or anything breakable in the chosen
// area. A break the server has not answered yet stays off the list (areaCheckPending puts it back).
func (m *DiamondMiner) wants(pos miner.Pos, name string) bool {
	if !m.area.active {
		return miner.Classify(name) == miner.Ore
	}
	_, sent := m.area.pending[pos]
	return !sent && m.area.contains(pos) && minerAreaBreakable(name)
}

func (m *DiamondMiner) onBlockBroken(pos miner.Pos) {
	slog.Debug("miner broke", "pos", pos)
	m.blocksBroken++
	m.sv.confirmedBlocks++
	m.sv.noTargetTicks = 0
	m.lastProgressTick = m.tickCount
	m.consecutiveFailures = 0
	if m.grid != nil {
		m.grid.Invalidate(pos)
	}
	if m.walked == nil {
		m.walked = make(map[miner.Pos]bool)
	}
	m.walked[pos] = true
	m.ores.Remove(pos)
	if m.area.active {
		m.area.left = m.ores.Len()
	}
	delete(m.area.tries, pos)
	m.area.retryPass = 0
	if len(m.shellQueue) > 0 && m.shellQueue[0] == pos {
		m.shellQueue = m.shellQueue[1:]
	}
}

func (m *DiamondMiner) enqueueShellOres(w *World, feet miner.Pos, eye mgl32.Vec3) {
	if m.area.active {
		m.enqueueAreaReach(w, feet, eye)
		return
	}
	// Check shell positions live against w.Block so recently revealed ores are never missed.
	// Skip cells already scheduled in the next step's Dig list so forward tunnel steps stay top-down.
	g := liveWorldGrid{w: w}
	for _, ore := range miner.ShellOres(g, feet) {
		if m.hasActiveStep() {
			inNextDig := false
			for _, d := range m.plan.Steps[m.stepIdx].Dig {
				if d == ore {
					inNextDig = true
					break
				}
			}
			if inNextDig {
				continue
			}
		}
		if !m.safeToDig(w, ore) {
			continue
		}
		if m.tunnelOnly != nil && m.tunnelOnly.Value && !m.isUnsafe() && !m.tunnelShellOreCovered(w, feet, ore) {
			continue
		}
		if blockCenterDist(eye, protocol.BlockPos{ore.X, ore.Y, ore.Z}) > maxBlockReach {
			continue
		}
		dup := false
		for _, q := range m.shellQueue {
			if q == ore {
				dup = true
				break
			}
		}
		if !dup {
			m.shellQueue = append(m.shellQueue, ore)
		}
	}
}

// tunnelShellOreCovered reports whether breaking a wall/ceiling shell ore keeps the tunnel enclosed
// (every 6-neighbor other than our own tunnel cells is solid, with no lava overhead).
func (m *DiamondMiner) tunnelShellOreCovered(w *World, feet, ore miner.Pos) bool {
	head := miner.Pos{X: feet.X, Y: feet.Y + 1, Z: feet.Z}
	for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
		nb := miner.Pos{X: ore.X + d.X, Y: ore.Y + d.Y, Z: ore.Z + d.Z}
		if nb == feet || nb == head || m.walked[nb] {
			continue
		}
		name, ok := w.Block(nb.X, nb.Y, nb.Z)
		if !ok {
			return false
		}
		switch miner.Classify(name) {
		case miner.Solid, miner.Ore, miner.Unbreakable:
		default:
			return false
		}
	}
	return true
}

func (m *DiamondMiner) tryDigShellOre(ctx Ctx, w *World, p *packet.PlayerAuthInput, feet miner.Pos) bool {
	if m.hopping(w) {
		return false // finish the hop first
	}
	if m.area.active && len(m.shellQueue) == 0 {
		m.enqueueAreaReach(w, feet, p.Position)
	}
	for len(m.shellQueue) > 0 {
		ore := m.shellQueue[0]
		name, ok := w.Block(ore.X, ore.Y, ore.Z)
		if !ok {
			m.shellQueue = m.shellQueue[1:]
			continue
		}
		cls := miner.Classify(name)
		if m.area.active {
			if !m.areaShellOK(feet, ore, name) || !m.safeToDig(w, ore) {
				m.shellQueue = m.shellQueue[1:]
				continue
			}
			if _, exposed := areaExposedFace(w, p.Position, ore); !exposed {
				m.shellQueue = m.shellQueue[1:]
				continue
			}
		} else if cls != miner.Ore || !minerShellContains(feet, ore) || !m.safeToDig(w, ore) {
			m.shellQueue = m.shellQueue[1:]
			continue
		}
		bpos := protocol.BlockPos{ore.X, ore.Y, ore.Z}
		maxDist := maxBlockReach
		if m.area.active {
			maxDist = minerAreaStartReach
		}
		if blockCenterDist(p.Position, bpos) > maxDist {
			m.shellQueue = m.shellQueue[1:]
			continue
		}
		m.setForward(ctx, w, false)
		m.breakingShell = true
		m.startBreakCell(ctx, w, p, ore, name, cls)
		return true
	}
	m.breakingShell = false
	return false
}

func (m *DiamondMiner) tryClearHead(ctx Ctx, w *World, p *packet.PlayerAuthInput, feet miner.Pos) bool {
	head := miner.Pos{X: feet.X, Y: feet.Y + 1, Z: feet.Z}
	name, ok := w.Block(head.X, head.Y, head.Z)
	cls := miner.Classify(name)
	if !ok || (cls != miner.Solid && cls != miner.Falling) || !m.safeToDig(w, head) {
		return false
	}
	m.setForward(ctx, w, false)
	m.breakingShell = true
	m.startBreakCell(ctx, w, p, head, name, cls)
	return true
}

// hopping reports a player in the air just above the ground, as in a hop up a step. Its feet cell is then not
// where it will stand, so floor laid or blocks dug from there would be wrong.
func (m *DiamondMiner) hopping(w *World) bool {
	if !m.packetMode() || m.pup == nil || !m.pup.engaged || m.pup.body.onGround {
		return false
	}
	floor := minerFloor(posFromVec3(m.pup.body.feet))
	return minerCellSolid(w, floor) || minerCellClear(w, floor) && minerCellSolid(w, minerFloor(floor))
}

func (m *DiamondMiner) startBreakCell(ctx Ctx, w *World, p *packet.PlayerAuthInput, pos miner.Pos, blockName string, cls miner.Class) {
	if m.hopping(w) {
		return // about to land; digging in the air takes 5x as long
	}
	slot, ok := m.toolSlotFor(w, blockName, cls)
	if !ok {
		// No pick that can harvest this (e.g. diamond ore with only stone picks): never waste the ore.
		m.stopPlan(ctx, w)
		return
	}
	swapped := slot != w.Self.HeldSlot
	if swapped {
		equipHotbarSlot(ctx, w, slot)
	}
	held := w.HeldItem()
	ticks, known := breakTicksFor(w, blockName, held)
	if !known {
		m.stopPlan(ctx, w)
		return
	}
	if swapped || (m.area.active && ticks > 1) {
		ticks++
	}
	bpos := protocol.BlockPos{pos.X, pos.Y, pos.Z}
	face := faceToward(p.Position, bpos)
	if m.area.active {
		if f, ok := areaExposedFace(w, p.Position, pos); ok {
			face = f
		}
	}
	m.breakTool, m.breakOre = w.ItemName(held), cls == miner.Ore
	m.breakSlot = w.Self.HeldSlot
	slog.Debug("miner dig", "pos", pos, "block", blockName, "slot", slot, "tool", m.breakTool, "ench", itemEnchants(held), "ticks", ticks)
	m.lastProgressTick = m.tickCount
	if m.breaker.start(p, bpos, ticks, face) {
		m.areaTrackPending(pos)
		m.onBlockBroken(pos)
	}
}
