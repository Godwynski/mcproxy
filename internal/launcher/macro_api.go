package launcher

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"mcproxy/internal/macro"
	"mcproxy/internal/proxy"
)

var _ macroController = (*proxy.Proxy)(nil)

const maxMacrosFileBytes = 256 << 10 // 256 KiB

// macroController is optionally implemented by a RuntimeProvider for live macro state/control.
type macroController interface {
	MacroStatus() []macro.Status
	MacroRun(name string) error
	MacroStop(name string) error
	MacroReload() error
	MacrosFilePath() string
}

// defaultMacrosPath resolves the default macros.json location (overridable in tests).
var defaultMacrosPath = func() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "macros.json"
	}
	return filepath.Join(dir, "mcproxy", "macros.json")
}

func (h *handler) macrosFilePath() string {
	if p, ok := h.runtime.(interface{ MacrosFilePath() string }); ok {
		if path := strings.TrimSpace(p.MacrosFilePath()); path != "" {
			return path
		}
	}
	return defaultMacrosPath()
}

func (h *handler) getMacros(w http.ResponseWriter, _ *http.Request) {
	path := h.macrosFilePath()
	rawBytes, err := os.ReadFile(path)
	raw := "{\n  \"macros\": []\n}\n"
	loadErr := ""
	var items []macro.Status

	if err == nil {
		raw = string(rawBytes)
		f, perr := macro.Parse(rawBytes)
		if perr != nil {
			loadErr = perr.Error()
		} else {
			items = make([]macro.Status, 0, len(f.Macros))
			for _, m := range f.Macros {
				items = append(items, macro.Status{
					Name:        m.Name,
					Description: m.Description,
					Trigger:     m.Trigger.Type,
					Steps:       macro.CountSteps(m.Steps),
				})
			}
		}
	} else if !os.IsNotExist(err) {
		loadErr = err.Error()
	}

	connected := false
	if mc, ok := h.runtime.(macroController); ok {
		connected = h.runtime.ActiveSessions() > 0
		live := mc.MacroStatus()
		if len(live) > 0 {
			liveByName := make(map[string]macro.Status, len(live))
			for _, s := range live {
				liveByName[strings.ToLower(s.Name)] = s
			}
			for i := range items {
				if ls, ok := liveByName[strings.ToLower(items[i].Name)]; ok {
					items[i].Running = ls.Running
					items[i].Runs = ls.Runs
					items[i].LastError = ls.LastError
				}
			}
			if len(items) == 0 {
				items = live
			}
		}
	} else if h.runtime != nil {
		connected = h.runtime.ActiveSessions() > 0
	}

	if items == nil {
		items = []macro.Status{}
	}
	writeJSON(w, http.StatusOK, struct {
		Path      string         `json:"path"`
		Connected bool           `json:"connected"`
		Macros    []macro.Status `json:"macros"`
		Raw       string         `json:"raw"`
		Error     string         `json:"error,omitempty"`
	}{
		Path:      path,
		Connected: connected,
		Macros:    items,
		Raw:       raw,
		Error:     loadErr,
	})
}

func (h *handler) postMacros(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Action string `json:"action"`
		Name   string `json:"name"`
	}
	if !decode(w, r, &input) {
		fail(w, http.StatusBadRequest, "Invalid macro request.")
		return
	}
	action := strings.ToLower(strings.TrimSpace(input.Action))
	name := strings.TrimSpace(input.Name)

	switch action {
	case "run":
		if name == "" {
			fail(w, http.StatusBadRequest, "Choose a macro to run.")
			return
		}
	case "stop", "reload":
	default:
		fail(w, http.StatusBadRequest, "Action must be run, stop, or reload.")
		return
	}

	var err error
	if mc, ok := h.runtime.(macroController); ok {
		switch action {
		case "run":
			err = mc.MacroRun(name)
		case "stop":
			err = mc.MacroStop(name)
		case "reload":
			err = mc.MacroReload()
		}
	} else if hc, ok := h.runtime.(hackController); ok {
		line := ".macro " + action
		if name != "" && action != "reload" {
			line += " " + name
		}
		err = hc.RunCommand(line)
	} else {
		fail(w, http.StatusServiceUnavailable, "Macro controls need the running proxy.")
		return
	}

	if err != nil {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *handler) putMacrosFile(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMacrosFileBytes))
	if err != nil {
		fail(w, http.StatusBadRequest, "Macros file is too large or unreadable.")
		return
	}

	// Accept either raw macros.json directly or {"raw": "..."} wrapper.
	raw := body
	var wrapped struct {
		Raw *string `json:"raw"`
	}
	if json.Unmarshal(body, &wrapped) == nil && wrapped.Raw != nil {
		if strings.TrimSpace(*wrapped.Raw) == "" {
			fail(w, http.StatusBadRequest, "Macros file cannot be empty.")
			return
		}
		raw = []byte(*wrapped.Raw)
	}

	f, err := macro.SaveFileAtomic(h.macrosFilePath(), raw)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, os.ErrPermission) {
			status = http.StatusInternalServerError
		}
		fail(w, status, err.Error())
		return
	}

	reloaded := false
	if mc, ok := h.runtime.(macroController); ok {
		if mc.MacroReload() == nil {
			reloaded = true
		}
	} else if hc, ok := h.runtime.(hackController); ok && h.runtime.ActiveSessions() > 0 {
		if hc.RunCommand(".macro reload") == nil {
			reloaded = true
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"count":    len(f.Macros),
		"reloaded": reloaded,
	})
}
