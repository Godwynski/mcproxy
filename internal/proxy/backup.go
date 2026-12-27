package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"mcproxy/internal/config"
	"mcproxy/internal/fsutil"
	"mcproxy/internal/hack"
	"mcproxy/internal/keybind"
	"mcproxy/internal/macro"
	"mcproxy/internal/nav"
	"mcproxy/internal/social"
	"mcproxy/internal/xray"
)

// backupVersion goes up when an older proxy could no longer read the file.
const backupVersion = 1

const (
	backupUndoFile    = "backup-undo.json"
	maxPlayerNameRune = 64
)

var (
	// ErrBadBackup is a backup that cannot be restored; nothing was changed.
	ErrBadBackup = errors.New("this backup cannot be restored")
	// ErrBackupBlocked is a restore the current state does not allow; nothing was changed.
	ErrBackupBlocked = errors.New("nothing was restored")
	// ErrNoBackupUndo means no restore has been made that could be undone.
	ErrNoBackupUndo = errors.New("there is no restore to undo")
)

// Backup is everything the player set up. It holds no sign-in, config secret or account name. A
// part that is absent is not in the backup; an empty one is, and restoring it clears that part.
type Backup struct {
	Version     int                            `json:"version"`
	CreatedAt   time.Time                      `json:"created_at"`
	Modules     map[string]hack.SavedModule    `json:"modules,omitzero"`
	Presets     map[string]hack.SavedPreset    `json:"presets,omitzero"`
	Binds       *keybind.Binds                 `json:"binds,omitzero"`
	Macros      []macro.Macro                  `json:"macros,omitzero"`
	Waypoints   map[string][]nav.Waypoint      `json:"waypoints,omitzero"`
	Friends     []string                       `json:"friends,omitzero"`
	Mutes       []string                       `json:"mutes,omitzero"`
	Profiles    map[string]config.WorldProfile `json:"profiles,omitzero"`
	AutoPresets map[string]string              `json:"auto_presets,omitzero"`
	// Warnings names the parts that could not be read when the backup was made.
	Warnings []string `json:"warnings,omitempty"`
}

// BackupResult says what a restore put back.
type BackupResult struct {
	Restored map[string]int `json:"restored"` // part -> how many entries
	Warnings []string       `json:"warnings"`
}

// backupPart is one part of a backup: read copies the current state into b, check cleans what b
// holds, and write makes b's state the current one, in the running game too.
type backupPart struct {
	id, label string
	has       func(b *Backup) bool
	read      func(p *Proxy, b *Backup) error
	check     func(p *Proxy, b *Backup) error
	write     func(p *Proxy, b *Backup) (int, []string, error)
}

// backupParts is in restore order: modules last, so a macro module that comes on finds its macros.
var backupParts = []backupPart{
	{"presets", "presets", func(b *Backup) bool { return b.Presets != nil },
		func(p *Proxy, b *Backup) (err error) {
			b.Presets, err = hack.SavedPresetsFile(p.hacksConfigPath())
			return err
		},
		func(_ *Proxy, b *Backup) error {
			for name := range b.Presets {
				if err := hack.ValidatePresetName(name); err != nil {
					return fmt.Errorf("preset %q: %w", name, err)
				}
			}
			return nil
		},
		func(p *Proxy, b *Backup) (int, []string, error) {
			return len(b.Presets), nil, hack.ReplacePresetsFile(p.hacksConfigPath(), b.Presets)
		}},
	{"binds", "key binds", func(b *Backup) bool { return b.Binds != nil },
		func(p *Proxy, b *Backup) error {
			s, err := p.bindStore()
			if err != nil {
				return err
			}
			binds := s.Snapshot()
			b.Binds = &binds
			return nil
		},
		func(_ *Proxy, b *Backup) error {
			binds, err := b.Binds.Check()
			b.Binds = &binds
			return err
		},
		func(p *Proxy, b *Backup) (int, []string, error) {
			s, err := p.bindStore()
			if err != nil {
				return 0, nil, err
			}
			return len(b.Binds.Keys), nil, s.Replace(*b.Binds)
		}},
	{"friends", "friends", func(b *Backup) bool { return b.Friends != nil },
		func(p *Proxy, b *Backup) error {
			path, err := p.dataFile("friends.json")
			if err == nil {
				err = hack.LoadFriends(path)
			}
			if err == nil {
				b.Friends = hack.ListFriends()
			}
			return err
		},
		func(_ *Proxy, b *Backup) (err error) { b.Friends, err = checkPlayerNames(b.Friends); return err },
		func(p *Proxy, b *Backup) (int, []string, error) {
			path, err := p.dataFile("friends.json")
			if err != nil {
				return 0, nil, err
			}
			return len(b.Friends), nil, hack.ReplaceFriends(path, b.Friends)
		}},
	{"mutes", "muted players", func(b *Backup) bool { return b.Mutes != nil },
		func(p *Proxy, b *Backup) error {
			m, err := p.muteList()
			if err == nil {
				b.Mutes = m.players()
			}
			return err
		},
		func(_ *Proxy, b *Backup) (err error) { b.Mutes, err = checkPlayerNames(b.Mutes); return err },
		func(p *Proxy, b *Backup) (int, []string, error) {
			m, err := p.muteList()
			if err != nil {
				return 0, nil, err
			}
			return len(b.Mutes), nil, m.replace(b.Mutes)
		}},
	{"waypoints", "waypoints", func(b *Backup) bool { return b.Waypoints != nil },
		func(p *Proxy, b *Backup) error {
			s, err := p.waypointStore()
			if err == nil {
				b.Waypoints = s.All()
			}
			return err
		},
		func(p *Proxy, b *Backup) error {
			s, err := p.waypointStore()
			if err == nil {
				b.Waypoints, err = s.Check(b.Waypoints)
			}
			return err
		},
		(*Proxy).writeWaypoints},
	{"auto_presets", "presets per world", func(b *Backup) bool { return b.AutoPresets != nil },
		func(p *Proxy, b *Backup) error {
			if b.AutoPresets = p.AutoPresets(); b.AutoPresets == nil {
				b.AutoPresets = map[string]string{}
			}
			return nil
		},
		func(_ *Proxy, b *Backup) error { return config.CheckAutoPresets(b.AutoPresets) },
		func(p *Proxy, b *Backup) (int, []string, error) {
			return len(b.AutoPresets), nil, p.UpdateConfigSettings(b.AutoPresets)
		}},
	{"macros", "macros", func(b *Backup) bool { return b.Macros != nil }, (*Proxy).readMacros,
		func(_ *Proxy, b *Backup) error { return macro.Validate(&macro.File{Macros: b.Macros}) },
		(*Proxy).writeMacros},
	{"profiles", "world tools", func(b *Backup) bool { return b.Profiles != nil },
		func(p *Proxy, b *Backup) error {
			s, err := p.profileStore()
			if err == nil {
				b.Profiles = s.All()
			}
			return err
		},
		func(_ *Proxy, b *Backup) (err error) { b.Profiles, err = config.CheckProfiles(b.Profiles); return err },
		(*Proxy).writeProfiles},
	{"modules", "modules", func(b *Backup) bool { return b.Modules != nil },
		func(p *Proxy, b *Backup) (err error) {
			if m, live := p.activeHacks(); live == nil {
				b.Modules = m.SavedModules()
				return nil
			}
			b.Modules, err = hack.SavedModulesFile(p.hacksConfigPath())
			return err
		},
		func(*Proxy, *Backup) error { return nil }, // what this version does not know becomes a warning
		func(p *Proxy, b *Backup) (int, []string, error) {
			n, warnings, live := 0, []string(nil), false
			for _, m := range p.liveHacks() {
				count, more, err := m.RestoreModules(b.Modules)
				if err != nil && m.Stopped() {
					continue // it saved before it ended
				}
				if err != nil {
					return 0, nil, err
				}
				n, live = count, true
				for _, w := range more {
					if !slices.Contains(warnings, w) {
						warnings = append(warnings, w)
					}
				}
			}
			if live {
				return n, warnings, nil
			}
			return hack.RestoreModulesFile(p.hacksConfigPath(), b.Modules)
		}},
}

func newBackup() Backup { return Backup{Version: backupVersion, CreatedAt: time.Now().UTC()} }

// ExportBackup collects everything the player set up. A part that cannot be read is left out and
// named in Warnings.
func (p *Proxy) ExportBackup() Backup {
	p.backupMu.Lock()
	defer p.backupMu.Unlock()
	b := newBackup()
	for _, part := range backupParts {
		if err := part.read(p, &b); err != nil {
			b.Warnings = append(b.Warnings, fmt.Sprintf("Without the %s: %v", part.label, err))
		}
	}
	return b
}

// ParseBackup reads a backup file and checks its version and shape.
func ParseBackup(data []byte) (Backup, error) {
	var head struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &head); err != nil || head.Version < 1 {
		return Backup{}, fmt.Errorf("%w: it is not an mcproxy backup file", ErrBadBackup)
	}
	if head.Version > backupVersion {
		return Backup{}, fmt.Errorf("%w: a newer version of mcproxy made it", ErrBadBackup)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var b Backup
	if err := d.Decode(&b); err != nil {
		return Backup{}, fmt.Errorf("%w: %w", ErrBadBackup, err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return Backup{}, fmt.Errorf("%w: there is more after its end", ErrBadBackup)
	}
	return b, nil
}

// RestoreBackup replaces the named parts (nil = all b holds) with the backup's, in the running game
// too. Everything is checked first and the state from before is kept for UndoBackup. When a part
// cannot be written, the ones before it go back to what they were.
func (p *Proxy) RestoreBackup(b Backup, parts []string) (BackupResult, error) {
	p.backupMu.Lock()
	defer p.backupMu.Unlock()
	return p.restoreBackupLocked(b, parts)
}

// UndoBackup puts back the state from before the last restore. Undoing again redoes the restore.
func (p *Proxy) UndoBackup() (BackupResult, error) {
	p.backupMu.Lock()
	defer p.backupMu.Unlock()
	path, err := p.dataFile(backupUndoFile)
	if err != nil {
		return BackupResult{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return BackupResult{}, ErrNoBackupUndo
	}
	if err != nil {
		return BackupResult{}, err
	}
	b, err := ParseBackup(data)
	if err != nil {
		return BackupResult{}, err
	}
	return p.restoreBackupLocked(b, nil)
}

func (p *Proxy) restoreBackupLocked(b Backup, ids []string) (BackupResult, error) {
	parts, err := chooseBackupParts(&b, ids)
	if err != nil {
		return BackupResult{}, err
	}
	for _, part := range parts {
		if err := part.check(p, &b); err != nil {
			return BackupResult{}, fmt.Errorf("%w: %w", ErrBadBackup, err)
		}
	}
	if jobs := p.runningJobs(); len(jobs) > 0 {
		return BackupResult{}, fmt.Errorf("%w: stop what is running first (%s)", ErrBackupBlocked, strings.Join(jobs, ", "))
	}
	undoPath, err := p.dataFile(backupUndoFile)
	if err != nil {
		return BackupResult{}, err
	}
	before := newBackup()
	for _, part := range parts {
		if err := part.read(p, &before); err != nil {
			return BackupResult{}, fmt.Errorf("%w: your current %s could not be saved first: %w", ErrBackupBlocked, part.label, err)
		}
	}
	oldUndo, oldErr := os.ReadFile(undoPath)
	if err := fsutil.WriteJSONAtomic(undoPath, before, 0o600); err != nil {
		return BackupResult{}, fmt.Errorf("%w: your current setup could not be saved first: %w", ErrBackupBlocked, err)
	}

	res := BackupResult{Restored: map[string]int{}, Warnings: []string{}}
	for i, part := range parts {
		n, warnings, err := part.write(p, &b)
		if err == nil {
			res.Restored[part.id] = n
			res.Warnings = append(res.Warnings, warnings...)
			continue
		}
		err = fmt.Errorf("the %s could not be restored: %w", part.label, err)
		for _, done := range slices.Backward(parts[:i+1]) {
			_, _, _ = done.write(p, &before) // stillAs below is what counts
		}
		if !p.stillAs(before, parts) {
			return BackupResult{}, fmt.Errorf("%w, and not all of your setup from before could be put back; Undo tries that again", err)
		}
		if oldErr == nil { // the undo copy is the current state now; keep the one that is worth something
			_ = fsutil.WriteFileAtomic(undoPath, oldUndo, 0o600)
		} else {
			_ = os.Remove(undoPath)
		}
		return BackupResult{}, fmt.Errorf("%w, everything is as it was", err)
	}
	return res, nil
}

// stillAs reports whether the current state of parts is what before holds.
func (p *Proxy) stillAs(before Backup, parts []backupPart) bool {
	now := Backup{Version: before.Version, CreatedAt: before.CreatedAt}
	for _, part := range parts {
		if part.read(p, &now) != nil {
			return false
		}
	}
	a, errA := json.Marshal(before)
	b, errB := json.Marshal(now)
	return errA == nil && errB == nil && bytes.Equal(a, b)
}

func chooseBackupParts(b *Backup, ids []string) ([]backupPart, error) {
	for _, id := range ids {
		i := slices.IndexFunc(backupParts, func(part backupPart) bool { return part.id == id })
		if i < 0 {
			return nil, fmt.Errorf("%w: there is no part called %q", ErrBadBackup, id)
		}
		if !backupParts[i].has(b) {
			return nil, fmt.Errorf("%w: it holds no %s", ErrBadBackup, backupParts[i].label)
		}
	}
	var parts []backupPart
	for _, part := range backupParts {
		if part.has(b) && (ids == nil || slices.Contains(ids, part.id)) {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("%w: there is nothing to restore", ErrBadBackup)
	}
	return parts, nil
}

// jobLabels are the names the launcher shows for running jobs.
var jobLabels = map[string]string{
	"miner": "Diamond Miner", "area": "Area Mine", "automine": "Auto Mine", "place": "Auto Place",
	"tunnel": "Tunnel", "tunnel3x3": "Tunnel", "surface": "Go to surface", "build": "AutoBuild", "organize": "Organizer",
	"move": "Walk to a place", "elytra": "Elytra flight", "macros": "Macros", "vein": "Vein Miner", "chop": "Tree Chop",
}

func (p *Proxy) runningJobs() []string {
	var jobs []string
	for _, m := range p.liveHacks() {
		for _, id := range m.LiveState().Jobs {
			if label, ok := jobLabels[id]; ok {
				id = label
			}
			if !slices.Contains(jobs, id) {
				jobs = append(jobs, id)
			}
		}
	}
	return jobs
}

// dataFile is the path of one of the proxy's own data files.
func (p *Proxy) dataFile(name string) (string, error) {
	dir := p.resolvedDataDir()
	if dir == "" {
		return "", errors.New("the data folder is not available")
	}
	return filepath.Join(dir, name), nil
}

func (p *Proxy) waypointStore() (*nav.WaypointStore, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.waypoints == nil {
		return nil, errors.New("the waypoints file could not be opened")
	}
	return p.waypoints, nil
}

func (p *Proxy) profileStore() (*config.ProfileStore, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.profiles == nil {
		return nil, errors.New("the world tools file could not be opened")
	}
	return p.profiles, nil
}

// muteAccess is the mute list of the running game, or the saved one. replace reaches every session.
type muteAccess struct {
	players func() []string
	replace func([]string) error
}

func (p *Proxy) muteList() (muteAccess, error) {
	var logs []*hack.ChatLog
	for _, m := range p.liveHacks() {
		mod, _ := m.Module("chatlog")
		if cl, ok := mod.(*hack.ChatLog); ok {
			logs = append(logs, cl)
		}
	}
	if len(logs) > 0 {
		return muteAccess{logs[0].MutedPlayers, func(names []string) error {
			for _, cl := range logs {
				if err := cl.ReplaceMutes(names); err != nil {
					return err
				}
			}
			return nil
		}}, nil
	}
	path, err := p.dataFile("social_mutes.json")
	if err != nil {
		return muteAccess{}, err
	}
	s := social.NewMuteStore(path)
	return muteAccess{s.Players, s.Replace}, nil
}

func checkPlayerNames(names []string) ([]string, error) {
	out := make([]string, 0, len(names))
	for _, name := range names {
		clean := strings.TrimSpace(social.StripFormatting(name))
		if clean == "" || utf8.RuneCountInString(clean) > maxPlayerNameRune || HasControlChars(clean) {
			return nil, fmt.Errorf("%q is not a player name", name)
		}
		if !slices.ContainsFunc(out, func(have string) bool { return strings.EqualFold(have, clean) }) {
			out = append(out, clean)
		}
	}
	return out, nil
}

func (p *Proxy) readMacros(b *Backup) error {
	path, err := p.dataFile("macros.json")
	if err != nil {
		return err
	}
	f, err := macro.LoadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		b.Macros = []macro.Macro{}
	case err != nil:
		return err
	default:
		b.Macros = append([]macro.Macro{}, f.Macros...)
	}
	return nil
}

func (p *Proxy) writeMacros(b *Backup) (int, []string, error) {
	path, err := p.dataFile("macros.json")
	if err != nil {
		return 0, nil, err
	}
	raw, err := json.MarshalIndent(macro.File{Macros: b.Macros}, "", "  ")
	if err != nil {
		return 0, nil, err
	}
	if _, err := macro.SaveFileAtomic(path, raw); err != nil {
		return 0, nil, err
	}
	for _, mm := range p.liveMacroMods() {
		if err := mm.Reload(); err != nil {
			return 0, nil, err
		}
	}
	return len(b.Macros), nil, nil
}

func (p *Proxy) writeWaypoints(b *Backup) (int, []string, error) {
	store, err := p.waypointStore()
	if err != nil {
		return 0, nil, err
	}
	if err := store.ReplaceAll(b.Waypoints); err != nil {
		return 0, nil, err
	}
	target := p.WorldTargetID()
	p.waypointsChanged(target, func(s *session) {
		if s.selectedWP == nil || s.selectedWP.ID == "" { // nothing tracked, or the last death
			return
		}
		if wp, ok := store.Find(target, s.selectedWP.ID); ok {
			s.selectedWP = &wp
		} else {
			s.selectedWP = nil
		}
	})
	n := 0
	for _, list := range b.Waypoints {
		n += len(list)
	}
	return n, nil, nil
}

func (p *Proxy) writeProfiles(b *Backup) (int, []string, error) {
	store, err := p.profileStore()
	if err != nil {
		return 0, nil, err
	}
	sessions := p.liveSessions()
	for _, s := range sessions { // all of them held, so none saves its old tools in between
		s.mu.Lock()
		defer s.mu.Unlock()
	}
	if err := store.ReplaceAll(b.Profiles); err != nil {
		return 0, nil, err
	}
	for _, s := range sessions {
		if err := s.takeProfileLocked(); err != nil {
			return 0, nil, err
		}
	}
	return len(b.Profiles), nil, nil
}

// takeProfileLocked switches the world tools to this world's saved profile without saving them, so
// that what the game cannot take (X-ray without block hashes) stays in the profile.
func (s *session) takeProfileLocked() error {
	if s.profiles == nil || s.target.ID == "" || !s.privateAllowed {
		return nil
	}
	profiles := s.profiles
	s.profiles = nil // saveToolsLocked does nothing without a store
	defer func() { s.profiles = profiles }()
	prof := profiles.Get(s.target.ID)
	f, err := xray.NewFilter(xray.Config{Preset: prof.XrayPreset, SelectedOres: prof.XrayOres})
	if err != nil {
		return err
	}
	s.xrayFilter, s.xrayStyle = f, prof.XrayStyleOrDefault()
	s.favorites = slices.Clone(prof.Favorites)
	s.beaconsEnabled = !prof.HideWaypointLabels
	if prof.HideWaypointLabels {
		_ = s.clearBeaconsLocked() // a failed write also ends the session's own loops
	}
	s.applyWorldPresetStateLocked(profileToolStates(prof))
	s.savedTools = s.toolProfileLocked()
	if s.xray {
		return s.syncOutlinesLocked(true)
	}
	return nil
}
