package hack

import (
	"fmt"
	"strings"
	"time"

	"mcproxy/internal/miner"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// The .miner command and the status line.

func (m *DiamondMiner) HandleCommand(ctx Ctx, w *World, _ string, args []string) error {
	if len(args) == 0 {
		return ctx.Say(minerUsage)
	}
	switch strings.ToLower(args[0]) {
	case "start":
		// No diamonds in the Nether: hand over to AutoTunnel's covered Ancient Debris mode.
		if w != nil && w.Self.Dimension == packet.DimensionNether && m.mgr != nil {
			if at, ok := m.mgr.byID["autotunnel"].(*AutoTunnel); ok {
				_ = ctx.Say("Diamond Miner: no diamonds in the Nether, starting the Ancient Debris tunnel instead.")
				return at.HandleCommand(ctx, w, ".autotunnel", []string{"start", "debris"})
			}
		}
		force := len(args) >= 2 && strings.EqualFold(args[1], "force")
		if m.lastProbe.HasRun && m.lastProbe.Yaw == "FAIL" && !force {
			return ctx.Say("Diamond Miner: the last steering test failed, so it will not start. Start anyway is under Steering tests in Jobs > Diamond Miner.")
		}
		if why := m.cannotStart(w, false); why != "" {
			return ctx.Say("Diamond Miner: not started, " + why + ".")
		}
		if m.probe != nil {
			m.abortProbe(ctx, w, "replaced by start")
		}
		if !m.Enabled() {
			m.setEnabled(true)
		}
		if err := m.OnEnable(ctx, w); err != nil {
			return err
		}
		m.area.active = false
		return ctx.Say("Diamond Miner started.")
	case "area":
		return m.areaCommand(ctx, w, args[1:])
	case "probe":
		return m.startProbe(ctx, w)
	case "selftest":
		return m.startSelfTest(ctx, w)
	case "walktest":
		return m.startWalkTest(ctx, w)
	case "yawtest":
		return m.startYawTest(ctx, w, args[1:])
	case "stop":
		_ = m.OnDisable(ctx, w)
		m.setEnabled(false)
		return ctx.Say("Diamond Miner stopped.")
	case "status":
		return ctx.Say(m.statusLine(w))
	case "sethome":
		if w == nil {
			return ctx.Say("Diamond Miner: world unavailable.")
		}
		m.home = selfFeetPos(w)
		m.hasHome = true
		return ctx.Say(fmt.Sprintf("Diamond Miner home set to (%d, %d, %d).", m.home.X, m.home.Y, m.home.Z))
	case "home":
		if !m.hasHome {
			return ctx.Say("Diamond Miner: no home set yet. Press Set home first.")
		}
		if m.probe != nil {
			m.abortProbe(ctx, w, "replaced by home")
		}
		if !m.Enabled() {
			m.setEnabled(true)
			m.resetRun(w)
		}
		m.stopPlan(ctx, w)
		m.state = minerStateReturn
		m.lastProgressTick = m.tickCount
		m.consecutiveFailures = 0
		m.syncWorldState(w)
		return ctx.Say(fmt.Sprintf("Diamond Miner returning home to (%d, %d, %d).", m.home.X, m.home.Y, m.home.Z))
	case "y":
		if len(args) < 2 {
			return ctx.Say("Diamond Miner: which Y level?")
		}
		if err := m.targetY.Set(args[1]); err != nil {
			return ctx.Say("Diamond Miner: " + err.Error())
		}
		if m.state == minerStateExplore {
			m.stopPlan(ctx, w)
		}
		return ctx.Say(fmt.Sprintf("Diamond Miner target Y = %d.", m.targetY.Value))
	case "unsafe":
		if len(args) < 2 {
			m.unsafeMode.Value = !m.unsafeMode.Value
		} else if err := m.unsafeMode.Set(args[1]); err != nil {
			return ctx.Say("Diamond Miner: unsafe is on or off.")
		}
		if m.unsafeMode.Value {
			clear(m.targetFails)
			clear(m.skipCells)
			m.area.tries = map[miner.Pos]int{}
			return ctx.Say("Diamond Miner: unsafe mode ON (ignores lava, water, gravel, and unknown edges).")
		}
		return ctx.Say("Diamond Miner: unsafe mode OFF (safe hazard checks restored).")
	default:
		return ctx.Say(minerUsage)
	}
}

func (m *DiamondMiner) statusLine(w *World) string {
	line := "Diamond Miner is off"
	if m.Enabled() {
		line = minerStateText[m.state]
		if m.state == minerStateHalted && m.stopReason != "" {
			line += ": " + m.stopReason
			if done, ok := strings.CutPrefix(m.stopReason, "area "); ok { // finished, not cut short
				line = "Area " + done
			}
		}
		if m.state == minerStatePaused {
			switch m.pauseReason {
			case minerPausePlayer:
				line += ", a player is near"
			case "eating", "sorting inventory":
				line += ", " + m.pauseReason
			}
		}
		if m.area.active && m.area.set && m.state == minerStateMining {
			line = fmt.Sprintf("Mining the selected area · %d left", m.area.left)
		}
	}
	if !m.startTime.IsZero() {
		spent, found := time.Since(m.startTime), m.endDiamonds
		if !m.endTime.IsZero() {
			spent = m.endTime.Sub(m.startTime)
		} else if w != nil {
			found = minerDiamondsCollected(w, m.startDiamonds, m.startPicked)
		}
		if w != nil && (found > 0 || !m.area.active) {
			line += " · " + Count(found, "diamond")
		}
		line += " · " + Count(m.blocksBroken, "block") + " dug"
		if m.Enabled() {
			line += " in " + roughTime(spent)
		}
	}
	if m.sv.recoveryReason != "" && m.Enabled() && m.state != minerStateHalted { // stopped means stopped
		line += " · " + minerRecoveryText(m.sv.recoveryReason)
	}
	if m.lastSelfTest != "" {
		line += " · self-test " + strings.SplitN(m.lastSelfTest, ":", 2)[0]
	}
	return line
}

var minerStateText = map[minerState]string{
	minerStateHalted: "Stopped", minerStatePaused: "Paused", minerStateRetreat: "Backing away from danger",
	minerStateReturn: "Going home", minerStateMining: "Mining", minerStateExplore: "Looking for diamonds",
	minerStateProbing: "Testing how this server handles movement",
}

// minerRecoveryText says what the miner is doing about a recovery code (the log keeps the code).
func minerRecoveryText(code string) string {
	switch code {
	case "low-health":
		return "waiting until health is back"
	case "manual-yield":
		return "you are steering"
	case "drop-junk":
		return "dropping junk"
	case "drop-unverified":
		return "the server kept the junk"
	case "consolidate-inv":
		return "tidying the inventory"
	case "keys-fallback(retries-exhausted)":
		return "walking with keys, the server refused packet movement"
	case "frontier", "escape-tunnel", "no-target-rotate":
		return "trying another way"
	}
	return "getting unstuck"
}

// roughTime says how long d is the way a person would: "40 s", "6 min", "1 h 20 min".
func roughTime(d time.Duration) string {
	switch mins := int(d.Round(time.Minute).Minutes()); {
	case d < 55*time.Second:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case mins < 60:
		return fmt.Sprintf("%d min", mins)
	default:
		return fmt.Sprintf("%d h %d min", mins/60, mins%60)
	}
}
