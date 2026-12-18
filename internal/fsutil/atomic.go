// Package fsutil provides concurrency-safe atomic file writes and debounced background flushing.
package fsutil

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var (
	pathLocksMu sync.Mutex
	pathLocks   = map[string]*sync.Mutex{}
)

func lockForPath(path string) *sync.Mutex {
	key := filepath.Clean(path)
	if abs, err := filepath.Abs(key); err == nil {
		key = abs
	}
	pathLocksMu.Lock()
	mu, ok := pathLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		pathLocks[key] = mu
	}
	pathLocksMu.Unlock()
	return mu
}

// WriteFileAtomic writes data to path via a unique temp file in the same directory, syncing and
// renaming atomically. Writes to the same path are serialized so concurrent callers never collide.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	if path == "" {
		return nil
	}
	mu := lockForPath(path)
	mu.Lock()
	defer mu.Unlock()

	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create directory %s: %w", dir, err)
		}
	}

	prefix := "." + filepath.Base(path) + "-*.tmp"
	f, err := os.CreateTemp(dir, prefix)
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tmpPath := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("write temp file for %s: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync temp file for %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close temp file for %s: %w", path, err)
	}
	if perm != 0 {
		_ = os.Chmod(tmpPath, perm)
	}
	if err := renameRetry(tmpPath, path); err != nil {
		return fmt.Errorf("rename temp file to %s: %w", path, err)
	}
	cleanup = false
	return nil
}

// renameRetry retries for up to about a quarter second: on Windows, antivirus or the search indexer
// can hold either file open for a moment, which makes a rename fail that would otherwise succeed.
func renameRetry(from, to string) error {
	var err error
	for i := range 10 {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 5 * time.Millisecond)
	}
	return err
}

// WriteJSONAtomic marshals v with indentation and writes it atomically to path.
func WriteJSONAtomic(path string, v any, perm os.FileMode) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal json for %s: %w", path, err)
	}
	return WriteFileAtomic(path, data, perm)
}

// ReadJSON decodes path into v and reports whether v was loaded. A missing file is (false, nil).
// A file that does not parse is renamed to path+".bad" and also gives (false, nil), so the caller
// starts empty and its next save cannot replace the user's data. If that rename fails, the parse
// error is returned and the caller must not write path. On false, v may hold partial data: discard it.
func ReadJSON(path string, v any) (bool, error) {
	if path == "" {
		return false, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, v); err != nil {
		bad := path + ".bad"
		if rerr := os.Rename(path, bad); rerr != nil {
			return false, fmt.Errorf("parse %s: %w", path, err)
		}
		slog.Warn("data file unreadable; moved aside", "path", path, "moved_to", bad, "err", err)
		return false, nil
	}
	return true, nil
}
