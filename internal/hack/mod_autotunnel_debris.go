package hack

import (
	"fmt"
	"slices"
	"strings"

	"mcproxy/internal/miner"
)

const coveredDebrisRadius = 5

// coveredTunnelShell requires a solid ceiling, floor and walls around the two
// body cells. Only the opening into the tunnel the player came from is allowed.
func coveredTunnelShell(w *World, feet miner.Pos, entrances ...miner.Pos) string {
	check := func(p miner.Pos) string {
		name, known := w.Block(p.X, p.Y, p.Z)
		if !known {
			return fmt.Sprintf("unloaded tunnel boundary at (%d,%d,%d)", p.X, p.Y, p.Z)
		}
		if !tunnelSupports(miner.Classify(name)) {
			return fmt.Sprintf("uncovered tunnel boundary (%s) at (%d,%d,%d)",
				strings.TrimPrefix(name, "minecraft:"), p.X, p.Y, p.Z)
		}
		return ""
	}
	for _, y := range []int32{-1, 2} {
		if reason := check(tunnelAbove(feet, y)); reason != "" {
			return reason
		}
	}
	for _, dir := range [4]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}} {
		side := tunnelAdd(feet, dir)
		if slices.Contains(entrances, side) {
			continue
		}
		if reason := check(side); reason != "" {
			return reason
		}
		if reason := check(tunnelAbove(side, 1)); reason != "" {
			return reason
		}
	}
	return ""
}

// Search loaded rock at the current tunnel height. Mining a two-block branch
// through a deposit uses the same breaking and safety checks as the main tunnel.
func (m *AutoTunnel) coveredDebrisGoals(w *World, start miner.Pos) map[miner.Pos]bool {
	var goals map[miner.Pos]bool
	for dx := int32(-coveredDebrisRadius); dx <= coveredDebrisRadius; dx++ {
		for dz := int32(-coveredDebrisRadius); dz <= coveredDebrisRadius; dz++ {
			if dx == 0 && dz == 0 {
				continue
			}
			feet := miner.Pos{X: start.X + dx, Y: start.Y, Z: start.Z + dz}
			if m.length.Value > 0 && m.forwardOffset(feet) > m.length.Value {
				continue
			}
			for _, y := range []int32{feet.Y, feet.Y + 1} {
				name, known := w.Block(feet.X, y, feet.Z)
				if known && strings.TrimPrefix(name, "minecraft:") == "ancient_debris" {
					if goals == nil {
						goals = make(map[miner.Pos]bool)
					}
					goals[feet] = true
					break
				}
			}
		}
	}
	return goals
}
