package launcher

import (
	"net/http"
	"strconv"
	"sync"

	"github.com/helix-bedrock/worldgen/blocks"
	"github.com/helix-bedrock/worldgen/cube"
	"github.com/helix-bedrock/worldgen/end"
)

const (
	cityRegionSize = 20 * 16
	cityScanRadius = 5
	worldLimit     = 30_000_000
)

type endCity struct {
	X int32 `json:"x"`
	Y int32 `json:"y"`
	Z int32 `json:"z"`
}

// The scan needs only terrain. Register the states that End's constructor resolves
// without loading a server palette or using the decoration and template writers.
var endCityRegistry = sync.OnceValues(func() (*blocks.Registry, error) {
	var states []blocks.State
	defaults := make(map[string]uint32)
	add := func(name string, props map[string]any) {
		name = "minecraft:" + name
		if _, ok := defaults[name]; !ok {
			defaults[name] = uint32(len(states))
		}
		states = append(states, blocks.State{Name: name, Props: props})
	}
	for _, name := range []string{"air", "end_stone", "obsidian", "chorus_plant", "end_gateway", "end_portal"} {
		add(name, nil)
	}
	add("chorus_flower", map[string]any{"age": int32(5)})
	add("bedrock", map[string]any{"infiniburn_bit": uint8(1)})
	for join := range 16 {
		props := make(map[string]any)
		for _, d := range cube.Directions() {
			props["minecraft:connection_"+d.String()] = uint8(join >> d & 1)
		}
		add("iron_bars", props)
	}
	for _, f := range cube.Faces() {
		add("frame", map[string]any{"facing_direction": int32(f)})
	}
	for _, d := range cube.Directions() {
		add("torch", map[string]any{"torch_facing_direction": d.String()})
	}
	return blocks.New(blocks.Source{States: states, Defaults: defaults})
})

func (h *handler) serveEndCities(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	seed, es := strconv.ParseInt(q.Get("seed"), 10, 64)
	x, ex := strconv.ParseInt(q.Get("x"), 10, 32)
	z, ez := strconv.ParseInt(q.Get("z"), 10, 32)
	if es != nil || ex != nil || ez != nil || x < -worldLimit || x > worldLimit || z < -worldLimit || z > worldLimit {
		fail(w, http.StatusBadRequest, "Provide a signed 64-bit seed and valid block coordinates.")
		return
	}
	reg, err := endCityRegistry()
	if err != nil {
		fail(w, http.StatusInternalServerError, "End City block states failed to load.")
		return
	}
	generator, err := end.New(seed, reg, map[string]uint32{"the_end": 9})
	if err != nil {
		fail(w, http.StatusInternalServerError, "End City prediction could not start.")
		return
	}
	cities := make([]endCity, 0)
	for dx := int32(-cityScanRadius); dx <= cityScanRadius; dx++ {
		for dz := int32(-cityScanRadius); dz <= cityScanRadius; dz++ {
			if r.Context().Err() != nil {
				return
			}
			// Zero searches one placement region. Sample each region once.
			cx, cy, cz, found := generator.NearestCity(int32(x)+dx*cityRegionSize, int32(z)+dz*cityRegionSize, 0)
			if found && cx >= -worldLimit && cx <= worldLimit && cz >= -worldLimit && cz <= worldLimit {
				cities = append(cities, endCity{X: cx, Y: cy, Z: cz})
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"cities": cities})
}
