package proxy

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"strings"
	"sync"

	"mcproxy/internal/hack"
	"mcproxy/internal/nav"
	"mcproxy/internal/worldmap"
)

// SetDataDir sets the base data directory for map tile persistence and world tools.
func (p *Proxy) SetDataDir(dir string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dataDir = dir
}

// resolvedDataDir returns the shared app data dir (dataDir, falling back to filepath.Dir(hacksPath)).
func (p *Proxy) resolvedDataDir() string {
	p.mu.RLock()
	dir := p.dataDir
	hacksPath := p.hacksPath
	p.mu.RUnlock()
	if dir != "" {
		return dir
	}
	if hacksPath != "" {
		return filepath.Dir(hacksPath)
	}
	return ""
}

func (p *Proxy) activeSession() *session {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for s := range p.sessions {
		return s
	}
	return nil
}

// WorldTargetID returns the active target ID (from live session or configured target).
func (p *Proxy) WorldTargetID() string {
	if s := p.activeSession(); s != nil && s.target.ID != "" {
		return s.target.ID
	}
	return p.target.snapshot().ID
}

// WorldSeed is the seed of the world you are in as the server sent it, or 0 when it is not known.
func (p *Proxy) WorldSeed() int64 {
	if s := p.activeSession(); s != nil {
		return s.seed
	}
	return 0
}

// WorldBeaconsEnabled reports whether in-game waypoint beacons are active in the current session.
func (p *Proxy) WorldBeaconsEnabled() bool {
	s := p.activeSession()
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.beaconsEnabled
}

// trackedDeath is the WorldTracking value for the last death, which has no waypoint ID.
const trackedDeath = "death"

// WorldTracking reports what the HUD points at: a waypoint ID, "death", or "" for nothing.
func (p *Proxy) WorldTracking() string {
	s := p.activeSession()
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.selectedWP == nil:
		return ""
	case s.selectedWP.ID == "":
		return trackedDeath
	}
	return s.selectedWP.ID
}

// waypointsChanged redraws the in-game labels after the launcher edited targetID's waypoints, so
// they don't wait for the player to move. update may adjust the tracked waypoint first.
func (p *Proxy) waypointsChanged(targetID string, update func(*session)) {
	s := p.activeSession()
	if s == nil || s.target.ID != targetID {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if update != nil {
		update(s)
	}
	_ = s.syncBeaconsLocked() // the edit is saved; a failed redraw is retried on the next move
}

// WorldWaypoints returns all saved waypoints for the active target.
func (p *Proxy) WorldWaypoints() ([]nav.Waypoint, error) {
	p.mu.RLock()
	store := p.waypoints
	p.mu.RUnlock()
	targetID := p.WorldTargetID()
	if store == nil || targetID == "" {
		return nil, errors.New("waypoint store unavailable")
	}
	return store.List(targetID), nil
}

// WorldAddWaypoint adds a waypoint for the active target, defaulting to player position if coords are nil.
func (p *Proxy) WorldAddWaypoint(name string, x, y, z *float32, dim *int32) (nav.Waypoint, error) {
	p.mu.RLock()
	store := p.waypoints
	p.mu.RUnlock()
	targetID := p.WorldTargetID()
	if store == nil || targetID == "" {
		return nav.Waypoint{}, errors.New("waypoint store unavailable")
	}
	var wx, wy, wz float32
	var wdim int32
	if x != nil && y != nil && z != nil {
		wx, wy, wz = *x, *y, *z
		if dim != nil {
			wdim = *dim
		}
	} else {
		s := p.activeSession()
		if s == nil || s.nav == nil || !s.nav.Snapshot().HasPosition {
			return nav.Waypoint{}, errors.New("player position unavailable; specify x, y, z")
		}
		snap := s.nav.Snapshot()
		wx, wy, wz, wdim = snap.X, snap.Y, snap.Z, snap.Dimension
		if dim != nil {
			wdim = *dim
		}
	}
	wp, err := store.Add(targetID, name, wx, wy, wz, wdim)
	if err == nil {
		p.waypointsChanged(targetID, nil)
	}
	return wp, err
}

// WorldRemoveWaypoint removes a waypoint by ID or name from the active target.
func (p *Proxy) WorldRemoveWaypoint(idOrName string) (bool, error) {
	p.mu.RLock()
	store := p.waypoints
	p.mu.RUnlock()
	targetID := p.WorldTargetID()
	if store == nil || targetID == "" {
		return false, errors.New("waypoint store unavailable")
	}
	wp, _ := store.Find(targetID, idOrName)
	removed, err := store.Remove(targetID, idOrName)
	if err == nil && removed {
		p.waypointsChanged(targetID, func(s *session) {
			if s.selectedWP != nil && s.selectedWP.ID == wp.ID {
				s.selectedWP = nil // the HUD must not keep pointing at a deleted place
			}
		})
	}
	return removed, err
}

// WorldRenameWaypoint updates the saved label for the world shown in the launcher.
func (p *Proxy) WorldRenameWaypoint(targetID, id, name string) (nav.Waypoint, error) {
	if targetID == "" || p.WorldTargetID() != targetID {
		return nav.Waypoint{}, errors.New("Map target changed. Refresh the map and try again.")
	}
	p.mu.RLock()
	store := p.waypoints
	p.mu.RUnlock()
	if store == nil {
		return nav.Waypoint{}, errors.New("waypoint store unavailable")
	}
	wp, err := store.Rename(targetID, id, name)
	if err != nil {
		return nav.Waypoint{}, err
	}
	p.waypointsChanged(targetID, func(s *session) {
		if s.selectedWP != nil && s.selectedWP.ID == wp.ID {
			s.selectedWP = &wp
		}
	})
	return wp, nil
}

// WorldUpdateWaypoint edits a saved waypoint in place; a tracked one is followed to its new spot.
func (p *Proxy) WorldUpdateWaypoint(targetID, id string, patch nav.WaypointPatch) (nav.Waypoint, error) {
	if targetID == "" || p.WorldTargetID() != targetID {
		return nav.Waypoint{}, errors.New("Map target changed. Refresh the map and try again.")
	}
	p.mu.RLock()
	store := p.waypoints
	p.mu.RUnlock()
	if store == nil {
		return nav.Waypoint{}, errors.New("waypoint store unavailable")
	}
	wp, err := store.Update(targetID, id, patch)
	if err != nil {
		return nav.Waypoint{}, err
	}
	p.waypointsChanged(targetID, func(s *session) {
		if s.selectedWP != nil && s.selectedWP.ID == wp.ID {
			s.selectedWP = &wp
		}
	})
	return wp, nil
}

// WorldDeaths returns the remembered deaths in targetID, newest first.
func (p *Proxy) WorldDeaths(targetID string) []nav.DeathLocation {
	p.mu.RLock()
	store := p.waypoints
	p.mu.RUnlock()
	if store == nil {
		return nil
	}
	return store.Deaths(targetID)
}

// chestForgets keeps two offline edits of the saved chest index from losing each other.
var chestForgets sync.Mutex

// WorldForgetChest drops one container from the chest index and reports whether it was there.
func (p *Proxy) WorldForgetChest(dim, x, y, z int32) (bool, error) {
	if m, err := p.activeHacks(); err == nil {
		if mod, ok := m.Module("chestindex"); ok {
			if ci, ok := mod.(*hack.ChestIndex); ok {
				return ci.Forget(dim, x, y, z)
			}
		}
	}
	chestForgets.Lock()
	defer chestForgets.Unlock()
	ci, err := p.savedChestIndex()
	if err != nil {
		return false, err
	}
	return ci.Forget(dim, x, y, z)
}

// savedChestIndex loads the selected target's chest index for use while no game is running.
func (p *Proxy) savedChestIndex() (*hack.ChestIndex, error) {
	dir := p.resolvedDataDir()
	if dir == "" {
		return nil, ErrNotInGame
	}
	ci := hack.NewChestIndex()
	if tid := p.WorldTargetID(); tid != "" {
		ci.SetTarget(tid)
	}
	_ = hack.NewManager(nil, &hack.World{}, filepath.Join(dir, "hacks.json"), []hack.Module{ci})
	return ci, nil
}

// WorldSelectWaypoint points the existing HUD guidance at a saved waypoint or the last death.
func (p *Proxy) WorldSelectWaypoint(targetID, id string, death bool) error {
	s := p.activeSession()
	if s == nil || s.target.ID != targetID {
		return ErrNotInGame
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.privateAllowed {
		return fmt.Errorf("Private modules disabled: %s", s.privateReason)
	}
	var wp nav.Waypoint
	if death {
		var d nav.DeathLocation
		if s.nav != nil {
			d = s.nav.LastDeath()
		}
		if !d.Valid && s.waypoints != nil {
			d = s.waypoints.LastDeath(targetID)
		}
		if !d.Valid {
			return nav.ErrWaypointNotFound
		}
		wp = nav.Waypoint{Name: "Last death", X: d.X, Y: d.Y, Z: d.Z, Dimension: d.Dimension}
	} else {
		if s.waypoints == nil {
			return errors.New("waypoint store unavailable")
		}
		var found bool
		wp, found = s.waypoints.Find(targetID, id)
		if !found {
			return nav.ErrWaypointNotFound
		}
	}
	previous := s.selectedWP
	s.selectedWP = &wp
	if err := s.syncBeaconsLocked(); err != nil {
		s.selectedWP = previous
		return err
	}
	return nil
}

// WorldSearchChests queries the active session's ChestIndex (or persisted file for the active target).
func (p *Proxy) WorldSearchChests(query string) ([]hack.ChestMatch, error) {
	if m, err := p.activeHacks(); err == nil {
		if mod, ok := m.Module("chestindex"); ok {
			if ci, ok := mod.(*hack.ChestIndex); ok {
				return ci.Search(query, nil), nil
			}
		}
	}
	ci, err := p.savedChestIndex()
	if err != nil {
		return nil, err
	}
	return ci.Search(query, nil), nil
}

// WorldMapMeta returns the active target ID, live player pose, and saved waypoints.
func (p *Proxy) WorldMapMeta() (string, nav.Snapshot, []nav.Waypoint) {
	targetID := p.WorldTargetID()
	var snap nav.Snapshot
	if s := p.activeSession(); s != nil && s.nav != nil {
		snap = s.nav.Snapshot()
	}
	p.mu.RLock()
	store := p.waypoints
	p.mu.RUnlock()
	var wps []nav.Waypoint
	if store != nil && targetID != "" {
		wps = store.List(targetID)
		if !snap.LastDeath.Valid {
			snap.LastDeath = store.LastDeath(targetID)
		}
	}
	return targetID, snap, wps
}

// WorldMapPNG renders the explored map around (x, z) or the live player position.
func (p *Proxy) WorldMapPNG(dim *int32, x, z *int32, width, height int, scale float64) ([]byte, error) {
	var cx, cz, cdim int32
	var wm *worldmap.WorldMap
	if s := p.activeSession(); s != nil {
		wm = s.worldMap
		if s.nav != nil {
			snap := s.nav.Snapshot()
			if snap.HasPosition {
				cx = int32(math.Floor(float64(snap.X)))
				cz = int32(math.Floor(float64(snap.Z)))
				cdim = snap.Dimension
			}
		}
	}
	if x != nil {
		cx = *x
	}
	if z != nil {
		cz = *z
	}
	if dim != nil {
		cdim = *dim
	}
	if wm != nil {
		return wm.RenderPNG(cdim, cx, cz, width, height, scale)
	}
	dataDir := p.resolvedDataDir()
	if dataDir == "" {
		return (*worldmap.WorldMap)(nil).RenderPNG(cdim, cx, cz, width, height, scale)
	}
	tmp := worldmap.New(worldmap.Config{DataDir: dataDir, TargetID: p.WorldTargetID()})
	defer tmp.Close()
	return tmp.RenderPNG(cdim, cx, cz, width, height, scale)
}

// handleWaypointExtraLocked handles `.wp near`, `.wp export [file]`, and `.wp import <file>`.
func (s *session) handleWaypointExtraLocked(args []string) (bool, error) {
	switch strings.ToLower(args[0]) {
	case "near":
		if s.nav == nil || !s.nav.Snapshot().HasPosition {
			return true, s.say("Position unavailable yet.")
		}
		snap := s.nav.Snapshot()
		near := s.waypoints.Nearest(s.target.ID, snap.X, snap.Y, snap.Z, snap.Yaw, snap.Dimension, 5)
		if len(near) == 0 {
			return true, s.say("No waypoints saved in this dimension.")
		}
		parts := make([]string, 0, len(near))
		for _, n := range near {
			parts = append(parts, fmt.Sprintf("%s (%.0fm %s, %s)", n.Waypoint.Name, n.Guidance.Distance, n.Guidance.Cardinal, n.Guidance.Relative))
		}
		return true, s.say("Nearest waypoints: " + strings.Join(parts, "; "))
	case "export":
		dir := s.waypoints.Dir()
		name := "waypoints-export.json"
		if len(args) >= 2 {
			name = strings.Join(args[1:], " ")
		}
		full, err := nav.ResolveDataFile(dir, name)
		if err != nil {
			return true, s.say("Could not export waypoints: " + err.Error())
		}
		n, err := s.waypoints.Export(s.target.ID, full)
		if err != nil {
			return true, s.say("Could not export waypoints: " + err.Error())
		}
		return true, s.say(fmt.Sprintf("Saved %s to %s.", hack.Count(n, "waypoint"), full))
	case "import":
		if len(args) < 2 {
			return true, s.say("Which file should be imported?")
		}
		dir := s.waypoints.Dir()
		name := strings.Join(args[1:], " ")
		full, err := nav.ResolveDataFile(dir, name)
		if err != nil {
			return true, s.say("Could not import waypoints: " + err.Error())
		}
		added, skipped, err := s.waypoints.Import(s.target.ID, full)
		if errors.Is(err, fs.ErrNotExist) {
			return true, s.say("Could not import waypoints: there is no " + filepath.Base(full) + " in " + filepath.Dir(full) + ".")
		}
		if err != nil {
			return true, s.say("Could not import waypoints: " + err.Error())
		}
		if err := s.syncBeaconsLocked(); err != nil {
			return true, err
		}
		text := fmt.Sprintf("Loaded %s from %s", hack.Count(added, "waypoint"), filepath.Base(full))
		if skipped > 0 {
			text += fmt.Sprintf(" (skipped %d that you have already or that have no valid place)", skipped)
		}
		return true, s.say(text + ".")
	default:
		return false, nil
	}
}
