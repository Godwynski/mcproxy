package launcher

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestEndCityPredictions(t *testing.T) {
	const local = "http://127.0.0.1:8787"
	const endpoint = "/api/map/end-cities?seed=1234567890123456789"
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{}, &fixtureDevice{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	get := func(url string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
		return rec
	}
	for _, tc := range []struct {
		name, query string
		cities      [][2]int32
	}{
		{"near gateway", "&x=-112&z=-1264", [][2]int32{{-232, -1240}}},
		{"far End", "&x=-2039871&z=-1259777", [][2]int32{{-2039656, -1258168}, {-2039240, -1260696}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := get(local + endpoint + tc.query)
			if rec.Code != http.StatusOK {
				t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
			}
			var result struct {
				Cities []struct{ X, Y, Z int32 }
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			for _, city := range tc.cities {
				if !slices.ContainsFunc(result.Cities, func(p struct{ X, Y, Z int32 }) bool {
					return p.X == city[0] && p.Z == city[1] && p.Y >= 60
				}) {
					t.Errorf("missing Bedrock-verified city %v from %+v", city, result.Cities)
				}
			}
		})
	}
	for _, tc := range []struct {
		name, url string
		want      int
	}{
		{"missing seed", local + "/api/map/end-cities?x=0&z=0", 400},
		{"seed overflow", local + "/api/map/end-cities?seed=9223372036854775808&x=0&z=0", 400},
		{"signed seed and world edge", local + "/api/map/end-cities?seed=-9223372036854775808&x=-30000000&z=30000000", 200},
		{"out of bounds", local + endpoint + "&x=-30000001&z=0", 400},
		{"fractional", local + endpoint + "&x=0&z=3.5", 400},
		{"foreign host", "http://outside.example:8787" + endpoint + "&x=0&z=0", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rec := get(tc.url); rec.Code != tc.want {
				t.Fatalf("got %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}
