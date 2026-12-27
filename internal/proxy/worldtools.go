package proxy

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"mcproxy/internal/config"
	"mcproxy/internal/xray"
)

// The built-in world tools (X-ray, Local Daylight, Clear Weather, Coordinates, Actionbar HUD) act
// like modules: a change is saved at once in the world's profile, comes back on the next join, and
// can be made while no game is running.

func isWorldModuleID(id string) bool {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "xray", "daylight", "clear_weather", "coordinates", "hud":
		return true
	}
	return false
}

// setProfileTool turns one world tool on or off in a saved profile.
func setProfileTool(prof *config.WorldProfile, id string, on bool) error {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "xray":
		prof.Xray = on
	case "daylight":
		prof.Daylight = on
	case "clear_weather":
		prof.ClearWeather = on
	case "coordinates":
		prof.Coordinates = &on
	case "hud":
		prof.HUD = on
	default:
		return fmt.Errorf("unknown world module %q", id)
	}
	return nil
}

// clearProfileTools is what .panic does to the saved tools: all off, coordinates back to the world's own setting.
func clearProfileTools(prof *config.WorldProfile) error {
	prof.HideWaypointLabels = true
	prof.Xray, prof.Daylight, prof.ClearWeather, prof.HUD, prof.Coordinates = false, false, false, false, nil
	return nil
}

func profileToolStates(prof config.WorldProfile) map[string]bool {
	m := map[string]bool{"xray": prof.Xray, "daylight": prof.Daylight, "clear_weather": prof.ClearWeather, "hud": prof.HUD}
	if prof.Coordinates != nil {
		m["coordinates"] = *prof.Coordinates
	}
	return m
}

// updateSavedTools changes the selected target's saved world tools while no game is running.
func (p *Proxy) updateSavedTools(change func(*config.WorldProfile) error) error {
	p.mu.RLock()
	profiles, target := p.profiles, p.target.snapshot()
	p.mu.RUnlock()
	if profiles == nil || target.ID == "" {
		return ErrNotInGame
	}
	prof := profiles.Get(target.ID)
	if err := change(&prof); err != nil {
		return err
	}
	return profiles.Save(target.ID, prof)
}

// xrayFilterFor returns cur with one X-ray setting (preset, search or ore_<id>) changed.
func xrayFilterFor(cur *xray.Filter, setting, value string) (*xray.Filter, error) {
	key, val := strings.ToLower(strings.TrimSpace(setting)), strings.TrimSpace(value)
	switch {
	case key == "preset":
		preset := strings.ToLower(val)
		if preset == "storage" {
			preset = xray.PresetCustom // containers are framed in every preset; Custom starts with no ores
		} else if preset == xray.PresetCustom {
			ores := cur.SelectedOres()
			if !slices.Contains(slices.Collect(maps.Values(ores)), true) {
				for id := range ores { // start from everything: Custom with nothing picked is Storage
					ores[id] = true
				}
			}
			return xray.NewFilter(xray.Config{Preset: xray.PresetCustom, SelectedOres: ores})
		}
		return xray.NewFilter(xray.Config{Preset: preset})
	case key == "search":
		if val == "" {
			return xray.NewFilter(xray.Config{Preset: xray.PresetAll})
		}
		return searchFilter(val)
	case strings.HasPrefix(key, "ore_"):
		oreID := strings.TrimPrefix(key, "ore_")
		next := cur.SelectedOres()
		if _, known := next[oreID]; !known {
			return nil, fmt.Errorf("X-ray has no ore %q", oreID)
		}
		on, err := strconv.ParseBool(strings.NewReplacer("on", "true", "off", "false").Replace(strings.ToLower(val)))
		if err != nil {
			return nil, fmt.Errorf("%s: want on/off, got %q", key, value)
		}
		next[oreID] = on
		return xray.NewFilter(xray.Config{Preset: xray.PresetCustom, SelectedOres: next})
	}
	return nil, fmt.Errorf("X-ray has no setting %q", setting)
}

// searchFilter frames one block only. query may use spaces: "ancient debris".
func searchFilter(query string) (*xray.Filter, error) {
	f, err := xray.NewFilter(xray.Config{Preset: xray.PresetCustom, SearchBlock: strings.Join(strings.Fields(query), "_")})
	if err == nil && !f.SearchKnown() {
		return nil, fmt.Errorf("no block is called %q; use its id, like ancient_debris", query)
	}
	return f, err
}

// setProfileToolSetting changes one world tool setting in a saved profile.
func setProfileToolSetting(prof *config.WorldProfile, id, setting, value string) error {
	if !strings.EqualFold(strings.TrimSpace(id), "xray") {
		return fmt.Errorf("%s has no setting %q", id, setting)
	}
	if strings.EqualFold(strings.TrimSpace(setting), "search") {
		return fmt.Errorf("searching for a block needs a running game")
	}
	cur, err := xray.NewFilter(xray.Config{Preset: prof.XrayPreset, SelectedOres: prof.XrayOres})
	if err != nil {
		return err
	}
	f, err := xrayFilterFor(cur, setting, value)
	if err != nil {
		return err
	}
	cfg := f.Config()
	prof.XrayPreset, prof.XrayOres = cfg.Preset, cfg.SelectedOres
	return nil
}

// savedToolStates is the selected target's saved world tools, for a preset saved while offline.
func (p *Proxy) savedToolStates() map[string]bool {
	p.mu.RLock()
	profiles, target := p.profiles, p.target.snapshot()
	p.mu.RUnlock()
	if profiles == nil || target.ID == "" {
		return nil
	}
	return profileToolStates(profiles.Get(target.ID))
}

func (s *session) setWorldModuleEnabled(id string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.saveToolsLocked()
	if !s.privateAllowed {
		return fmt.Errorf("private modules disabled: %s", s.privateReason)
	}
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "xray":
		if s.xray == on {
			return nil
		}
		if !s.hashed {
			return errXrayUnsupported
		}
		return s.toggleXrayLocked()
	case "daylight":
		return s.setDaylightLocked(on)
	case "clear_weather":
		return s.setClearWeatherLocked(on)
	case "coordinates":
		return s.setCoordinatesLocked(&on)
	case "hud":
		return s.setHUDLocked(on)
	default:
		return fmt.Errorf("unknown world module %q", id)
	}
}

func (s *session) setWorldModuleSetting(id, setting, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.saveToolsLocked()
	if !s.privateAllowed {
		return fmt.Errorf("private modules disabled: %s", s.privateReason)
	}
	if !strings.EqualFold(strings.TrimSpace(id), "xray") {
		return fmt.Errorf("%s has no setting %q", id, setting)
	}
	if !s.hashed {
		return errXrayUnsupported
	}
	f, err := xrayFilterFor(s.currentFilter(), setting, value)
	if err != nil {
		return err
	}
	s.xrayFilter = f
	if s.xray {
		return s.syncOutlinesLocked(true)
	}
	return nil
}

func (s *session) setDaylightLocked(on bool) error {
	if s.visuals == nil {
		return fmt.Errorf("Local Daylight unavailable")
	}
	for _, pk := range s.visuals.SetDaylight(on) {
		if err := s.client.WritePacket(pk); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) setClearWeatherLocked(on bool) error {
	if s.visuals == nil {
		return fmt.Errorf("Clear Weather unavailable")
	}
	for _, pk := range s.visuals.SetClearWeather(on) {
		if err := s.client.WritePacket(pk); err != nil {
			return err
		}
	}
	return nil
}

// toolProfileLocked is the profile that describes the world tools as they are now.
func (s *session) toolProfileLocked() config.WorldProfile {
	cfg := s.currentFilter().Config()
	prof := config.WorldProfile{
		Xray:        s.xray,
		XrayPreset:  cfg.Preset,
		XrayOres:    cfg.SelectedOres,
		XrayStyle:   s.currentXrayStyleLocked(),
		Coordinates: s.mods.coordinates,
		HUD:         s.hudEnabled,
		Favorites:   s.favorites,

		HideWaypointLabels: !s.beaconsEnabled,
	}
	if s.visuals != nil {
		prof.Daylight = s.visuals.Daylight()
		prof.ClearWeather = s.visuals.ClearWeather()
	}
	return prof
}

// saveToolsLocked saves the world tools if they changed since the last save. Call it after anything
// that can change one; it is cheap when nothing did.
func (s *session) saveToolsLocked() {
	if s.profiles == nil || s.target.ID == "" || !s.privateAllowed {
		return
	}
	prof := s.toolProfileLocked()
	if s.currentFilter().SearchBlock() != "" {
		// A one-block search is a look around, not a preference: keep the ores that were saved.
		prof.XrayPreset, prof.XrayOres = s.savedTools.XrayPreset, s.savedTools.XrayOres
	}
	if reflect.DeepEqual(prof, s.savedTools) {
		return
	}
	if err := s.profiles.Save(s.target.ID, prof); err != nil {
		if s.log != nil {
			s.log.Warn("world tools not saved", "target", s.target.ID, "err", err)
		}
		return
	}
	s.savedTools = prof
}

// restoreTools turns the saved world tools back on when a game starts.
func (s *session) restoreTools() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.profiles == nil || s.target.ID == "" || !s.privateAllowed {
		return
	}
	prof := s.profiles.Get(s.target.ID)
	if prof.Xray && s.hashed {
		s.xray = true // frames are drawn as the chunks arrive
	}
	s.hudEnabled = prof.HUD
	s.beaconsEnabled = !prof.HideWaypointLabels
	var errs []error
	if prof.Coordinates != nil {
		errs = append(errs, s.setCoordinatesLocked(prof.Coordinates))
	}
	if prof.Daylight {
		errs = append(errs, s.setDaylightLocked(true))
	}
	if prof.ClearWeather {
		errs = append(errs, s.setClearWeatherLocked(true))
	}
	for _, err := range errs {
		if err != nil && s.log != nil {
			s.log.Warn("world tool not restored", "target", s.target.ID, "err", err)
		}
	}
	s.savedTools = s.toolProfileLocked()
	if s.currentFilter().SearchBlock() != "" { // carried over from before a reconnect: never the saved choice
		s.savedTools.XrayPreset, s.savedTools.XrayOres = prof.XrayPreset, prof.XrayOres
	}
}

func (s *session) worldPresetState() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return profileToolStates(s.toolProfileLocked())
}

func (s *session) applyWorldPresetStateLocked(world map[string]bool) {
	if len(world) == 0 || !s.privateAllowed {
		return
	}
	defer s.saveToolsLocked()
	if on, ok := world["xray"]; ok && s.hashed && s.xray != on {
		_ = s.toggleXrayLocked()
	}
	if s.visuals != nil {
		if on, ok := world["daylight"]; ok && s.visuals.Daylight() != on {
			_ = s.setDaylightLocked(on)
		}
		if on, ok := world["clear_weather"]; ok && s.visuals.ClearWeather() != on {
			_ = s.setClearWeatherLocked(on)
		}
	}
	if on, ok := world["coordinates"]; ok {
		_ = s.setCoordinatesLocked(&on)
	} else if s.mods.coordinates != nil {
		_ = s.setCoordinatesLocked(nil) // the preset was saved with the world's own setting
	}
	if on, ok := world["hud"]; ok && s.hudEnabled != on {
		_ = s.setHUDLocked(on)
	}
}

func (s *session) applyWorldPresetState(world map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.applyWorldPresetStateLocked(world)
}
