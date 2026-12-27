package hack

import (
	"fmt"
	"strings"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// How Tunnel runs the bore: its settings, ticks and input packets.

func (m *AutoTunnel) boreConfig() boreConfig {
	valStr := func(s *EnumSetting, def string) string {
		if s != nil && s.Value != "" {
			return s.Value
		}
		return def
	}
	valInt := func(s *IntSetting, def int) int {
		if s != nil {
			return s.Value
		}
		return def
	}
	valBool := func(s *BoolSetting, def bool) bool {
		if s != nil {
			return s.Value
		}
		return def
	}
	walkMode := valStr(m.walkMode, "auto")
	if m.targetLen > 0 {
		walkMode = "auto" // slope and length come from the route's legs
	}
	return boreConfig{
		Direction:    valStr(m.direction, "facing"),
		WalkMode:     walkMode,
		Pace:         valStr(m.pace, "walk"),
		Slope:        valStr(m.slope, "flat"),
		Length:       valInt(m.length, 0),
		Width:        valInt(m.tunnelWidth, 3),
		Height:       valInt(m.tunnelHeight, 3),
		DigInterior:  valBool(m.digInterior, true),
		ClearLava:    valBool(m.clearLava, true),
		BuildFloor:   valBool(m.buildFloor, true),
		BuildWalls:   valBool(m.buildWalls, true),
		BuildCeiling: valBool(m.buildCeiling, true),
		BuildCorners: valBool(m.buildCorners, true),
		BlockSource:  valStr(m.blockSource, "auto"),
		CustomBlock:  m.customBlock,
		AirPlace:     valBool(m.airPlace, false),
		Reach:        valInt(m.boreReach, 5),
		Lookahead:    valInt(m.lookahead, 4),
		PlacePerTick: valInt(m.placePerTick, 8),
		PickReserve:  valInt(m.pickReserve, 30),
		StopOnDebris: valBool(m.boreStopOnDebris, false),
		MendPick:     valBool(m.mendPick, true),
	}
}

func (m *AutoTunnel) resetBore(w *World, origin, dir miner.Pos, yaw float32) {
	m.bore.reset(w, origin, dir, yaw)
	m.hasPrevBorePos = false
}

func (m *AutoTunnel) clearBore() {
	m.bore = boreEngine{}
	m.hasPrevBorePos = false
}

func (m *AutoTunnel) boreOnTick(ctx Ctx, w *World) bool {
	if !m.boreMode || m.state != tunnelStateActive {
		return false
	}
	cfg := m.boreConfig()
	if m.drop.active {
		m.bore.lastProgressTick = m.bore.tickCount
	}
	if reason, warn := m.bore.onTick(ctx, w, cfg); reason != "" {
		m.halt(ctx, w, reason, warn)
		return true
	}
	if m.bore.statusNote != "" {
		m.statusNote = m.bore.statusNote
	}
	if cfg.WalkMode == "manual" {
		if m.minHealth != nil && w.Self.Health > 0 && int(w.Self.Health) <= m.minHealth.Value {
			m.halt(ctx, w, fmt.Sprintf("low health (%.1f <= %d)", w.Self.Health, m.minHealth.Value), true)
			return true
		}
		m.syncWorldState(w)
		return true
	}
	if m.checkEmergencyTick(ctx, w) {
		return true
	}
	m.syncWorldState(w)
	return true
}

func boreSelfFluidHazard(w *World, feet miner.Pos) string {
	if w == nil {
		return ""
	}
	for _, c := range [2]miner.Pos{feet, tunnelAbove(feet, 1)} {
		name, ok := w.Block(c.X, c.Y, c.Z)
		if !ok {
			continue
		}
		b := strings.TrimPrefix(name, "minecraft:")
		if isLava(name) {
			return fmt.Sprintf("lava at %d %d %d", c.X, c.Y, c.Z)
		}
		if b == "fire" || b == "soul_fire" {
			return fmt.Sprintf("%s at %d %d %d", b, c.X, c.Y, c.Z)
		}
	}
	return ""
}

func (m *AutoTunnel) boreOnClientPacket(ctx Ctx, w *World, p *packet.PlayerAuthInput) (packet.Packet, bool, bool) {
	if !m.boreMode {
		return nil, false, false
	}
	cfg := m.boreConfig()
	if cfg.WalkMode == "manual" && m.state == tunnelStateActive {
		m.releasePuppet(ctx, w)
		m.restoreBorrowedSlot(ctx, w)
		if m.breaker.flushAbort(p) {
			m.syncWorldState(w)
			return p, false, true
		}
		if w.Self.SlotBorrowedByOther(slotBorrowAutoTunnel) || w.Self.BreakingByOther(breakOwnerAutoTunnel) || w.Self.isSyntheticBreak(p.Tick) {
			if m.breaker.active {
				m.breaker.abort()
				m.breaker.flushAbort(p)
			}
			m.bore.lastProgressTick = m.bore.tickCount
			m.syncWorldState(w)
			return p, false, true
		}
		var vel mgl32.Vec2
		if m.hasPrevBorePos {
			vel = mgl32.Vec2{p.Position[0] - m.prevBorePos[0], p.Position[2] - m.prevBorePos[2]}
		}
		m.prevBorePos = p.Position
		m.hasPrevBorePos = true

		reason, warn := m.bore.step(
			ctx, w, p, cfg,
			&m.breaker, &m.breakSlot, &m.breakTool, &m.breakBlockName, &m.blocksDug,
			nil, p.Yaw, vel, w.Self.OnGround,
		)
		m.dir = m.bore.dir
		m.advanced = m.bore.advanceCount()
		if m.bore.statusNote != "" {
			m.statusNote = m.bore.statusNote
		}
		m.lastProgressTick = m.tickCount
		if reason != "" {
			m.halt(ctx, w, reason, warn)
			return p, false, true
		}
		m.syncWorldState(w)
		return p, false, true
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

	if m.state != tunnelStateActive {
		m.onAuthInput(ctx, w, &q)
		if m.state == tunnelStateHalted || !m.pup.engaged {
			return &q, false, true
		}
		g := m.buildPuppetGoal(w)
		q.Position = p.Position
		res := m.pup.apply(ctx, w, &q, g)
		if m.pup.failed != "" {
			m.halt(ctx, w, "movement rejected by server ("+m.pup.failed+")", true)
		}
		return res, false, true
	}

	m.restoreBorrowedSlot(ctx, w)
	feet := standCell(w, m.pup.body.feet)
	m.breadcrumbs.Push(feet)
	m.markWalked(feet)

	if w.Self.SlotBorrowedByOther(slotBorrowAutoTunnel) || w.Self.BreakingByOther(breakOwnerAutoTunnel) || w.Self.isSyntheticBreak(p.Tick) {
		if m.breaker.active {
			m.breaker.abort()
			m.breaker.flushAbort(&q)
		}
		m.walking = false
		m.lastProgressTick = m.tickCount
		m.bore.lastProgressTick = m.bore.tickCount
		m.syncWorldState(w)
		return &q, false, true
	}

	if m.checkEmergencyTick(ctx, w) {
		return &q, false, true
	}
	if hz := boreSelfFluidHazard(w, feet); hz != "" {
		m.startEmergencyRetreat(ctx, w, hz)
		return &q, false, true
	}
	if mob, ok := m.nearbyHostile(w); ok {
		m.startEmergencyRetreat(ctx, w, "hostile mob nearby: "+strings.TrimPrefix(mob.Type, "minecraft:"))
		return &q, false, true
	}
	if m.scanDebrisOpt(ctx, w, feet, cfg.StopOnDebris) {
		return &q, false, true
	}
	if m.drop.active || (w.FreeSlots() <= 1 && m.dropCooldown == 0) {
		if m.stepDrop(ctx, w) {
			m.bore.lastProgressTick = m.bore.tickCount
			g := m.buildPuppetGoal(w)
			q.Position = p.Position
			res := m.pup.apply(ctx, w, &q, g)
			if m.pup.failed != "" {
				m.halt(ctx, w, "movement rejected by server ("+m.pup.failed+")", true)
			}
			return res, false, true
		}
		if w.FreeSlots() == 0 {
			m.halt(ctx, w, "inventory full (nothing left to drop)", true)
			return &q, false, true
		}
	}

	vel := mgl32.Vec2{m.pup.body.vel[0], m.pup.body.vel[2]}
	reason, warn := m.bore.step(
		ctx, w, &q, cfg,
		&m.breaker, &m.breakSlot, &m.breakTool, &m.breakBlockName, &m.blocksDug,
		func(pos miner.Pos) { m.pushTrail(pos) }, m.pup.yaw, vel, m.pup.body.onGround,
	)
	m.dir = m.bore.dir
	m.advanced = m.bore.advanceCount()
	if m.bore.statusNote != "" {
		m.statusNote = m.bore.statusNote
	}
	m.lastProgressTick = m.tickCount
	if reason != "" {
		m.halt(ctx, w, reason, warn)
		return &q, false, true
	}
	m.syncWorldState(w)

	g := m.borePuppetGoal(w)
	q.Position = p.Position
	res := m.pup.apply(ctx, w, &q, g)
	if m.pup.failed != "" {
		m.halt(ctx, w, "movement rejected by server ("+m.pup.failed+")", true)
	}
	return res, false, true
}

func (m *AutoTunnel) borePuppetGoal(_ *World) puppetGoal {
	if m.drop.active {
		return puppetGoal{look: protocol.Option(m.dropLook())}
	}
	bg := m.bore.moveGoal()
	g := puppetGoal{
		active:     bg.Active,
		target:     bg.Target,
		stop:       bg.Stop,
		jump:       bg.Jump,
		sprint:     bg.Sprint,
		sprintJump: bg.SprintJump,
	}
	if bg.HasLook {
		g.look = protocol.Option(bg.Look)
	}
	return g
}
