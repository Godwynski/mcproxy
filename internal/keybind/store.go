package keybind

import (
	"errors"
	"fmt"
	"maps"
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

// Open loads path, falling back to Defaults when the file does not exist yet. An unparseable
// file is moved to binds.json.bad. On error the store keeps Defaults and never writes path.
func Open(path string) (*Store, error) {
	s := &Store{path: path, binds: Defaults()}
	var b Binds
	ok, err := fsutil.ReadJSON(path, &b)
	if err != nil {
		s.path = "" // saveLocked skips an empty path, so the user's file survives
		s.reindex()
		return s, fmt.Errorf("binds file %s: %w", path, err)
	}
	if ok {
		clean := map[string]string{}
		for k, a := range b.Keys {
			if key, err := Normalize(k); err == nil && strings.TrimSpace(a) != "" {
				clean[key] = strings.TrimSpace(a)
			}
		}
		b.Keys = clean
		s.binds = b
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

// ReplaceAction makes every key, and the double sneak, that does exactly from do to.
func (s *Store) ReplaceAction(from, to string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, changed := s.binds, false
	next := Binds{Keys: maps.Clone(prev.Keys), SneakDoubleTap: prev.SneakDoubleTap}
	for key, action := range next.Keys {
		if action == from {
			next.Keys[key], changed = to, true
		}
	}
	if next.SneakDoubleTap == from {
		next.SneakDoubleTap, changed = to, true
	}
	if !changed {
		return nil
	}
	s.binds = next
	err := s.saveLocked()
	if err != nil {
		s.binds = prev
	}
	s.reindex()
	return err
}

// Check returns b with canonical keys, or why one of its keys cannot be used.
func (b Binds) Check() (Binds, error) {
	out := Binds{Keys: make(map[string]string, len(b.Keys)), SneakDoubleTap: strings.TrimSpace(b.SneakDoubleTap)}
	for key, action := range b.Keys {
		canon, err := Normalize(key)
		if err != nil {
			return Binds{}, err
		}
		if action = strings.TrimSpace(action); action == "" {
			continue
		}
		if _, twice := out.Keys[canon]; twice {
			return Binds{}, fmt.Errorf("%s is bound twice", canon)
		}
		out.Keys[canon] = action
	}
	return out, nil
}

// Replace makes b the only binds and saves them.
func (s *Store) Replace(b Binds) error {
	next, err := b.Check()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.binds
	s.binds = next
	if err = s.saveLocked(); err != nil {
		s.binds = prev
	}
	s.reindex()
	return err
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	return fsutil.WriteJSONAtomic(s.path, s.binds, 0o600)
}
