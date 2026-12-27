package launcher

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"mcproxy/internal/hack"
)

func (h *handler) exportPreset(w http.ResponseWriter, r *http.Request) {
	path, ok := h.dataPath(w)
	if !ok {
		return
	}
	name := r.URL.Query().Get("name")
	data, err := hack.ExportPreset(path, name)
	if err != nil {
		failPresetErr(w, err)
		return
	}
	// A valid preset name holds only letters, digits, spaces, - and _, so it is safe in the header.
	w.Header().Set("Content-Disposition", `attachment; filename="preset-`+strings.ReplaceAll(name, " ", "-")+`.json"`)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(data)
}

func (h *handler) importPreset(w http.ResponseWriter, r *http.Request) {
	var input struct {
		File    json.RawMessage `json:"file"`
		Replace bool            `json:"replace"`
	}
	if !decode(w, r, &input) {
		fail(w, http.StatusBadRequest, hack.ErrPresetFile.Error())
		return
	}
	path, ok := h.dataPath(w)
	if !ok {
		return
	}
	presetWrites.Lock()
	defer presetWrites.Unlock()
	name, skipped, err := hack.ImportPreset(path, input.File, input.Replace)
	if skipped == nil {
		skipped = []string{}
	}
	switch {
	case errors.Is(err, hack.ErrPresetExists):
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "name": name})
	case errors.Is(err, hack.ErrPresetFile), errors.Is(err, hack.ErrInvalidPresetName):
		fail(w, http.StatusBadRequest, err.Error())
	case err != nil: // not a conflict: the page offers to replace on those
		fail(w, http.StatusInternalServerError, err.Error())
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": name, "skipped": skipped})
	}
}
