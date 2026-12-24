package hack

import (
	"log/slog"
	"path/filepath"

	"mcproxy/internal/fsutil"
	"mcproxy/internal/miner"
)

// savedAutoMine is automine_<target>.json: the marked blocks of one Realm or server, oldest first.
type savedAutoMine struct {
	Marks []savedAutoMineMark `json:"marks"`
}

type savedAutoMineMark struct {
	Pos   miner.Pos `json:"pos"`
	Dim   int32     `json:"dim"`
	Block string    `json:"block"`
}

func (m *AutoMine) setConfigDir(dir string) { m.configDir = dir }

// SetTarget loads the marks saved for one Realm or server.
func (m *AutoMine) SetTarget(targetID string) {
	m.targetID = sanitizeChestTarget(targetID)
	m.keepFile, m.dirty, m.seq = false, false, 0
	clear(m.marks)
	path := m.savePath()
	if path == "" {
		return
	}
	var f savedAutoMine
	if _, err := fsutil.ReadJSON(path, &f); err != nil {
		slog.Warn("saved Auto Mine marks unreadable; not overwriting them", "path", path, "err", err)
		m.keepFile = true
		return
	}
	for _, s := range f.Marks {
		if s.Block == "" || autoMineRefusal(s.Block) != "" || len(m.marks) >= autoMineMaxMarks {
			continue
		}
		m.seq++
		m.marks[autoMineKey{s.Dim, s.Pos}] = &autoMineMark{kind: autoMineKind(s.Block), seq: m.seq}
	}
}

func (m *AutoMine) savePath() string {
	if m.configDir == "" || m.targetID == "" {
		return ""
	}
	return filepath.Join(m.configDir, "automine_"+m.targetID+".json")
}

func (m *AutoMine) save() {
	m.dirty = false
	path := m.savePath()
	if path == "" || m.keepFile {
		return
	}
	f := savedAutoMine{Marks: []savedAutoMineMark{}}
	for _, k := range m.sortedMarks() {
		f.Marks = append(f.Marks, savedAutoMineMark{Pos: k.Pos, Dim: k.Dim, Block: m.marks[k].kind})
	}
	if err := fsutil.WriteJSONAtomic(path, f, 0o600); err != nil {
		slog.Warn("failed to save Auto Mine marks", "path", path, "err", err)
	}
}
