package hack

import (
	"fmt"
	"path/filepath"
	"slices"
	"sync"

	"mcproxy/internal/fsutil"
)

// JobRun is one finished run of a long job, as history.json and the web page hold it.
type JobRun struct {
	ID     string `json:"id"`
	At     int64  `json:"at"`               // start, Unix milliseconds
	Ms     int64  `json:"ms"`               // how long it ran
	Status string `json:"status,omitempty"` // the last thing it said it was doing
	Why    string `json:"why,omitempty"`    // the chat line it stopped with, if it said one
}

const (
	historyMax     = 100
	historyMinMs   = 2000 // a run shorter than this never really started
	historyTextMax = 200  // characters kept of Status and Why
)

type historyFile struct {
	Runs []JobRun `json:"runs"`
}

var historyFileMu sync.Mutex

func historyPath(hacksPath string) string {
	return filepath.Join(filepath.Dir(hacksPath), "history.json")
}

func readHistoryLocked(hacksPath string) ([]JobRun, error) {
	var f historyFile
	if _, err := fsutil.ReadJSON(historyPath(hacksPath), &f); err != nil {
		return nil, fmt.Errorf("read job history: %w", err)
	}
	return tidyRuns(f.Runs), nil
}

func writeHistoryLocked(hacksPath string, runs []JobRun) error {
	return fsutil.WriteJSONAtomic(historyPath(hacksPath), historyFile{Runs: runs}, 0o600)
}

// tidyRuns drops unusable and repeated runs, puts the newest first and caps the list.
func tidyRuns(runs []JobRun) []JobRun {
	type key struct {
		id string
		at int64
	}
	seen := map[key]bool{}
	out := []JobRun{}
	for _, r := range runs {
		k := key{r.ID, r.At}
		if r.ID == "" || len(r.ID) > 32 || r.At <= 0 || r.Ms < historyMinMs || seen[k] {
			continue
		}
		seen[k] = true
		r.Status, r.Why = clipText(r.Status), clipText(r.Why)
		out = append(out, r)
	}
	slices.SortStableFunc(out, func(a, b JobRun) int { return int((b.At + b.Ms) - (a.At + a.Ms)) })
	return out[:min(len(out), historyMax)]
}

func clipText(s string) string {
	if r := []rune(s); len(r) > historyTextMax {
		return string(r[:historyTextMax])
	}
	return s
}

// ReadHistory returns the finished runs kept beside hacksPath, newest first.
func ReadHistory(hacksPath string) ([]JobRun, error) {
	if hacksPath == "" {
		return []JobRun{}, nil
	}
	historyFileMu.Lock()
	defer historyFileMu.Unlock()
	return readHistoryLocked(hacksPath)
}

// AddHistory merges runs into the history; one already there (same job and start) is not added twice.
func AddHistory(hacksPath string, runs ...JobRun) ([]JobRun, error) {
	if hacksPath == "" {
		return []JobRun{}, nil
	}
	historyFileMu.Lock()
	defer historyFileMu.Unlock()
	old, err := readHistoryLocked(hacksPath)
	if err != nil {
		return nil, err
	}
	all := tidyRuns(append(old, runs...))
	return all, writeHistoryLocked(hacksPath, all)
}

// ClearHistory empties the history and returns what it held, so it can be put back.
func ClearHistory(hacksPath string) ([]JobRun, error) {
	if hacksPath == "" {
		return []JobRun{}, nil
	}
	historyFileMu.Lock()
	defer historyFileMu.Unlock()
	old, err := readHistoryLocked(hacksPath)
	if err != nil {
		return nil, err
	}
	return old, writeHistoryLocked(hacksPath, []JobRun{})
}
