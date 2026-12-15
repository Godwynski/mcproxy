package hack

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"

	"mcproxy/internal/fsutil"
	"mcproxy/internal/miner"
)

const tunnelTrailSaveSteps = 16 // save the way out at least every this many new tunnel cells

// tunnelTrailFile is the saved way out: every tunnel cell from the start to the player, in order.
type tunnelTrailFile struct {
	Dimension int32       `json:"dimension"`
	Path      []miner.Pos `json:"path"`
}

func (m *AutoTunnel) setConfigDir(dir string) { m.configDir = dir }

// SetTarget keeps one saved tunnel per Realm or server.
func (m *AutoTunnel) SetTarget(targetID string) { m.targetID = sanitizeChestTarget(targetID) }

func (m *AutoTunnel) trailPath() string {
	if m.configDir == "" {
		return ""
	}
	if m.targetID == "" {
		return filepath.Join(m.configDir, "autotunnel_trail.json")
	}
	return filepath.Join(m.configDir, "autotunnel_trail_"+m.targetID+".json")
}

func (m *AutoTunnel) loadTrail() (tunnelTrailFile, bool) {
	var f tunnelTrailFile
	ok, err := fsutil.ReadJSON(m.trailPath(), &f)
	if err != nil {
		slog.Warn("saved AutoTunnel way out unreadable; not overwriting it", "err", err)
		m.trailKeep = true
		return f, false
	}
	return f, ok && len(f.Path) > 0
}

// startTrail continues the saved tunnel when the run starts inside it, so restarting a run keeps the
// way out; starting anywhere else begins a new one.
func (m *AutoTunnel) startTrail(w *World, origin miner.Pos) {
	m.trailDim = w.Self.Dimension
	m.trail = []miner.Pos{origin}
	if f, ok := m.loadTrail(); ok && f.Dimension == m.trailDim {
		if i := slices.Index(f.Path, origin); i >= 0 {
			m.trail = f.Path[:i+1]
		}
	}
	m.saveTrail()
}

// pushTrail records the player's cell. Coming back onto an earlier cell cuts the loop off, so the
// path home never wanders through detours.
func (m *AutoTunnel) pushTrail(p miner.Pos) {
	m.markWalked(p)
	n := len(m.trail)
	if n == 0 || m.trail[n-1] == p {
		return
	}
	if i := slices.Index(m.trail, p); i >= 0 {
		m.trail = m.trail[:i+1]
	} else {
		m.trail = append(m.trail, p)
	}
	if m.trailUnsaved++; m.trailUnsaved >= tunnelTrailSaveSteps {
		m.saveTrail()
	}
}

func (m *AutoTunnel) markWalked(p miner.Pos) {
	if m.walked == nil {
		m.walked = map[miner.Pos]bool{}
	}
	m.walked[p], m.walked[tunnelAbove(p, 1)] = true, true
}

// loadWalked starts the walked set from the saved way out, so a restart inside its own
// branching tunnel does not see the branches as open caves.
func (m *AutoTunnel) loadWalked(w *World) {
	m.walked = map[miner.Pos]bool{}
	if f, ok := m.loadTrail(); ok && f.Dimension == w.Self.Dimension {
		for _, p := range f.Path {
			m.markWalked(p)
		}
	}
}

func (m *AutoTunnel) saveTrail() {
	path := m.trailPath()
	if path == "" || m.trailKeep || len(m.trail) == 0 {
		return
	}
	if err := fsutil.WriteJSONAtomic(path, tunnelTrailFile{Dimension: m.trailDim, Path: m.trail}, 0o600); err != nil {
		slog.Warn("save AutoTunnel way out", "err", err)
		return
	}
	m.trailUnsaved = 0
}

// startHome walks back to the start of the saved tunnel without digging.
func (m *AutoTunnel) startHome(ctx Ctx, w *World) error {
	if m.Enabled() && m.state != tunnelStateHalted {
		return ctx.Say("AutoTunnel: stop the current run first (.autotunnel stop).")
	}
	if c := m.movementConflict(); c != "" {
		return ctx.Say("AutoTunnel: stop " + c + " first.")
	}
	if w == nil || w.Self.Dead {
		return ctx.Say("AutoTunnel: cannot walk home while dead.")
	}
	f, ok := m.loadTrail()
	if !ok {
		return ctx.Say("AutoTunnel: no saved tunnel for this world.")
	}
	if f.Dimension != w.Self.Dimension {
		return ctx.Say("AutoTunnel: the saved tunnel is in another dimension.")
	}
	feet := selfFeetPos(w)
	i := slices.Index(f.Path, feet)
	if i < 0 {
		s := f.Path[0]
		return ctx.Say(fmt.Sprintf("AutoTunnel: stand inside the saved tunnel first (it starts at %d, %d, %d).", s.X, s.Y, s.Z))
	}
	if i == 0 {
		return ctx.Say("AutoTunnel: you are already at the start of the saved tunnel.")
	}
	route := make([]tunnelStep, 0, i)
	for j := i - 1; j >= 0; j-- {
		prev, p := f.Path[j+1], f.Path[j]
		route = append(route, tunnelStep{Feet: p, Dir: miner.Pos{X: p.X - prev.X, Z: p.Z - prev.Z}})
	}
	m.breaker.reset()
	m.bridge = tunnelBridgeState{restore: -1}
	m.seal = minerSeal{}
	m.drop = tunnelDropState{}
	m.debrisMode = false
	m.hasGoal = false
	m.trail, m.trailDim = f.Path[:i+1], f.Dimension
	m.route = route
	m.walking = false
	m.state = tunnelStateHome
	m.haltReason = ""
	m.statusNote = fmt.Sprintf("going home (%d steps)", len(route))
	m.lastProgressTick = m.tickCount
	m.lastHP, m.hasLastHP = w.Self.Health, true
	if m.pup == nil {
		m.pup = newPuppet()
	} else if m.pup.engaged {
		m.pup.release(nil, w, w.Self.Yaw, 0)
	}
	m.setEnabled(true)
	m.syncWorldState(w)
	return ctx.Say(fmt.Sprintf("AutoTunnel: walking home through the saved tunnel (%d steps).", len(route)))
}

// stepHome walks the saved path back. It never digs: anything in the way stops it.
func (m *AutoTunnel) stepHome(ctx Ctx, w *World, feet miner.Pos) {
	for len(m.route) > 0 && feet == m.route[0].Feet {
		m.lastDir = m.route[0].Dir
		m.route = m.route[1:]
		m.lastProgressTick = m.tickCount
	}
	if len(m.route) == 0 {
		m.walking = false
		m.halt(ctx, w, "back at the start of the tunnel", false)
		return
	}
	next := m.route[0].Feet
	if !adjacentHorizontal(feet, next) {
		m.halt(ctx, w, fmt.Sprintf("way home has a gap at (%d,%d,%d)", next.X, next.Y, next.Z), true)
		return
	}
	if reason := homeStepBlocked(w, next); reason != "" {
		m.halt(ctx, w, "way home blocked: "+reason, true)
		return
	}
	m.walking = true
	m.statusNote = fmt.Sprintf("going home (%d steps left)", len(m.route))
	m.syncWorldState(w)
}

func homeStepBlocked(w *World, p miner.Pos) string {
	for _, c := range [2]miner.Pos{p, tunnelAbove(p, 1)} {
		name, ok := w.Block(c.X, c.Y, c.Z)
		if !ok {
			return fmt.Sprintf("unloaded at (%d,%d,%d)", c.X, c.Y, c.Z)
		}
		if !tunnelClear(miner.Classify(name)) {
			return fmt.Sprintf("%s at (%d,%d,%d)", name, c.X, c.Y, c.Z)
		}
	}
	if name, ok := w.Block(p.X, p.Y-1, p.Z); !ok || !tunnelSupports(miner.Classify(name)) {
		return fmt.Sprintf("no floor at (%d,%d,%d)", p.X, p.Y-1, p.Z)
	}
	return tunnelFluidHazard(w, p)
}
