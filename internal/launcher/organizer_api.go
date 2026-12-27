package launcher

import (
	"net/http"
	"strings"

	"mcproxy/internal/hack"
)

type organizerProvider interface {
	OrganizerStatus() (hack.OrganizerStatus, error)
	OrganizerControl(hack.OrganizerCommand) error
}

func (h *handler) organizerRuntime(w http.ResponseWriter) (organizerProvider, bool) {
	p, ok := h.runtime.(organizerProvider)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "The Organizer needs the running proxy.")
	}
	return p, ok
}

// organizer returns everything the Organizer panel shows.
func (h *handler) organizer(w http.ResponseWriter, _ *http.Request) {
	p, ok := h.organizerRuntime(w)
	if !ok {
		return
	}
	s, err := p.OrganizerStatus()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"in_game": false, "reason": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"in_game": true, "status": s})
}

// organizerAction carries out one button of the panel.
func (h *handler) organizerAction(w http.ResponseWriter, r *http.Request) {
	var input hack.OrganizerCommand
	if !decode(w, r, &input) || input.Action == "" {
		fail(w, http.StatusBadRequest, "Invalid Organizer request.")
		return
	}
	p, ok := h.organizerRuntime(w)
	if !ok {
		return
	}
	if err := p.OrganizerControl(input); err != nil {
		// Go errors start in lower case; the page shows them as sentences.
		text := err.Error()
		if text != "" {
			text = strings.ToUpper(text[:1]) + strings.TrimSuffix(text[1:], ".") + "."
		}
		fail(w, http.StatusConflict, text)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
