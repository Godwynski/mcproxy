package fsutil

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWriteJSONAtomicConcurrentNoCollision(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")

	const workers = 16
	const iters = 20
	var wg sync.WaitGroup
	errCh := make(chan error, workers*iters)

	for w := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range iters {
				payload := map[string]int{"worker": id, "iter": i}
				if err := WriteJSONAtomic(path, payload, 0o600); err != nil {
					errCh <- err
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent WriteJSONAtomic failed: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read final file: %v", err)
	}
	var got map[string]int
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("final file invalid JSON: %v (%q)", err, string(data))
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

func TestDebouncerCoalescesSingleInFlightAndFlush(t *testing.T) {
	var calls atomic.Int32
	var active atomic.Int32
	var maxActive atomic.Int32

	d := NewDebouncer(30*time.Millisecond, func() error {
		cur := active.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		active.Add(-1)
		calls.Add(1)
		return nil
	})

	// Rapid triggers coalesce into a single debounced write.
	for range 20 {
		d.Trigger()
	}
	if calls.Load() != 0 {
		t.Fatalf("debouncer fired synchronously on Trigger: calls=%d", calls.Load())
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	for calls.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if calls.Load() != 1 {
		t.Fatalf("coalesced calls = %d, want 1", calls.Load())
	}
	if maxActive.Load() > 1 {
		t.Fatalf("max concurrent writes = %d, want <= 1", maxActive.Load())
	}

	// Trigger and Stop flushes synchronously.
	d.Trigger()
	if err := d.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls after Stop = %d, want 2", calls.Load())
	}
}

// A failed save must stay pending so a later Flush retries it instead of dropping it.
func TestDebouncerRetriesAfterFailedSave(t *testing.T) {
	var calls atomic.Int32
	d := NewDebouncer(time.Hour, func() error {
		if calls.Add(1) == 1 {
			return errors.New("disk full")
		}
		return nil
	})
	d.Trigger()
	if err := d.Flush(); err == nil {
		t.Fatal("first flush hid the error")
	}
	if err := d.Flush(); err != nil || calls.Load() != 2 {
		t.Fatalf("retry: err %v calls %d, want nil and 2", err, calls.Load())
	}
	if err := d.Flush(); err != nil || calls.Load() != 2 {
		t.Fatalf("clean flush ran the save again: calls %d", calls.Load())
	}

	// The background timer path keeps failed work too.
	calls.Store(0)
	bg := NewDebouncer(10*time.Millisecond, func() error {
		if calls.Add(1) == 1 {
			return errors.New("locked")
		}
		return nil
	})
	bg.Trigger()
	deadline := time.Now().Add(time.Second)
	for calls.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := bg.Stop(); err != nil || calls.Load() != 2 {
		t.Fatalf("stop after failed timer save: err %v calls %d, want nil and 2", err, calls.Load())
	}
}

func TestReadJSON(t *testing.T) {
	dir := t.TempDir()
	var v struct{ N int }

	if ok, err := ReadJSON(filepath.Join(dir, "missing.json"), &v); ok || err != nil {
		t.Fatalf("missing file = (%v, %v), want (false, nil)", ok, err)
	}

	good := filepath.Join(dir, "good.json")
	if err := os.WriteFile(good, []byte(`{"N": 7}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := ReadJSON(good, &v); !ok || err != nil || v.N != 7 {
		t.Fatalf("good file = (%v, %v, %d), want (true, nil, 7)", ok, err, v.N)
	}

	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"N": `), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := ReadJSON(bad, &v); ok || err != nil {
		t.Fatalf("damaged file = (%v, %v), want (false, nil)", ok, err)
	}
	if _, err := os.Stat(bad); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("damaged file still in place: %v", err)
	}
	if got, err := os.ReadFile(bad + ".bad"); err != nil || string(got) != `{"N": ` {
		t.Fatalf("damaged file not kept: %q %v", got, err)
	}

	// The .bad slot is taken by a non-empty directory: the parse error comes back.
	if err := os.Remove(bad + ".bad"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte(`{"N": `), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bad+".bad", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if ok, err := ReadJSON(bad, &v); ok || err == nil || !strings.Contains(err.Error(), "bad.json") {
		t.Fatalf("unmovable damaged file = (%v, %v), want parse error", ok, err)
	}
}

// Another process holding the file for a moment must not lose the save.
func TestWriteFileAtomicSurvivesBriefLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	release := time.AfterFunc(30*time.Millisecond, func() { _ = held.Close() })
	defer release.Stop()
	if err := WriteFileAtomic(path, []byte("new"), 0o600); err != nil {
		t.Fatalf("save lost while the file was briefly open: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Fatalf("content = %q, want new", got)
	}
}

func TestWriteFileAtomicReportsPermanentFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.MkdirAll(filepath.Join(path, "child"), 0o700); err != nil { // a folder can never be replaced by a file
		t.Fatal(err)
	}
	if err := WriteFileAtomic(path, []byte("x"), 0o600); err == nil {
		t.Fatal("writing over a folder reported success")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temp file left behind: %v", entries)
	}
}
