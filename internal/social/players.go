package social

import (
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"mcproxy/internal/fsutil"
)

// PlayerEntry is the minimal PlayerList entry fields needed for join/leave tracking.
type PlayerEntry struct {
	ActionType byte
	UUID       string
	UniqueID   int64
	Name       string
	XUID       string
}

const (
	ActionAdd    byte = 0
	ActionRemove byte = 1
)

// PlayerRecord is a snapshot of one player's online and last-seen state.
type PlayerRecord struct {
	UUID      string    `json:"uuid,omitempty"`
	Name      string    `json:"name"`
	XUID      string    `json:"xuid,omitempty"`
	Online    bool      `json:"online"`
	InRange   bool      `json:"in_range"`
	Friend    bool      `json:"friend"`
	FirstSeen time.Time `json:"first_seen,omitempty"`
	LastSeen  time.Time `json:"last_seen"`
	JoinedAt  time.Time `json:"joined_at,omitempty"`
}

type seenFile struct {
	Players map[string]*PlayerRecord `json:"players"`
}

// activeTrackers lets LoadPersistedPlayers flush a live debounced tracker for the same path
// before reading from disk, without putting file I/O on the packet path.
var (
	activeTrackersMu sync.Mutex
	activeTrackers   = map[string]*PlayerTracker{}
)

func trackerPathKey(path string) string {
	if path == "" {
		return ""
	}
	k := filepath.Clean(path)
	if abs, err := filepath.Abs(k); err == nil {
		return abs
	}
	return k
}

// PlayerTracker tracks online Realm players, render-range presence, and persisted last-seen times.
type PlayerTracker struct {
	mu      sync.RWMutex
	now     func() time.Time
	path    string
	online  map[string]*PlayerRecord // keyed by UUID
	inRange map[int64]string         // EntityUniqueID -> username
	seen    map[string]*PlayerRecord // keyed by lowercase username
	dirty   bool
	flusher *fsutil.Debouncer
}

// NewPlayerTracker creates a PlayerTracker backed by path (empty disables disk persistence).
func NewPlayerTracker(path string, now func() time.Time) *PlayerTracker {
	return newPlayerTrackerWithDelay(path, now, fsutil.DefaultFlushDelay)
}

func newPlayerTrackerWithDelay(path string, now func() time.Time, flushDelay time.Duration) *PlayerTracker {
	if now == nil {
		now = time.Now
	}
	t := &PlayerTracker{
		now:     now,
		path:    path,
		online:  map[string]*PlayerRecord{},
		inRange: map[int64]string{},
		seen:    map[string]*PlayerRecord{},
	}
	t.flusher = fsutil.NewDebouncer(flushDelay, t.flushToDisk)
	t.registerPath(path)
	t.load()
	return t
}

func (t *PlayerTracker) registerPath(path string) {
	if k := trackerPathKey(path); k != "" {
		activeTrackersMu.Lock()
		activeTrackers[k] = t
		activeTrackersMu.Unlock()
	}
}

func (t *PlayerTracker) unregisterPath(path string) {
	if k := trackerPathKey(path); k != "" {
		activeTrackersMu.Lock()
		if activeTrackers[k] == t {
			delete(activeTrackers, k)
		}
		activeTrackersMu.Unlock()
	}
}

// SetPath updates the persistence path and merges any previously saved records from disk.
func (t *PlayerTracker) SetPath(path string) {
	_ = t.Flush()
	t.mu.Lock()
	oldPath := t.path
	t.path = path
	t.loadLocked()
	t.mu.Unlock()
	if oldPath != path {
		t.unregisterPath(oldPath)
		t.registerPath(path)
	}
}

// ApplyPlayerList diffs a batch of PlayerList entries and returns newly joined and left players.
func (t *PlayerTracker) ApplyPlayerList(entries []PlayerEntry, selfName string) (joined, left []PlayerRecord) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now().UTC()
	changed := false

	for _, e := range entries {
		switch e.ActionType {
		case ActionAdd:
			name := strings.TrimSpace(StripFormatting(e.Name))
			if name == "" || e.UUID == "" {
				continue
			}
			if selfName != "" && strings.EqualFold(name, StripFormatting(selfName)) {
				continue
			}
			key := strings.ToLower(name)
			rec, exists := t.seen[key]
			if !exists {
				rec = &PlayerRecord{
					Name:      name,
					FirstSeen: now,
				}
				t.seen[key] = rec
			}
			rec.UUID = e.UUID
			rec.Name = name
			if e.XUID != "" {
				rec.XUID = e.XUID
			}
			rec.LastSeen = now
			if _, wasOnline := t.online[e.UUID]; !wasOnline {
				rec.Online = true
				rec.JoinedAt = now
				t.online[e.UUID] = rec
				joined = append(joined, *rec)
				changed = true
			} else {
				rec.Online = true
				t.online[e.UUID] = rec
			}

		case ActionRemove:
			if e.UUID == "" {
				continue
			}
			rec, wasOnline := t.online[e.UUID]
			if !wasOnline {
				continue
			}
			delete(t.online, e.UUID)
			rec.Online = false
			rec.InRange = false
			rec.LastSeen = now
			left = append(left, *rec)
			changed = true
		}
	}

	if changed {
		t.markDirtyLocked()
	}
	return joined, left
}

// EnterRange marks a player entity as inside render range. Returns true if newly entered.
func (t *PlayerTracker) EnterRange(uniqueID int64, name, selfName string) bool {
	name = strings.TrimSpace(StripFormatting(name))
	if name == "" {
		return false
	}
	if selfName != "" && strings.EqualFold(name, StripFormatting(selfName)) {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, already := t.inRange[uniqueID]; already {
		return false
	}
	now := t.now().UTC()
	t.inRange[uniqueID] = name
	key := strings.ToLower(name)
	rec, ok := t.seen[key]
	if !ok {
		rec = &PlayerRecord{Name: name, FirstSeen: now}
		t.seen[key] = rec
	}
	rec.InRange = true
	rec.LastSeen = now
	t.markDirtyLocked()
	return true
}

// LeaveRange removes a player entity from render range. Returns the player name and true if tracked.
func (t *PlayerTracker) LeaveRange(uniqueID int64) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	name, ok := t.inRange[uniqueID]
	if !ok {
		return "", false
	}
	delete(t.inRange, uniqueID)
	if rec, exists := t.seen[strings.ToLower(name)]; exists {
		rec.InRange = false
		rec.LastSeen = t.now().UTC()
	}
	return name, true
}

// ClearRange clears render-range state (e.g. on dimension change or module disable).
func (t *PlayerTracker) ClearRange() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, name := range t.inRange {
		if rec, ok := t.seen[strings.ToLower(name)]; ok {
			rec.InRange = false
		}
	}
	clear(t.inRange)
}

// Online returns currently online players sorted alphabetically (case-insensitive).
func (t *PlayerTracker) Online(isFriend func(string) bool) []PlayerRecord {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]PlayerRecord, 0, len(t.online))
	for _, rec := range t.online {
		cp := *rec
		cp.Online = true
		if isFriend != nil {
			cp.Friend = isFriend(cp.Name)
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// Seen looks up a player by name (case-insensitive).
func (t *PlayerTracker) Seen(name string, isFriend func(string) bool) (PlayerRecord, bool) {
	key := strings.ToLower(strings.TrimSpace(StripFormatting(name)))
	if key == "" {
		return PlayerRecord{}, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	rec, ok := t.seen[key]
	if !ok {
		return PlayerRecord{}, false
	}
	cp := *rec
	if isFriend != nil {
		cp.Friend = isFriend(cp.Name)
	}
	return cp, true
}

// Snapshot returns all known players: online first (A-Z), then offline (most recently seen first).
func (t *PlayerTracker) Snapshot(isFriend func(string) bool) []PlayerRecord {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]PlayerRecord, 0, len(t.seen))
	for _, rec := range t.seen {
		cp := *rec
		if isFriend != nil {
			cp.Friend = isFriend(cp.Name)
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Online != out[j].Online {
			return out[i].Online
		}
		if out[i].Online {
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		}
		if !out[i].LastSeen.Equal(out[j].LastSeen) {
			return out[i].LastSeen.After(out[j].LastSeen)
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// LoadPersistedPlayers reads persisted last-seen records from path without modifying disk
// (flushing any active debounced tracker for the same path first).
func LoadPersistedPlayers(path string, isFriend func(string) bool) []PlayerRecord {
	if k := trackerPathKey(path); k != "" {
		activeTrackersMu.Lock()
		live := activeTrackers[k]
		activeTrackersMu.Unlock()
		if live != nil {
			_ = live.Flush()
		}
	}
	t := &PlayerTracker{
		now:     time.Now,
		path:    path,
		online:  map[string]*PlayerRecord{},
		inRange: map[int64]string{},
		seen:    map[string]*PlayerRecord{},
	}
	t.load()
	return t.Snapshot(isFriend)
}

func (t *PlayerTracker) markDirtyLocked() {
	if t.path == "" {
		return
	}
	t.dirty = true
	if t.flusher != nil {
		t.flusher.Trigger()
	}
}

// Flush immediately persists any pending dirty state to disk.
func (t *PlayerTracker) Flush() error {
	if t.flusher == nil {
		return nil
	}
	return t.flusher.Flush()
}

// Close flushes pending state and stops the background flusher.
func (t *PlayerTracker) Close() error {
	var err error
	if t.flusher != nil {
		err = t.flusher.Stop()
	}
	t.mu.RLock()
	p := t.path
	t.mu.RUnlock()
	t.unregisterPath(p)
	return err
}

func (t *PlayerTracker) flushToDisk() error {
	t.mu.Lock()
	if t.path == "" || !t.dirty {
		t.mu.Unlock()
		return nil
	}
	path := t.path
	out := make(map[string]*PlayerRecord, len(t.seen))
	for k, rec := range t.seen {
		cp := *rec
		cp.Online = false
		cp.InRange = false
		out[k] = &cp
	}
	t.dirty = false
	t.mu.Unlock()

	if err := writeAtomicJSON(path, seenFile{Players: out}); err != nil {
		t.mu.Lock()
		t.dirty = true // keep the changes so the next flush retries them
		t.mu.Unlock()
		return err
	}
	return nil
}

func (t *PlayerTracker) load() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.loadLocked()
}

func (t *PlayerTracker) loadLocked() {
	var f seenFile
	ok, err := fsutil.ReadJSON(t.path, &f)
	if err != nil {
		slog.Warn("seen players unreadable; not saving them this session", "err", err)
		t.path = "" // flushes skip an empty path
		return
	}
	if !ok {
		return
	}
	for k, rec := range f.Players {
		if rec == nil || rec.Name == "" {
			continue
		}
		key := strings.ToLower(k)
		if _, exists := t.seen[key]; !exists {
			cp := *rec
			cp.Online = false
			cp.InRange = false
			t.seen[key] = &cp
		}
	}
}
