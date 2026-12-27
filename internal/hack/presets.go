package hack

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"mcproxy/internal/fsutil"
)

var (
	ErrPresetNotFound    = errors.New("preset not found")
	ErrInvalidPresetName = errors.New("that preset name does not work")
	ErrPresetExists      = errors.New("a preset with that name already exists")
)

type presetFile struct {
	Version int                  `json:"version"`
	Presets map[string]savedFile `json:"presets"`
}

var presetFileMu sync.Mutex

// PresetsPath returns the presets.json path alongside hacksPath (or "" when hacksPath is empty).
func PresetsPath(hacksPath string) string {
	if hacksPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(hacksPath), "presets.json")
}

// ValidatePresetName checks that name is 1-48 chars using only [A-Za-z0-9_-] and single spaces between words.
func ValidatePresetName(name string) error {
	if len(name) == 0 || len(name) > 48 {
		return fmt.Errorf("%w: use 1 to 48 characters", ErrInvalidPresetName)
	}
	if name != presetName(strings.Fields(name)) {
		return fmt.Errorf("%w: use single spaces between words", ErrInvalidPresetName)
	}
	for _, r := range name {
		isAlpha := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isDigit := r >= '0' && r <= '9'
		if !isAlpha && !isDigit && r != '-' && r != '_' && r != ' ' {
			return fmt.Errorf("%w: use letters, digits, spaces, - and _", ErrInvalidPresetName)
		}
	}
	return nil
}

// presetName puts the words of a typed command back together: ".preset load my base" means "my base".
func presetName(words []string) string { return strings.Join(words, " ") }

func readPresetsFile(path string) (presetFile, error) {
	pf := presetFile{Version: 1, Presets: map[string]savedFile{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return pf, nil
	}
	if err != nil {
		return pf, fmt.Errorf("read presets: %w", err)
	}
	if err := json.Unmarshal(data, &pf); err != nil {
		return pf, fmt.Errorf("parse presets: %w", err)
	}
	if pf.Presets == nil {
		pf.Presets = map[string]savedFile{}
	}
	if pf.Version == 0 {
		pf.Version = 1
	}
	return pf, nil
}

func writeFileAtomic(path string, data []byte) error {
	return fsutil.WriteFileAtomic(path, data, 0o600)
}

func writePresetsFile(path string, pf presetFile) error {
	pf.Version = 1
	if pf.Presets == nil {
		pf.Presets = map[string]savedFile{}
	}
	data, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return fmt.Errorf("encode presets: %w", err)
	}
	return writeFileAtomic(path, data)
}

func sortedKeys(m map[string]savedFile) []string {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// PresetSummary describes a saved preset's enabled module IDs and saved settings.
type PresetSummary struct {
	Name     string                       `json:"name"`
	Enabled  []string                     `json:"enabled"`
	World    map[string]bool              `json:"world,omitempty"`
	Settings map[string]map[string]string `json:"settings,omitempty"`
}

func summariesFromMap(presets map[string]savedFile) []PresetSummary {
	names := sortedKeys(presets)
	out := make([]PresetSummary, 0, len(names))
	for _, name := range names {
		sf := presets[name]
		enabled := []string{}
		var settings map[string]map[string]string
		for id, sm := range sf.Modules {
			if sm.Enabled {
				enabled = append(enabled, id)
			}
			if len(sm.Settings) > 0 {
				if settings == nil {
					settings = map[string]map[string]string{}
				}
				cp := make(map[string]string, len(sm.Settings))
				for k, v := range sm.Settings {
					cp[k] = v
				}
				settings[id] = cp
			}
		}
		var world map[string]bool
		if len(sf.World) > 0 {
			world = make(map[string]bool, len(sf.World))
			for k, v := range sf.World {
				world[k] = v
			}
		}
		sort.Strings(enabled)
		out = append(out, PresetSummary{
			Name:     name,
			Enabled:  enabled,
			World:    world,
			Settings: settings,
		})
	}
	return out
}

// PresetSummariesFile returns sorted preset summaries from presets.json alongside hacksPath.
func PresetSummariesFile(hacksPath string) ([]PresetSummary, error) {
	p := PresetsPath(hacksPath)
	if p == "" {
		return []PresetSummary{}, nil
	}
	presetFileMu.Lock()
	defer presetFileMu.Unlock()
	pf, err := readPresetsFile(p)
	if err != nil {
		return nil, err
	}
	return summariesFromMap(pf.Presets), nil
}

// ListPresetsFile returns sorted preset names stored alongside hacksPath.
func ListPresetsFile(hacksPath string) ([]string, error) {
	p := PresetsPath(hacksPath)
	if p == "" {
		return []string{}, nil
	}
	presetFileMu.Lock()
	defer presetFileMu.Unlock()
	pf, err := readPresetsFile(p)
	if err != nil {
		return nil, err
	}
	return sortedKeys(pf.Presets), nil
}

// DeletePresetFile removes name from the presets file alongside hacksPath.
func DeletePresetFile(hacksPath, name string) error {
	if err := ValidatePresetName(name); err != nil {
		return err
	}
	p := PresetsPath(hacksPath)
	if p == "" {
		return fmt.Errorf("%w: %q", ErrPresetNotFound, name)
	}
	presetFileMu.Lock()
	defer presetFileMu.Unlock()
	pf, err := readPresetsFile(p)
	if err != nil {
		return err
	}
	if _, ok := pf.Presets[name]; !ok {
		return fmt.Errorf("%w: %q", ErrPresetNotFound, name)
	}
	delete(pf.Presets, name)
	return writePresetsFile(p, pf)
}

func (m *Manager) snapshotLocked() savedFile {
	snap := savedFile{Modules: make(map[string]savedModule, len(m.modules))}
	for _, mod := range m.modules {
		sm := savedModule{Enabled: mod.Enabled(), Settings: map[string]string{}}
		for _, s := range mod.Settings() {
			sm.Settings[s.ID()] = s.String()
		}
		snap.Modules[mod.ID()] = sm
	}
	return snap
}

// SavePreset stores a named snapshot of every module's enabled state and settings, and of the
// built-in world tools.
func (m *Manager) SavePreset(name string) error {
	var world map[string]bool
	if m.worldTools != nil {
		world = m.worldTools()
	}
	return m.savePresetWithWorld(name, world)
}

func (m *Manager) savePresetWithWorld(name string, world map[string]bool) error {
	if err := ValidatePresetName(name); err != nil {
		return err
	}
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return errStopped
	}
	snap := m.snapshotLocked()
	if len(world) > 0 {
		snap.World = make(map[string]bool, len(world))
		for k, v := range world {
			snap.World[k] = v
		}
	}
	path := PresetsPath(m.path)
	if path == "" {
		if m.presets == nil {
			m.presets = map[string]savedFile{}
		}
		m.presets[name] = snap
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	presetFileMu.Lock()
	defer presetFileMu.Unlock()
	pf, err := readPresetsFile(path)
	if err != nil {
		return err
	}
	pf.Presets[name] = snap
	return writePresetsFile(path, pf)
}

// LoadPreset restores a named snapshot, world tools included. Unknown modules, unknown settings,
// and invalid setting values are ignored and returned as warnings.
func (m *Manager) LoadPreset(name string) ([]string, error) { return m.loadPreset(name, false) }

// LoadPresetOnJoin is LoadPreset for the preset a world loads by itself: it never starts a Transient module.
func (m *Manager) LoadPresetOnJoin(name string) ([]string, error) { return m.loadPreset(name, true) }

func (m *Manager) loadPreset(name string, onJoin bool) ([]string, error) {
	warnings, world, err := m.loadPresetModules(name, onJoin)
	if err == nil && m.setWorldTools != nil {
		m.setWorldTools(world)
	}
	return warnings, err
}

// LoadPresetWithWorld restores the modules of a named snapshot and returns its saved world tool
// states for the caller to apply.
func (m *Manager) LoadPresetWithWorld(name string) ([]string, map[string]bool, error) {
	return m.loadPresetModules(name, false)
}

func (m *Manager) loadPresetModules(name string, onJoin bool) ([]string, map[string]bool, error) {
	if err := ValidatePresetName(name); err != nil {
		return nil, nil, err
	}
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return nil, nil, errStopped
	}
	path := PresetsPath(m.path)
	var snap savedFile
	var ok bool
	if path == "" {
		snap, ok = m.presets[name]
		if !ok {
			m.mu.Unlock()
			return nil, nil, fmt.Errorf("%w: %q", ErrPresetNotFound, name)
		}
	} else {
		m.mu.Unlock()
		presetFileMu.Lock()
		pf, err := readPresetsFile(path)
		presetFileMu.Unlock()
		if err != nil {
			return nil, nil, err
		}
		snap, ok = pf.Presets[name]
		if !ok {
			return nil, nil, fmt.Errorf("%w: %q", ErrPresetNotFound, name)
		}
		m.mu.Lock()
		if m.stopped {
			m.mu.Unlock()
			return nil, nil, errStopped
		}
	}
	defer m.mu.Unlock()

	var warnings []string
	for id, sm := range snap.Modules {
		mod, exists := m.byID[id]
		if !exists {
			warnings = append(warnings, fmt.Sprintf("unknown module %q", id))
			continue
		}
		bySetting := make(map[string]Setting, len(mod.Settings()))
		for _, s := range mod.Settings() {
			bySetting[strings.ToLower(s.ID())] = s
		}
		for k, v := range sm.Settings {
			s, found := bySetting[strings.ToLower(k)]
			if !found {
				warnings = append(warnings, fmt.Sprintf("unknown setting %s.%s", id, k))
				continue
			}
			if err := s.Set(v); err != nil {
				warnings = append(warnings, fmt.Sprintf("invalid setting %s.%s=%q: %v", id, k, v, err))
			}
		}
	}
	for _, mod := range m.modules {
		if _, svc := mod.(Service); svc {
			continue
		}
		sm, inPreset := snap.Modules[mod.ID()]
		wantOn := inPreset && sm.Enabled
		if _, transient := mod.(Transient); transient && onJoin {
			wantOn = false
		}
		if err := m.switchLocked(mod, wantOn); err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: %v", mod.Name(), err))
		}
	}
	m.saveLocked()
	sort.Strings(warnings)
	var world map[string]bool
	if len(snap.World) > 0 {
		world = make(map[string]bool, len(snap.World))
		for k, v := range snap.World {
			world[k] = v
		}
	}
	return warnings, world, nil
}

// ListPresets returns sorted names of all saved presets.
func (m *Manager) ListPresets() ([]string, error) {
	m.mu.Lock()
	path := PresetsPath(m.path)
	if path == "" {
		names := sortedKeys(m.presets)
		m.mu.Unlock()
		return names, nil
	}
	m.mu.Unlock()
	return ListPresetsFile(m.path)
}

// PresetSummaries returns sorted summaries of all saved presets.
func (m *Manager) PresetSummaries() ([]PresetSummary, error) {
	m.mu.Lock()
	path := PresetsPath(m.path)
	if path == "" {
		out := summariesFromMap(m.presets)
		m.mu.Unlock()
		return out, nil
	}
	m.mu.Unlock()
	return PresetSummariesFile(m.path)
}

// DeletePreset removes a saved preset by name.
func (m *Manager) DeletePreset(name string) error {
	if err := ValidatePresetName(name); err != nil {
		return err
	}
	m.mu.Lock()
	path := PresetsPath(m.path)
	if path == "" {
		if _, ok := m.presets[name]; !ok {
			m.mu.Unlock()
			return fmt.Errorf("%w: %q", ErrPresetNotFound, name)
		}
		delete(m.presets, name)
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()
	return DeletePresetFile(m.path, name)
}

// renameIn moves presets[name] to newName; names are case-sensitive, like the map they live in.
func renameIn(presets map[string]savedFile, name, newName string) error {
	snap, ok := presets[name]
	if !ok {
		return fmt.Errorf("%w: %q", ErrPresetNotFound, name)
	}
	if _, taken := presets[newName]; taken {
		return fmt.Errorf("%w: %q", ErrPresetExists, newName)
	}
	presets[newName] = snap
	delete(presets, name)
	return nil
}

// RenamePresetFile renames a preset in the presets file alongside hacksPath.
func RenamePresetFile(hacksPath, name, newName string) error {
	if err := errors.Join(ValidatePresetName(name), ValidatePresetName(newName)); err != nil {
		return err
	}
	p := PresetsPath(hacksPath)
	if p == "" {
		return fmt.Errorf("%w: %q", ErrPresetNotFound, name)
	}
	presetFileMu.Lock()
	defer presetFileMu.Unlock()
	pf, err := readPresetsFile(p)
	if err != nil {
		return err
	}
	if err := renameIn(pf.Presets, name, newName); err != nil {
		return err
	}
	return writePresetsFile(p, pf)
}

// RenamePreset renames a saved preset. It never replaces another one.
func (m *Manager) RenamePreset(name, newName string) error {
	if err := errors.Join(ValidatePresetName(name), ValidatePresetName(newName)); err != nil {
		return err
	}
	m.mu.Lock()
	if PresetsPath(m.path) == "" {
		defer m.mu.Unlock()
		return renameIn(m.presets, name, newName)
	}
	m.mu.Unlock()
	return RenamePresetFile(m.path, name, newName)
}

func (m *Manager) handlePresetCommand(args []string) error {
	if len(args) == 0 {
		return m.ctx.Say("Presets: unknown action.")
	}
	sub, name := strings.ToLower(args[0]), presetName(args[1:])
	switch sub {
	case "list":
		names, err := m.ListPresets()
		if err != nil {
			return m.ctx.Say(err.Error())
		}
		if len(names) == 0 {
			return m.ctx.Say("No presets saved.")
		}
		return m.ctx.Say("Presets: " + strings.Join(names, ", "))
	case "save":
		if name == "" {
			return m.ctx.Say("Presets: which one?")
		}
		if err := m.SavePreset(name); err != nil {
			return m.ctx.Say(err.Error())
		}
		return m.ctx.Say(fmt.Sprintf("Saved preset %q.", name))
	case "load":
		if name == "" {
			return m.ctx.Say("Presets: which one?")
		}
		warnings, err := m.LoadPreset(name)
		if err != nil {
			return m.ctx.Say(err.Error())
		}
		if len(warnings) > 0 {
			return m.ctx.Say(fmt.Sprintf("Loaded preset %q (ignored: %s).", name, strings.Join(warnings, "; ")))
		}
		return m.ctx.Say(fmt.Sprintf("Loaded preset %q.", name))
	case "delete", "del":
		if name == "" {
			return m.ctx.Say("Presets: which one?")
		}
		if err := m.DeletePreset(name); err != nil {
			return m.ctx.Say(err.Error())
		}
		return m.ctx.Say(fmt.Sprintf("Deleted preset %q.", name))
	default:
		return m.ctx.Say("Presets: unknown action.")
	}
}
