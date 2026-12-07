// Package logging configures structured slog output with size-based file rotation.
package logging

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	DefaultFile      = "logs/proxy.log"
	DefaultMaxSizeMB = 10
	DefaultMaxFiles  = 5
)

// Options configures Setup.
type Options struct {
	File      string    // Rotating log file path; empty disables file logging.
	Level     string    // debug, info, warn, error (default: info).
	JSON      bool      // Emit JSON lines when true, text when false.
	MaxSizeMB int       // Rotate active file when exceeding this size in MiB (default: 10).
	MaxFiles  int       // Total files to keep including active file (default: 5).
	Stderr    io.Writer // Destination for console output (default: os.Stderr).
}

// ParseLevel parses a log level name into a slog.Level.
func ParseLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid log level %q (want debug, info, warn, or error)", raw)
	}
}

// Setup builds a slog.Logger writing to stderr and, when opts.File is non-empty,
// to a size-rotating file writer. The caller should close the returned io.Closer.
func Setup(opts Options) (*slog.Logger, io.Closer, error) {
	level, err := ParseLevel(opts.Level)
	if err != nil {
		return nil, nil, err
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}

	out := stderr
	var closer io.Closer = nopCloser{}

	if strings.TrimSpace(opts.File) != "" {
		maxMB := opts.MaxSizeMB
		if maxMB <= 0 {
			maxMB = DefaultMaxSizeMB
		}
		maxFiles := opts.MaxFiles
		if maxFiles <= 0 {
			maxFiles = DefaultMaxFiles
		}
		rw, err := NewRotatingWriter(opts.File, int64(maxMB)*1024*1024, maxFiles)
		if err != nil {
			return nil, nil, err
		}
		out = io.MultiWriter(stderr, rw)
		closer = rw
	}

	hOpts := &slog.HandlerOptions{Level: level}
	var handler slog.Handler
	if opts.JSON {
		handler = slog.NewJSONHandler(out, hOpts)
	} else {
		handler = slog.NewTextHandler(out, hOpts)
	}
	return slog.New(handler), closer, nil
}

type nopCloser struct{}

func (nopCloser) Close() error { return nil }

// RotatingWriter is a concurrency-safe io.WriteCloser that rotates its target file
// when a write would exceed maxBytes, keeping at most maxFiles files total
// (the active file plus .1 through .(maxFiles-1)).
type RotatingWriter struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	maxFiles int
	file     *os.File
	size     int64
	closed   bool
}

// NewRotatingWriter opens (or creates) path for appending and prepares size-based rotation.
// maxBytes must be > 0. maxFiles <= 0 defaults to DefaultMaxFiles; maxFiles == 1 truncates
// in place without keeping numbered backups.
func NewRotatingWriter(path string, maxBytes int64, maxFiles int) (*RotatingWriter, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("log file path must not be empty")
	}
	if maxBytes <= 0 {
		return nil, fmt.Errorf("maxBytes must be positive, got %d", maxBytes)
	}
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFiles
	}
	w := &RotatingWriter{
		path:     path,
		maxBytes: maxBytes,
		maxFiles: maxFiles,
	}
	if err := w.openExistingOrNew(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *RotatingWriter) openExistingOrNew() error {
	if dir := filepath.Dir(w.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create log dir: %w", err)
		}
	}
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return fmt.Errorf("stat log file: %w", err)
	}
	w.file = f
	w.size = info.Size()
	return nil
}

// Write appends p to the active log file, rotating first if the write would exceed maxBytes.
func (w *RotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return 0, os.ErrClosed
	}
	if w.file == nil {
		if err := w.openExistingOrNew(); err != nil {
			return 0, err
		}
	}
	// Rotate only when the active file already has content so a single oversized
	// record still gets written instead of triggering an endless rotation loop.
	if w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotateLocked(); err != nil {
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *RotatingWriter) rotateLocked() error {
	if w.file != nil {
		if err := w.file.Close(); err != nil {
			return fmt.Errorf("close active log before rotate: %w", err)
		}
		w.file = nil
		w.size = 0
	}

	backups := w.maxFiles - 1
	if backups <= 0 {
		// Keep only the active file: truncate it in place.
		f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return fmt.Errorf("truncate log file: %w", err)
		}
		w.file = f
		w.size = 0
		return nil
	}

	// Remove the oldest backup if it exists, then shift .i -> .(i+1).
	oldest := w.backupPath(backups)
	if err := os.Remove(oldest); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove oldest log backup: %w", err)
	}
	for i := backups - 1; i >= 1; i-- {
		src := w.backupPath(i)
		dst := w.backupPath(i + 1)
		if err := os.Rename(src, dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("shift log backup %d: %w", i, err)
		}
	}
	if err := os.Rename(w.path, w.backupPath(1)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("rotate active log: %w", err)
	}

	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("reopen active log: %w", err)
	}
	w.file = f
	w.size = 0
	return nil
}

func (w *RotatingWriter) backupPath(index int) string {
	return fmt.Sprintf("%s.%d", w.path, index)
}

// Close flushes and closes the active log file. Safe to call multiple times.
func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil
	}
	w.closed = true
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}
