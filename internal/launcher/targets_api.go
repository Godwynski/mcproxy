package launcher

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mcproxy/internal/config"
)

// targetEditor is implemented by the proxy to edit the servers and Realms in its config file.
type targetEditor interface {
	FileTargets() (saved, running []config.TargetConfig, err error)
	SaveFileTargets([]config.TargetConfig) error
}

func (h *handler) targetEditor(w http.ResponseWriter) (targetEditor, bool) {
	e, ok := h.runtime.(targetEditor)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "Editing servers needs the running proxy.")
	}
	return e, ok
}

func (h *handler) getFileTargets(w http.ResponseWriter, _ *http.Request) {
	e, ok := h.targetEditor(w)
	if !ok {
		return
	}
	saved, running, err := e.FileTargets()
	if err != nil {
		fail(w, http.StatusInternalServerError, "config.json could not be read: "+entryNames(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": saved, "restart_needed": !slices.Equal(saved, running)})
}

// postFileTargets replaces the whole list, which makes add, edit, remove, default and Undo one request.
func (h *handler) postFileTargets(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Items []config.TargetConfig `json:"items"`
	}
	if !decode(w, r, &input) {
		fail(w, http.StatusBadRequest, "Invalid server list.")
		return
	}
	e, ok := h.targetEditor(w)
	if !ok {
		return
	}
	if err := e.SaveFileTargets(input.Items); err != nil {
		fail(w, http.StatusBadRequest, "Not saved: "+entryNames(err))
		return
	}
	h.getFileTargets(w, r)
}

var targetIndex = regexp.MustCompile(`targets\[(\d+)\](\.|: )?`)

// entryNames turns "targets[1].name: ..." into "entry 2, name: ...".
func entryNames(err error) string {
	return targetIndex.ReplaceAllStringFunc(err.Error(), func(m string) string {
		parts := targetIndex.FindStringSubmatch(m)
		n, _ := strconv.Atoi(parts[1])
		sep := ""
		if parts[2] != "" {
			sep = ", "
		}
		return strings.TrimSpace(fmt.Sprintf("entry %d", n+1)) + sep
	})
}
