package launcher

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/nav"
	"mcproxy/internal/proxy"
)

var (
	_ presetRenamer   = (*proxy.Proxy)(nil)
	_ waypointUpdater = (*proxy.Proxy)(nil)
	_ deathHistory    = (*proxy.Proxy)(nil)
	_ chestForgetter  = (*proxy.Proxy)(nil)
	_ profileCopier   = (*proxy.Proxy)(nil)
)

type featureRuntime struct {
	*presetFixtureRuntime
	*worldFixtureRuntime
	forgotten [4]int32
}

func (r *featureRuntime) ActiveSessions() int                     { return 1 }
func (r *featureRuntime) ActiveModuleCatalog() []proxy.ModuleInfo { return nil }

func (r *featureRuntime) RenamePreset(name, newName string) error {
	r.presets[newName] = r.presets[name]
	delete(r.presets, name)
	return nil
}

func (r *featureRuntime) WorldUpdateWaypoint(target, id string, patch nav.WaypointPatch) (nav.Waypoint, error) {
	return r.store.Update(target, id, patch)
}

func (r *featureRuntime) WorldDeaths(string) []nav.DeathLocation {
	return []nav.DeathLocation{{X: 1, Y: 2, Z: 3, Dimension: 1, Timestamp: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Valid: true}}
}

func (r *featureRuntime) WorldForgetChest(dim, x, y, z int32) (bool, error) {
	r.forgotten = [4]int32{dim, x, y, z}
	return x == 1, nil
}

func (r *featureRuntime) WorldProfiles() (string, []proxy.SavedProfile) {
	return "realm:7", []proxy.SavedProfile{{ID: "server:play.example.net:19132"}}
}

func (r *featureRuntime) CopyWorldProfile(string) (bool, error) { return true, nil }

func TestFeatureRoutes(t *testing.T) {
	const local = "http://127.0.0.1:8787"
	store, err := nav.NewWaypointStore("")
	if err != nil {
		t.Fatal(err)
	}
	wp, err := store.Add("realm:1", "Home", 1, 2, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	rt := &featureRuntime{
		presetFixtureRuntime: &presetFixtureRuntime{presets: map[string]bool{"mining": true}},
		worldFixtureRuntime:  &worldFixtureRuntime{targetID: "realm:1", store: store},
	}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path, origin, body string
		status                   int
		want                     string
	}{
		{"if_new on a taken name", "/api/presets", local, `{"action":"save","name":"mining","if_new":true}`, 409, "already exists"},
		{"if_new on a free name", "/api/presets", local, `{"action":"save","name":"farm","if_new":true}`, 200, "farm"},
		{"plain save overwrites", "/api/presets", local, `{"action":"save","name":"mining"}`, 200, ""},
		{"rename to nothing", "/api/presets", local, `{"action":"rename","name":"mining","new_name":""}`, 400, ""},
		{"rename", "/api/presets", local, `{"action":"rename","name":"mining","new_name":"deep"}`, 200, `"name":"deep"`},
		{"update", "/api/waypoints", local, `{"action":"update","target_id":"realm:1","id":"` + wp.ID + `","name":"Base"}`, 200, `"name":"Base"`},
		{"update partial position", "/api/waypoints", local, `{"action":"update","target_id":"realm:1","id":"` + wp.ID + `","x":1}`, 400, ""},
		{"update blank name", "/api/waypoints", local, `{"action":"update","target_id":"realm:1","id":"` + wp.ID + `","name":""}`, 400, ""},
		{"update missing", "/api/waypoints", local, `{"action":"update","target_id":"realm:1","id":"nope","name":"a"}`, 404, ""},
		{"update stale map", "/api/waypoints", local, `{"action":"update","target_id":"realm:2","id":"nope"}`, 409, ""},
		{"forget", "/api/chests", local, `{"action":"forget","dimension":0,"x":1,"y":-2,"z":3}`, 200, ""},
		{"forget unknown", "/api/chests", local, `{"action":"forget","dimension":0,"x":9,"y":0,"z":0}`, 404, ""},
		{"forget without position", "/api/chests", local, `{"action":"forget","dimension":0,"x":1}`, 400, ""},
		{"forget from outside", "/api/chests", "https://outside.example", `{"action":"forget","dimension":0,"x":1,"y":0,"z":0}`, 403, ""},
		{"copy", "/api/world-profiles", local, `{"action":"copy","from":"realm:2"}`, 200, `"applied":true`},
		{"copy from nothing", "/api/world-profiles", local, `{"action":"copy"}`, 400, ""},
		{"copy from outside", "/api/world-profiles", "https://outside.example", `{"action":"copy","from":"realm:2"}`, 403, ""},
	} {
		w := postJSON(h, tc.path, tc.origin, tc.body)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	for path, want := range map[string]string{
		"/api/map/meta":       `"deaths":[{"x":1,"y":2,"z":3,"dimension":1,"at":"2026-01-02T03:04:05Z","items_left":0}]`,
		"/api/world-profiles": `{"current":"realm:7","items":[{"id":"server:play.example.net:19132"}]}`,
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, local+path, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
}
