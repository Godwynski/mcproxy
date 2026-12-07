package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var (
	ErrInvalidTargetID = errors.New("invalid target ID")
	ErrInvalidProfile  = errors.New("invalid world profile")
	ErrProfileNotFound = errors.New("source profile not found")
)

// WorldProfile stores saved per-world/per-Realm module preferences.
// Session-only toggles stay separate until explicitly saved.
type WorldProfile struct {
	XrayPreset       string          `json:"xray_preset"`
	XrayOres         map[string]bool `json:"xray_ores,omitempty"`
	XrayStyle        string          `json:"xray_style,omitempty"`
	XrayThroughWalls *bool           `json:"xray_through_walls,omitempty"`
	Coordinates      *bool           `json:"coordinates,omitempty"`
	Daylight         bool            `json:"daylight"`
	ClearWeather     bool            `json:"clear_weather"`
	NightVision      bool            `json:"night_vision"`
	HUD              bool            `json:"hud"`
	Favorites        []string        `json:"favorites,omitempty"`
}

// XrayStyleOrDefault returns the saved X-ray visual style, defaulting to "both".
func (p WorldProfile) XrayStyleOrDefault() string {
	return "outline" // glass X-ray was removed; frames are the only style
}

// ThroughWallsEnabled reports whether through-walls X-ray mode should be enabled
// for this profile, defaulting to true when unset.
func (p WorldProfile) ThroughWallsEnabled() bool {
	if p.XrayThroughWalls == nil {
		return true
	}
	return *p.XrayThroughWalls
}

// DefaultProfile returns predictable, safe default preferences for a world.
func DefaultProfile() WorldProfile {
	return WorldProfile{XrayPreset: "all", XrayStyle: "outline"}
}

func (p WorldProfile) clone() WorldProfile {
	out := p
	if p.XrayOres != nil {
		out.XrayOres = maps.Clone(p.XrayOres)
	}
	if p.XrayThroughWalls != nil {
		v := *p.XrayThroughWalls
		out.XrayThroughWalls = &v
	}
	if p.Coordinates != nil {
		v := *p.Coordinates
		out.Coordinates = &v
	}
	if len(p.Favorites) > 0 {
		out.Favorites = append([]string(nil), p.Favorites...)
	} else {
		out.Favorites = nil
	}
	return out
}

func validateTargetID(targetID string) error {
	trimmed := strings.TrimSpace(targetID)
	if trimmed == "" || trimmed != targetID || len(trimmed) > 128 {
		return ErrInvalidTargetID
	}
	if strings.Contains(trimmed, "..") {
		return ErrInvalidTargetID
	}
	for _, r := range trimmed {
		if r < 0x21 || r == 0x7f {
			return ErrInvalidTargetID
		}
	}
	return nil
}

func validateProfile(p *WorldProfile) error {
	if p.XrayPreset == "" {
		p.XrayPreset = "all"
	}
	switch p.XrayPreset {
	case "all", "overworld", "nether", "custom":
	default:
		return fmt.Errorf("%w: unknown xray preset %q", ErrInvalidProfile, p.XrayPreset)
	}
	switch p.XrayStyle {
	case "", "both", "outline", "glass":
	default:
		return fmt.Errorf("%w: unknown xray style %q", ErrInvalidProfile, p.XrayStyle)
	}
	seen := make(map[string]bool, len(p.Favorites))
	cleanFavs := make([]string, 0, len(p.Favorites))
	for _, id := range p.Favorites {
		id = strings.TrimSpace(id)
		if id == "" || len(id) > 64 || seen[id] {
			continue
		}
		seen[id] = true
		cleanFavs = append(cleanFavs, id)
	}
	p.Favorites = cleanFavs
	return nil
}

type profileFile struct {
	Version  int                     `json:"version"`
	Profiles map[string]WorldProfile `json:"profiles"`
}

// ProfileStore persists WorldProfile records keyed by stable target ID.
type ProfileStore struct {
	mu       sync.RWMutex
	path     string
	profiles map[string]WorldProfile
}

// OpenProfileStore loads profiles from path (or creates an empty store if missing).
// An empty path creates an in-memory store.
func OpenProfileStore(path string) (*ProfileStore, error) {
	s := &ProfileStore{path: path, profiles: make(map[string]WorldProfile)}
	if path == "" {
		return s, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read profiles: %w", err)
	}
	var doc profileFile
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse profiles: %w", err)
	}
	for targetID, prof := range doc.Profiles {
		if err := validateTargetID(targetID); err != nil {
			return nil, fmt.Errorf("profile %q: %w", targetID, err)
		}
		if err := validateProfile(&prof); err != nil {
			return nil, fmt.Errorf("profile %q: %w", targetID, err)
		}
		s.profiles[targetID] = prof.clone()
	}
	return s, nil
}

// Get returns a defensive copy of the saved profile for targetID, or DefaultProfile if none exists.
func (s *ProfileStore) Get(targetID string) WorldProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if p, ok := s.profiles[targetID]; ok {
		return p.clone()
	}
	return DefaultProfile()
}

// Has reports whether a saved profile exists for targetID.
func (s *ProfileStore) Has(targetID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.profiles[targetID]
	return ok
}

// ListIDs returns all target IDs with saved profiles.
func (s *ProfileStore) ListIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make([]string, 0, len(s.profiles))
	for id := range s.profiles {
		ids = append(ids, id)
	}
	return ids
}

// Save validates and persists profile under targetID.
func (s *ProfileStore) Save(targetID string, profile WorldProfile) error {
	if err := validateTargetID(targetID); err != nil {
		return err
	}
	clean := profile.clone()
	if err := validateProfile(&clean); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, had := s.profiles[targetID]
	s.profiles[targetID] = clean
	if err := s.persistLocked(); err != nil {
		if had {
			s.profiles[targetID] = prev
		} else {
			delete(s.profiles, targetID)
		}
		return err
	}
	return nil
}

// Copy explicitly copies a saved profile from one target ID to another.
func (s *ProfileStore) Copy(fromTargetID, toTargetID string) error {
	if err := validateTargetID(fromTargetID); err != nil {
		return err
	}
	if err := validateTargetID(toTargetID); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	src, ok := s.profiles[fromTargetID]
	if !ok {
		return fmt.Errorf("%w: %s", ErrProfileNotFound, fromTargetID)
	}
	prev, had := s.profiles[toTargetID]
	s.profiles[toTargetID] = src.clone()
	if err := s.persistLocked(); err != nil {
		if had {
			s.profiles[toTargetID] = prev
		} else {
			delete(s.profiles, toTargetID)
		}
		return err
	}
	return nil
}

func (s *ProfileStore) persistLocked() error {
	if s.path == "" {
		return nil
	}
	if dir := filepath.Dir(s.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create profile dir: %w", err)
		}
	}
	doc := profileFile{Version: 1, Profiles: s.profiles}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("encode profiles: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write temp profiles: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("commit profiles: %w", err)
	}
	return nil
}
