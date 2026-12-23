package hack

import (
	"fmt"
	"strings"

	"mcproxy/internal/miner"
	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// What makes a cell unsafe to dig or walk into.

// checkDigSafety verifies a single block can be broken safely right now (not unloaded/avoid/unbreakable,
// no fluid neighbors, no unknown neighbors, no falling block immediately overhead).
func (m *AutoTunnel) checkDigSafety(w *World, pos miner.Pos) string {
	name, ok := m.tunnelBlock(w, pos)
	if !ok {
		return fmt.Sprintf("unloaded block at %d %d %d", pos.X, pos.Y, pos.Z)
	}
	cls := miner.Classify(name)
	if tunnelClear(cls) {
		return ""
	}
	if cls == miner.Lava {
		return fmt.Sprintf("lava at %d %d %d", pos.X, pos.Y, pos.Z)
	}
	if cls == miner.Water {
		return fmt.Sprintf("water at %d %d %d", pos.X, pos.Y, pos.Z)
	}
	if cls == miner.Avoid {
		return fmt.Sprintf("%s at %d %d %d", plainName(name), pos.X, pos.Y, pos.Z)
	}
	if cls == miner.Unbreakable {
		return fmt.Sprintf("unbreakable %s ahead", plainName(name))
	}
	if !tunnelBreakable(cls) {
		return fmt.Sprintf("blocked by %s", plainName(name))
	}
	if upName, upOk := m.tunnelBlock(w, tunnelAbove(pos, 1)); !upOk {
		return fmt.Sprintf("unloaded block above %d %d %d", pos.X, pos.Y, pos.Z)
	} else if miner.Classify(upName) == miner.Falling {
		return fmt.Sprintf("falling %s above %d %d %d", plainName(upName), pos.X, pos.Y+1, pos.Z)
	}
	for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
		nb := tunnelAdd(pos, d)
		nbName, nbOk := m.tunnelBlock(w, nb)
		if !nbOk {
			return fmt.Sprintf("unloaded chunk next to %d %d %d", pos.X, pos.Y, pos.Z)
		}
		switch miner.Classify(nbName) {
		case miner.Lava:
			return fmt.Sprintf("lava next to %d %d %d", nb.X, nb.Y, nb.Z)
		case miner.Water:
			return fmt.Sprintf("water next to %d %d %d", nb.X, nb.Y, nb.Z)
		}
	}
	return ""
}

// inspectTunnelStep evaluates whether moving from cur -> next in stepDir is safe for Nether tunneling.
// When checkAheadBuffer is true, it also inspects extra lookahead blocks along stepDir out to lavaMargin.
func (m *AutoTunnel) inspectTunnelStep(w *World, cur, next, stepDir miner.Pos, checkAheadBuffer bool) string {
	if m.debrisMode {
		if reason := m.coveredTunnelShell(w, next, cur); reason != "" {
			return reason
		}
	}
	// 1. Validate body (feet & head) cells and all 6 immediate neighbors of each.
	for _, cell := range [2]miner.Pos{next, tunnelAbove(next, 1)} {
		name, ok := m.tunnelBlock(w, cell)
		if !ok {
			return fmt.Sprintf("unloaded block at %d %d %d", cell.X, cell.Y, cell.Z)
		}
		cls := miner.Classify(name)
		switch cls {
		case miner.Lava:
			return fmt.Sprintf("lava at %d %d %d", cell.X, cell.Y, cell.Z)
		case miner.Water:
			return fmt.Sprintf("water at %d %d %d", cell.X, cell.Y, cell.Z)
		case miner.Avoid:
			return fmt.Sprintf("%s at %d %d %d", plainName(name), cell.X, cell.Y, cell.Z)
		case miner.Unbreakable:
			return fmt.Sprintf("%s ahead", plainName(name))
		}
		if !tunnelClear(cls) {
			if reason := m.checkDigSafety(w, cell); reason != "" {
				return reason
			}
			if _, status := tunnelToolFor(w, name, m.pickReserve.Value); status != "" {
				return status
			}
		}
		// Even for already-open air cells, ensure no adjacent lava, water, fire, or unloaded chunks.
		for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
			nb := tunnelAdd(cell, d)
			nbName, nbOk := m.tunnelBlock(w, nb)
			if !nbOk {
				return fmt.Sprintf("unloaded chunk next to %d %d %d", nb.X, nb.Y, nb.Z)
			}
			nbCls := miner.Classify(nbName)
			if nbCls == miner.Lava {
				return fmt.Sprintf("lava next to tunnel at %d %d %d", nb.X, nb.Y, nb.Z)
			}
			if nbCls == miner.Water {
				return fmt.Sprintf("water next to tunnel at %d %d %d", nb.X, nb.Y, nb.Z)
			}
			if nbCls == miner.Avoid && (strings.Contains(nbName, "fire") || strings.Contains(nbName, "tnt")) {
				return fmt.Sprintf("%s next to tunnel at %d %d %d", plainName(nbName), nb.X, nb.Y, nb.Z)
			}
		}
	}

	// 2. Floor support or safe bridge check.
	floor := tunnelAbove(next, -1)
	fName, fOk := m.tunnelBlock(w, floor)
	if !fOk {
		return fmt.Sprintf("unloaded floor at %d %d %d", floor.X, floor.Y, floor.Z)
	}
	fCls := miner.Classify(fName)
	switch {
	case fCls == miner.Lava:
		return fmt.Sprintf("lava floor at %d %d %d", floor.X, floor.Y, floor.Z)
	case fCls == miner.Avoid:
		return fmt.Sprintf("unsafe %s floor at %d %d %d", plainName(fName), floor.X, floor.Y, floor.Z)
	case fCls == miner.Falling:
		// Standing on gravel over a void or lava drops the player; avoid.
		return fmt.Sprintf("loose %s floor at %d %d %d", plainName(fName), floor.X, floor.Y, floor.Z)
	case strings.TrimPrefix(fName, "minecraft:") == "soul_sand":
		// Soul sand sinks feet to y-0.125 and slows horizontal motion, desyncing the full-cube puppet.
		return fmt.Sprintf("soul sand floor at %d %d %d", floor.X, floor.Y, floor.Z)
	case !tunnelSupports(fCls):
		if !m.bridgeGaps.Value || !tunnelClear(fCls) || !m.canBridgeFrom(w, cur, floor) {
			return fmt.Sprintf("gap in floor at %d %d %d", floor.X, floor.Y, floor.Z)
		}
	}

	// 3. Ceiling lava / overhead falling gravel scan out to lavaMargin blocks above head.
	margin := max(1, m.lavaMargin.Value)
	if up1Name, ok := m.tunnelBlock(w, tunnelAbove(next, 2)); !ok {
		return fmt.Sprintf("unloaded ceiling at %d %d %d", next.X, next.Y+2, next.Z)
	} else if c := miner.Classify(up1Name); c == miner.Lava || c == miner.Water || c == miner.Falling ||
		(c == miner.Avoid && strings.Contains(up1Name, "fire")) {
		return fmt.Sprintf("%s in the ceiling at %d %d %d", plainName(up1Name), next.X, next.Y+2, next.Z)
	}
	overhead := int32(margin) + 1
	if m.debrisMode {
		overhead = max(overhead, tunnelLavaOverhead+1)
		if n := m.lavaAround(w, next, tunnelLavaCrowdRadius, -2, tunnelLavaOverhead); n > tunnelLavaCrowdMax {
			return fmt.Sprintf("too much lava (%d blocks) around %d %d %d", n, next.X, next.Y, next.Z)
		}
	}
	for dy := int32(2); dy <= overhead; dy++ {
		cPos := tunnelAbove(next, dy)
		if cName, ok := m.tunnelBlock(w, cPos); ok && miner.Classify(cName) == miner.Lava {
			return fmt.Sprintf("lava in the ceiling at %d %d %d", cPos.X, cPos.Y, cPos.Z)
		}
	}

	// 4. Lateral cushion when lavaMargin >= 3 (keeps lava at least margin-1 blocks from side walls).
	if margin >= 3 {
		lat := miner.Pos{X: -stepDir.Z, Z: stepDir.X}
		for dist := int32(2); dist <= int32(margin)-1; dist++ {
			for _, sign := range [2]int32{-1, 1} {
				for _, yy := range [2]int32{next.Y, next.Y + 1} {
					sp := miner.Pos{X: next.X + lat.X*dist*sign, Y: yy, Z: next.Z + lat.Z*dist*sign}
					if sName, ok := m.tunnelBlock(w, sp); ok && miner.Classify(sName) == miner.Lava {
						return fmt.Sprintf("lava close to the side wall at %d %d %d", sp.X, sp.Y, sp.Z)
					}
				}
			}
		}
	}

	// 5. Lookahead along stepDir out to lavaMargin blocks past next so higher margin reacts earlier.
	if checkAheadBuffer {
		for ahead := int32(1); ahead <= int32(margin); ahead++ {
			ap := miner.Pos{X: next.X + stepDir.X*ahead, Y: next.Y, Z: next.Z + stepDir.Z*ahead}
			for _, yy := range [4]int32{ap.Y - 1, ap.Y, ap.Y + 1, ap.Y + 2} {
				if aName, ok := m.tunnelBlock(w, miner.Pos{X: ap.X, Y: yy, Z: ap.Z}); ok {
					ac := miner.Classify(aName)
					if ac == miner.Lava || (ac == miner.Avoid && strings.Contains(aName, "fire")) {
						return fmt.Sprintf("%s %d blocks ahead at %d %d %d",
							strings.TrimPrefix(aName, "minecraft:"), ahead+1, ap.X, yy, ap.Z)
					}
				}
			}
		}
	}

	return ""
}

func (m *AutoTunnel) canBridgeFrom(w *World, from, targetFloor miner.Pos) bool {
	if tunnelBridgeSlot(w) < 0 {
		return false
	}
	fromFloor, ok := w.Block(from.X, from.Y-1, from.Z)
	if !ok || !tunnelSupports(miner.Classify(fromFloor)) {
		return false
	}
	// Never bridge right next to a fluid at floor height either.
	for _, d := range [4]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}} {
		nb := tunnelAdd(targetFloor, d)
		if nbName, nbOk := w.Block(nb.X, nb.Y, nb.Z); nbOk && miner.Classify(nbName) == miner.Lava {
			return false
		}
	}
	return true
}

func (m *AutoTunnel) scanDebris(ctx Ctx, w *World, feet miner.Pos) bool {
	return m.scanDebrisOpt(ctx, w, feet, m.stopOnDebris.Value)
}

func (m *AutoTunnel) scanDebrisOpt(ctx Ctx, w *World, feet miner.Pos, stop bool) bool {
	if w == nil {
		return false
	}
	prunePosSet(m.debrisSeen, feet, 128)
	for dx := int32(-tunnelDebrisRadius); dx <= tunnelDebrisRadius; dx++ {
		for dy := int32(-1); dy <= 3; dy++ {
			for dz := int32(-tunnelDebrisRadius); dz <= tunnelDebrisRadius; dz++ {
				p := miner.Pos{X: feet.X + dx, Y: feet.Y + dy, Z: feet.Z + dz}
				if m.debrisSeen[p] {
					continue
				}
				name, ok := w.Block(p.X, p.Y, p.Z)
				if !ok || strings.TrimPrefix(name, "minecraft:") != "ancient_debris" {
					continue
				}
				m.debrisSeen[p] = true
				if ctx != nil {
					_ = ctx.Say(fmt.Sprintf("§dTunnel:§r Ancient Debris spotted at %d %d %d!", p.X, p.Y, p.Z))
					_ = w.ShowActionbar(ctx, ActionbarWarn, fmt.Sprintf("§dAncient Debris at %d %d %d", p.X, p.Y, p.Z), 40, 10)
					_ = ctx.SendToClient(&packet.PlaySound{
						SoundName:                "random.orb",
						Position:                 w.Self.Pos,
						Volume:                   1.0,
						Pitch:                    1.2,
						BypassListenerRangeCheck: true,
					})
				}
				if stop {
					m.halt(ctx, w, fmt.Sprintf("Ancient Debris found at %d %d %d", p.X, p.Y, p.Z), false)
					return true
				}
			}
		}
	}
	return false
}

func (m *AutoTunnel) nearbyHostile(w *World) (*Entity, bool) {
	if !m.avoidMobs.Value || w == nil {
		return nil, false
	}
	eye := w.Self.Pos
	for _, e := range w.Entities {
		if e.RuntimeID == w.Self.RuntimeID || !e.IsHostile() {
			continue
		}
		rule := minerMobRuleFor(e.Type)
		d := w.DistanceToBox(e)
		if d > rule.dist {
			continue
		}
		// Ignore mobs sealed behind solid walls — they cannot reach or hit the player.
		// Only bypass line-of-sight when a mob is practically overlapping the player's own cell.
		if d <= 1.2 || minerSees(w, eye, minerMobEye(e)) {
			return e, true
		}
	}
	return nil, false
}

// tunnelFluidHazard checks the player's body and immediate horizontal/overhead cells for lava or fire.
func tunnelFluidHazard(w *World, feet miner.Pos) string {
	if w == nil {
		return ""
	}
	head := tunnelAbove(feet, 1)
	cells := []miner.Pos{feet, head, tunnelAbove(head, 1)}
	for _, c := range []miner.Pos{feet, head} {
		for _, d := range [4]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}} {
			cells = append(cells, tunnelAdd(c, d))
		}
	}
	for _, c := range cells {
		name, ok := w.Block(c.X, c.Y, c.Z)
		if !ok {
			continue
		}
		b := strings.TrimPrefix(name, "minecraft:")
		if xray.IsLavaName(name) {
			return fmt.Sprintf("lava at %d %d %d", c.X, c.Y, c.Z)
		}
		if b == "fire" || b == "soul_fire" {
			return fmt.Sprintf("%s at %d %d %d", b, c.X, c.Y, c.Z)
		}
	}
	return ""
}
