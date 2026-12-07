package launcher

import (
	"net/http"
	"strings"

	"mcproxy/internal/keybind"
)

type bindController interface {
	Keybinds() (keybind.Binds, bool, error)
	BindKey(action, key string) (string, error)
	UnbindKey(key string) error
	SetSneakBind(action string) error
}

func (h *handler) bindsCtl(w http.ResponseWriter) (bindController, bool) {
	c, ok := h.runtime.(bindController)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "Keybinds need the running proxy.")
	}
	return c, ok
}

func (h *handler) writeBinds(w http.ResponseWriter, c bindController) {
	b, supported, err := c.Keybinds()
	if err != nil {
		fail(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": b.Keys, "sneak_double_tap": b.SneakDoubleTap, "supported": supported})
}

func (h *handler) getBinds(w http.ResponseWriter, _ *http.Request) {
	if c, ok := h.bindsCtl(w); ok {
		h.writeBinds(w, c)
	}
}

// postBinds changes one bind: {"action","key"} binds (empty key unbinds the action),
// {"unbind":"F6"} frees a key, {"sneak":"autowalk"} sets the double-tap-sneak action.
func (h *handler) postBinds(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Action *string `json:"action"`
		Key    string  `json:"key"`
		Unbind string  `json:"unbind"`
		Sneak  *string `json:"sneak"`
	}
	if !decode(w, r, &input) {
		fail(w, http.StatusBadRequest, "Invalid keybind request.")
		return
	}
	c, ok := h.bindsCtl(w)
	if !ok {
		return
	}
	var err error
	switch {
	case input.Sneak != nil:
		err = c.SetSneakBind(strings.TrimSpace(*input.Sneak))
	case strings.TrimSpace(input.Unbind) != "":
		err = c.UnbindKey(input.Unbind)
	case input.Action != nil:
		_, err = c.BindKey(*input.Action, input.Key)
	default:
		fail(w, http.StatusBadRequest, "Say which action to bind, which key to free, or the sneak action.")
		return
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	h.writeBinds(w, c)
}
