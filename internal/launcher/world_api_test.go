package launcher

import (
	"bytes"
	"encoding/json"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/hack"
	"mcproxy/internal/nav"
	"mcproxy/internal/proxy"
	"mcproxy/internal/worldmap"
	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var _ worldProvider = (*proxy.Proxy)(nil)

type noopHackCtx struct{}

func (noopHackCtx) SendToServer(packet.Packet) error { return nil }
func (noopHackCtx) SendToClient(packet.Packet) error { return nil }
func (noopHackCtx) Say(string) error                 { return nil }

type worldFixtureRuntime struct {
	fixtureRuntime
	targetID string
	store    *nav.WaypointStore
	chests   *hack.ChestIndex
	wm       *worldmap.WorldMap
	player   nav.Snapshot
}

func (f *worldFixtureRuntime) WorldTargetID() string { return f.targetID }

func (f *worldFixtureRuntime) WorldWaypoints() ([]nav.Waypoint, error) {
	return f.store.List(f.targetID), nil
}

func (f *worldFixtureRuntime) WorldAddWaypoint(name string, x, y, z *float32, dim *int32) (nav.Waypoint, error) {
	wx, wy, wz, wdim := f.player.X, f.player.Y, f.player.Z, f.player.Dimension
	if x != nil && y != nil && z != nil {
		wx, wy, wz = *x, *y, *z
	}
	if dim != nil {
		wdim = *dim
	}
	return f.store.Add(f.targetID, name, wx, wy, wz, wdim)
}

func (f *worldFixtureRuntime) WorldRemoveWaypoint(idOrName string) (bool, error) {
	return f.store.Remove(f.targetID, idOrName)
}

type waypointEditorFixture struct {
	*worldFixtureRuntime
	selected string
	seed     int64
}

func (f *waypointEditorFixture) WorldRenameWaypoint(target, id, name string) (nav.Waypoint, error) {
	return f.store.Rename(target, id, name)
}

func (f *waypointEditorFixture) WorldSelectWaypoint(target, id string, death bool) error {
	if !death {
		if _, ok := f.store.Find(target, id); !ok {
			return nav.ErrWaypointNotFound
		}
	}
	if death {
		id = "death"
	}
	f.selected = id
	return nil
}

func (f *waypointEditorFixture) WorldTracking() string { return f.selected }
func (f *waypointEditorFixture) WorldSeed() int64      { return f.seed }

func TestWaypointEditingKeepsIdentityAndRespectsTargetAndOrigin(t *testing.T) {
	const local = "http://127.0.0.1:8787"
	store, err := nav.NewWaypointStoreWithLimit("", 2)
	if err != nil {
		t.Fatal(err)
	}
	wp, err := store.Add("realm:1", "Home", 1, 64, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add("realm:1", "Cave", 4, 64, 6, 0); err != nil {
		t.Fatal(err)
	}
	rt := &waypointEditorFixture{worldFixtureRuntime: &worldFixtureRuntime{targetID: "realm:1", store: store}}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, origin, body string
		status             int
	}{
		{"external origin", "https://outside.example", `{"action":"rename","target_id":"realm:1","id":"Home","name":"Village"}`, http.StatusForbidden},
		{"stale map", local, `{"action":"rename","target_id":"realm:2","id":"Home","name":"Village"}`, http.StatusConflict},
		{"empty name", local, `{"action":"rename","target_id":"realm:1","id":"Home","name":" "}`, http.StatusBadRequest},
		{"duplicate", local, `{"action":"rename","target_id":"realm:1","id":"Home","name":"cave"}`, http.StatusConflict},
		{"missing waypoint", local, `{"action":"select","target_id":"realm:1","id":"absent"}`, http.StatusNotFound},
		{"case change at capacity", local, `{"action":"rename","target_id":"realm:1","id":"Home","name":"HOME"}`, http.StatusOK},
		{"saved waypoint", local, `{"action":"select","target_id":"realm:1","id":"HOME"}`, http.StatusOK},
		{"death location", local, `{"action":"select-death","target_id":"realm:1"}`, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := postJSON(h, "/api/waypoints", tc.origin, tc.body)
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.status, w.Body.String())
			}
		})
	}
	renamed, ok := store.Find("realm:1", wp.ID)
	if !ok || renamed.Name != "HOME" || renamed.X != wp.X || renamed.CreatedAt != wp.CreatedAt || len(store.List("realm:1")) != 2 {
		t.Fatalf("rename changed identity or position: %+v", renamed)
	}
	if rt.selected != "death" {
		t.Fatalf("death location was not selected: %q", rt.selected)
	}
	req := httptest.NewRequest(http.MethodGet, local+"/api/map/meta", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var meta struct {
		Tracking string `json:"tracking"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil || meta.Tracking != "death" {
		t.Fatalf("map meta should say what the HUD tracks: %q %v", meta.Tracking, err)
	}
	// The seed keeps every digit as text, and is left out when the server sent none.
	if strings.Contains(rec.Body.String(), "seed") {
		t.Fatalf("no seed is known: %s", rec.Body.String())
	}
	rt.seed = -6396214517958105095
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `"seed":"-6396214517958105095"`) {
		t.Fatalf("the seed lost digits: %s", rec.Body.String())
	}
}

func (f *worldFixtureRuntime) WorldSearchChests(query string) ([]hack.ChestMatch, error) {
	return f.chests.Search(query, nil), nil
}

func (f *worldFixtureRuntime) WorldMapMeta() (string, nav.Snapshot, []nav.Waypoint) {
	return f.targetID, f.player, f.store.List(f.targetID)
}

func (f *worldFixtureRuntime) WorldMapPNG(dim *int32, x, z *int32, width, height int, scale float64) ([]byte, error) {
	cx, cz, cdim := int32(f.player.X), int32(f.player.Z), f.player.Dimension
	if x != nil {
		cx = *x
	}
	if z != nil {
		cz = *z
	}
	if dim != nil {
		cdim = *dim
	}
	return f.wm.RenderPNG(cdim, cx, cz, width, height, scale)
}

func TestWorldAPI_WaypointsChestsAndMap(t *testing.T) {
	const local = "http://127.0.0.1:8787"
	dir := t.TempDir()

	store, err := nav.NewWaypointStore(filepath.Join(dir, "waypoints.json"))
	if err != nil {
		t.Fatal(err)
	}
	chests := hack.NewChestIndex()
	w := &hack.World{
		ItemNames: map[int32]string{1: "minecraft:diamond_sword", 2: "minecraft:oak_planks"},
	}
	mgr := hack.NewManager(noopHackCtx{}, w, "", []hack.Module{chests})
	_ = mgr.SetEnabled("chestindex", true)
	mgr.HandleServer(&packet.ContainerOpen{WindowID: 1, ContainerType: protocol.ContainerTypeContainer, ContainerPosition: protocol.BlockPos{12, 64, -8}})
	mgr.HandleServer(&packet.InventoryContent{WindowID: 1, Content: []protocol.ItemInstance{
		{Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 1}, Count: 3}},
		{Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 2}, Count: 32}},
	}})
	mgr.HandleServer(&packet.ContainerClose{WindowID: 1})

	wm := worldmap.New(worldmap.Config{DataDir: dir, TargetID: "realm:7", MaxTiles: 4})
	defer wm.Close()
	wm.Observe(&packet.UpdateBlock{
		Position:          protocol.BlockPos{10, 70, 20},
		NewBlockRuntimeID: xray.Hash("minecraft:grass_block", nil),
		Layer:             0,
	})
	wm.Flush()

	rt := &worldFixtureRuntime{
		fixtureRuntime: fixtureRuntime{sessions: 1},
		targetID:       "realm:7",
		store:          store,
		chests:         chests,
		wm:             wm,
		player:         nav.Snapshot{HasPosition: true, X: 10, Y: 71, Z: 20, Yaw: 90, Dimension: 0},
	}

	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 7}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, local+path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Waypoints: add, list, remove, error cases.
	if rec := postJSON(h, "/api/waypoints", local, `{"action":"add","name":"End City","target_id":"realm:7","x":-112,"y":70,"z":-1264,"dimension":2}`); rec.Code != http.StatusOK {
		t.Fatalf("POST add waypoint: %d %s", rec.Code, rec.Body.String())
	}
	if rec := postJSON(h, "/api/waypoints", local, `{"action":"add","name":"Here"}`); rec.Code != http.StatusOK {
		t.Fatalf("POST add waypoint at player pos: %d %s", rec.Code, rec.Body.String())
	}
	rec := get("/api/waypoints")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/waypoints: %d %s", rec.Code, rec.Body.String())
	}
	var wpList struct {
		TargetID  string         `json:"target_id"`
		Waypoints []nav.Waypoint `json:"waypoints"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &wpList); err != nil {
		t.Fatal(err)
	}
	if wpList.TargetID != "realm:7" || len(wpList.Waypoints) != 2 {
		t.Fatalf("unexpected waypoints response: %+v", wpList)
	}
	if wp, ok := rt.store.Find("realm:7", "End City"); !ok || wp.X != -112 || wp.Y != 70 || wp.Z != -1264 || wp.Dimension != 2 {
		t.Fatalf("pasted waypoint lost its coordinates or dimension: %+v", wp)
	}

	// Bad POST requests.
	for _, tc := range []struct {
		name, origin, body string
		code               int
	}{
		{"foreign_origin", "https://evil.example", `{"action":"add","name":"X"}`, http.StatusForbidden},
		{"stale_target", local, `{"action":"add","name":"End City","target_id":"realm:8","x":-112,"y":70,"z":-1264,"dimension":2}`, http.StatusConflict},
		{"bad_action", local, `{"action":"noop","name":"X"}`, http.StatusBadRequest},
		{"missing_name", local, `{"action":"add"}`, http.StatusBadRequest},
		{"partial_coords", local, `{"action":"add","name":"Bad","x":1}`, http.StatusBadRequest},
		{"remove_missing", local, `{"action":"remove","name":"DoesNotExist"}`, http.StatusNotFound},
	} {
		if r := postJSON(h, "/api/waypoints", tc.origin, tc.body); r.Code != tc.code {
			t.Fatalf("%s: got %d (%s), want %d", tc.name, r.Code, r.Body.String(), tc.code)
		}
	}
	if r := postJSON(h, "/api/waypoints", local, `{"action":"remove","name":"Here"}`); r.Code != http.StatusOK {
		t.Fatalf("remove waypoint: %d %s", r.Code, r.Body.String())
	}

	// 2. Chests: fuzzy search + empty query.
	rec = get("/api/chests?q=dia+swor")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/chests: %d %s", rec.Code, rec.Body.String())
	}
	var chestResp struct {
		Query      string            `json:"query"`
		TotalCount int               `json:"total_count"`
		Containers []hack.ChestMatch `json:"containers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &chestResp); err != nil {
		t.Fatal(err)
	}
	if chestResp.TotalCount != 3 || len(chestResp.Containers) != 1 || chestResp.Containers[0].X != 12 {
		t.Fatalf("unexpected chest search response: %+v", chestResp)
	}

	// 3. Map PNG + meta + bad query params.
	rec = get("/api/map.png?w=64&h=64&scale=1")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("GET /api/map.png: %d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	img, err := png.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("decode map.png: %v", err)
	}
	if img.Bounds().Dx() != 64 || img.Bounds().Dy() != 64 {
		t.Fatalf("map.png dims = %dx%d, want 64x64", img.Bounds().Dx(), img.Bounds().Dy())
	}
	// Centered on player (10, 20) -> center pixel (32, 32) is grass_block.
	if got := color.NRGBAModel.Convert(img.At(32, 32)).(color.NRGBA); got != worldmap.BlockColor("minecraft:grass_block") {
		t.Fatalf("center pixel = %v, want grass %v", got, worldmap.BlockColor("minecraft:grass_block"))
	}
	for _, badURL := range []string{"/api/map.png?x=abc", "/api/map.png?z=abc", "/api/map.png?dim=abc", "/api/map.png?scale=-2"} {
		if r := get(badURL); r.Code != http.StatusBadRequest {
			t.Fatalf("%s: got %d, want 400", badURL, r.Code)
		}
	}

	rec = get("/api/map/meta")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/map/meta: %d %s", rec.Code, rec.Body.String())
	}
	var metaResp struct {
		TargetID  string         `json:"target_id"`
		Player    MapPlayerMeta  `json:"player"`
		LastDeath *MapDeathMeta  `json:"last_death"`
		Waypoints []nav.Waypoint `json:"waypoints"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &metaResp); err != nil {
		t.Fatal(err)
	}
	if !metaResp.Player.HasPosition || metaResp.Player.X != 10 || len(metaResp.Waypoints) != 1 || metaResp.LastDeath != nil {
		t.Fatalf("unexpected map meta: %+v", metaResp)
	}

	// Valid LastDeath is serialized in /api/map/meta.
	rt.player.LastDeath = nav.DeathLocation{Valid: true, X: -42, Y: 64, Z: 99, Dimension: 1}
	rec = get("/api/map/meta")
	metaResp = struct {
		TargetID  string         `json:"target_id"`
		Player    MapPlayerMeta  `json:"player"`
		LastDeath *MapDeathMeta  `json:"last_death"`
		Waypoints []nav.Waypoint `json:"waypoints"`
	}{}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &metaResp) != nil ||
		metaResp.LastDeath == nil || metaResp.LastDeath.X != -42 || metaResp.LastDeath.Dimension != 1 {
		t.Fatalf("expected last_death in map meta: %d %s", rec.Code, rec.Body.String())
	}

	// 4. Standalone map page and script are served.
	for path, want := range map[string]string{"/map.html": `id="map-canvas"`, "/map.js": "/api/map/meta"} {
		r := get(path)
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), want) {
			t.Fatalf("GET %s: %d missing %q", path, r.Code, want)
		}
	}

	// 5. Off/unavailable path: launcher without worldProvider returns 503.
	plain, _ := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, nil, nil)
	for _, path := range []string{"/api/waypoints", "/api/chests?q=diamond", "/api/map.png", "/api/map/meta"} {
		req := httptest.NewRequest(http.MethodGet, local+path, nil)
		r := httptest.NewRecorder()
		plain.ServeHTTP(r, req)
		if r.Code != http.StatusServiceUnavailable {
			t.Fatalf("plain GET %s = %d, want 503", path, r.Code)
		}
	}
}
