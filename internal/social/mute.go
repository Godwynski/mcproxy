package social

import (
	"log/slog"
	"mcproxy/internal/fsutil"
	"sort"
	"strings"
	"sync"
)

type muteFile struct {
	Players []string `json:"players"`
}

// MuteStore persists client-side muted players atomically and evaluates player/word mutes.
type MuteStore struct {
	mu      sync.RWMutex
	path    string
	players map[string]string // lowercase -> display name
}

// NewMuteStore creates a MuteStore backed by path (empty disables disk persistence).
func NewMuteStore(path string) *MuteStore {
	s := &MuteStore{
		path:    path,
		players: map[string]string{},
	}
	s.load()
	return s
}

// SetPath updates the persistence file path and loads existing mutes.
func (s *MuteStore) SetPath(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.path = path
	s.loadLocked()
}

// Mute adds a player name (case-insensitive) and persists atomically. Returns true if newly added.
func (s *MuteStore) Mute(name string) (bool, error) {
	clean := strings.TrimSpace(StripFormatting(name))
	if clean == "" {
		return false, nil
	}
	key := strings.ToLower(clean)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.players[key]; exists {
		return false, nil
	}
	s.players[key] = clean
	if err := s.saveLocked(); err != nil {
		delete(s.players, key)
		return false, err
	}
	return true, nil
}

// Unmute removes a player name (case-insensitive) and persists atomically. Returns true if removed.
func (s *MuteStore) Unmute(name string) (bool, error) {
	clean := strings.TrimSpace(StripFormatting(name))
	if clean == "" {
		return false, nil
	}
	key := strings.ToLower(clean)
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, exists := s.players[key]
	if !exists {
		return false, nil
	}
	delete(s.players, key)
	if err := s.saveLocked(); err != nil {
		s.players[key] = prev
		return false, err
	}
	return true, nil
}

// Replace makes names the only muted players and persists atomically.
func (s *MuteStore) Replace(names []string) error {
	next := make(map[string]string, len(names))
	for _, name := range names {
		if clean := strings.TrimSpace(StripFormatting(name)); clean != "" {
			next[strings.ToLower(clean)] = clean
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.players
	s.players = next
	if err := s.saveLocked(); err != nil {
		s.players = prev
		return err
	}
	return nil
}

// IsPlayerMuted reports whether name is muted (case-insensitive).
func (s *MuteStore) IsPlayerMuted(name string) bool {
	key := strings.ToLower(strings.TrimSpace(StripFormatting(name)))
	if key == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.players[key]
	return ok
}

// Players returns the sorted list of muted player names.
func (s *MuteStore) Players() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.players))
	for _, display := range s.players {
		out = append(out, display)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i]) < strings.ToLower(out[j])
	})
	return out
}

// ShouldMute reports whether a message from sender matches a muted player or any comma-separated muted word.
func (s *MuteStore) ShouldMute(sender, message, mutedWordsCSV string) bool {
	if s.IsPlayerMuted(sender) {
		return true
	}
	cleanMsg := strings.ToLower(StripFormatting(message))
	if cleanMsg == "" || strings.TrimSpace(mutedWordsCSV) == "" {
		return false
	}
	for _, raw := range strings.Split(mutedWordsCSV, ",") {
		word := strings.ToLower(strings.TrimSpace(raw))
		if word == "" {
			continue
		}
		if strings.Contains(cleanMsg, word) {
			return true
		}
	}
	return false
}

func (s *MuteStore) load() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
}

func (s *MuteStore) loadLocked() {
	var f muteFile
	ok, err := fsutil.ReadJSON(s.path, &f)
	if err != nil {
		slog.Warn("mute list unreadable; not saving it this session", "err", err)
		s.path = "" // saveLocked skips an empty path
		return
	}
	if !ok {
		return
	}
	for _, p := range f.Players {
		clean := strings.TrimSpace(StripFormatting(p))
		if clean == "" {
			continue
		}
		s.players[strings.ToLower(clean)] = clean
	}
}

func (s *MuteStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	players := make([]string, 0, len(s.players))
	for _, display := range s.players {
		players = append(players, display)
	}
	sort.Slice(players, func(i, j int) bool {
		return strings.ToLower(players[i]) < strings.ToLower(players[j])
	})
	return writeAtomicJSON(s.path, muteFile{Players: players})
}
