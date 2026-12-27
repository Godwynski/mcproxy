package hack

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"mcproxy/internal/fsutil"
)

// SavedModule is one module's on/off state and settings as hacks.json and presets.json hold them.
type SavedModule = savedModule

// SavedPreset is one preset as presets.json holds it.
type SavedPreset = savedFile

// SavedModules returns every module's current state and settings.
func (m *Manager) SavedModules() map[string]SavedModule {
	m.mu.Lock()
	defer m.mu.Unlock()
	return snapshotModules(m.modules).Modules
}

// SavedModulesFile returns every module's state and settings from hacks.json, for use while offline.
func SavedModulesFile(path string) (map[string]SavedModule, error) {
	if path == "" {
		return nil, ErrNoConfigPath
	}
	hacksFileMu.Lock()
	defer hacksFileMu.Unlock()
	mods, _, err := loadModulesFromFileLocked(path)
	if err != nil {
		return nil, err
	}
	return snapshotModules(mods).Modules, nil
}

// RestoreModules puts saved states and settings on the running modules and saves them. Modules that
// saved does not name stay as they are. It returns how many modules it restored and what it skipped.
func (m *Manager) RestoreModules(saved map[string]SavedModule) (int, []string, error) {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return 0, nil, errStopped
	}
	if m.keepFile {
		m.mu.Unlock()
		return 0, nil, errors.New("the module settings file could not be read when you joined, so it is not replaced")
	}
	n, warnings := restoreSettings(m.byID, saved)
	for _, mod := range m.modules {
		sm, ok := saved[mod.ID()]
		if !ok || !restoresState(mod) {
			continue
		}
		if err := m.switchLocked(mod, sm.Enabled); err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: %v", mod.Name(), err))
		}
	}
	path, seq, f, save := m.prepareSaveLocked()
	m.mu.Unlock()
	if save {
		if err := m.writeSave(path, seq, f); err != nil {
			return 0, nil, err
		}
	}
	return n, warnings, nil
}

// RestoreModulesFile is RestoreModules on hacks.json, for the next join.
func RestoreModulesFile(path string, saved map[string]SavedModule) (int, []string, error) {
	if path == "" {
		return 0, nil, ErrNoConfigPath
	}
	hacksFileMu.Lock()
	defer hacksFileMu.Unlock()
	mods, byID, err := loadModulesFromFileLocked(path)
	if err != nil {
		return 0, nil, err
	}
	n, warnings := restoreSettings(byID, saved)
	for _, mod := range mods {
		if sm, ok := saved[mod.ID()]; ok && restoresState(mod) {
			mod.setEnabled(sm.Enabled)
		}
	}
	return n, warnings, writeSavedFileLocked(path, snapshotModules(mods))
}

// restoresState reports whether a restore may switch mod on or off. Services are always on, and
// jobs such as the miner must never start because of a backup.
func restoresState(mod Module) bool {
	_, service := mod.(Service)
	_, transient := mod.(Transient)
	return !service && !transient
}

// restoreSettings sets the saved settings and reports what this version does not know or refuses.
func restoreSettings(byID map[string]Module, saved map[string]SavedModule) (int, []string) {
	n, warnings := 0, []string{}
	for _, id := range slices.Sorted(maps.Keys(saved)) {
		mod, ok := byID[id]
		if !ok {
			warnings = append(warnings, fmt.Sprintf("This version has no module %q, so it was skipped.", id))
			continue
		}
		n++
		for _, key := range slices.Sorted(maps.Keys(saved[id].Settings)) {
			i := slices.IndexFunc(mod.Settings(), func(s Setting) bool { return strings.EqualFold(s.ID(), key) })
			if i < 0 {
				warnings = append(warnings, fmt.Sprintf("%s has no setting %q, so it was skipped.", mod.Name(), key))
				continue
			}
			s := mod.Settings()[i]
			if err := s.Set(saved[id].Settings[key]); err != nil {
				warnings = append(warnings, fmt.Sprintf("%s, %s kept its value: %v", mod.Name(), s.Name(), err))
			}
		}
	}
	return n, warnings
}

// SavedPresetsFile returns every preset stored alongside hacksPath.
func SavedPresetsFile(hacksPath string) (map[string]SavedPreset, error) {
	if hacksPath == "" {
		return nil, ErrNoConfigPath
	}
	presetFileMu.Lock()
	defer presetFileMu.Unlock()
	pf, err := readPresetsFile(PresetsPath(hacksPath))
	return pf.Presets, err
}

// ReplacePresetsFile makes presets the only presets stored alongside hacksPath.
func ReplacePresetsFile(hacksPath string, presets map[string]SavedPreset) error {
	if hacksPath == "" {
		return ErrNoConfigPath
	}
	for name := range presets {
		if err := ValidatePresetName(name); err != nil {
			return fmt.Errorf("preset %q: %w", name, err)
		}
	}
	presetFileMu.Lock()
	defer presetFileMu.Unlock()
	return writePresetsFile(PresetsPath(hacksPath), presetFile{Presets: presets})
}

// ReplaceFriends makes names the friend list, in memory and in the file at path.
func ReplaceFriends(path string, names []string) error {
	next := make(map[string]bool, len(names))
	for _, name := range names {
		if key := strings.ToLower(strings.TrimSpace(name)); key != "" {
			next[key] = true
		}
	}
	if err := fsutil.WriteJSONAtomic(path, friendsFile{Friends: slices.Sorted(maps.Keys(next))}, 0o600); err != nil {
		return err
	}
	friendsMu.Lock()
	Friends = next
	friendsMu.Unlock()
	return nil
}

// ReplaceMutes makes names the list of muted players and saves it.
func (m *ChatLog) ReplaceMutes(names []string) error { return m.mutes.Replace(names) }
