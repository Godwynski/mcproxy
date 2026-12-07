// Package fsutil provides concurrency-safe atomic file writes and debounced background flushing.
package fsutil

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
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
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename temp file to %s: %w", path, err)
	}
	cleanup = false
	return nil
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
