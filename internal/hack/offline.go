package hack

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"mcproxy/internal/fsutil"
)

// ErrNoConfigPath is returned when an offline hack operation is requested without a configured hacks.json path.
var ErrNoConfigPath = errors.New("hack settings path is not configured")

var hacksFileMu sync.Mutex

func readSavedFileLocked(path string) (savedFile, error) {
	f := savedFile{Modules: map[string]savedModule{}}
	if path == "" {
		return f, nil
	}
	ok, err := fsutil.ReadJSON(path, &f)
	if err != nil {
		return savedFile{Modules: map[string]savedModule{}}, fmt.Errorf("read hack settings: %w", err)
	}
	if !ok || f.Modules == nil {
		f = savedFile{Modules: map[string]savedModule{}}
	}
	return f, nil
}

func writeSavedFileLocked(path string, f savedFile) error {
	if f.Modules == nil {
		f.Modules = map[string]savedModule{}
	}
	return fsutil.WriteJSONAtomic(path, f, 0o600)
}

func snapshotModules(mods []Module) savedFile {
	f := savedFile{Modules: make(map[string]savedModule, len(mods))}
	for _, mod := range mods {
		sm := savedModule{Enabled: mod.Enabled(), Settings: map[string]string{}}
		for _, s := range mod.Settings() {
			sm.Settings[s.ID()] = s.String()
		}
		f.Modules[mod.ID()] = sm
	}
	return f
}

func lookupModule(mods []Module, byID map[string]Module, id string) (Module, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	if mod, ok := byID[id]; ok {
		return mod, true
	}
	for _, mod := range mods {
		if strings.EqualFold(strings.ReplaceAll(mod.Name(), " ", ""), strings.ReplaceAll(id, " ", "")) {
			return mod, true
		}
	}
	return nil, false
}

// applySaved sets saved settings on mods and returns the IDs that were saved as enabled.
func applySaved(mods []Module, f savedFile) []string {
	var enabled []string
	for _, mod := range mods {
		sm, ok := f.Modules[mod.ID()]
		if !ok {
			continue
		}
		for _, s := range mod.Settings() {
			if v, ok := sm.Settings[s.ID()]; ok {
				_ = s.Set(v)
			}
		}
		if sm.Enabled {
			enabled = append(enabled, mod.ID())
		}
	}
	return enabled
}

// loadModulesFromFileLocked instantiates every registered module and applies saved settings
// and non-transient enabled flags from path without triggering OnEnable side effects.
// An error means path holds a file that could not be read and must not be overwritten.
func loadModulesFromFileLocked(path string) ([]Module, map[string]Module, error) {
	mods := All()
	byID := make(map[string]Module, len(mods))
	for _, mod := range mods {
		byID[mod.ID()] = mod
	}
	f, err := readSavedFileLocked(path)
	for _, id := range applySaved(mods, f) {
		if _, transient := byID[id].(Transient); !transient {
			byID[id].setEnabled(true)
		}
	}
	return mods, byID, err
}

func SavedInfos(path string) []Info {
	hacksFileMu.Lock()
	mods, _, _ := loadModulesFromFileLocked(path) // read-only: defaults are fine to show
	hacksFileMu.Unlock()
	out := make([]Info, 0, len(mods))
	for _, mod := range mods {
		out = append(out, infoOf(mod))
	}
	return out
}

// SetEnabledFile updates one module's persisted enabled state in hacks.json while no gameplay
// session is active. Transient modules cannot be pre-enabled offline because they always start
// off on join.
func SetEnabledFile(path, id string, on bool) error {
	if path == "" {
		return ErrNoConfigPath
	}
	hacksFileMu.Lock()
	defer hacksFileMu.Unlock()
	mods, byID, err := loadModulesFromFileLocked(path)
	if err != nil {
		return err
	}
	mod, ok := lookupModule(mods, byID, id)
	if !ok {
		return fmt.Errorf("unknown module %q", id)
	}
	if on {
		if _, transient := mod.(Transient); transient {
			return fmt.Errorf("%s starts off on every join and can only be enabled in game", mod.Name())
		}
	}
	mod.setEnabled(on)
	return writeSavedFileLocked(path, snapshotModules(mods))
}

// SetSettingFile validates and persists one hack module setting in hacks.json while offline.
func SetSettingFile(path, id, setting, value string) error {
	if path == "" {
		return ErrNoConfigPath
	}
	hacksFileMu.Lock()
	defer hacksFileMu.Unlock()
	mods, byID, err := loadModulesFromFileLocked(path)
	if err != nil {
		return err
	}
	mod, ok := lookupModule(mods, byID, id)
	if !ok {
		return fmt.Errorf("unknown module %q", id)
	}
	for _, s := range mod.Settings() {
		if strings.EqualFold(s.ID(), setting) {
			if err := s.Set(value); err != nil {
				return err
			}
			return writeSavedFileLocked(path, snapshotModules(mods))
		}
	}
	return fmt.Errorf("%s has no setting %q", mod.Name(), setting)
}

// PanicFile disables every saved module in hacks.json while preserving all saved settings.
func PanicFile(path string) error {
	if path == "" {
		return ErrNoConfigPath
	}
	hacksFileMu.Lock()
	defer hacksFileMu.Unlock()
	mods, _, err := loadModulesFromFileLocked(path)
	if err != nil {
		return err
	}
	for _, mod := range mods {
		mod.setEnabled(false)
	}
	return writeSavedFileLocked(path, snapshotModules(mods))
}

// SavePresetFile snapshots the persisted hack configuration in hacksPath, plus the saved world tool
// states, into presets.json.
func SavePresetFile(hacksPath, name string, world map[string]bool) error {
	if err := ValidatePresetName(name); err != nil {
		return err
	}
	if hacksPath == "" {
		return ErrNoConfigPath
	}
	hacksFileMu.Lock()
	mods, _, err := loadModulesFromFileLocked(hacksPath)
	snap := snapshotModules(mods)
	snap.World = world
	hacksFileMu.Unlock()
	if err != nil {
		return err
	}

	p := PresetsPath(hacksPath)
	presetFileMu.Lock()
	defer presetFileMu.Unlock()
	pf, err := readPresetsFile(p)
	if err != nil {
		return err
	}
	pf.Presets[name] = snap
	return writePresetsFile(p, pf)
}

// LoadPresetFile applies a saved preset from presets.json directly into hacksPath so it takes
// effect on the next join. Unknown modules, unknown settings, invalid values, and transient
// modules skipped while offline are returned as warnings. The preset's world tool states are
// returned for the caller to save.
func LoadPresetFile(hacksPath, name string) ([]string, map[string]bool, error) {
	if err := ValidatePresetName(name); err != nil {
		return nil, nil, err
	}
	if hacksPath == "" {
		return nil, nil, ErrNoConfigPath
	}
	p := PresetsPath(hacksPath)
	presetFileMu.Lock()
	pf, err := readPresetsFile(p)
	presetFileMu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	snap, ok := pf.Presets[name]
	if !ok {
		return nil, nil, fmt.Errorf("%w: %q", ErrPresetNotFound, name)
	}

	hacksFileMu.Lock()
	defer hacksFileMu.Unlock()
	mods, byID, err := loadModulesFromFileLocked(hacksPath)
	if err != nil {
		return nil, nil, err
	}

	var warnings []string
	for id, sm := range snap.Modules {
		mod, exists := byID[id]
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
	for _, mod := range mods {
		sm, inPreset := snap.Modules[mod.ID()]
		wantOn := inPreset && sm.Enabled
		if wantOn {
			if _, transient := mod.(Transient); transient {
				warnings = append(warnings, fmt.Sprintf("transient module %q stays off until in game", mod.ID()))
				wantOn = false
			}
		}
		mod.setEnabled(wantOn)
	}
	if err := writeSavedFileLocked(hacksPath, snapshotModules(mods)); err != nil {
		return nil, nil, err
	}
	sort.Strings(warnings)
	return warnings, snap.World, nil
}
