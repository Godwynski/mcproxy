package hack

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"

	"mcproxy/internal/fsutil"
	"mcproxy/internal/miner"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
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
		slog.Warn("saved Tunnel way out unreadable; not overwriting it", "err", err)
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

// pushTrail records a cell the player arrived in. Coming back onto an earlier cell cuts the loop off,
// so the path home never wanders through detours.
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
		slog.Warn("save Tunnel way out", "err", err)
		return
	}
	m.trailUnsaved = 0
}

// startHome walks back to the start of the saved tunnel (see stepHome for what it may dig).
func (m *AutoTunnel) startHome(ctx Ctx, w *World) error {
	if m.Enabled() && m.state != tunnelStateHalted {
		return ctx.Say("Tunnel: stop the current run first (.autotunnel stop).")
	}
	if c := m.movementConflict(w); c != "" {
		return ctx.Say("Tunnel: stop " + c + " first.")
	}
	if w == nil || w.Self.Dead {
		return ctx.Say("Tunnel: cannot walk home while dead.")
	}
	f, ok := m.loadTrail()
	if !ok {
		return ctx.Say("Tunnel: no saved tunnel for this world.")
	}
	if f.Dimension != w.Self.Dimension {
		return ctx.Say("Tunnel: the saved tunnel is in another dimension.")
	}
	feet := selfFeetPos(w)
	i := slices.Index(f.Path, feet)
	if i < 0 {
		s := f.Path[0]
		return ctx.Say(fmt.Sprintf("Tunnel: stand inside the saved tunnel first (it starts at %d, %d, %d).", s.X, s.Y, s.Z))
	}
	if i == 0 {
		return ctx.Say("Tunnel: you are already at the start of the saved tunnel.")
	}
	m.trailDim = f.Dimension
	m.enterHome(w, f.Path[:i+1])
	m.autoHome = false
	if m.pup == nil {
		m.pup = newPuppet()
	} else if m.pup.engaged {
		m.pup.release(nil, w, w.Self.Yaw, 0)
	}
	m.setEnabled(true)
	m.syncWorldState(w)
	return ctx.Say(fmt.Sprintf("Tunnel: walking home through the saved tunnel (%d steps).", len(m.route)))
}

// walkHome ends a running debris run and walks back out through the tunnel dug so far.
func (m *AutoTunnel) walkHome(ctx Ctx, w *World, why string) {
	m.pushTrail(selfFeetPos(w))
	m.enterHome(w, m.trail)
	m.autoHome = true
	m.saveTrail()
	m.syncWorldState(w)
	if ctx != nil {
		_ = ctx.Say(fmt.Sprintf("§eTunnel:§r %s: stopped mining (%d Ancient Debris), walking home through the tunnel (%d steps).",
			why, m.debrisMined, len(m.route)))
	}
}

// enterHome turns the way out (tunnel start .. player) into a route back to its start.
func (m *AutoTunnel) enterHome(w *World, path []miner.Pos) {
	route := make([]tunnelStep, 0, len(path))
	for j := len(path) - 2; j >= 0; j-- {
		prev, p := path[j+1], path[j]
		kind := miner.Flat
		if p.Y > prev.Y {
			kind = miner.Up
		} else if p.Y < prev.Y {
			kind = miner.Down
		}
		route = append(route, tunnelStep{Feet: p, Dir: miner.Pos{X: p.X - prev.X, Z: p.Z - prev.Z}, Kind: kind})
	}
	m.breaker.reset()
	m.bridge = tunnelBridgeState{restore: -1}
	m.seal = minerSeal{}
	m.drop = tunnelDropState{}
	m.debrisMode = false
	m.hasGoal = false
	m.trail = path
	m.route = route
	m.walking = false
	m.state = tunnelStateHome
	m.haltReason = ""
	m.statusNote = Count(len(route), "step") + " left"
	m.lastProgressTick = m.tickCount
	m.lastHP, m.hasLastHP = w.Self.Health, true
}

// stepHome walks the saved path back. Only a block that fell or was placed into the way is dug out
// (with the pickaxe reserve); lava, a missing floor or anything unsafe stops it.
func (m *AutoTunnel) stepHome(ctx Ctx, w *World, p *packet.PlayerAuthInput, feet miner.Pos) {
	if m.breaker.active {
		m.stepActiveBreak(ctx, w, p)
		return
	}
	if m.bridge.active {
		m.stepBridge(ctx, w, p)
		return
	}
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
	if m.walking && m.route[0].midStep(feet) {
		return
	}
	if abs32(feet.X-next.X)+abs32(feet.Z-next.Z) != 1 || abs32(feet.Y-next.Y) > 1 {
		m.halt(ctx, w, fmt.Sprintf("way home has a gap at %d %d %d", next.X, next.Y, next.Z), true)
		return
	}
	cells := homeStepCells(feet, next)
	if reason := homeStepBlocked(w, next, cells); reason != "" {
		if dig, name, ok := m.homeDig(w, cells); ok {
			m.walking = false
			m.lastProgressTick = m.tickCount
			m.statusNote = fmt.Sprintf("digging out the way home at %d %d %d", dig.X, dig.Y, dig.Z)
			m.startBreakCell(ctx, w, p, dig, name)
			m.syncWorldState(w)
			return
		}
		if m.homeFill(ctx, w, next, cells) {
			return
		}
		m.halt(ctx, w, "way home blocked: "+reason, true)
		return
	}
	m.walking = true
	m.statusNote = Count(len(m.route), "step") + " left"
	m.syncWorldState(w)
}

// homeStepCells lists, top first, the cells a step home moves through: the next body, plus the head
// room to jump up from feet or to walk over the drop down to next.
func homeStepCells(feet, next miner.Pos) []miner.Pos {
	cells := []miner.Pos{tunnelAbove(next, 1), next}
	switch {
	case next.Y > feet.Y:
		cells = append([]miner.Pos{tunnelAbove(feet, 2)}, cells...)
	case next.Y < feet.Y:
		cells = append([]miner.Pos{tunnelAbove(next, 2)}, cells...)
	}
	return cells
}

// homeDig returns the top blocked cell of the next home step when it is a plain breakable block that
// can be dug safely (no lava or water next to it, nothing falling on it) with the pickaxe reserve.
func (m *AutoTunnel) homeDig(w *World, cells []miner.Pos) (miner.Pos, string, bool) {
	for _, c := range cells {
		name, ok := w.Block(c.X, c.Y, c.Z)
		if ok && tunnelClear(miner.Classify(name)) {
			continue
		}
		if !ok || !tunnelBreakable(miner.Classify(name)) || m.checkDigSafety(w, c) != "" {
			return miner.Pos{}, "", false
		}
		if _, why := tunnelToolFor(w, name, tunnelHomePickReserve); why != "" {
			return miner.Pos{}, "", false
		}
		return c, name, true
	}
	return miner.Pos{}, "", false
}

// homeFill closes a hole in the floor of the next home step, as a branch dug under the path leaves. It returns false when the floor is not the trouble or there is nothing to fill it with.
func (m *AutoTunnel) homeFill(ctx Ctx, w *World, next miner.Pos, cells []miner.Pos) bool {
	floor := tunnelAbove(next, -1)
	for _, c := range append([]miner.Pos{floor}, cells...) {
		if name, ok := w.Block(c.X, c.Y, c.Z); !ok || !tunnelClear(miner.Classify(name)) {
			return false
		}
	}
	slot := tunnelBridgeSlot(w)
	support, face, clicked, _, ok := boreSupportFor(w, protocol.BlockPos{floor.X, floor.Y, floor.Z}, false, nil)
	if slot < 0 || !ok || tunnelFluidHazard(w, next) != "" {
		return false
	}
	restore := -1
	if w.Self.HeldSlot != slot {
		restore = w.Self.HeldSlot
		equipHotbarSlot(ctx, w, slot)
	}
	m.bridge = tunnelBridgeState{active: true, target: floor, support: miner.Pos{X: support[0], Y: support[1], Z: support[2]},
		face: face, clicked: clicked, slot: slot, restore: restore}
	m.walking = false
	m.lastProgressTick = m.tickCount
	m.statusNote = fmt.Sprintf("filling a hole at %d %d %d", floor.X, floor.Y, floor.Z)
	m.syncWorldState(w)
	return true
}

func homeStepBlocked(w *World, p miner.Pos, cells []miner.Pos) string {
	for _, c := range cells {
		name, ok := w.Block(c.X, c.Y, c.Z)
		if !ok {
			return fmt.Sprintf("unloaded at %d %d %d", c.X, c.Y, c.Z)
		}
		if !tunnelClear(miner.Classify(name)) {
			return fmt.Sprintf("%s at %d %d %d", name, c.X, c.Y, c.Z)
		}
	}
	if !tunnelFloorAt(w, tunnelAbove(p, -1)) {
		return fmt.Sprintf("no floor at %d %d %d", p.X, p.Y-1, p.Z)
	}
	return tunnelFluidHazard(w, p)
}
