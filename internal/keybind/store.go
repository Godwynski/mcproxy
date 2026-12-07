package keybind

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"

	"mcproxy/internal/fsutil"
)

// Binds is the saved keybind configuration.
type Binds struct {
	// Keys maps a canonical key combo ("F6", "Ctrl+K") to an action: a module id ("killaura")
	// or a dot-command (".xray outline").
	Keys map[string]string `json:"keys"`
	// SneakDoubleTap is the action run when the player double-taps sneak ("" = off).
	SneakDoubleTap string `json:"sneak_double_tap"`
}

// Defaults are used until the user saves their own binds.
func Defaults() Binds {
	return Binds{
		Keys: map[string]string{
			"F12": ".panic",
			"F6":  "killaura",
			"F7":  ".xray",
			"F8":  "treechop",
			"F9":  "autowalk",
		},
		SneakDoubleTap: "autowalk",
	}
}

// Store holds binds in memory and persists them as JSON. A nil or path-less Store keeps
// everything in memory.
type Store struct {
	mu    sync.RWMutex
	path  string
	binds Binds
	index map[uint32]map[Mod]string
}

// Open loads path, falling back to Defaults when the file does not exist yet.
func Open(path string) (*Store, error) {
	s := &Store{path: path, binds: Defaults()}
	if path != "" {
		data, err := os.ReadFile(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			s.reindex()
			return s, err
		default:
			var b Binds
			if err := json.Unmarshal(data, &b); err != nil {
				s.reindex()
				return s, fmt.Errorf("binds file %s: %w", path, err)
			}
			if b.Keys == nil {
				b.Keys = map[string]string{}
			}
			clean := map[string]string{}
			for k, a := range b.Keys {
				if key, err := Normalize(k); err == nil && strings.TrimSpace(a) != "" {
					clean[key] = strings.TrimSpace(a)
				}
			}
			b.Keys = clean
			s.binds = b
		}
	}
	s.reindex()
	return s, nil
}

func (s *Store) reindex() {
	s.index = map[uint32]map[Mod]string{}
	for key, action := range s.binds.Keys {
		vk, mods, err := Parse(key)
		if err != nil {
			continue
		}
		if s.index[vk] == nil {
			s.index[vk] = map[Mod]string{}
		}
		s.index[vk][mods] = action
	}
}

// Snapshot returns a copy of the binds.
func (s *Store) Snapshot() Binds {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := Binds{Keys: make(map[string]string, len(s.binds.Keys)), SneakDoubleTap: s.binds.SneakDoubleTap}
	for k, v := range s.binds.Keys {
		out.Keys[k] = v
	}
	return out
}

// KeyFor returns the key bound to action, or "".
func (s *Store) KeyFor(action string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	keys := make([]string, 0, 1)
	for k, a := range s.binds.Keys {
		if strings.EqualFold(a, action) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return ""
	}
	return keys[0]
}

// Lookup returns the action bound to vk with exactly mods held.
func (s *Store) Lookup(vk uint32, mods Mod) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.index[vk][mods]
	return a, ok
}

// Bound reports whether vk is used by any bind (with any modifiers).
func (s *Store) Bound(vk uint32) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.index[vk]) > 0
}

// Bind sets action's key. An action has at most one key: binding it again moves it, and a key
// already used by another action is taken over. An empty key unbinds action.
func (s *Store) Bind(action, key string) (string, error) {
	action = strings.TrimSpace(action)
	if action == "" {
		return "", errors.New("choose what the key should do")
	}
	canon := ""
	if strings.TrimSpace(key) != "" {
		var err error
		if canon, err = Normalize(key); err != nil {
			return "", err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, a := range s.binds.Keys {
		if strings.EqualFold(a, action) {
			delete(s.binds.Keys, k)
		}
	}
	if canon != "" {
		s.binds.Keys[canon] = action
	}
	s.reindex()
	return canon, s.saveLocked()
}

// Unbind removes whatever is bound to key.
func (s *Store) Unbind(key string) error {
	canon, err := Normalize(key)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.binds.Keys, canon)
	s.reindex()
	return s.saveLocked()
}

// SetSneakDoubleTap sets the double-tap-sneak action ("" turns the gesture off).
func (s *Store) SetSneakDoubleTap(action string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.binds.SneakDoubleTap = strings.TrimSpace(action)
	return s.saveLocked()
}

// SneakAction returns the double-tap-sneak action.
func (s *Store) SneakAction() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.binds.SneakDoubleTap
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	return fsutil.WriteJSONAtomic(s.path, s.binds, 0o600)
}
