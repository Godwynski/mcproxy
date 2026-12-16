package hack

// LiveItem is one non-empty inventory slot, for the web UI.
type LiveItem struct {
	Slot  int    `json:"slot"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// LiveState is a read-only copy of the local player's state for the web UI.
type LiveState struct {
	Name      string     `json:"name"`
	X         float32    `json:"x"` // feet position
	Y         float32    `json:"y"`
	Z         float32    `json:"z"`
	Yaw       float32    `json:"yaw"`
	Pitch     float32    `json:"pitch"`
	Health    float32    `json:"health"`
	Hunger    float32    `json:"hunger"`
	GameMode  int32      `json:"game_mode"`
	Dimension int32      `json:"dimension"`
	HeldSlot  int        `json:"held_slot"`
	OnGround  bool       `json:"on_ground"`
	MoveSpeed float32    `json:"move_speed"` // server movement attribute; 0.1 = normal walking
	Dead      bool       `json:"dead"`
	Items     []LiveItem `json:"items"`
	Miner        string     `json:"miner,omitempty"`
	Area         string     `json:"area,omitempty"`
	AreaActive   bool       `json:"area_active,omitempty"`
	Placer       string     `json:"placer,omitempty"`
	PlacerActive bool       `json:"placer_active,omitempty"`
	Tunnel       string     `json:"tunnel,omitempty"`
	Moving       string     `json:"moving,omitempty"`
	Cut          string     `json:"cut,omitempty"`
	// Jobs lists the running task ids (miner, area, place, tunnel, surface,
	// build, move, macros, vein, chop; the proxy adds cut) for the UI's Running strip.
	Jobs []string `json:"jobs,omitempty"`
}

// LiveState copies the player state under the manager lock.
func (m *Manager) LiveState() LiveState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.liveStateLocked()
}

func (m *Manager) liveStateLocked() LiveState {
	w := m.world
	s := LiveState{
		Name: w.Self.Name, X: w.Self.Pos.X(), Y: w.Self.Pos.Y() - EyeHeight, Z: w.Self.Pos.Z(),
		Yaw: w.Self.Yaw, Pitch: w.Self.Pitch, Health: w.Self.Health, Hunger: w.Self.Hunger,
		GameMode: w.Self.GameMode, Dimension: w.Self.Dimension, HeldSlot: w.Self.HeldSlot,
		OnGround: w.Self.OnGround, MoveSpeed: w.Self.MoveSpeed, Dead: w.Self.Dead, Items: []LiveItem{},
	}
	for i, it := range w.Inventory {
		if n := w.ItemName(it); n != "" {
			s.Items = append(s.Items, LiveItem{Slot: i, Name: n, Count: int(it.Stack.Count)})
		}
	}
	if mod, ok := m.byID["diamondminer"]; ok {
		if dm, ok := mod.(*DiamondMiner); ok {
			s.Area, s.AreaActive = dm.areaLiveSummary(w)
			if dm.Enabled() {
				s.Miner = dm.statusLine(w)
				if dm.pup != nil && dm.pup.engaged {
					s.Moving = "miner " + dm.pup.liveStatus()
				}
			}
		}
	}
	if mod, ok := m.byID["autoplacer"]; ok {
		if ap, ok := mod.(*AutoPlacer); ok {
			s.Placer, s.PlacerActive = ap.liveSummary(w)
		}
	}
	if mod, ok := m.byID["autotunnel"]; ok {
		if at, ok := mod.(*AutoTunnel); ok && at.Enabled() {
			s.Tunnel = at.statusLine(w)
			if s.Moving == "" && at.pup != nil && at.pup.engaged {
				s.Moving = "autotunnel " + at.pup.liveStatus()
			}
		}
	}
	if mod, ok := m.byID["packetmove"]; ok && s.Moving == "" {
		if pm, ok := mod.(*PacketMove); ok {
			s.Moving = pm.liveStatus()
		}
	}
	s.Jobs = m.runningJobsLocked(s)
	return s
}

// runningJobsLocked reports which long-running tasks are active right now.
func (m *Manager) runningJobsLocked(s LiveState) []string {
	var jobs []string
	if dm, ok := m.byID["diamondminer"].(*DiamondMiner); ok && dm.Enabled() && dm.state != minerStateHalted {
		jobs = append(jobs, "miner")
	}
	if s.AreaActive {
		jobs = append(jobs, "area")
	}
	if s.PlacerActive {
		jobs = append(jobs, "place")
	}
	if at, ok := m.byID["autotunnel"].(*AutoTunnel); ok && at.active() {
		jobs = append(jobs, "tunnel")
	}
	if sf, ok := m.byID["surface"].(*Surface); ok && sf.Enabled() && sf.active {
		jobs = append(jobs, "surface")
	}
	if b, ok := m.byID["autobuilder"].(*AutoBuilder); ok && b.job != nil && b.job.State == "running" {
		jobs = append(jobs, "build")
	}
	if pm, ok := m.byID["packetmove"].(*PacketMove); ok && pm.busy() {
		jobs = append(jobs, "move")
	}
	if mm, ok := m.byID["macro"].(*MacroMod); ok && mm.engine != nil && mm.engine.RunningCount() > 0 {
		jobs = append(jobs, "macros")
	}
	if vm, ok := m.byID["veinminer"].(*VeinMiner); ok && vm.job != mineJobNone {
		jobs = append(jobs, "vein")
	}
	if tc, ok := m.byID["treechop"].(*TreeChop); ok && tc.active {
		jobs = append(jobs, "chop")
	}
	return jobs
}
