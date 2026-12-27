package proxy

import (
	"fmt"
	"slices"

	"mcproxy/internal/config"
	"mcproxy/internal/xray"
)

// SavedProfile is a world with saved world tools; Name is "" when the proxy does not know it.
type SavedProfile struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// WorldProfiles returns the selected target's ID and every world with a saved profile, by ID.
func (p *Proxy) WorldProfiles() (current string, items []SavedProfile) {
	current, name := p.CurrentWorld()
	p.mu.RLock()
	profiles := p.profiles
	p.mu.RUnlock()
	items = []SavedProfile{}
	if profiles == nil {
		return current, items
	}
	ids := profiles.ListIDs()
	slices.Sort(ids)
	for _, id := range ids {
		item := SavedProfile{ID: id}
		if id == current {
			item.Name = name
		}
		items = append(items, item)
	}
	return current, items
}

// CopyWorldProfile puts from's saved world tools on the selected target. applied reports that a
// running game took them over at once.
func (p *Proxy) CopyWorldProfile(from string) (applied bool, err error) {
	p.mu.RLock()
	profiles, target := p.profiles, p.target.snapshot()
	var live *session
	for s := range p.sessions {
		if s.target.ID == target.ID {
			live = s
			break
		}
	}
	p.mu.RUnlock()
	if profiles == nil || target.ID == "" {
		return false, ErrNotInGame
	}
	if from == target.ID {
		return false, fmt.Errorf("%w: that is this world", config.ErrInvalidTargetID)
	}
	if live == nil {
		return false, profiles.Copy(from, target.ID)
	}
	return live.copyProfile(from)
}

func (s *session) copyProfile(from string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Saved first, so an unknown source changes nothing.
	if err := s.profiles.Copy(from, s.target.ID); err != nil {
		return false, err
	}
	if !s.privateAllowed {
		return false, nil
	}
	prof := s.profiles.Get(s.target.ID)
	if f, err := xray.NewFilter(xray.Config{Preset: prof.XrayPreset, SelectedOres: prof.XrayOres}); err == nil {
		s.xrayFilter = f
	}
	s.xrayStyle = prof.XrayStyleOrDefault()
	s.favorites = append([]string(nil), prof.Favorites...)
	s.beaconsEnabled = !prof.HideWaypointLabels
	if prof.HideWaypointLabels {
		_ = s.clearBeaconsLocked() // a failed write also ends the session's own loops
	}
	s.applyWorldPresetStateLocked(profileToolStates(prof))
	// Applying saves what the game could take (no X-ray without block hashes); keep the full copy.
	if err := s.profiles.Copy(from, s.target.ID); err != nil {
		return false, err
	}
	s.savedTools = s.toolProfileLocked()
	if s.xray {
		return true, s.syncOutlinesLocked(true)
	}
	return true, nil
}
