package config

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"

	"mcproxy/internal/fsutil"
)

// fileMu keeps two launcher requests from overwriting each other's read-modify-write of the config file.
var fileMu sync.Mutex

// SaveTargets replaces the servers and Realms in the config file at path and leaves every other
// key as it is. A file using the top-level realm or remote_addr form is turned into a targets list.
// Nothing is written unless the result would load and every entry could be selected.
func SaveTargets(path string, targets []TargetConfig) error {
	if len(targets) == 0 {
		return fmt.Errorf("keep at least one server or Realm")
	}
	fileMu.Lock()
	defer fileMu.Unlock()
	doc, err := readDoc(path)
	if err != nil {
		return err
	}
	// The top-level transport only covered the one top-level server, whose list entry carries its own.
	if _, had := doc["targets"]; !had {
		delete(doc, "remote_transport")
	}
	delete(doc, "realm")
	delete(doc, "remote_addr")
	raw, err := json.Marshal(targets)
	if err != nil {
		return err
	}
	doc["targets"] = raw
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	c, err := parse(path, data)
	if err != nil {
		return err
	}
	for i, t := range c.Targets {
		if _, _, err := c.SelectTarget(t.Name); err != nil {
			return fmt.Errorf("targets[%d]: %w", i, err)
		}
	}
	return fsutil.WriteFileAtomic(path, append(data, '\n'), 0o600)
}

func readDoc(path string) (map[string]json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	doc := map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if doc == nil {
		return nil, fmt.Errorf("parse %s: not a JSON object", path)
	}
	return doc, nil
}

// SaveSettings writes the per-world presets edited in the launcher into the config file at path and
// leaves every other key as it is. nil means "do not change". Bad values are refused
// before anything is written, so the file always loads again.
func SaveSettings(path string, autoPresets map[string]string) error {
	if err := validateAutoPresets(autoPresets); err != nil {
		return err
	}
	if path == "" || autoPresets == nil {
		return nil
	}
	fileMu.Lock()
	defer fileMu.Unlock()
	doc, err := readDoc(path)
	if err != nil {
		return err
	}
	if len(autoPresets) == 0 {
		delete(doc, "auto_presets")
	} else {
		raw, err := json.Marshal(autoPresets)
		if err != nil {
			return err
		}
		doc["auto_presets"] = raw
	}
	return fsutil.WriteJSONAtomic(path, doc, 0o600)
}
