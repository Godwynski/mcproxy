package proxy

import (
	"maps"
	"strings"

	"mcproxy/internal/config"
	"mcproxy/internal/hack"
)

type proxyConfigState struct {
	aliases      map[string]string
	autoPresets  map[string]string
	targets      []config.TargetConfig
	activeTarget string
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
	warnings, world, err := s.hacks.LoadPresetWithWorld(name)
	if err != nil {
		if s.log != nil {
			s.log.Warn("auto-preset load failed", "target", s.target.ID, "preset", name, "err", err)
		}
		return
	}
	_ = s.applyWorldPresetState(world)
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

// SavePreset snapshots the active session's hack modules and built-in world tools (or persisted hacks.json when offline) under name.
func (p *Proxy) SavePreset(name string) error {
	if s := p.activeSession(); s != nil && s.hacks != nil {
		return s.hacks.SavePresetWithWorld(name, s.worldPresetState())
	}
	if m, err := p.activeHacks(); err == nil {
		return m.SavePreset(name)
	}
	if path := p.hacksConfigPath(); path != "" {
		return hack.SavePresetFile(path, name)
	}
	return ErrNotInGame
}

// LoadPreset loads a saved preset into the active session (including built-in world tools), or applies it to hacks.json when offline.
func (p *Proxy) LoadPreset(name string) ([]string, error) {
	if s := p.activeSession(); s != nil && s.hacks != nil {
		warnings, world, err := s.hacks.LoadPresetWithWorld(name)
		if err != nil {
			return nil, err
		}
		_ = s.applyWorldPresetState(world)
		return warnings, nil
	}
	if m, err := p.activeHacks(); err == nil {
		return m.LoadPreset(name)
	}
	if path := p.hacksConfigPath(); path != "" {
		return hack.LoadPresetFile(path, name)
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
