package proxy

import (
	"errors"
	"maps"
	"strings"

	"mcproxy/internal/config"
	"mcproxy/internal/hack"
)

type proxyConfigState struct {
	path         string // config.json; "" keeps launcher edits in memory only
	aliases      map[string]string
	autoPresets  map[string]string
	targets      []config.TargetConfig
	activeTarget string
}

// SetConfigPath sets the config file that UpdateConfigSettings writes to.
func (p *Proxy) SetConfigPath(path string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfgState.path = path
}

// UpdateConfigSettings saves aliases and auto-presets edited in the launcher to the config file and
// starts using them. nil leaves one as it is; nothing changes when either is invalid.
func (p *Proxy) UpdateConfigSettings(aliases, autoPresets map[string]string) error {
	p.mu.RLock()
	path := p.cfgState.path
	p.mu.RUnlock()
	if err := config.SaveSettings(path, aliases, autoPresets); err != nil {
		return err
	}
	if aliases != nil {
		p.SetAliases(aliases)
	}
	if autoPresets != nil {
		p.SetAutoPresets(autoPresets)
	}
	return nil
}

// SetAliases replaces the proxy's command alias map (safe for hot-reload).
func (p *Proxy) SetAliases(aliases map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfgState.aliases = maps.Clone(aliases)
}

// Aliases returns a copy of the proxy's active command alias map.
func (p *Proxy) Aliases() map[string]string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return maps.Clone(p.cfgState.aliases)
}

// SetAutoPresets replaces the per-target auto-preset map (safe for hot-reload).
func (p *Proxy) SetAutoPresets(autoPresets map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfgState.autoPresets = maps.Clone(autoPresets)
}

// AutoPresets returns a copy of the proxy's per-target auto-preset map.
func (p *Proxy) AutoPresets() map[string]string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return maps.Clone(p.cfgState.autoPresets)
}

// SetConfiguredTargets records the configured targets list and active target name for the launcher API.
func (p *Proxy) SetConfiguredTargets(targets []config.TargetConfig, active string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfgState.targets = append([]config.TargetConfig(nil), targets...)
	p.cfgState.activeTarget = active
}

// ConfiguredTargets returns the configured targets list and the active target name.
func (p *Proxy) ConfiguredTargets() ([]config.TargetConfig, string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := append([]config.TargetConfig(nil), p.cfgState.targets...)
	return out, p.cfgState.activeTarget
}

// CurrentWorld is the Realm or server the proxy sends players to now; "" when none is picked.
func (p *Proxy) CurrentWorld() (id, name string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	t := p.target.snapshot()
	return t.ID, t.Name
}

func (p *Proxy) expandAlias(line string) string {
	p.mu.RLock()
	aliases := p.cfgState.aliases
	p.mu.RUnlock()
	return config.ExpandAlias(line, aliases)
}

func (p *Proxy) autoPresetFor(t Target) string {
	p.mu.RLock()
	ap := p.cfgState.autoPresets
	p.mu.RUnlock()
	if len(ap) == 0 {
		return ""
	}
	if t.ID != "" {
		if name, ok := ap[t.ID]; ok {
			return name
		}
	}
	if !t.IsRealm && t.Name != "" {
		if name, ok := ap[t.Name]; ok {
			return name
		}
		if name, ok := ap[strings.ToLower(strings.TrimSpace(t.Name))]; ok {
			return name
		}
	}
	return ""
}

func (p *Proxy) applyAutoPreset(s *session) {
	if s.hacks == nil {
		return
	}
	name := p.autoPresetFor(s.target)
	if name == "" {
		return
	}
	warnings, err := s.hacks.LoadPreset(name)
	if err != nil {
		if s.log != nil {
			s.log.Warn("auto-preset load failed", "target", s.target.ID, "preset", name, "err", err)
		}
		return
	}
	if s.log != nil {
		s.log.Info("auto-preset loaded", "target", s.target.ID, "preset", name, "warnings", len(warnings))
	}
}

// ListPresets lists saved hack presets from the active session or presets.json on disk.
func (p *Proxy) ListPresets() ([]string, error) {
	if m, err := p.activeHacks(); err == nil {
		return m.ListPresets()
	}
	p.mu.RLock()
	hacksPath := p.hacksPath
	p.mu.RUnlock()
	return hack.ListPresetsFile(hacksPath)
}

// PresetSummaries returns saved hack preset details from the active session or presets.json on disk.
func (p *Proxy) PresetSummaries() ([]hack.PresetSummary, error) {
	if m, err := p.activeHacks(); err == nil {
		return m.PresetSummaries()
	}
	p.mu.RLock()
	hacksPath := p.hacksPath
	p.mu.RUnlock()
	return hack.PresetSummariesFile(hacksPath)
}

// SavePreset snapshots the hack modules and world tools under name: the live ones, or the saved ones when offline.
func (p *Proxy) SavePreset(name string) error {
	if m, err := p.activeHacks(); err == nil {
		return m.SavePreset(name)
	}
	if path := p.hacksConfigPath(); path != "" {
		return hack.SavePresetFile(path, name, p.savedToolStates())
	}
	return ErrNotInGame
}

// LoadPreset loads a saved preset, world tools included, into the active session, or into the saved settings when offline.
func (p *Proxy) LoadPreset(name string) ([]string, error) {
	if m, err := p.activeHacks(); err == nil {
		return m.LoadPreset(name)
	}
	if path := p.hacksConfigPath(); path != "" {
		warnings, world, err := hack.LoadPresetFile(path, name)
		if err != nil || len(world) == 0 {
			return warnings, err
		}
		err = p.updateSavedTools(func(prof *config.WorldProfile) error {
			prof.Coordinates = nil // a preset without them was saved with the world's own setting
			for id, on := range world {
				if err := setProfileTool(prof, id, on); err != nil {
					warnings = append(warnings, err.Error())
				}
			}
			return nil
		})
		if errors.Is(err, ErrNotInGame) { // no world picked yet, so there is nowhere to keep them
			return append(warnings, "X-ray, Daylight, Weather, Coordinates and HUD need a world: pick one first"), nil
		}
		return warnings, err
	}
	return nil, ErrNotInGame
}

// DeletePreset deletes a saved preset from the active session or presets.json on disk.
func (p *Proxy) DeletePreset(name string) error {
	if m, err := p.activeHacks(); err == nil {
		return m.DeletePreset(name)
	}
	p.mu.RLock()
	hacksPath := p.hacksPath
	p.mu.RUnlock()
	return hack.DeletePresetFile(hacksPath, name)
}
