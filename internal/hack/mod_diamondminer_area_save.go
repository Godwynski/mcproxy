package hack

import (
	"log/slog"
	"os"
	"path/filepath"

	"mcproxy/internal/fsutil"
	"mcproxy/internal/miner"
)

// savedAreaFile persists the selected Area Mine box so mining can resume after proxy restarts.
type savedAreaFile struct {
	Min  miner.Pos `json:"min"`
	Max  miner.Pos `json:"max"`
	Dim  int32     `json:"dim"`
	Mode string    `json:"mode,omitempty"`
}

func (m *DiamondMiner) setConfigDir(dir string) {
	m.configDir = dir
	if !m.area.set {
		m.loadAreaState()
	}
}

// SetTarget scopes the persisted Area Mine selection to a specific Realm or server.
func (m *DiamondMiner) SetTarget(targetID string) {
	m.targetID = sanitizeChestTarget(targetID)
	m.areaKeepCorrupt = false
	if !m.area.active {
		m.loadAreaState()
	}
}

func (m *DiamondMiner) areaSavePath() string {
	if m.configDir == "" {
		return ""
	}
	if m.targetID == "" {
		return filepath.Join(m.configDir, "areamine.json")
	}
	return filepath.Join(m.configDir, "areamine_"+m.targetID+".json")
}

func (m *DiamondMiner) loadAreaState() bool {
	path := m.areaSavePath()
	if path == "" {
		return false
	}
	var f savedAreaFile
	ok, err := fsutil.ReadJSON(path, &f)
	if err != nil {
		slog.Warn("saved Area Mine selection unreadable; not overwriting it", "path", path, "err", err)
		m.areaKeepCorrupt = true
		return false
	}
	if !ok {
		return false
	}
	m.area.setCorners(f.Min, f.Max, f.Dim)
	m.area.selecting = 0
	if mode, valid := normalizeAreaMode(f.Mode); valid && m.areaMode != nil {
		_ = m.areaMode.Set(mode)
	}
	return true
}

func (m *DiamondMiner) saveAreaState() {
	path := m.areaSavePath()
	if path == "" || m.areaKeepCorrupt || !m.area.set {
		return
	}
	f := savedAreaFile{
		Min:  m.area.min,
		Max:  m.area.max,
		Dim:  m.area.dim,
		Mode: m.currentAreaMode(),
	}
	if err := fsutil.WriteJSONAtomic(path, f, 0o600); err != nil {
		slog.Warn("failed to save Area Mine selection", "path", path, "err", err)
	}
}

func (m *DiamondMiner) clearSavedAreaState() {
	path := m.areaSavePath()
	if path == "" || m.areaKeepCorrupt {
		return
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		slog.Warn("failed to remove saved Area Mine selection", "path", path, "err", err)
	}
}
