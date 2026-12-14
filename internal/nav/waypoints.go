package nav

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"mcproxy/internal/fsutil"
)

const (
	// MaxWaypointsPerTarget bounds persisted waypoints per world/Realm target.
	MaxWaypointsPerTarget = 64
	// MaxWaypointNameLength bounds sanitized waypoint label length in runes.
	MaxWaypointNameLength = 40
)

var (
	ErrInvalidTargetID      = errors.New("nav: invalid waypoint target ID")
	ErrInvalidWaypointName  = errors.New("nav: invalid waypoint name")
	ErrInvalidCoordinates   = errors.New("nav: invalid waypoint coordinates")
	ErrWaypointExists       = errors.New("nav: waypoint with that name already exists")
	ErrWaypointNotFound     = errors.New("nav: waypoint not found")
	ErrWaypointLimitReached = errors.New("nav: waypoint limit reached for target")
)

// Waypoint is an explicitly saved navigation bookmark scoped to a world/Realm target.
type Waypoint struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	X         float32   `json:"x"`
	Y         float32   `json:"y"`
	Z         float32   `json:"z"`
	Dimension int32     `json:"dimension"`
	CreatedAt time.Time `json:"created_at"`
}

// WaypointGuidance describes direction and distance from a player pose to a waypoint.
type WaypointGuidance struct {
	SameDimension bool
	Distance      float32
	Horizontal    float32
	Bearing       float32
	Cardinal      string
	Relative      string
	Arrow         string
	RelativeAngle float32
	ConvertedX    int
	ConvertedZ    int
	HasConverted  bool
}

type waypointFileData struct {
	Version    int                      `json:"version"`
	Targets    map[string][]Waypoint    `json:"targets"`
	LastDeaths map[string]DeathLocation `json:"last_deaths,omitempty"`
}

// WaypointStore persists explicitly created waypoints and last death locations scoped by target ID.
type WaypointStore struct {
	mu           sync.RWMutex
	path         string
	maxPerTarget int
	targets      map[string][]Waypoint
	lastDeaths   map[string]DeathLocation
}

// NewWaypointStore opens or initializes a JSON-backed waypoint store with the default per-target cap.
func NewWaypointStore(path string) (*WaypointStore, error) {
	return NewWaypointStoreWithLimit(path, MaxWaypointsPerTarget)
}

// NewWaypointStoreWithLimit opens or initializes a JSON-backed waypoint store with a custom per-target cap.
func NewWaypointStoreWithLimit(path string, maxPerTarget int) (*WaypointStore, error) {
	if maxPerTarget <= 0 {
		maxPerTarget = MaxWaypointsPerTarget
	}
	s := &WaypointStore{
		path:         path,
		maxPerTarget: maxPerTarget,
		targets:      make(map[string][]Waypoint),
		lastDeaths:   make(map[string]DeathLocation),
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *WaypointStore) load() error {
	if strings.TrimSpace(s.path) == "" {
		return nil
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read waypoint store: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	var parsed waypointFileData
	if err := json.Unmarshal(data, &parsed); err != nil {
		return fmt.Errorf("parse waypoint store: %w", err)
	}
	for targetID, list := range parsed.Targets {
		cleanTarget, err := sanitizeTargetID(targetID)
		if err != nil {
			continue
		}
		kept := make([]Waypoint, 0, min(len(list), s.maxPerTarget))
		for _, wp := range list {
			if len(kept) >= s.maxPerTarget {
				break
			}
			cleanName, err := SanitizeWaypointName(wp.Name)
			if err != nil || !validCoords(wp.X, wp.Y, wp.Z) {
				continue
			}
			wp.Name = cleanName
			if wp.ID == "" {
				wp.ID = newWaypointID()
			}
			kept = append(kept, wp)
		}
		if len(kept) > 0 {
			s.targets[cleanTarget] = kept
		}
	}
	for targetID, d := range parsed.LastDeaths {
		cleanTarget, err := sanitizeTargetID(targetID)
		if err != nil || !d.Valid || !validCoords(d.X, d.Y, d.Z) {
			continue
		}
		s.lastDeaths[cleanTarget] = d
	}
	return nil
}

func (s *WaypointStore) saveLocked() error {
	if strings.TrimSpace(s.path) == "" {
		return nil
	}
	payload := waypointFileData{
		Version:    1,
		Targets:    s.targets,
		LastDeaths: s.lastDeaths,
	}
	return fsutil.WriteJSONAtomic(s.path, payload, 0o600)
}

// LastDeath returns the persisted last death location for targetID, or a zero DeathLocation if none.
func (s *WaypointStore) LastDeath(targetID string) DeathLocation {
	cleanTarget, err := sanitizeTargetID(targetID)
	if err != nil {
		return DeathLocation{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastDeaths[cleanTarget]
}

// SetLastDeath persists the last death location for targetID without altering saved waypoints.
func (s *WaypointStore) SetLastDeath(targetID string, d DeathLocation) error {
	if !d.Valid {
		return nil
	}
	cleanTarget, err := sanitizeTargetID(targetID)
	if err != nil {
		return err
	}
	if !validCoords(d.X, d.Y, d.Z) {
		return ErrInvalidCoordinates
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, had := s.lastDeaths[cleanTarget]
	s.lastDeaths[cleanTarget] = d
	if err := s.saveLocked(); err != nil {
		if had {
			s.lastDeaths[cleanTarget] = prev
		} else {
			delete(s.lastDeaths, cleanTarget)
		}
		return err
	}
	return nil
}

// SanitizeWaypointName trims whitespace and enforces non-empty, <=40 rune, no-control-char labels.
func SanitizeWaypointName(name string) (string, error) {
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", ErrInvalidWaypointName
		}
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", ErrInvalidWaypointName
	}
	if utf8.RuneCountInString(trimmed) > MaxWaypointNameLength {
		return "", ErrInvalidWaypointName
	}
	return trimmed, nil
}

func sanitizeTargetID(targetID string) (string, error) {
	for _, r := range targetID {
		if unicode.IsControl(r) {
			return "", ErrInvalidTargetID
		}
	}
	trimmed := strings.TrimSpace(targetID)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > 128 {
		return "", ErrInvalidTargetID
	}
	return trimmed, nil
}

func validCoords(x, y, z float32) bool {
	for _, v := range []float64{float64(x), float64(y), float64(z)} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

func newWaypointID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("wp-%d", time.Now().UnixNano())
	}
	return "wp-" + hex.EncodeToString(b[:])
}

// Add saves a new explicit waypoint scoped to targetID and persists the store atomically.
func (s *WaypointStore) Add(targetID, name string, x, y, z float32, dimension int32) (Waypoint, error) {
	cleanTarget, err := sanitizeTargetID(targetID)
	if err != nil {
		return Waypoint{}, err
	}
	cleanName, err := SanitizeWaypointName(name)
	if err != nil {
		return Waypoint{}, err
	}
	if !validCoords(x, y, z) {
		return Waypoint{}, ErrInvalidCoordinates
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	existing := s.targets[cleanTarget]
	if len(existing) >= s.maxPerTarget {
		return Waypoint{}, ErrWaypointLimitReached
	}
	for _, wp := range existing {
		if strings.EqualFold(wp.Name, cleanName) {
			return Waypoint{}, ErrWaypointExists
		}
	}

	wp := Waypoint{
		ID:        newWaypointID(),
		Name:      cleanName,
		X:         x,
		Y:         y,
		Z:         z,
		Dimension: dimension,
		CreatedAt: time.Now().UTC(),
	}

	prev := existing
	next := make([]Waypoint, len(existing)+1)
	copy(next, existing)
	next[len(existing)] = wp
	s.targets[cleanTarget] = next

	if err := s.saveLocked(); err != nil {
		if len(prev) == 0 {
			delete(s.targets, cleanTarget)
		} else {
			s.targets[cleanTarget] = prev
		}
		return Waypoint{}, err
	}
	return wp, nil
}

// Remove deletes a waypoint matching ID or case-insensitive name within targetID.
func (s *WaypointStore) Remove(targetID, idOrName string) (bool, error) {
	cleanTarget, err := sanitizeTargetID(targetID)
	if err != nil {
		return false, err
	}
	needle := strings.TrimSpace(idOrName)
	if needle == "" {
		return false, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	existing := s.targets[cleanTarget]
	idx := -1
	for i, wp := range existing {
		if wp.ID == needle || strings.EqualFold(wp.Name, needle) {
			idx = i
			break
		}
	}
	if idx == -1 {
		return false, nil
	}

	prev := existing
	next := make([]Waypoint, 0, len(existing)-1)
	next = append(next, existing[:idx]...)
	next = append(next, existing[idx+1:]...)
	if len(next) == 0 {
		delete(s.targets, cleanTarget)
	} else {
		s.targets[cleanTarget] = next
	}

	if err := s.saveLocked(); err != nil {
		s.targets[cleanTarget] = prev
		return false, err
	}
	return true, nil
}

// Rename changes a waypoint label without replacing its ID, position, or creation time.
func (s *WaypointStore) Rename(targetID, idOrName, name string) (Waypoint, error) {
	target, err := sanitizeTargetID(targetID)
	if err != nil {
		return Waypoint{}, err
	}
	name, err = SanitizeWaypointName(name)
	if err != nil {
		return Waypoint{}, err
	}
	needle := strings.TrimSpace(idOrName)
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.targets[target]
	index := -1
	for i, wp := range list {
		if wp.ID == needle || (index < 0 && strings.EqualFold(wp.Name, needle)) {
			index = i
		}
	}
	if index < 0 {
		return Waypoint{}, ErrWaypointNotFound
	}
	for i, wp := range list {
		if i != index && strings.EqualFold(wp.Name, name) {
			return Waypoint{}, ErrWaypointExists
		}
	}
	prev := list[index]
	if prev.Name == name {
		return prev, nil
	}
	list[index].Name = name
	if err := s.saveLocked(); err != nil {
		list[index] = prev
		return Waypoint{}, err
	}
	return list[index], nil
}

// List returns a copy of all waypoints saved for targetID.
func (s *WaypointStore) List(targetID string) []Waypoint {
	cleanTarget, err := sanitizeTargetID(targetID)
	if err != nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	src := s.targets[cleanTarget]
	if len(src) == 0 {
		return nil
	}
	out := make([]Waypoint, len(src))
	copy(out, src)
	return out
}

// ListInDimension returns a copy of waypoints for targetID matching dim.
func (s *WaypointStore) ListInDimension(targetID string, dim int32) []Waypoint {
	cleanTarget, err := sanitizeTargetID(targetID)
	if err != nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	src := s.targets[cleanTarget]
	var out []Waypoint
	for _, wp := range src {
		if wp.Dimension == dim {
			out = append(out, wp)
		}
	}
	return out
}

// Find looks up a waypoint by ID or case-insensitive name within targetID.
func (s *WaypointStore) Find(targetID, name string) (Waypoint, bool) {
	cleanTarget, err := sanitizeTargetID(targetID)
	if err != nil {
		return Waypoint{}, false
	}
	needle := strings.TrimSpace(name)
	if needle == "" {
		return Waypoint{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, wp := range s.targets[cleanTarget] {
		if wp.ID == needle || strings.EqualFold(wp.Name, needle) {
			return wp, true
		}
	}
	return Waypoint{}, false
}

// Dir returns the directory containing the waypoint store file, or "" for in-memory stores.
func (s *WaypointStore) Dir() string {
	if s == nil || strings.TrimSpace(s.path) == "" {
		return ""
	}
	return filepath.Dir(s.path)
}

// NearEntry pairs a waypoint with its computed guidance from a reference pose.
type NearEntry struct {
	Waypoint Waypoint
	Guidance WaypointGuidance
}

// Nearest returns up to limit waypoints in targetID and dim sorted by 3D distance ascending.
func (s *WaypointStore) Nearest(targetID string, x, y, z, yaw float32, dim int32, limit int) []NearEntry {
	if limit <= 0 {
		limit = 5
	}
	wps := s.ListInDimension(targetID, dim)
	if len(wps) == 0 {
		return nil
	}
	out := make([]NearEntry, 0, len(wps))
	for _, wp := range wps {
		out = append(out, NearEntry{
			Waypoint: wp,
			Guidance: Guidance(x, y, z, yaw, dim, wp),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Guidance.Distance != out[j].Guidance.Distance {
			return out[i].Guidance.Distance < out[j].Guidance.Distance
		}
		return strings.ToLower(out[i].Waypoint.Name) < strings.ToLower(out[j].Waypoint.Name)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

type waypointExportData struct {
	Version   int        `json:"version"`
	Target    string     `json:"target,omitempty"`
	Waypoints []Waypoint `json:"waypoints"`
}

// ResolveDataFile resolves name strictly inside dataDir/exports, rejecting path traversal and adding
// .json if omitted. The subfolder keeps an export named "waypoints" or "hacks" off the live data files.
func ResolveDataFile(dataDir, name string) (string, error) {
	if strings.TrimSpace(dataDir) == "" {
		return "", errors.New("nav: data directory unavailable")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("nav: filename is required")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", errors.New("nav: invalid filename")
		}
	}
	if filepath.IsAbs(name) || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return "", errors.New("nav: filename must be a plain name inside the data directory")
	}
	if !strings.HasSuffix(strings.ToLower(name), ".json") {
		name += ".json"
	}
	absDir, err := filepath.Abs(filepath.Join(dataDir, "exports"))
	if err != nil {
		return "", err
	}
	full := filepath.Join(absDir, name)
	if filepath.Dir(full) != absDir {
		return "", errors.New("nav: filename escapes data directory")
	}
	return full, nil
}

// Export writes targetID's waypoints atomically as JSON to filePath and returns the count written.
func (s *WaypointStore) Export(targetID, filePath string) (int, error) {
	cleanTarget, err := sanitizeTargetID(targetID)
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(filePath) == "" {
		return 0, errors.New("nav: export path is empty")
	}
	wps := s.List(cleanTarget)
	if wps == nil {
		wps = []Waypoint{}
	}
	payload := waypointExportData{
		Version:   1,
		Target:    cleanTarget,
		Waypoints: wps,
	}
	if err := fsutil.WriteJSONAtomic(filePath, payload, 0o600); err != nil {
		return 0, fmt.Errorf("write waypoint export: %w", err)
	}
	return len(wps), nil
}

// Import reads waypoints from a JSON export file (or raw waypoint array) into targetID,
// skipping duplicates and invalid entries while respecting the per-target cap.
func (s *WaypointStore) Import(targetID, filePath string) (added int, skipped int, err error) {
	cleanTarget, err := sanitizeTargetID(targetID)
	if err != nil {
		return 0, 0, err
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		return 0, 0, fmt.Errorf("read waypoint import: %w", err)
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return 0, 0, errors.New("parse waypoint import: empty file")
	}

	var incoming []Waypoint
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal(data, &incoming); err != nil {
			return 0, 0, fmt.Errorf("parse waypoint import: %w", err)
		}
	} else {
		var exp struct {
			Version   int                   `json:"version"`
			Waypoints []Waypoint            `json:"waypoints"`
			Targets   map[string][]Waypoint `json:"targets"`
		}
		if err := json.Unmarshal(data, &exp); err != nil {
			return 0, 0, fmt.Errorf("parse waypoint import: %w", err)
		}
		switch {
		case exp.Waypoints != nil:
			incoming = exp.Waypoints
		case len(exp.Targets) > 0:
			if list, ok := exp.Targets[cleanTarget]; ok {
				incoming = list
			} else {
				for _, list := range exp.Targets {
					incoming = append(incoming, list...)
				}
			}
		default:
			return 0, 0, errors.New("parse waypoint import: missing waypoints field")
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	existing := s.targets[cleanTarget]
	next := make([]Waypoint, len(existing), min(len(existing)+len(incoming), s.maxPerTarget))
	copy(next, existing)

	hasName := func(name string) bool {
		for _, wp := range next {
			if strings.EqualFold(wp.Name, name) {
				return true
			}
		}
		return false
	}

	for _, wp := range incoming {
		if len(next) >= s.maxPerTarget {
			skipped++
			continue
		}
		cleanName, nerr := SanitizeWaypointName(wp.Name)
		if nerr != nil || !validCoords(wp.X, wp.Y, wp.Z) || hasName(cleanName) {
			skipped++
			continue
		}
		wp.Name = cleanName
		wp.ID = newWaypointID()
		if wp.CreatedAt.IsZero() {
			wp.CreatedAt = time.Now().UTC()
		}
		next = append(next, wp)
		added++
	}

	if added == 0 {
		return 0, skipped, nil
	}

	prev := existing
	s.targets[cleanTarget] = next
	if err := s.saveLocked(); err != nil {
		if len(prev) == 0 {
			delete(s.targets, cleanTarget)
		} else {
			s.targets[cleanTarget] = prev
		}
		return 0, 0, err
	}
	return added, skipped, nil
}

// Guidance computes bearing, relative direction, and distance to wp when dimensions match.
// For Overworld <-> Nether mismatches it populates ConvertedX/ConvertedZ only; End never converts.
func Guidance(fromX, fromY, fromZ, yaw float32, fromDim int32, wp Waypoint) WaypointGuidance {
	if fromDim != wp.Dimension {
		g := WaypointGuidance{SameDimension: false}
		if (fromDim == DimensionOverworld && wp.Dimension == DimensionNether) ||
			(fromDim == DimensionNether && wp.Dimension == DimensionOverworld) {
			cx, cz, _, ok := ConvertCoords(wp.X, wp.Z, wp.Dimension)
			g.ConvertedX = cx
			g.ConvertedZ = cz
			g.HasConverted = ok
		}
		return g
	}

	dx := float64(wp.X - fromX)
	dy := float64(wp.Y - fromY)
	dz := float64(wp.Z - fromZ)

	horiz := math.Hypot(dx, dz)
	dist := math.Sqrt(dx*dx + dy*dy + dz*dz)

	if horiz < 1e-4 {
		normYaw := NormalizeYaw(yaw)
		return WaypointGuidance{
			SameDimension: true,
			Distance:      float32(dist),
			Horizontal:    0,
			Bearing:       normYaw,
			Cardinal:      CardinalHeading(normYaw),
			Relative:      "Ahead",
			Arrow:         "↑",
			RelativeAngle: 0,
		}
	}

	bearingDeg := math.Atan2(-dx, dz) * 180.0 / math.Pi
	bearing := NormalizeYaw(float32(bearingDeg))
	rel := normalizeSigned180(float64(bearing) - float64(NormalizeYaw(yaw)))
	relText, arrow := relativeDirection(rel)

	return WaypointGuidance{
		SameDimension: true,
		Distance:      float32(dist),
		Horizontal:    float32(horiz),
		Bearing:       bearing,
		Cardinal:      CardinalHeading(bearing),
		Relative:      relText,
		Arrow:         arrow,
		RelativeAngle: float32(rel),
	}
}

func normalizeSigned180(deg float64) float64 {
	d := math.Mod(deg+180.0, 360.0)
	if d < 0 {
		d += 360.0
	}
	d -= 180.0
	if d <= -180.0 {
		d += 360.0
	}
	return d
}

func relativeDirection(relDeg float64) (text, arrow string) {
	switch {
	case relDeg >= -45.0 && relDeg <= 45.0:
		return "Ahead", "↑"
	case relDeg > 45.0 && relDeg < 135.0:
		return "Right", "→"
	case relDeg < -45.0 && relDeg > -135.0:
		return "Left", "←"
	default:
		return "Behind", "↓"
	}
}
