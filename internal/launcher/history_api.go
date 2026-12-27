package launcher

import (
	"net/http"

	"mcproxy/internal/hack"
)

// dataPather gives the settings path the history and preset files sit beside, in game or not.
type dataPather interface {
	HacksPath() string
}

func (h *handler) dataPath(w http.ResponseWriter) (string, bool) {
	p, ok := h.runtime.(dataPather)
	if !ok || p.HacksPath() == "" {
		fail(w, http.StatusServiceUnavailable, "This needs the running proxy.")
		return "", false
	}
	return p.HacksPath(), true
}

func (h *handler) registerShareRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/history", h.getHistory)
	mux.HandleFunc("POST /api/history", h.postHistory)
	mux.HandleFunc("GET /api/presets/export", h.exportPreset)
	mux.HandleFunc("POST /api/presets/import", h.importPreset)
}

func (h *handler) getHistory(w http.ResponseWriter, _ *http.Request) {
	path, ok := h.dataPath(w)
	if !ok {
		return
	}
	runs, err := hack.ReadHistory(path)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

// postHistory clears the history, or adds runs: Undo, and the runs an older page kept by itself.
func (h *handler) postHistory(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Action string        `json:"action"`
		Runs   []hack.JobRun `json:"runs"`
	}
	if !decode(w, r, &input) || (input.Action != "clear" && input.Action != "add") {
		fail(w, http.StatusBadRequest, "Invalid history request.")
		return
	}
	path, ok := h.dataPath(w)
	if !ok {
		return
	}
	var runs []hack.JobRun
	var err error
	out := map[string]any{"ok": true}
	if input.Action == "clear" {
		var removed []hack.JobRun
		removed, err = hack.ClearHistory(path)
		out["removed"], runs = removed, []hack.JobRun{}
	} else {
		runs, err = hack.AddHistory(path, input.Runs...)
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "Not saved: "+err.Error())
		return
	}
	out["runs"] = runs
	writeJSON(w, http.StatusOK, out)
}
