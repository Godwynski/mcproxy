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
