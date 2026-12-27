package hack

import (
	"encoding/binary"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"mcproxy/internal/fsutil"
	"mcproxy/internal/mcstructure"
)

// What AutoBuild changed in the world, for undo and redo. Only what the server confirmed goes in.

const (
	journalBuilds   = 20
	journalCells    = 100_000 // in all builds together
	journalSaveWait = 30 * time.Second
	journalCellSize = 20 // bytes of one cell in the file
)

type buildChange struct{ before, after uint32 }

type buildRecord struct {
	ID        int64  `json:"id"` // when it began, Unix milliseconds
	Name      string `json:"name"`
	Key       string `json:"key"` // the job that made it
	Dimension int32  `json:"dimension"`
	Undone    bool   `json:"undone,omitempty"`
	Replay    string `json:"replay,omitempty"` // the last job that undid or redid it
	Cut       bool   `json:"cut,omitempty"`    // it was too big to keep all of it
	Packed    []byte `json:"cells"`

	cells map[mcstructure.Pos]buildChange
}

type buildJournal struct {
	records []*buildRecord // oldest first
	path    string
	dirty   bool
	saved   time.Time
}

type journalFile struct {
	Records []*buildRecord `json:"records"`
}

func buildJobKey(c BuilderConfig) string {
	return fmt.Sprintf("%s %d,%d,%d %d %s %d", c.StructureID, c.Anchor.X, c.Anchor.Y, c.Anchor.Z, c.Rotation, c.Mirror, c.Dimension)
}

// open loads the journal that belongs to the job file at jobPath.
func (j *buildJournal) open(jobPath string) {
	*j = buildJournal{}
	if jobPath == "" {
		return
	}
	j.path = strings.TrimSuffix(jobPath, ".json") + ".undo.json"
	var f journalFile
	if _, err := fsutil.ReadJSON(j.path, &f); err != nil {
		slog.Warn("the undo list of earlier builds cannot be read", "err", err)
		return
	}
	for _, r := range f.Records {
		if r == nil || len(r.Packed)%journalCellSize != 0 {
			continue
		}
		r.cells = make(map[mcstructure.Pos]buildChange, len(r.Packed)/journalCellSize)
		for raw := range slices.Chunk(r.Packed, journalCellSize) {
			n := func(i int) uint32 { return binary.LittleEndian.Uint32(raw[4*i:]) }
			r.cells[mcstructure.Pos{X: int32(n(0)), Y: int32(n(1)), Z: int32(n(2))}] = buildChange{n(3), n(4)}
		}
		r.Packed = nil
		j.records = append(j.records, r)
	}
}

// save writes the journal when it changed; without now at most every journalSaveWait.
func (j *buildJournal) save(now bool) error {
	if j.path == "" || !j.dirty || !now && time.Since(j.saved) < journalSaveWait {
		return nil
	}
	f := journalFile{Records: make([]*buildRecord, len(j.records))}
	for i, r := range j.records {
		out := *r
		out.Packed = make([]byte, 0, len(r.cells)*journalCellSize)
		for p, c := range r.cells {
			for _, v := range [...]uint32{uint32(p.X), uint32(p.Y), uint32(p.Z), c.before, c.after} {
				out.Packed = binary.LittleEndian.AppendUint32(out.Packed, v)
			}
		}
		f.Records[i] = &out
	}
	if err := fsutil.WriteJSONAtomic(j.path, f, 0o600); err != nil {
		return err
	}
	j.dirty, j.saved = false, time.Now()
	return nil
}

func (j *buildJournal) size() (n int) {
	for _, r := range j.records {
		n += len(r.cells)
	}
	return n
}

// note records one confirmed change of the running job. A break and the block that then takes its place
// are one change.
func (j *buildJournal) note(c BuilderConfig, name string, pos mcstructure.Pos, before, after uint32) {
	key := buildJobKey(c)
	if slices.ContainsFunc(j.records, func(r *buildRecord) bool { return r.Replay == key }) {
		return // an undo or a redo changes nothing that is not in the list already
	}
	var r *buildRecord
	if n := len(j.records); n > 0 {
		r = j.records[n-1]
	}
	if r == nil || r.Key != key || r.Undone {
		// Something new was built: what was undone before it cannot be redone any more.
		j.records = slices.DeleteFunc(j.records, func(r *buildRecord) bool { return r.Undone })
		if n := len(j.records) - journalBuilds + 1; n > 0 {
			j.records = slices.Delete(j.records, 0, n)
		}
		r = &buildRecord{ID: time.Now().UnixMilli(), Name: name, Key: key, Dimension: c.Dimension, cells: map[mcstructure.Pos]buildChange{}}
		if n := len(j.records); n > 0 {
			r.ID = max(r.ID, j.records[n-1].ID+1)
		}
		j.records = append(j.records, r)
	}
	j.dirty = true
	if first, ok := r.cells[pos]; ok {
		if first.before == after {
			delete(r.cells, pos)
		} else {
			r.cells[pos] = buildChange{first.before, after}
		}
		return
	}
	for j.size() >= journalCells {
		if len(j.records) == 1 {
			r.Cut = true
			return
		}
		j.records = slices.Delete(j.records, 0, 1)
	}
	r.cells[pos] = buildChange{before, after}
}

// next is the build that undo (or redo) takes: the newest one that stands, or the one undone last.
func (j *buildJournal) next(redo bool, id int64) *buildRecord {
	for i := range j.records {
		r := j.records[i]
		if !redo {
			r = j.records[len(j.records)-1-i]
		}
		if r.Undone == redo && (id == 0 || r.ID == id) {
			return r
		}
	}
	return nil
}

// journalChange is the hook of AutoBuild: the server confirmed that pos turned from before into after.
func (b *AutoBuilder) journalChange(pos mcstructure.Pos, before, after uint32) {
	if b.job != nil && b.blueprint != nil && before != after && before != 0 {
		b.journal.note(b.job.Config, strings.TrimSuffix(b.blueprint.Name, ".mcstructure"), pos, before, after)
	}
}

// blockID is what stands at pos now, 0 when that is not known.
func (b *AutoBuilder) blockID(w *World, pos mcstructure.Pos) uint32 {
	_, rid, _ := b.blockInfoAt(w, pos)
	return rid
}
