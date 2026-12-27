package config

import "fmt"

// CheckAutoPresets reports the first world or preset name SaveSettings would refuse.
func CheckAutoPresets(autoPresets map[string]string) error { return validateAutoPresets(autoPresets) }

// CheckProfiles returns a clean copy of all, or the first profile ProfileStore would refuse.
func CheckProfiles(all map[string]WorldProfile) (map[string]WorldProfile, error) {
	out := make(map[string]WorldProfile, len(all))
	for id, prof := range all {
		if err := validateTargetID(id); err != nil {
			return nil, fmt.Errorf("world %q: %w", id, err)
		}
		prof = prof.clone()
		if err := validateProfile(&prof); err != nil {
			return nil, fmt.Errorf("world %q: %w", id, err)
		}
		if prof.XrayStyle != "" {
			prof.XrayStyle = "outline" // older styles load as this one
		}
		out[id] = prof
	}
	return out, nil
}

// All returns a copy of every saved profile by target ID.
func (s *ProfileStore) All() map[string]WorldProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]WorldProfile, len(s.profiles))
	for id, prof := range s.profiles {
		out[id] = prof.clone()
	}
	return out
}

// ReplaceAll makes all the only saved profiles and persists them.
func (s *ProfileStore) ReplaceAll(all map[string]WorldProfile) error {
	next, err := CheckProfiles(all)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.profiles
	s.profiles = next
	if err := s.persistLocked(); err != nil {
		s.profiles = prev
		return err
	}
	return nil
}
