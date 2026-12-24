package config

import (
	"encoding/json"
	"fmt"
	"os"

	"mcproxy/internal/fsutil"
)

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
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	doc := map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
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
