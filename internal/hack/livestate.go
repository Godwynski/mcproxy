package hack

import "github.com/sandertv/gophertunnel/minecraft/protocol"

// LiveItem is one non-empty inventory or equipment slot, for the web UI. For worn armour Slot is
// 0 head, 1 chest, 2 legs, 3 feet. The durability fields are absent on items that cannot wear.
type LiveItem struct {
	Slot          int    `json:"slot"`
	Name          string `json:"name"`
	Count         int    `json:"count"`
	Durability    *int   `json:"durability,omitempty"` // uses left; 0 is a real value
	MaxDurability int    `json:"max_durability,omitempty"`
}

func liveItem(w *World, slot int, it protocol.ItemInstance) (LiveItem, bool) {
	name := w.ItemName(it)
	if name == "" {
		return LiveItem{}, false
	}
	out := LiveItem{Slot: slot, Name: name, Count: int(it.Stack.Count)}
	if left, maxDur, ok := itemDurabilityLeft(w, it); ok {
		out.Durability, out.MaxDurability = &left, maxDur
	}
	return out, true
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
	Armor        []LiveItem `json:"armor"` // worn pieces only, head to feet
	Offhand      *LiveItem  `json:"offhand,omitempty"`
	Miner        string     `json:"miner,omitempty"`
	Area         string     `json:"area,omitempty"`
	AreaActive   bool       `json:"area_active,omitempty"`
	Placer       string     `json:"placer,omitempty"`
	PlacerActive bool       `json:"placer_active,omitempty"`
	AutoMine     string     `json:"automine,omitempty"`
	Organizer    string     `json:"organizer,omitempty"`
	Tunnel       string     `json:"tunnel,omitempty"`
	Tunnel3x3    string     `json:"tunnel3x3,omitempty"`
	Moving       string     `json:"moving,omitempty"`
	Cut          string     `json:"cut,omitempty"`
	Elytra       string     `json:"elytra,omitempty"` // flight status while gliding or flying somewhere
	// Jobs lists the running task ids (miner, area, automine, place, tunnel, tunnel3x3, surface,
	// build, organize, move, elytra, macros, vein, chop; the proxy adds cut) for the UI's Running strip.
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
		OnGround: w.Self.OnGround, MoveSpeed: w.Self.MoveSpeed, Dead: w.Self.Dead, Corrections: w.Self.Corrections, Items: []LiveItem{}, Armor: []LiveItem{},
	}
	for i, it := range w.Inventory {
		if item, ok := liveItem(w, i, it); ok {
			s.Items = append(s.Items, item)
		}
	}
	for i := range min(4, len(w.Armour)) {
		if item, ok := liveItem(w, i, w.Armour[i]); ok {
			s.Armor = append(s.Armor, item)
		}
	}
	if item, ok := liveItem(w, 0, w.Offhand); ok {
		s.Offhand = &item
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
	if o, ok := m.byID["organizer"].(*Organizer); ok {
		s.Organizer = o.liveStatus()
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
	s.Jobs = m.runningJobsLocked()
	return s
}

// runningJobsLocked reports which long-running tasks are active right now.
func (m *Manager) runningJobsLocked() []string {
	jobs := m.taskJobsLocked()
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

// taskJobsLocked lists the running tasks with a target: the ones a macro can wait for. A running
// macro is not one, or it would wait for itself.
func (m *Manager) taskJobsLocked() []string {
	var jobs []string
	if dm, ok := m.byID["diamondminer"].(*DiamondMiner); ok {
		if _, area := dm.areaLiveSummary(m.world); area { // DiamondMiner does the digging, but it is one job
			jobs = append(jobs, "area")
		} else if dm.Enabled() && dm.state != minerStateHalted {
			jobs = append(jobs, "miner")
		}
	}
	if am, ok := m.byID["automine"].(*AutoMine); ok && am.active() {
		jobs = append(jobs, "automine")
	}
	if ap, ok := m.byID["autoplacer"].(*AutoPlacer); ok {
		if _, active := ap.liveSummary(m.world); active {
			jobs = append(jobs, "place")
		}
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
	if o, ok := m.byID["organizer"].(*Organizer); ok && o.working() {
		jobs = append(jobs, "organize")
	}
	if pm, ok := m.byID["packetmove"].(*PacketMove); ok && pm.busy() {
		jobs = append(jobs, "move")
	}
	if el, ok := m.byID["elytra"].(*Elytra); ok && el.Enabled() && el.pilot != nil {
		jobs = append(jobs, "elytra")
	}
	return jobs
}
