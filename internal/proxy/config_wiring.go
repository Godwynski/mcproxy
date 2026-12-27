package proxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"mcproxy/internal/config"
	"mcproxy/internal/hack"
	"mcproxy/internal/macro"
)

type proxyConfigState struct {
	path         string // config.json; "" keeps launcher edits in memory only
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

// UpdateConfigSettings saves auto-presets edited in the launcher to the config file and starts
// using them. nil leaves them as they are; nothing changes when one is invalid.
func (p *Proxy) UpdateConfigSettings(autoPresets map[string]string) error {
	p.mu.RLock()
	path := p.cfgState.path
	p.mu.RUnlock()
	if err := config.SaveSettings(path, autoPresets); err != nil {
		return err
	}
	if autoPresets != nil {
		p.SetAutoPresets(autoPresets)
	}
	return nil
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
	warnings, err := s.hacks.LoadPresetOnJoin(name)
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

// RenamePreset renames a saved preset, and with it every world, key and macro that loads it. When one of
// them cannot be saved, the others go back to the old name.
func (p *Proxy) RenamePreset(name, newName string) error {
	p.backupMu.Lock() // a restore replaces the same files
	defer p.backupMu.Unlock()
	steps := []struct {
		what   string
		rename func(from, to string) (undo func() error, err error)
	}{
		{"", p.renameSavedPreset}, // first: it refuses a name that is taken or missing
		{"world settings", p.renameInAutoPresets},
		{"keys", p.renameInBinds},
		{"macros", p.renameInMacros},
	}
	var undos []func() error
	for i, step := range steps {
		undo, err := step.rename(name, newName)
		if err == nil {
			undos = append(undos, undo)
			continue
		}
		if i == 0 {
			return err
		}
		errs := []error{fmt.Errorf("preset not renamed, your %s could not be changed: %w", step.what, err)}
		for _, undo := range slices.Backward(undos) {
			errs = append(errs, undo())
		}
		return errors.Join(errs...)
	}
	return nil
}

// Each of these returns how to put back what was there before. Renaming the new name to the old one is not
// that: something else may have said the new name already.
func noUndo() error { return nil }

func (p *Proxy) renameSavedPreset(from, to string) (func() error, error) {
	rename := func(from, to string) error {
		if m, err := p.activeHacks(); err == nil {
			return m.RenamePreset(from, to)
		}
		return hack.RenamePresetFile(p.hacksConfigPath(), from, to)
	}
	return func() error { return rename(to, from) }, rename(from, to)
}

func (p *Proxy) renameInAutoPresets(from, to string) (func() error, error) {
	before := p.AutoPresets()
	auto, changed := maps.Clone(before), false
	for target, preset := range auto {
		if preset == from {
			auto[target], changed = to, true
		}
	}
	if !changed {
		return noUndo, nil
	}
	return func() error { return p.UpdateConfigSettings(before) }, p.UpdateConfigSettings(auto)
}

// presetLine is the action line that loads a preset, as the page writes it.
func presetLine(name string) string { return ".preset load " + name }

func (p *Proxy) renameInBinds(from, to string) (func() error, error) {
	s, err := p.bindStore()
	if err != nil {
		return noUndo, nil // no keys are set up, so none loads it
	}
	before := s.Snapshot()
	return func() error { return s.Replace(before) }, s.ReplaceAction(presetLine(from), presetLine(to))
}

// renameInMacros is the last step, so nothing after it can fail and call for an undo.
func (p *Proxy) renameInMacros(from, to string) (func() error, error) {
	path := p.MacrosFilePath()
	if path == "" {
		return noUndo, nil
	}
	f, err := macro.LoadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return noUndo, nil
	}
	if err != nil {
		return nil, err
	}
	if f.ReplaceCmd(presetLine(from), presetLine(to)) == 0 {
		return noUndo, nil
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	if _, err := macro.SaveFileAtomic(path, raw); err != nil {
		return nil, err
	}
	for _, mm := range p.liveMacroMods() {
		mm.Engine().ReplaceCmd(presetLine(from), presetLine(to))
	}
	return noUndo, nil
}

// DeletePreset deletes a saved preset from the active session or presets.json on disk. Worlds that loaded
// it on join stop doing so, or the next preset given that name would load there by itself.
func (p *Proxy) DeletePreset(name string) error {
	p.backupMu.Lock()
	defer p.backupMu.Unlock()
	var err error
	if m, noGame := p.activeHacks(); noGame == nil {
		err = m.DeletePreset(name)
	} else {
		err = hack.DeletePresetFile(p.hacksConfigPath(), name)
	}
	if err != nil {
		return err
	}
	auto := p.AutoPresets()
	n := len(auto)
	maps.DeleteFunc(auto, func(_, preset string) bool { return preset == name })
	if len(auto) == n {
		return nil
	}
	if err := p.UpdateConfigSettings(auto); err != nil {
		return fmt.Errorf("deleted, but a world still loads it on join: %w", err)
	}
	return nil
}
