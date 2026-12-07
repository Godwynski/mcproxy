package logging

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestParseLevel(t *testing.T) {
	cases := []struct {
		in      string
		want    slog.Level
		wantErr bool
	}{
		{"", slog.LevelInfo, false},
		{"debug", slog.LevelDebug, false},
		{"DEBUG", slog.LevelDebug, false},
		{"  info  ", slog.LevelInfo, false},
		{"warn", slog.LevelWarn, false},
		{"warning", slog.LevelWarn, false},
		{"ERROR", slog.LevelError, false},
		{"trace", slog.LevelInfo, true},
		{"verbose", slog.LevelInfo, true},
	}
	for _, tc := range cases {
		got, err := ParseLevel(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseLevel(%q) error = nil, want error", tc.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseLevel(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseLevel(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestRotatingWriterValidation(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewRotatingWriter("", 100, 3); err == nil {
		t.Fatal("expected error for empty path")
	}
	if _, err := NewRotatingWriter(filepath.Join(dir, "a.log"), 0, 3); err == nil {
		t.Fatal("expected error for maxBytes=0")
	}
	if _, err := NewRotatingWriter(filepath.Join(dir, "a.log"), -10, 3); err == nil {
		t.Fatal("expected error for negative maxBytes")
	}
}

func TestRotatingWriterBoundaryAndRetention(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "sub", "proxy.log")

	// Max 10 bytes per file, keep 3 files total (proxy.log, .1, .2).
	w, err := NewRotatingWriter(logPath, 10, 3)
	if err != nil {
		t.Fatalf("NewRotatingWriter: %v", err)
	}
	defer w.Close()

	// Exact boundary: 5 + 5 = 10 bytes should NOT rotate.
	if _, err := w.Write([]byte("12345")); err != nil {
		t.Fatalf("write 1: %v", err)
	}
	if _, err := w.Write([]byte("67890")); err != nil {
		t.Fatalf("write 2: %v", err)
	}
	if _, err := os.Stat(logPath + ".1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no rotation at exact maxBytes boundary, stat err=%v", err)
	}

	// Next write crosses 10 bytes -> rotates "1234567890" into .1.
	if _, err := w.Write([]byte("aaaaabbbbb")); err != nil {
		t.Fatalf("write 3: %v", err)
	}
	// Another full chunk -> rotates "aaaaabbbbb" into .1 and "1234567890" into .2.
	if _, err := w.Write([]byte("cccccddddd")); err != nil {
		t.Fatalf("write 4: %v", err)
	}
	// One more -> prunes "1234567890"; active has "eeeee", .1 has "cccccddddd", .2 has "aaaaabbbbb".
	if _, err := w.Write([]byte("eeeee")); err != nil {
		t.Fatalf("write 5: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	checkContent := func(path, want string) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if string(b) != want {
			t.Fatalf("%s = %q, want %q", filepath.Base(path), string(b), want)
		}
	}
	checkContent(logPath, "eeeee")
	checkContent(logPath+".1", "cccccddddd")
	checkContent(logPath+".2", "aaaaabbbbb")

	if _, err := os.Stat(logPath + ".3"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected .3 to be pruned/absent, stat err=%v", err)
	}

	// Writing after Close returns os.ErrClosed.
	if _, err := w.Write([]byte("x")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Write after Close = %v, want os.ErrClosed", err)
	}
	// Double Close is safe.
	if err := w.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestRotatingWriterSingleFileMode(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "single.log")

	w, err := NewRotatingWriter(logPath, 8, 1)
	if err != nil {
		t.Fatalf("NewRotatingWriter: %v", err)
	}
	if _, err := w.Write([]byte("12345678")); err != nil {
		t.Fatalf("write 1: %v", err)
	}
	if _, err := w.Write([]byte("abcd")); err != nil {
		t.Fatalf("write 2: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read active: %v", err)
	}
	if string(got) != "abcd" {
		t.Fatalf("active = %q, want %q", string(got), "abcd")
	}
	if _, err := os.Stat(logPath + ".1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no backup file when maxFiles=1, stat err=%v", err)
	}
}

func TestRotatingWriterReopenPreservesSize(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "reopen.log")

	w1, err := NewRotatingWriter(logPath, 10, 2)
	if err != nil {
		t.Fatalf("open 1: %v", err)
	}
	if _, err := w1.Write([]byte("12345678")); err != nil {
		t.Fatalf("write 1: %v", err)
	}
	if err := w1.Close(); err != nil {
		t.Fatalf("close 1: %v", err)
	}

	w2, err := NewRotatingWriter(logPath, 10, 2)
	if err != nil {
		t.Fatalf("open 2: %v", err)
	}
	// 8 existing + 4 new = 12 > 10 -> must rotate immediately on reopen.
	if _, err := w2.Write([]byte("abcd")); err != nil {
		t.Fatalf("write 2: %v", err)
	}
	if err := w2.Close(); err != nil {
		t.Fatalf("close 2: %v", err)
	}

	active, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read active: %v", err)
	}
	backup, err := os.ReadFile(logPath + ".1")
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(active) != "abcd" || string(backup) != "12345678" {
		t.Fatalf("got active=%q backup=%q, want active=%q backup=%q", active, backup, "abcd", "12345678")
	}
}

func TestRotatingWriterOversizedSingleRecord(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "oversized.log")

	w, err := NewRotatingWriter(logPath, 5, 2)
	if err != nil {
		t.Fatalf("NewRotatingWriter: %v", err)
	}
	defer w.Close()

	big := []byte("0123456789")
	n, err := w.Write(big)
	if err != nil || n != len(big) {
		t.Fatalf("Write(big) = (%d, %v), want (%d, nil)", n, err, len(big))
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	got, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != string(big) {
		t.Fatalf("got %q, want %q", got, big)
	}
}

func TestRotatingWriterConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "concurrent.log")

	// Small rotation threshold to exercise rotation under concurrency.
	w, err := NewRotatingWriter(logPath, 256, 20)
	if err != nil {
		t.Fatalf("NewRotatingWriter: %v", err)
	}

	const workers = 8
	const perWorker = 25
	var wg sync.WaitGroup
	errCh := make(chan error, workers*perWorker)

	for g := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range perWorker {
				line := fmt.Sprintf("w=%02d i=%03d\n", id, i)
				if _, err := w.Write([]byte(line)); err != nil {
					errCh <- err
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent write error: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Count total lines across active file + backups.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) > 20 {
		t.Fatalf("file count = %d, want <= 20", len(entries))
	}
	totalLines := 0
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if line == "" {
				continue
			}
			if !strings.HasPrefix(line, "w=") {
				t.Fatalf("corrupted line in %s: %q", e.Name(), line)
			}
			totalLines++
		}
	}
	// With 200 lines of 11 bytes = 2200 bytes and 20*256 = 5120 capacity, no lines are pruned.
	if totalLines != workers*perWorker {
		t.Fatalf("total lines = %d, want %d", totalLines, workers*perWorker)
	}
}

func TestSetupDualOutputAndJSON(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "app.log")
	var stderr bytes.Buffer

	logger, closer, err := Setup(Options{
		File:   logPath,
		Level:  "warn",
		JSON:   true,
		Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}

	logger.Info("suppressed info")
	logger.Warn("visible warning", "port", 19135)
	if err := closer.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	fileBytes, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	for name, data := range map[string][]byte{"stderr": stderr.Bytes(), "file": fileBytes} {
		text := strings.TrimSpace(string(data))
		if strings.Contains(text, "suppressed info") {
			t.Fatalf("%s unexpectedly logged info at warn level: %s", name, text)
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(text), &rec); err != nil {
			t.Fatalf("%s is not valid JSON: %v (%q)", name, err, text)
		}
		if rec["msg"] != "visible warning" || rec["level"] != "WARN" {
			t.Fatalf("%s JSON record mismatch: %v", name, rec)
		}
	}
}

func TestSetupDisabledFileAndInvalidLevel(t *testing.T) {
	var stderr bytes.Buffer
	logger, closer, err := Setup(Options{
		File:   "",
		Level:  "debug",
		JSON:   false,
		Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("Setup stderr-only: %v", err)
	}
	logger.Debug("hello stderr")
	if err := closer.Close(); err != nil {
		t.Fatalf("Close nopCloser: %v", err)
	}
	if !strings.Contains(stderr.String(), "hello stderr") {
		t.Fatalf("stderr = %q, want debug message", stderr.String())
	}

	if _, _, err := Setup(Options{Level: "bogus", Stderr: &stderr}); err == nil {
		t.Fatal("expected error for invalid log level")
	}
}
