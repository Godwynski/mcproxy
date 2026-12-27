package nav

import (
	"fmt"
	"slices"
)

// All returns a copy of every world's waypoints by target ID.
func (s *WaypointStore) All() map[string][]Waypoint {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string][]Waypoint, len(s.targets))
	for id, list := range s.targets {
		out[id] = slices.Clone(list)
	}
	return out
}

// Check returns a clean copy of all, or the first thing in it this store would not hold.
func (s *WaypointStore) Check(all map[string][]Waypoint) (map[string][]Waypoint, error) {
	out := make(map[string][]Waypoint, len(all))
	for id, list := range all {
		target, err := sanitizeTargetID(id)
		if err != nil {
			return nil, fmt.Errorf("world %q: %w", id, err)
		}
		if _, twice := out[target]; twice {
			return nil, fmt.Errorf("world %q is listed twice", target)
		}
		if len(list) > s.maxPerTarget {
			return nil, fmt.Errorf("world %q has %d waypoints, the most is %d", target, len(list), s.maxPerTarget)
		}
		list = slices.Clone(list)
		for i := range list {
			wp := &list[i]
			name, err := SanitizeWaypointName(wp.Name)
			if err != nil {
				return nil, fmt.Errorf("waypoint %q: %w", wp.Name, err)
			}
			if err := checkPlace(wp.X, wp.Y, wp.Z, wp.Dimension); err != nil {
				return nil, fmt.Errorf("waypoint %q: %w", wp.Name, err)
			}
			wp.Name = name
			if wp.ID == "" {
				wp.ID = newWaypointID()
			}
		}
		if len(list) > 0 {
			out[target] = list
		}
	}
	return out, nil
}

// ReplaceAll makes all the only waypoints and saves them. Remembered deaths stay.
func (s *WaypointStore) ReplaceAll(all map[string][]Waypoint) error {
	next, err := s.Check(all)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.targets
	s.targets = next
	if err := s.saveLocked(); err != nil {
		s.targets = prev
		return err
	}
	return nil
}
