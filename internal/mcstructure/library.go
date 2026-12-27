package mcstructure

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode"

	"mcproxy/internal/fsutil"
)

const UploadLimit = 24 << 20

type Library struct {
	Dir string
}

type LibraryEntry struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Size   [3]int32 `json:"size"`
	Blocks int      `json:"blocks"`
	// Draft marks a plan the Builder made and nobody saved by name: List leaves it out.
	Draft bool `json:"draft,omitempty"`
}

var libraryWrites sync.Mutex

// Import adds a structure file to the library. A file that is there already keeps its name, unless it was a draft.
func (l Library) Import(name string, raw []byte) (LibraryEntry, error) {
	return l.store(name, raw, false)
}

func (l Library) store(name string, raw []byte, draft bool) (LibraryEntry, error) {
	name = strings.TrimSpace(name)
	ext := strings.ToLower(filepath.Ext(name))
	if len(name) > 180 || strings.ContainsAny(name, `/\:<>"|?*`) ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 || ext != ".mcstructure" && javaParsers[ext] == nil {
		return LibraryEntry{}, errors.New("choose a .mcstructure, .litematic, .schem or .nbt file, without a path")
	}
	if len(raw) > UploadLimit {
		return LibraryEntry{}, fmt.Errorf("structure upload exceeds %d MiB", UploadLimit>>20)
	}
	if l.Dir == "" {
		return LibraryEntry{}, errors.New("structure library is unavailable")
	}
	if ext != ".mcstructure" { // Java files are stored converted, under their own name
		converted, err := javaToStructure(ext, raw)
		if err != nil {
			return LibraryEntry{}, err
		}
		raw = converted
	}
	structure, err := Parse(raw)
	if err != nil {
		return LibraryEntry{}, err
	}
	digest := sha256.Sum256(raw)
	id := hex.EncodeToString(digest[:])
	entry := LibraryEntry{ID: id, Name: name, Size: structure.Size, Blocks: structure.Imported, Draft: draft}

	libraryWrites.Lock()
	defer libraryWrites.Unlock()
	existing, err := l.entry(id)
	if err == nil {
		if draft || !existing.Draft {
			entry = existing
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return LibraryEntry{}, err
	}
	if err := fsutil.WriteFileAtomic(l.path(id, ".mcstructure"), raw, 0o600); err != nil {
		return LibraryEntry{}, err
	}
	if err := fsutil.WriteJSONAtomic(l.path(id, ".json"), entry, 0o600); err != nil {
		return LibraryEntry{}, err
	}
	return entry, nil
}

// List is the library without its drafts, by name.
func (l Library) List() ([]LibraryEntry, error) {
	items := []LibraryEntry{}
	if l.Dir == "" {
		return items, errors.New("structure library is unavailable")
	}
	entries, err := os.ReadDir(l.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return items, nil
	}
	if err != nil {
		return items, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if !ValidStructureID(id) {
			continue
		}
		item, err := l.entry(id)
		if err != nil { // one damaged entry must not hide the rest of the library
			slog.Warn("skipping unreadable structure library entry", "id", id, "err", err)
			continue
		}
		if !item.Draft {
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := strings.ToLower(items[i].Name), strings.ToLower(items[j].Name)
		if a == b {
			return items[i].ID < items[j].ID
		}
		return a < b
	})
	return items, nil
}

func (l Library) Open(id string) (LibraryEntry, *Structure, error) {
	entry, err := l.entry(id)
	if err != nil {
		return LibraryEntry{}, nil, err
	}
	file, err := os.Open(l.path(id, ".mcstructure"))
	if err != nil {
		return LibraryEntry{}, nil, err
	}
	defer file.Close()
	raw, err := readStructureBytes(file)
	if err != nil {
		return LibraryEntry{}, nil, err
	}
	digest := sha256.Sum256(raw)
	if hex.EncodeToString(digest[:]) != id {
		return LibraryEntry{}, nil, errors.New("saved structure content no longer matches its identifier")
	}
	structure, err := Parse(raw)
	return entry, structure, err
}

func ValidStructureID(id string) bool {
	if len(id) != 2*sha256.Size || id != strings.ToLower(id) {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (l Library) path(id, suffix string) string {
	return filepath.Join(l.Dir, id+suffix)
}

func (l Library) entry(id string) (LibraryEntry, error) {
	var entry LibraryEntry
	if l.Dir == "" || !ValidStructureID(id) {
		return entry, errors.New("invalid structure identifier")
	}
	raw, err := os.ReadFile(l.path(id, ".json"))
	if err != nil {
		return entry, err
	}
	if err := json.Unmarshal(raw, &entry); err != nil {
		return entry, err
	}
	if entry.ID != id || entry.Name == "" {
		return LibraryEntry{}, errors.New("invalid library entry")
	}
	return entry, nil
}
