package hack

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"mcproxy/internal/fsutil"
	"mcproxy/internal/organize"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

const (
	orgMaxContainers = 256
	orgMaxRules      = 1024
	orgMaxNames      = 256     // items in the kit, in the junk list and in one rule
	orgMaxFile       = 8 << 20 // bytes; a full storage takes about 2 MB
	orgMaxSide       = 128     // blocks along one side of the area
)

// savedOrganizer is organizer_<target>.json: what the player chose for one Realm or server, and what the
// containers held when the Organizer last looked.
type savedOrganizer struct {
	Rules      map[string]organize.Rule `json:"rules,omitempty"` // by container id
	Kit        map[string]int           `json:"kit,omitempty"`
	Junk       []string                 `json:"junk,omitempty"`
	Locked     []int                    `json:"locked,omitempty"`
	Hotbar     []orgWish                `json:"hotbar,omitempty"`
	Area       *OrganizerArea           `json:"area,omitempty"`
	Containers []*orgContainer          `json:"containers,omitempty"`
	Scanned    bool                     `json:"scanned,omitempty"` // a scan has gone through all of them
	Box        *orgGroundBox            `json:"box,omitempty"`     // a shulker box that stands on the ground
}

// orgWish is one slot of the remembered hotbar.
type orgWish struct {
	Name string `json:"name,omitempty"`
	Key  string `json:"key,omitempty"`
}

type orgGroundBox struct {
	builderBox
	Dim int32 `json:"dim"`
}

// orgContainer is a chest, barrel, shulker box or ender chest and what it held when last seen.
type orgContainer struct {
	ID    string             `json:"id"`
	Kind  string             `json:"kind"`
	Pos   protocol.BlockPos  `json:"pos"`
	Pair  *protocol.BlockPos `json:"pair,omitempty"`  // the other half of a double chest
	Slots []organize.Item    `json:"slots,omitempty"` // nil until somebody looked
	Seen  int64              `json:"seen,omitempty"`  // Unix seconds
	Skip  string             `json:"skip,omitempty"`  // why it is left alone

	refusals int
}

func (m *Organizer) setConfigDir(dir string) { m.configDir = dir }

// SetTarget loads what was saved for one Realm or server.
func (m *Organizer) SetTarget(targetID string) {
	m.targetID = sanitizeChestTarget(targetID)
	m.keepFile, m.saved, m.plan, m.paused, m.last, m.notes = false, savedOrganizer{}, nil, nil, nil, nil
	path := m.savePath()
	if path == "" {
		return
	}
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var f savedOrganizer
	if err == nil && st.Size() > orgMaxFile {
		err = errors.New("the file is too large")
	}
	loaded := false
	if err == nil {
		loaded, err = fsutil.ReadJSON(path, &f)
	}
	if err == nil && !loaded { // it was moved aside, next to the new one
		return
	}
	if err == nil {
		err = f.valid()
	}
	if err != nil {
		slog.Warn("saved Organizer choices unreadable; not overwriting them", "path", path, "err", err)
		m.keepFile = true
		return
	}
	m.saved = f
	if b := f.Box; b != nil {
		m.note("Your shulker box still stands at %d %d %d. The next storage run puts it away.", b.Pos.X, b.Pos.Y, b.Pos.Z)
	}
}

func (f *savedOrganizer) valid() error {
	if len(f.Containers) > orgMaxContainers || len(f.Rules) > orgMaxRules || len(f.Kit) > orgMaxNames || len(f.Junk) > orgMaxNames || len(f.Hotbar) > 9 {
		return errors.New("too many entries")
	}
	for _, r := range f.Rules {
		if err := orgCheckRule(r); err != nil {
			return err
		}
	}
	for _, c := range f.Containers {
		if c == nil || len(c.Slots) > 128 {
			return errors.New("a container is damaged")
		}
		for _, it := range c.Slots {
			if it.Count < 0 || it.Count > 255 {
				return errors.New("a slot is damaged")
			}
		}
	}
	if f.Area != nil {
		return f.Area.check()
	}
	if len(f.Containers) > 0 {
		return errors.New("containers without an area")
	}
	return nil
}

func (m *Organizer) savePath() string {
	if m.configDir == "" || m.targetID == "" {
		return ""
	}
	return filepath.Join(m.configDir, "organizer_"+m.targetID+".json")
}

func (m *Organizer) save() {
	path := m.savePath()
	if path == "" || m.keepFile {
		return
	}
	if err := fsutil.WriteJSONAtomic(path, m.saved, 0o600); err != nil {
		slog.Warn("failed to save the Organizer's choices", "path", path, "err", err)
	}
}
