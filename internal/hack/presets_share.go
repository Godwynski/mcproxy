package hack

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrPresetFile means an imported file is not a preset this proxy can read.
var ErrPresetFile = errors.New("that is not a preset file")

const presetShareFormat = 1

// presetShare is one preset as a file of its own.
type presetShare struct {
	Format int    `json:"mcproxy_preset"`
	Name   string `json:"name"`
	savedFile
}

// ExportPreset returns the named preset from beside hacksPath as a file to share.
func ExportPreset(hacksPath, name string) ([]byte, error) {
	if err := ValidatePresetName(name); err != nil {
		return nil, err
	}
	p := PresetsPath(hacksPath)
	if p == "" {
		return nil, fmt.Errorf("%w: %q", ErrPresetNotFound, name)
	}
	presetFileMu.Lock()
	defer presetFileMu.Unlock()
	pf, err := readPresetsFile(p)
	if err != nil {
		return nil, err
	}
	snap, ok := pf.Presets[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrPresetNotFound, name)
	}
	return json.MarshalIndent(presetShare{Format: presetShareFormat, Name: name, savedFile: snap}, "", "  ")
}

// ImportPreset saves a shared preset file beside hacksPath. Modules and settings this build does
// not have, and values it refuses, are left out and named in skipped. A preset of the same name is
// only replaced when replace is set; otherwise the error is ErrPresetExists and name says which.
func ImportPreset(hacksPath string, data []byte, replace bool) (name string, skipped []string, err error) {
	var in presetShare
	if json.Unmarshal(data, &in) != nil || in.Format != presetShareFormat || len(in.Modules) == 0 {
		return "", nil, ErrPresetFile
	}
	if err := ValidatePresetName(in.Name); err != nil {
		return "", nil, err
	}
	p := PresetsPath(hacksPath)
	if p == "" {
		return "", nil, errors.New("there is nowhere to save presets")
	}
	known := map[string]Module{}
	for _, mod := range All() { // fresh instances: trying a value on them changes nothing live
		known[mod.ID()] = mod
	}
	snap := savedFile{Modules: map[string]savedModule{}, World: in.World}
	for id, sm := range in.Modules {
		mod, ok := known[id]
		if !ok {
			skipped = append(skipped, "module "+clipText(id))
			continue
		}
		settings := map[string]Setting{}
		for _, s := range mod.Settings() {
			settings[strings.ToLower(s.ID())] = s
		}
		kept := savedModule{Enabled: sm.Enabled, Settings: map[string]string{}}
		for k, v := range sm.Settings {
			s, ok := settings[strings.ToLower(k)]
			if !ok || s.Set(v) != nil {
				skipped = append(skipped, "setting "+id+"."+clipText(k))
				continue
			}
			kept.Settings[s.ID()] = v
		}
		snap.Modules[id] = kept
	}
	slices.Sort(skipped)
	if len(snap.Modules) == 0 {
		return "", skipped, fmt.Errorf("%w: it has no module this proxy knows", ErrPresetFile)
	}
	presetFileMu.Lock()
	defer presetFileMu.Unlock()
	pf, err := readPresetsFile(p)
	if err != nil {
		return "", nil, err
	}
	if _, taken := pf.Presets[in.Name]; taken && !replace {
		return in.Name, skipped, fmt.Errorf("%w: %q", ErrPresetExists, in.Name)
	}
	pf.Presets[in.Name] = snap
	return in.Name, skipped, writePresetsFile(p, pf)
}
