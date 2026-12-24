package hack

// LiveItem is one non-empty inventory slot, for the web UI.
type LiveItem struct {
	Slot  int    `json:"slot"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// LiveState is a read-only copy of the local player's state for the web UI.
type LiveState struct {
	Name      string  `json:"name"`
	X         float32 `json:"x"` // feet position
	Y         float32 `json:"y"`
	Z         float32 `json:"z"`
	Yaw       float32 `json:"yaw"`
	Pitch     float32 `json:"pitch"`
	Health    float32 `json:"health"`
	Hunger    float32 `json:"hunger"`
	GameMode  int32   `json:"game_mode"`
	Dimension int32   `json:"dimension"`
	HeldSlot  int     `json:"held_slot"`
	OnGround  bool    `json:"on_ground"`
	MoveSpeed float32 `json:"move_speed"` // server movement attribute; 0.1 = normal walking
	Dead      bool    `json:"dead"`
	// Corrections is the server's movement corrections since joining; rising fast = stutter.
	Corrections  int        `json:"corrections"`
	Items        []LiveItem `json:"items"`
	Miner        string     `json:"miner,omitempty"`
	Area         string     `json:"area,omitempty"`
	AreaActive   bool       `json:"area_active,omitempty"`
	Placer       string     `json:"placer,omitempty"`
	PlacerActive bool       `json:"placer_active,omitempty"`
	AutoMine     string     `json:"automine,omitempty"`
	Tunnel       string     `json:"tunnel,omitempty"`
	Tunnel3x3    string     `json:"tunnel3x3,omitempty"`
	Moving       string     `json:"moving,omitempty"`
	Cut          string     `json:"cut,omitempty"`
	Elytra       string     `json:"elytra,omitempty"` // flight status while gliding or flying somewhere
	// Jobs lists the running task ids (miner, area, automine, place, tunnel, tunnel3x3, surface,
	// build, move, elytra, macros, vein, chop; the proxy adds cut) for the UI's Running strip.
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
		OnGround: w.Self.OnGround, MoveSpeed: w.Self.MoveSpeed, Dead: w.Self.Dead, Corrections: w.Self.Corrections, Items: []LiveItem{},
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
					s.Moving = "Diamond Miner: " + dm.pup.liveStatus()
				}
			}
		}
	}
	if mod, ok := m.byID["autoplacer"]; ok {
		if ap, ok := mod.(*AutoPlacer); ok {
			s.Placer, s.PlacerActive = ap.liveSummary(w)
		}
	}
	if am, ok := m.byID["automine"].(*AutoMine); ok {
		s.AutoMine = am.liveSummary(w)
	}
	if mod, ok := m.byID["autotunnel"]; ok {
		if at, ok := mod.(*AutoTunnel); ok && at.Enabled() {
			if at.boreMode {
				s.Tunnel3x3 = at.statusLine(w)
			} else {
				s.Tunnel = at.statusLine(w)
			}
			if s.Moving == "" && at.pup != nil && at.pup.engaged {
				s.Moving = "Tunnel: " + at.pup.liveStatus()
			}
		}
	}
	if mod, ok := m.byID["packetmove"]; ok && s.Moving == "" {
		if pm, ok := mod.(*PacketMove); ok {
			s.Moving = pm.liveStatus()
		}
	}
	if el, ok := m.byID["elytra"].(*Elytra); ok {
		s.Elytra, _ = el.liveFlight(w)
	}
	s.Jobs = m.runningJobsLocked(s)
	return s
}

// runningJobsLocked reports which long-running tasks are active right now.
func (m *Manager) runningJobsLocked(s LiveState) []string {
	var jobs []string
	if s.AreaActive { // DiamondMiner does the digging, but it is one job
		jobs = append(jobs, "area")
	} else if dm, ok := m.byID["diamondminer"].(*DiamondMiner); ok && dm.Enabled() && dm.state != minerStateHalted {
		jobs = append(jobs, "miner")
	}
	if am, ok := m.byID["automine"].(*AutoMine); ok && am.active() {
		jobs = append(jobs, "automine")
	}
	if s.PlacerActive {
		jobs = append(jobs, "place")
	}
	if at, ok := m.byID["autotunnel"].(*AutoTunnel); ok && at.active() {
		if at.boreMode {
			jobs = append(jobs, "tunnel3x3")
		} else {
			jobs = append(jobs, "tunnel")
		}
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
	if el, ok := m.byID["elytra"].(*Elytra); ok && el.Enabled() && el.pilot != nil {
		jobs = append(jobs, "elytra")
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
