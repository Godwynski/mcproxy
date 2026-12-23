package hack

import (
	"fmt"
	"math"

	"mcproxy/internal/miner"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Bridging gaps, and retreating behind a seal.

func (m *AutoTunnel) beginBridge(ctx Ctx, w *World, from, dir, floor miner.Pos) {
	slot := tunnelBridgeSlot(w)
	if slot < 0 {
		return
	}
	face, clicked := blockFaceForStep(dir.X, dir.Z)
	support := miner.Pos{X: from.X, Y: from.Y - 1, Z: from.Z}
	restore := -1
	if w.Self.HeldSlot != slot {
		restore = w.Self.HeldSlot
		equipHotbarSlot(ctx, w, slot)
	}
	m.bridge = tunnelBridgeState{
		active:  true,
		target:  floor,
		support: support,
		face:    face,
		clicked: clicked,
		slot:    slot,
		restore: restore,
	}
	m.walking = false
	m.statusNote = fmt.Sprintf("bridging gap at %d %d %d", floor.X, floor.Y, floor.Z)
	m.syncWorldState(w)
}

func (m *AutoTunnel) stepBridge(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	b := &m.bridge
	if !b.active {
		return
	}
	if name, ok := w.Block(b.target.X, b.target.Y, b.target.Z); ok && tunnelSupports(miner.Classify(name)) {
		if b.plug {
			delete(m.plugOK, b.target)
		}
		restore := b.restore
		*b = tunnelBridgeState{restore: -1}
		m.borrowedRestore = restore
		m.lastProgressTick = m.tickCount
		m.syncWorldState(w)
		return
	}
	if b.wait > 0 {
		b.wait++
		if b.wait > tunnelBridgeConfirmWait {
			restore, plug, lava := b.restore, b.plug, b.target
			*b = tunnelBridgeState{restore: -1}
			m.borrowedRestore = restore
			m.route = nil
			if plug {
				m.plugFailed(ctx, lava)
			} else {
				m.halt(ctx, w, "bridge block not confirmed by server", true)
			}
		}
		m.syncWorldState(w)
		return
	}
	if m.pup != nil && m.pup.engaged {
		v := m.pup.body.vel
		if math.Abs(float64(v[0])) > 0.03 || math.Abs(float64(v[2])) > 0.03 {
			return
		}
	}
	if w.Self.HeldSlot != b.slot {
		equipHotbarSlot(ctx, w, b.slot)
		return
	}
	if b.aimed < 1 {
		b.aimed++
		return
	}
	if injectClickBlockFace(w, p, protocol.BlockPos{b.support.X, b.support.Y, b.support.Z}, b.face, b.clicked, b.slot, w.Inventory[b.slot]) {
		b.wait = 1
		m.lastProgressTick = m.tickCount
	}
	m.syncWorldState(w)
}

func (m *AutoTunnel) startEmergencyRetreat(ctx Ctx, w *World, reason string) {
	m.breaker.abort()
	m.walking = false
	m.route = nil
	if m.bridge.active {
		if m.bridge.restore >= 0 {
			m.borrowedRestore = m.bridge.restore
		}
		m.bridge = tunnelBridgeState{restore: -1}
	}
	cur := selfFeetPos(w)
	if m.pup != nil && m.pup.engaged {
		cur = standCell(w, m.pup.body.feet)
	}
	rev := m.breadcrumbs.ReversePath()
	var steps []tunnelStep
	prev := cur
	for _, p := range rev {
		if p == prev {
			continue
		}
		if p.Y != prev.Y || abs32(p.X-prev.X)+abs32(p.Z-prev.Z) != 1 {
			continue
		}
		if tunnelFluidHazard(w, p) != "" {
			continue
		}
		if !tunnelFloorAt(w, tunnelAbove(p, -1)) {
			continue
		}
		steps = append(steps, tunnelStep{
			Feet: p,
			Dir:  miner.Pos{X: p.X - prev.X, Z: p.Z - prev.Z},
		})
		prev = p
		if len(steps) >= tunnelRetreatSteps {
			break
		}
	}
	if len(steps) == 0 {
		m.halt(ctx, w, "emergency halt — "+reason, true)
		return
	}
	m.state = tunnelStateRetreat
	m.retreatReason = "emergency retreat — " + reason
	m.statusNote = m.retreatReason
	m.route = steps
	m.seal = minerSeal{wanted: m.sealLava.Value}
	m.lastProgressTick = m.tickCount
	m.syncWorldState(w)
}

func (m *AutoTunnel) stepRetreat(ctx Ctx, w *World, p *packet.PlayerAuthInput, feet miner.Pos) {
	for len(m.route) > 0 && feet == m.route[0].Feet {
		m.lastDir = m.route[0].Dir
		m.route = m.route[1:]
		m.pushTrail(feet)
		m.lastProgressTick = m.tickCount
	}
	if len(m.route) > 0 {
		m.walking = true
		m.syncWorldState(w)
		return
	}
	m.walking = false
	if m.seal.wanted {
		m.beginTunnelSeal(w, feet)
	}
	if m.seal.active {
		m.stepTunnelSeal(ctx, w, p)
		return
	}
	m.halt(ctx, w, m.retreatReason, true)
}

func (m *AutoTunnel) beginTunnelSeal(w *World, feet miner.Pos) {
	m.seal.wanted = false
	cell := miner.Pos{X: feet.X - m.lastDir.X, Y: feet.Y, Z: feet.Z - m.lastDir.Z}
	head := miner.Pos{X: cell.X, Y: cell.Y + 1, Z: cell.Z}
	if !minerCellClear(w, cell) || !minerCellClear(w, head) || !minerCellSolid(w, tunnelAbove(cell, -1)) {
		return
	}
	slot := tunnelBridgeSlot(w)
	if slot < 0 {
		return
	}
	m.seal = minerSeal{active: true, cells: [2]miner.Pos{cell, head}, slot: slot}
}

func (m *AutoTunnel) stepTunnelSeal(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	s := &m.seal
	if !s.active {
		return
	}
	cell := s.cells[s.idx]
	if minerCellSolid(w, cell) {
		s.idx++
		s.wait, s.aimed = 0, 0
		m.lastProgressTick = m.tickCount
		if s.idx >= len(s.cells) {
			s.active, s.done = false, true
			m.halt(ctx, w, m.retreatReason+" (tunnel sealed)", true)
		}
		return
	}
	if s.wait > 0 {
		if s.wait++; s.wait > minerSealConfirmTicks {
			m.halt(ctx, w, m.retreatReason, true)
		}
		return
	}
	if m.pup != nil && m.pup.engaged {
		v := m.pup.body.vel
		if math.Abs(float64(v[0])) > 0.03 || math.Abs(float64(v[2])) > 0.03 {
			return
		}
	}
	if w.Self.HeldSlot != s.slot {
		equipHotbarSlot(ctx, w, s.slot)
		return
	}
	if s.aimed < 1 {
		s.aimed++
		return
	}
	c := s.clickPos()
	if injectClickBlock(w, p, protocol.BlockPos{c.X, c.Y, c.Z}, s.slot, w.Inventory[s.slot]) {
		s.wait = 1
		m.lastProgressTick = m.tickCount
	}
}
