package launcher

import (
	"errors"
	"net/http"
	"strings"

	"mcproxy/internal/config"
	"mcproxy/internal/proxy"
)

type profileCopier interface {
	WorldProfiles() (current string, items []proxy.SavedProfile)
	CopyWorldProfile(from string) (applied bool, err error)
}

func (h *handler) profileCopier(w http.ResponseWriter) (profileCopier, bool) {
	c, ok := h.runtime.(profileCopier)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "World tools need the running proxy.")
	}
	return c, ok
}

func (h *handler) listWorldProfiles(w http.ResponseWriter, _ *http.Request) {
	c, ok := h.profileCopier(w)
	if !ok {
		return
	}
	current, items := c.WorldProfiles()
	// Names the config knows, for worlds other than the one in play.
	if tl, ok := h.runtime.(targetLister); ok {
		targets, _ := tl.ConfiguredTargets()
		for i := range items {
			for _, t := range targets {
				if items[i].Name == "" && t.RemoteAddr != "" && items[i].ID == "server:"+strings.ToLower(strings.TrimSpace(t.RemoteAddr)) {
					items[i].Name = t.Name
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"current": current, "items": items})
}

func (h *handler) manageWorldProfiles(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Action string `json:"action"`
		From   string `json:"from"`
	}
	if !decode(w, r, &input) || input.Action != "copy" || input.From == "" {
		fail(w, http.StatusBadRequest, "Choose a world to copy from.")
		return
	}
	c, ok := h.profileCopier(w)
	if !ok {
		return
	}
	applied, err := c.CopyWorldProfile(input.From)
	switch {
	case errors.Is(err, config.ErrProfileNotFound):
		fail(w, http.StatusNotFound, "That world has no saved tools.")
	case errors.Is(err, config.ErrInvalidTargetID):
		fail(w, http.StatusBadRequest, "Choose another world to copy from.")
	case err != nil:
		fail(w, http.StatusConflict, err.Error())
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "applied": applied})
	}
}
