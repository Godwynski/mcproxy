package hack

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"mcproxy/internal/miner"
)

// The .autotunnel command and the status line.

func (m *AutoTunnel) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	const usage = "AutoTunnel commands, each after .autotunnel:\n" +
		"start [length], stop, status, to <x> [y] <z>, home\n" +
		"block <auto|held|item>, drop <junk|item|slot>\n" +
		"After start you can add a shape (regular, debris, 3x3), a slope (flat, up, down), a direction " +
		"(facing, facing8, follow, north, ne ...), a pace (walk, sprint, sprint_jump) and auto or manual."
	if len(args) == 0 {
		if m.Enabled() {
			return ctx.Say(m.statusLine(w))
		}
		args = []string{"start"}
	}
	switch strings.ToLower(args[0]) {
	case "stop":
		_ = m.OnDisable(ctx, w)
		m.setEnabled(false)
		return ctx.Say("Tunnel stopped.")
	case "status":
		return ctx.Say(m.statusLine(w))
	case "home":
		return m.startHome(ctx, w)
	case "drop":
		return m.dropItems(ctx, w, args[1:])
	case "block":
		if len(args) == 1 {
			cur := m.blockSource.Value
			if m.customBlock != "" {
				return ctx.Say(fmt.Sprintf("Tunnel: filler block = %s (block_source=%s).", m.customBlock, cur))
			}
			return ctx.Say(fmt.Sprintf("Tunnel: filler block = %s.", cur))
		}
		if len(args) > 2 {
			return ctx.Say(usage)
		}
		low := strings.ToLower(args[1])
		switch low {
		case "auto", "held":
			if err := m.blockSource.Set(low); err != nil {
				return ctx.Say("Tunnel: " + err.Error())
			}
			m.customBlock = ""
			return ctx.Say(fmt.Sprintf("Tunnel: filler block set to %s.", m.blockSource.Value))
		default:
			shortName := strings.TrimPrefix(low, "minecraft:")
			if shortName == "" {
				return ctx.Say(usage)
			}
			m.customBlock = "minecraft:" + shortName
			if slices.Contains(m.blockSource.Options, shortName) {
				_ = m.blockSource.Set(shortName)
			} else {
				_ = m.blockSource.Set("auto")
			}
			return ctx.Say(fmt.Sprintf("Tunnel: filler block set to %s.", m.customBlock))
		}
	case "start":
		mode := "regular"
		if len(args) == 1 && m.mode != nil && m.mode.Value != "" {
			mode = m.mode.Value
		}
		sawMode := false
		for _, a := range args[1:] {
			low := strings.ToLower(a)
			switch low {
			case "debris":
				mode = "debris"
				sawMode = true
			case "regular":
				mode = "regular"
				sawMode = true
			case "3x3", "highway", "bore":
				mode = "3x3"
				sawMode = true
			case "auto", "manual":
				if m.walkMode != nil {
					if err := m.walkMode.Set(low); err != nil {
						return ctx.Say("Tunnel: " + err.Error())
					}
				}
			case "walk", "sprint", "sprint_jump":
				if m.pace != nil {
					if err := m.pace.Set(low); err != nil {
						return ctx.Say("Tunnel: " + err.Error())
					}
				}
			case "run":
				if m.pace != nil {
					if err := m.pace.Set("sprint"); err != nil {
						return ctx.Say("Tunnel: " + err.Error())
					}
				}
			case "sprintjump", "runjump", "jump":
				if m.pace != nil {
					if err := m.pace.Set("sprint_jump"); err != nil {
						return ctx.Say("Tunnel: " + err.Error())
					}
				}
			case "flat", "up", "down":
				if m.slope != nil {
					if err := m.slope.Set(low); err != nil {
						return ctx.Say("Tunnel: " + err.Error())
					}
				}
			case "stairs_up", "stairup":
				if m.slope != nil {
					if err := m.slope.Set("up"); err != nil {
						return ctx.Say("Tunnel: " + err.Error())
					}
				}
			case "stairs_down", "stairdown":
				if m.slope != nil {
					if err := m.slope.Set("down"); err != nil {
						return ctx.Say("Tunnel: " + err.Error())
					}
				}
			case "facing", "facing8", "north", "south", "east", "west", "ne", "nw", "se", "sw", "follow":
				if err := m.direction.Set(low); err != nil {
					return ctx.Say("Tunnel: " + err.Error())
				}
			case "northeast":
				if err := m.direction.Set("ne"); err != nil {
					return ctx.Say("Tunnel: " + err.Error())
				}
			case "northwest":
				if err := m.direction.Set("nw"); err != nil {
					return ctx.Say("Tunnel: " + err.Error())
				}
			case "southeast":
				if err := m.direction.Set("se"); err != nil {
					return ctx.Say("Tunnel: " + err.Error())
				}
			case "southwest":
				if err := m.direction.Set("sw"); err != nil {
					return ctx.Say("Tunnel: " + err.Error())
				}
			default:
				if _, err := strconv.Atoi(a); err == nil {
					if err := m.length.Set(a); err != nil {
						return ctx.Say("Tunnel: " + err.Error())
					}
				} else {
					return ctx.Say(usage)
				}
			}
		}
		if err := m.resetRun(w, mode); err != nil {
			return ctx.Say("Tunnel: not started, " + err.Error())
		}
		if sawMode && m.mode != nil {
			_ = m.mode.Set(mode)
		}
		m.setEnabled(true)
		m.syncWorldState(w)
		lenText := "endless"
		if m.length.Value > 0 {
			lenText = fmt.Sprintf("%d blocks", m.length.Value)
		}
		modeNote := ""
		if m.debrisMode {
			modeNote = " · covered Ancient Debris, nearest first (explores the way you face while none is in range)"
			if m.origin.Y < 8 || m.origin.Y > 22 {
				modeNote += fmt.Sprintf(" · §eY %d: most debris is at Y 8-22 (best 15)§r", m.origin.Y)
			}
		} else if m.boreMode {
			wVal, hVal := 3, 3
			if m.tunnelWidth != nil {
				wVal = m.tunnelWidth.Value
			}
			if m.tunnelHeight != nil {
				hVal = m.tunnelHeight.Value
			}
			modeNote = fmt.Sprintf(" · %d×%d", wVal, hVal)
			if m.slope != nil && m.slope.Value != "flat" {
				modeNote += " · stairs " + m.slope.Value
			}
			if m.walkMode != nil && m.walkMode.Value == "manual" {
				modeNote += " · you walk"
			}
		}
		return ctx.Say(fmt.Sprintf("Tunnel started (%s, %s)%s.", dirLabel(m.dir.X, m.dir.Z), lenText, modeNote))
	case "to":
		if w == nil || w.Self.Dead {
			return ctx.Say("Tunnel: join a world first.")
		}
		if len(args) != 3 && len(args) != 4 {
			return ctx.Say("Usage: .autotunnel to <x> [y] <z>")
		}
		xVal, errX := strconv.Atoi(args[1])
		var yVal, zVal int
		var hasY bool
		var errY, errZ error
		if len(args) == 3 {
			zVal, errZ = strconv.Atoi(args[2])
		} else {
			yVal, errY = strconv.Atoi(args[2])
			zVal, errZ = strconv.Atoi(args[3])
			hasY = true
		}
		if errX != nil || errY != nil || errZ != nil {
			return ctx.Say("Usage: .autotunnel to <x> [y] <z>")
		}
		from := selfFeetPos(w)
		target := miner.Pos{X: int32(xVal), Y: int32(yVal), Z: int32(zVal)}
		if !hasY {
			target.Y = from.Y
		}
		legs, slopeMode, err := borePlanLegs(from, target, hasY)
		if err != nil {
			return ctx.Say("Tunnel: " + err.Error())
		}
		if len(legs) == 0 {
			return ctx.Say(fmt.Sprintf("Tunnel: already at target %d %d %d.", target.X, target.Y, target.Z))
		}
		if m.walkMode != nil {
			_ = m.walkMode.Set("auto")
		}
		if m.slope != nil {
			_ = m.slope.Set(slopeMode)
		}
		if err := m.resetRun(w, "3x3"); err != nil {
			return ctx.Say("Tunnel: not started, " + err.Error())
		}
		if m.mode != nil {
			_ = m.mode.Set("3x3")
		}
		m.bore.setTarget(legs, target, hasY)
		m.dir = m.bore.dir
		totalLen := 0
		for _, leg := range legs {
			totalLen += leg.length
		}
		if m.length != nil {
			_ = m.length.Set(strconv.Itoa(totalLen))
		}
		m.setEnabled(true)
		m.syncWorldState(w)
		if hasY {
			return ctx.Say(fmt.Sprintf("Tunnel started toward %d %d %d · %s, %s (%s).",
				target.X, target.Y, target.Z, Count(len(legs), "leg"), Count(totalLen, "block"), slopeMode))
		}
		return ctx.Say(fmt.Sprintf("Tunnel started toward (%d, %d) · %s, %s.",
			target.X, target.Z, Count(len(legs), "leg"), Count(totalLen, "block")))
	default:
		return ctx.Say(usage)
	}
}

// compassWord spells out dirLabel's short diagonals for people.
func compassWord(dir string) string {
	switch dir {
	case "ne", "nw":
		return "north" + map[byte]string{'e': "east", 'w': "west"}[dir[1]]
	case "se", "sw":
		return "south" + map[byte]string{'e': "east", 'w': "west"}[dir[1]]
	}
	return dir
}

func (m *AutoTunnel) statusLine(w *World) string {
	if m.Enabled() && m.state == tunnelStateHome {
		return "Going home · " + m.statusNote
	}
	dir := dirLabel(m.dir.X, m.dir.Z)
	if m.dir == (miner.Pos{}) && w != nil {
		var dx, dz int32
		if m.boreMode || (m.mode != nil && m.mode.Value == "3x3") {
			dx, dz = m.resolvedDir8(w)
		} else {
			dx, dz = m.resolvedDir(w)
		}
		dir = dirLabel(dx, dz)
	}
	kind := "Tunneling "
	if m.boreMode {
		kind = "3×3 tunnel "
	}
	line := kind + compassWord(dir)
	switch {
	case !m.Enabled() || m.state == tunnelStateHalted:
		line = "Tunnel is off"
	case m.state == tunnelStateRetreat:
		line = "Backing away"
	}
	if m.length.Value > 0 {
		line += fmt.Sprintf(" · %d of %d blocks", m.advanced, m.length.Value)
	} else {
		line += " · " + Count(m.advanced, "block") + " long"
	}
	line += fmt.Sprintf(" · %d dug", m.blocksDug)
	if m.debrisMode {
		line += fmt.Sprintf(" · %d Ancient Debris", m.debrisMined)
	}
	if m.detours > 0 {
		line += " · " + Count(m.detours, "detour")
	}
	if m.boreMode {
		if part := m.bore.statusSummary(); part != "" {
			line += " · " + part
		}
	}
	if m.statusNote != "" {
		line += " · " + m.statusNote
	}
	return line
}
