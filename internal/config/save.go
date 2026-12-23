package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"mcproxy/internal/fsutil"
)

// SaveSettings writes the aliases and per-world presets edited in the launcher into the config file
// at path and leaves every other key as it is. nil means "do not change". Bad values are refused
// before anything is written, so the file always loads again.
func SaveSettings(path string, aliases, autoPresets map[string]string) error {
	if err := errors.Join(validateAliases(aliases), validateAutoPresets(autoPresets)); err != nil {
		return err
	}
	if path == "" {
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
	for key, m := range map[string]map[string]string{"aliases": aliases, "auto_presets": autoPresets} {
		switch {
		case m == nil:
		case len(m) == 0:
			delete(doc, key)
		default:
			raw, err := json.Marshal(m)
			if err != nil {
				return err
			}
			doc[key] = raw
		}
	}
	return fsutil.WriteJSONAtomic(path, doc, 0o600)
}
