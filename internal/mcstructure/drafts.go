package mcstructure

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"
)

// ImportDraft stores a plan made in the game under a name, outside the list the player sees. A plan that
// is in the library already stays there.
func (l Library) ImportDraft(name string, raw []byte) (LibraryEntry, error) {
	return l.store(name, raw, true)
}

// RemoveDrafts deletes the drafts last written before the given time, except those in keep, and returns
// how many went.
func (l Library) RemoveDrafts(keep []string, before time.Time) (int, error) {
	if l.Dir == "" {
		return 0, errors.New("structure library is unavailable")
	}
	libraryWrites.Lock()
	defer libraryWrites.Unlock()
	files, err := os.ReadDir(l.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	removed := 0
	for _, f := range files {
		id, isEntry := strings.CutSuffix(f.Name(), ".json")
		if !isEntry || !ValidStructureID(id) || slices.Contains(keep, id) {
			continue
		}
		entry, readErr := l.entry(id)
		info, infoErr := f.Info()
		if readErr != nil || infoErr != nil || !entry.Draft || !info.ModTime().Before(before) {
			continue
		}
		// The plan goes first: an entry without one is still a draft the next round can remove.
		if e := os.Remove(l.path(id, ".mcstructure")); e != nil && !errors.Is(e, fs.ErrNotExist) {
			err = errors.Join(err, e)
			continue
		}
		if e := os.Remove(l.path(id, ".json")); e != nil {
			err = errors.Join(err, e)
			continue
		}
		removed++
	}
	return removed, err
}
