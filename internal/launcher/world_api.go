package launcher

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mcproxy/internal/hack"
	"mcproxy/internal/nav"
)

// MapPlayerMeta describes the live player pose returned by /api/map/meta.
type MapPlayerMeta struct {
	HasPosition bool    `json:"has_position"`
	X           float32 `json:"x"`
	Y           float32 `json:"y"`
	Z           float32 `json:"z"`
	Yaw         float32 `json:"yaw"`
	Dimension   int32   `json:"dimension"`
}

// MapDeathMeta describes the last recorded player death pose returned by /api/map/meta.
type MapDeathMeta struct {
	X         float32 `json:"x"`
	Y         float32 `json:"y"`
	Z         float32 `json:"z"`
	Dimension int32   `json:"dimension"`
}

// MapDeathEntry is one remembered death in /api/map/meta, newest first.
type MapDeathEntry struct {
	MapDeathMeta
	At time.Time `json:"at,omitzero"`
	// ItemsLeft is the least number of seconds the dropped items still have, 0 when they may be gone.
	// Absent when there is nothing to fetch.
	ItemsLeft *int `json:"items_left,omitempty"`
}

type deathHistory interface {
	WorldDeaths(targetID string) []nav.DeathLocation
}

type waypointUpdater interface {
	WorldUpdateWaypoint(targetID, id string, patch nav.WaypointPatch) (nav.Waypoint, error)
}

type chestForgetter interface {
	WorldForgetChest(dim, x, y, z int32) (bool, error)
}

// worldProvider is optionally implemented by RuntimeProvider (e.g. *proxy.Proxy)
// to serve waypoints, chest search, and explored map endpoints.
type worldProvider interface {
	WorldTargetID() string
	WorldWaypoints() ([]nav.Waypoint, error)
	WorldAddWaypoint(name string, x, y, z *float32, dim *int32) (nav.Waypoint, error)
	WorldRemoveWaypoint(idOrName string) (bool, error)
	WorldSearchChests(query string) ([]hack.ChestMatch, error)
	WorldMapMeta() (targetID string, player nav.Snapshot, waypoints []nav.Waypoint)
	WorldMapPNG(dim *int32, x, z *int32, width, height int, scale float64) ([]byte, error)
}

type waypointEditor interface {
	WorldRenameWaypoint(targetID, id, name string) (nav.Waypoint, error)
	WorldSelectWaypoint(targetID, id string, death bool) error
}

type beaconReporter interface {
	WorldBeaconsEnabled() bool
}

// trackingReporter names what the in-game HUD points at: a waypoint ID, "death", or "".
type trackingReporter interface {
	WorldTracking() string
}

// seedReporter gives the seed of the world you are in, 0 when the server did not send one.
type seedReporter interface {
	WorldSeed() int64
}

func (h *handler) registerWorldRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/waypoints", h.listWaypoints)
	mux.HandleFunc("POST /api/waypoints", h.mutateWaypoints)
	mux.HandleFunc("GET /api/chests", h.searchChests)
	mux.HandleFunc("POST /api/chests", h.mutateChests)
	mux.HandleFunc("GET /api/map.png", h.serveMapPNG)
	mux.HandleFunc("GET /api/map/meta", h.serveMapMeta)
	mux.HandleFunc("GET /api/map/end-cities", h.serveEndCities)
}

func (h *handler) world(w http.ResponseWriter) (worldProvider, bool) {
	p, ok := h.runtime.(worldProvider)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "World tools need the running proxy.")
	}
	return p, ok
}

func (h *handler) listWaypoints(w http.ResponseWriter, r *http.Request) {
	p, ok := h.world(w)
	if !ok {
		return
	}
	wps, err := p.WorldWaypoints()
	if err != nil {
		fail(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if wps == nil {
		wps = []nav.Waypoint{}
	}
	writeJSON(w, http.StatusOK, struct {
		TargetID  string         `json:"target_id"`
		Waypoints []nav.Waypoint `json:"waypoints"`
	}{
		TargetID:  p.WorldTargetID(),
		Waypoints: wps,
	})
}

func (h *handler) mutateWaypoints(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Action    string   `json:"action"`
		Name      *string  `json:"name"`
		ID        string   `json:"id"`
		TargetID  string   `json:"target_id"`
		X         *float32 `json:"x"`
		Y         *float32 `json:"y"`
		Z         *float32 `json:"z"`
		Dimension *int32   `json:"dimension"`
	}
	if !decode(w, r, &input) {
		fail(w, http.StatusBadRequest, "Invalid waypoint request.")
		return
	}
	p, ok := h.world(w)
	if !ok {
		return
	}
	action := strings.ToLower(strings.TrimSpace(input.Action))
	name := ""
	if input.Name != nil {
		name = *input.Name
	}
	if input.TargetID != "" && input.TargetID != p.WorldTargetID() {
		fail(w, http.StatusConflict, "Map target changed. Refresh the map and try again.")
		return
	}
	switch action {
	case "add":
		if strings.TrimSpace(name) == "" {
			fail(w, http.StatusBadRequest, "Waypoint name is required.")
			return
		}
		if (input.X != nil || input.Y != nil || input.Z != nil) && (input.X == nil || input.Y == nil || input.Z == nil) {
			fail(w, http.StatusBadRequest, "Provide x, y, and z together, or omit all three to use player position.")
			return
		}
		wp, err := p.WorldAddWaypoint(name, input.X, input.Y, input.Z, input.Dimension)
		if err != nil {
			fail(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, struct {
			OK       bool         `json:"ok"`
			Waypoint nav.Waypoint `json:"waypoint"`
		}{OK: true, Waypoint: wp})
	case "remove", "del", "delete":
		needle := strings.TrimSpace(input.ID)
		if needle == "" {
			needle = strings.TrimSpace(name)
		}
		if needle == "" {
			fail(w, http.StatusBadRequest, "Waypoint name or id is required.")
			return
		}
		removed, err := p.WorldRemoveWaypoint(needle)
		if err != nil {
			fail(w, http.StatusConflict, err.Error())
			return
		}
		if !removed {
			fail(w, http.StatusNotFound, fmt.Sprintf("Waypoint %q not found.", needle))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": true})
	case "rename", "select", "select-death":
		editor, ok := p.(waypointEditor)
		if !ok {
			fail(w, http.StatusServiceUnavailable, "Waypoint editing needs the running proxy.")
			return
		}
		if input.TargetID == "" || (action != "select-death" && strings.TrimSpace(input.ID) == "") {
			fail(w, http.StatusBadRequest, "Choose a waypoint on the current map.")
			return
		}
		if action == "rename" {
			name, err := nav.SanitizeWaypointName(name)
			if err != nil {
				fail(w, http.StatusBadRequest, "Enter a waypoint name of 1 to 40 characters.")
				return
			}
			waypoint, err := editor.WorldRenameWaypoint(input.TargetID, input.ID, name)
			if waypointEditError(w, err) {
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "waypoint": waypoint})
			return
		}
		if !waypointEditError(w, editor.WorldSelectWaypoint(input.TargetID, input.ID, action == "select-death")) {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		}
	case "update":
		updater, ok := p.(waypointUpdater)
		if !ok {
			fail(w, http.StatusServiceUnavailable, "Waypoint editing needs the running proxy.")
			return
		}
		if input.TargetID == "" || strings.TrimSpace(input.ID) == "" {
			fail(w, http.StatusBadRequest, "Choose a waypoint on the current map.")
			return
		}
		if (input.X != nil || input.Y != nil || input.Z != nil) && (input.X == nil || input.Y == nil || input.Z == nil) {
			fail(w, http.StatusBadRequest, "Provide x, y, and z together, or omit all three.")
			return
		}
		if input.Name != nil {
			if _, err := nav.SanitizeWaypointName(name); err != nil {
				fail(w, http.StatusBadRequest, "Enter a waypoint name of 1 to 40 characters.")
				return
			}
		}
		waypoint, err := updater.WorldUpdateWaypoint(input.TargetID, input.ID, nav.WaypointPatch{Name: input.Name, X: input.X, Y: input.Y, Z: input.Z, Dimension: input.Dimension})
		if !waypointEditError(w, err) {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "waypoint": waypoint})
		}
	default:
		fail(w, http.StatusBadRequest, "Action must be add, remove, rename, update, select, or select-death.")
	}
}

func waypointEditError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, nav.ErrWaypointNotFound) {
		fail(w, http.StatusNotFound, "Waypoint or death point is unavailable.")
	} else {
		fail(w, http.StatusConflict, err.Error())
	}
	return true
}

func (h *handler) searchChests(w http.ResponseWriter, r *http.Request) {
	p, ok := h.world(w)
	if !ok {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	matches, err := p.WorldSearchChests(q)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if matches == nil {
		matches = []hack.ChestMatch{}
	}
	total := 0
	for _, m := range matches {
		total += m.Count
	}
	writeJSON(w, http.StatusOK, struct {
		Query      string            `json:"query"`
		TotalCount int               `json:"total_count"`
		Containers []hack.ChestMatch `json:"containers"`
	}{
		Query:      q,
		TotalCount: total,
		Containers: matches,
	})
}

func (h *handler) mutateChests(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Action    string `json:"action"`
		Dimension *int32 `json:"dimension"`
		X         *int32 `json:"x"`
		Y         *int32 `json:"y"`
		Z         *int32 `json:"z"`
	}
	if !decode(w, r, &input) || input.Action != "forget" || input.Dimension == nil || input.X == nil || input.Y == nil || input.Z == nil {
		fail(w, http.StatusBadRequest, "Choose a container to forget.")
		return
	}
	p, ok := h.runtime.(chestForgetter)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "World tools need the running proxy.")
		return
	}
	found, err := p.WorldForgetChest(*input.Dimension, *input.X, *input.Y, *input.Z)
	switch {
	case err != nil:
		fail(w, http.StatusConflict, err.Error())
	case !found:
		fail(w, http.StatusNotFound, "That container is not in the index.")
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func (h *handler) serveMapPNG(w http.ResponseWriter, r *http.Request) {
	p, ok := h.world(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	var (
		xPtr, zPtr, dimPtr *int32
		width, height      = 256, 256
		scale              = 1.0
	)
	if raw := strings.TrimSpace(q.Get("x")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 32)
		if err != nil {
			fail(w, http.StatusBadRequest, "Invalid x coordinate.")
			return
		}
		x32 := int32(v)
		xPtr = &x32
	}
	if raw := strings.TrimSpace(q.Get("z")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 32)
		if err != nil {
			fail(w, http.StatusBadRequest, "Invalid z coordinate.")
			return
		}
		z32 := int32(v)
		zPtr = &z32
	}
	if raw := strings.TrimSpace(q.Get("dim")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 32)
		if err != nil {
			fail(w, http.StatusBadRequest, "Invalid dimension.")
			return
		}
		d32 := int32(v)
		dimPtr = &d32
	}
	if raw := strings.TrimSpace(q.Get("scale")); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v <= 0 {
			fail(w, http.StatusBadRequest, "Invalid scale.")
			return
		}
		scale = v
	}
	if raw := strings.TrimSpace(q.Get("w")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			width = v
		}
	}
	if raw := strings.TrimSpace(q.Get("h")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			height = v
		}
	}

	data, err := p.WorldMapPNG(dimPtr, xPtr, zPtr, width, height, scale)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h *handler) serveMapMeta(w http.ResponseWriter, r *http.Request) {
	p, ok := h.world(w)
	if !ok {
		return
	}
	targetID, snap, wps := p.WorldMapMeta()
	if wps == nil {
		wps = []nav.Waypoint{}
	}
	player := MapPlayerMeta{
		HasPosition: snap.HasPosition,
		X:           snap.X,
		Y:           snap.Y,
		Z:           snap.Z,
		Yaw:         snap.Yaw,
		Dimension:   snap.Dimension,
	}
	var lastDeath *MapDeathMeta
	if snap.LastDeath.Valid {
		lastDeath = &MapDeathMeta{
			X:         snap.LastDeath.X,
			Y:         snap.LastDeath.Y,
			Z:         snap.LastDeath.Z,
			Dimension: snap.LastDeath.Dimension,
		}
	}
	deaths := []MapDeathEntry{}
	if dh, ok := p.(deathHistory); ok {
		for _, d := range dh.WorldDeaths(targetID) {
			entry := MapDeathEntry{MapDeathMeta: MapDeathMeta{X: d.X, Y: d.Y, Z: d.Z, Dimension: d.Dimension}, At: d.Timestamp}
			if left, ok := d.ItemsLeft(time.Now()); ok {
				sec := int(left.Seconds())
				entry.ItemsLeft = &sec
			}
			deaths = append(deaths, entry)
		}
	}
	beacons := false
	if br, ok := p.(beaconReporter); ok {
		beacons = br.WorldBeaconsEnabled()
	}
	tracking := ""
	if tr, ok := p.(trackingReporter); ok {
		tracking = tr.WorldTracking()
	}
	var seed int64
	if sr, ok := p.(seedReporter); ok {
		seed = sr.WorldSeed()
	}
	writeJSON(w, http.StatusOK, struct {
		TargetID  string          `json:"target_id"`
		Seed      int64           `json:"seed,string,omitempty"` // a string: JavaScript numbers lose digits of it
		Player    MapPlayerMeta   `json:"player"`
		LastDeath *MapDeathMeta   `json:"last_death,omitempty"`
		Deaths    []MapDeathEntry `json:"deaths"`
		Waypoints []nav.Waypoint  `json:"waypoints"`
		Beacons   bool            `json:"beacons"`
		Tracking  string          `json:"tracking"`
	}{
		TargetID:  targetID,
		Seed:      seed,
		Player:    player,
		LastDeath: lastDeath,
		Deaths:    deaths,
		Waypoints: wps,
		Beacons:   beacons,
		Tracking:  tracking,
	})
}
