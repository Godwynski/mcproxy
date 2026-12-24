package launcher

import (
	"fmt"
	"net/http"
	"strconv"

	"mcproxy/internal/hack"
	"mcproxy/internal/worldmap"
)

type autoMineProvider interface {
	AutoMine(layerUp int32) (hack.AutoMineView, error)
}

// autoMine returns what the Auto Mine panel shows. ?up=N moves the layer view up or down from the feet.
func (h *handler) autoMine(w http.ResponseWriter, r *http.Request) {
	p, ok := h.runtime.(autoMineProvider)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "Auto Mine needs the running proxy.")
		return
	}
	up := 0
	if s := r.URL.Query().Get("up"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < -384 || n > 384 {
			fail(w, http.StatusBadRequest, "up must be a whole number from -384 to 384.")
			return
		}
		up = n
	}
	v, err := p.AutoMine(int32(up))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"in_game": false, "reason": err.Error()})
		return
	}
	colors := make([]string, len(v.Layer.Names)) // one per layer name
	for i, name := range v.Layer.Names {
		c := worldmap.BlockColor(name)
		colors[i] = fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
	}
	writeJSON(w, http.StatusOK, map[string]any{"in_game": true, "view": v, "colors": colors})
}
