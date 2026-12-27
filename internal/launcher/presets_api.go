package launcher

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"mcproxy/internal/config"
	"mcproxy/internal/hack"
)

type presetController interface {
	ListPresets() ([]string, error)
	SavePreset(name string) error
	LoadPreset(name string) ([]string, error)
	DeletePreset(name string) error
}

type presetRenamer interface {
	RenamePreset(name, newName string) error
}

// presetWrites makes "save only if new" hold against another request.
var presetWrites sync.Mutex

type presetSummarizer interface {
	PresetSummaries() ([]hack.PresetSummary, error)
}

type targetLister interface {
	ConfiguredTargets() ([]config.TargetConfig, string)
	CurrentWorld() (id, name string)
}

func (h *handler) presets(w http.ResponseWriter) (presetController, bool) {
	c, ok := h.runtime.(presetController)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "Preset controls need the running proxy.")
	}
	return c, ok
}

func (h *handler) listPresets(w http.ResponseWriter, _ *http.Request) {
	c, ok := h.presets(w)
	if !ok {
		return
	}
	if ps, ok := h.runtime.(presetSummarizer); ok {
		details, err := ps.PresetSummaries()
		if err == nil {
			if details == nil {
				details = []hack.PresetSummary{}
			}
			names := make([]string, len(details))
			for i, preset := range details {
				names[i] = preset.Name
			}
			writeJSON(w, http.StatusOK, map[string]any{"items": names, "details": details})
			return
		}
	}
	items, err := c.ListPresets()
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *handler) managePreset(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Action  string `json:"action"`
		Name    string `json:"name"`
		NewName string `json:"new_name"` // rename
		IfNew   bool   `json:"if_new"`   // save: refuse to overwrite
	}
	if !decode(w, r, &input) {
		fail(w, http.StatusBadRequest, "Invalid preset request.")
		return
	}
	action := strings.ToLower(strings.TrimSpace(input.Action))
	switch action {
	case "save", "load", "delete", "rename":
	default:
		fail(w, http.StatusBadRequest, "Action must be save, load, rename, or delete.")
		return
	}
	if err := hack.ValidatePresetName(input.Name); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if action == "rename" {
		if err := hack.ValidatePresetName(input.NewName); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	c, ok := h.presets(w)
	if !ok {
		return
	}
	presetWrites.Lock()
	defer presetWrites.Unlock()
	switch action {
	case "rename":
		renamer, ok := c.(presetRenamer)
		if !ok {
			fail(w, http.StatusServiceUnavailable, "Renaming needs the running proxy.")
			return
		}
		if err := renamer.RenamePreset(input.Name, input.NewName); err != nil {
			failPresetErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": input.NewName})
	case "save":
		if input.IfNew {
			names, err := c.ListPresets()
			if err != nil {
				failPresetErr(w, err)
				return
			}
			if slices.Contains(names, input.Name) {
				failPresetErr(w, fmt.Errorf("%w: %q", hack.ErrPresetExists, input.Name))
				return
			}
		}
		if err := c.SavePreset(input.Name); err != nil {
			failPresetErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": input.Name})
	case "load":
		warnings, err := c.LoadPreset(input.Name)
		if err != nil {
			failPresetErr(w, err)
			return
		}
		if warnings == nil {
			warnings = []string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": input.Name, "warnings": warnings})
	case "delete":
		if err := c.DeletePreset(input.Name); err != nil {
			failPresetErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": input.Name})
	}
}

func failPresetErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, hack.ErrInvalidPresetName):
		fail(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, hack.ErrPresetNotFound):
		fail(w, http.StatusNotFound, err.Error())
	default:
		fail(w, http.StatusConflict, err.Error())
	}
}

func (h *handler) listTargets(w http.ResponseWriter, _ *http.Request) {
	var items []config.TargetConfig
	var active, id, name string
	if tl, ok := h.runtime.(targetLister); ok {
		items, active = tl.ConfiguredTargets()
		id, name = tl.CurrentWorld()
	}
	if items == nil {
		items = []config.TargetConfig{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"active":  active,
		"items":   items,
		"current": map[string]string{"id": id, "name": name},
	})
}

type configSettingsController interface {
	AutoPresets() map[string]string
	// UpdateConfigSettings saves and applies them; nil leaves them as they are.
	UpdateConfigSettings(autoPresets map[string]string) error
}

func (h *handler) getConfigSettings(w http.ResponseWriter, _ *http.Request) {
	autoPresets := map[string]string{}
	if cc, ok := h.runtime.(configSettingsController); ok {
		if ap := cc.AutoPresets(); ap != nil {
			autoPresets = ap
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"auto_presets": autoPresets,
	})
}

func (h *handler) postConfigSettings(w http.ResponseWriter, r *http.Request) {
	var input struct {
		AutoPresets map[string]string `json:"auto_presets"`
	}
	if !decode(w, r, &input) {
		fail(w, http.StatusBadRequest, "Invalid settings payload.")
		return
	}
	cc, ok := h.runtime.(configSettingsController)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "Settings require the running proxy.")
		return
	}
	var autoPresets map[string]string
	if input.AutoPresets != nil {
		autoPresets = make(map[string]string, len(input.AutoPresets))
		for k, v := range input.AutoPresets {
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if k == "" || v == "" {
				continue
			}
			if err := hack.ValidatePresetName(v); err != nil {
				fail(w, http.StatusBadRequest, err.Error())
				return
			}
			autoPresets[k] = v
		}
	}
	if err := cc.UpdateConfigSettings(autoPresets); err != nil {
		fail(w, http.StatusBadRequest, "Not saved: "+err.Error())
		return
	}
	h.getConfigSettings(w, r)
}
