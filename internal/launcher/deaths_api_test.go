package launcher

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"mcproxy/internal/nav"
)

type deathsRuntime struct {
	*featureRuntime
	deaths []nav.DeathLocation
}

func (r *deathsRuntime) WorldDeaths(string) []nav.DeathLocation { return r.deaths }

func TestMapMetaSaysHowLongDroppedItemsLast(t *testing.T) {
	store, err := nav.NewWaypointStore("")
	if err != nil {
		t.Fatal(err)
	}
	died := time.Now().Add(-2 * time.Minute)
	at := func(y float32, kept bool, when time.Time) nav.DeathLocation {
		return nav.DeathLocation{X: 1, Y: y, Z: 3, Timestamp: when, Valid: true, KeptItems: kept}
	}
	rt := &deathsRuntime{
		featureRuntime: &featureRuntime{presetFixtureRuntime: &presetFixtureRuntime{}, worldFixtureRuntime: &worldFixtureRuntime{targetID: "realm:1", store: store}},
		deaths:         []nav.DeathLocation{at(64, false, died), at(64, false, died.Add(-time.Hour)), at(-80, false, died), at(64, true, died)},
	}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/map/meta", nil))
	var got struct {
		Deaths []struct {
			ItemsLeft *int `json:"items_left"`
		} `json:"deaths"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Deaths) != 4 {
		t.Fatalf("%v: %s", err, w.Body.String())
	}
	d := got.Deaths
	if d[0].ItemsLeft == nil || *d[0].ItemsLeft < 170 || *d[0].ItemsLeft > 180 {
		t.Errorf("two minutes after a death: %v, want about 180 seconds", d[0].ItemsLeft)
	}
	if d[1].ItemsLeft == nil || *d[1].ItemsLeft != 0 {
		t.Errorf("an hour after: %v, want 0", d[1].ItemsLeft)
	}
	if d[2].ItemsLeft != nil || d[3].ItemsLeft != nil {
		t.Errorf("void %v, kept items %v; want nothing said", d[2].ItemsLeft, d[3].ItemsLeft)
	}
}
