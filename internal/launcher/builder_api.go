package launcher

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"mcproxy/internal/hack"
)

type buildToolProvider interface {
	BuildToolStatus() (hack.BuildToolStatus, error)
	BuildToolControl(hack.BuildToolCommand) error
}

func (h *handler) registerBuilderRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/builder", h.builderStatus)
	mux.HandleFunc("POST /api/builder/action", h.builderAction)
}

func (h *handler) buildTool(w http.ResponseWriter) (buildToolProvider, bool) {
	p, ok := h.runtime.(buildToolProvider)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "The Builder needs the running proxy.")
	}
	return p, ok
}

// writeBuilder answers with the status, or with why there is none.
func writeBuilder(w http.ResponseWriter, p buildToolProvider) {
	status, err := p.BuildToolStatus()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"in_game": false, "reason": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"in_game": true, "status": status})
}

func (h *handler) builderStatus(w http.ResponseWriter, _ *http.Request) {
	if p, ok := h.buildTool(w); ok {
		writeBuilder(w, p)
	}
}

func (h *handler) builderAction(w http.ResponseWriter, r *http.Request) {
	p, ok := h.buildTool(w)
	if !ok {
		return
	}
	var cmd hack.BuildToolCommand
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	d.DisallowUnknownFields()
	if d.Decode(&cmd) != nil || !errors.Is(d.Decode(new(any)), io.EOF) {
		fail(w, http.StatusBadRequest, "Invalid Builder command.")
		return
	}
	if err := p.BuildToolControl(cmd); err != nil {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	writeBuilder(w, p)
}
