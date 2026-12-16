package social

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStripFormattingAndAtomicMutePersistence(t *testing.T) {
	if got := StripFormatting("§l§bHello §rWorld§"); got != "Hello World" {
		t.Fatalf("StripFormatting = %q", got)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "mutes.json")
	ms := NewMuteStore(path)
	added, err := ms.Mute("Alice")
	if err != nil || !added {
		t.Fatalf("Mute Alice: added=%v err=%v", added, err)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("leftover temp file after atomic write: %v", err)
	}
	if added2, _ := ms.Mute("alice"); added2 {
		t.Fatal("duplicate case-insensitive mute returned added=true")
	}

	reloaded := NewMuteStore(path)
	if !reloaded.IsPlayerMuted("ALICE") {
		t.Fatal("reloaded MuteStore lost muted player")
	}
	if removed, err := reloaded.Unmute("alice"); err != nil || !removed {
		t.Fatalf("Unmute: removed=%v err=%v", removed, err)
	}
	if reloaded.IsPlayerMuted("Alice") {
		t.Fatal("Alice still muted after Unmute")
	}
}

func TestDailyLoggerResumesExistingSizeAndRotates(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 23, 23, 59, 0, 0, time.UTC)
	l1 := NewDailyLogger(dir, 90, func() time.Time { return now })
	if err := l1.Write(ChatEntry{Time: now, Type: "chat", Sender: "A", Message: "first line"}); err != nil {
		t.Fatalf("write 1: %v", err)
	}
	if err := l1.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopening on same day counts existing bytes toward cap.
	l2 := NewDailyLogger(dir, 90, func() time.Time { return now })
	defer l2.Close()
	if err := l2.Write(ChatEntry{Time: now, Type: "chat", Sender: "A", Message: "this second line is long enough to exceed 90 bytes total"}); err != ErrLogCapReached {
		t.Fatalf("expected ErrLogCapReached, got %v", err)
	}
}

func TestRingBufferAndTrackerConcurrentAccess(t *testing.T) {
	rb := NewRingBuffer(300)
	tr := NewPlayerTracker(filepath.Join(t.TempDir(), "seen.json"), nil)

	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		for i := 0; i < 400; i++ {
			rb.Add(ChatEntry{Type: "chat", Sender: "P", Message: "hi"})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			_, _ = rb.Since(uint64(i))
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			tr.ApplyPlayerList([]PlayerEntry{{ActionType: ActionAdd, UUID: "u1", Name: "Bob"}}, "Me")
			tr.ApplyPlayerList([]PlayerEntry{{ActionType: ActionRemove, UUID: "u1"}}, "Me")
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = tr.Snapshot(nil)
		}
	}()
	wg.Wait()

	if rb.Len() != 300 {
		t.Fatalf("ring buffer len = %d, want 300", rb.Len())
	}
	persisted := LoadPersistedPlayers(tr.path, nil)
	if len(persisted) != 1 || persisted[0].Name != "Bob" || persisted[0].Online {
		t.Fatalf("LoadPersistedPlayers = %+v", persisted)
	}
}

func TestPlayerTrackerDebouncedNoPacketPathIO(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "social_seen.json")
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)

	tr := newPlayerTrackerWithDelay(path, func() time.Time { return now }, 80*time.Millisecond)
	defer tr.Close()

	// ApplyPlayerList and EnterRange must NOT write synchronously on the packet path.
	tr.ApplyPlayerList([]PlayerEntry{
		{ActionType: ActionAdd, UUID: "u1", Name: "Alice"},
	}, "Me")
	tr.EnterRange(10, "Alice", "Me")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("social_seen.json written synchronously on packet path (stat err=%v)", err)
	}

	// After debounce delay, background flusher writes it.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("debounced social_seen.json not written: %v", err)
	}
}

// A failed save keeps the tracker's changes, so the next flush writes them.
func TestPlayerTrackerKeepsChangesWhenSaveFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "social_seen.json")
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	tr := newPlayerTrackerWithDelay(path, func() time.Time { return now }, time.Hour)
	if err := os.Mkdir(path, 0o700); err != nil { // a directory where the file should go, after load
		t.Fatal(err)
	}
	tr.ApplyPlayerList([]PlayerEntry{{ActionType: ActionAdd, UUID: "u1", Name: "Alice"}}, "Me")
	if err := tr.Flush(); err == nil {
		t.Fatal("flush into a directory succeeded")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := tr.Close(); err != nil {
		t.Fatalf("retry on close: %v", err)
	}
	if recs := LoadPersistedPlayers(path, nil); len(recs) != 1 || recs[0].Name != "Alice" {
		t.Fatalf("Alice was not saved after the retry: %+v", recs)
	}
}

// A disk error must not drop the queued chat lines; the next flush writes them.
func TestDailyLoggerKeepsLinesWhenDiskFails(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	if err := os.WriteFile(logs, nil, 0o600); err != nil { // a file where the logs folder should go
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	l := newDailyLoggerWithDelay(dir, 0, func() time.Time { return now }, time.Hour)
	l.Enqueue(ChatEntry{Time: now, Type: "chat", Sender: "A", Message: "kept line"})
	if err := l.Flush(); err == nil {
		t.Fatal("flush with a blocked logs folder succeeded")
	}
	if err := os.Remove(logs); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("retry on close: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(logs, "chat", "2026-12-08.log"))
	if err != nil || !strings.Contains(string(data), "kept line") {
		t.Fatalf("line lost after the retry: %v %q", err, data)
	}
}

// pinDamaged writes damaged bytes to path and blocks path+".bad", so the file can be neither
// parsed nor moved aside.
func pinDamaged(t *testing.T, path string) []byte {
	t.Helper()
	damaged := []byte(`{"players": ["Alice",]}`)
	if err := os.WriteFile(path, damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".bad", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path+".bad", "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return damaged
}

func TestDamagedMuteAndSeenFilesAreNeverReplaced(t *testing.T) {
	now := func() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) }
	for _, pinned := range []bool{false, true} {
		dir := t.TempDir()
		mutePath := filepath.Join(dir, "mutes.json")
		seenPath := filepath.Join(dir, "social_seen.json")
		damaged := []byte(`{"players": ["Alice",]}`)
		if pinned {
			pinDamaged(t, mutePath)
			pinDamaged(t, seenPath)
		} else {
			for _, p := range []string{mutePath, seenPath} {
				if err := os.WriteFile(p, damaged, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		ms := NewMuteStore(mutePath)
		if _, err := ms.Mute("Bob"); err != nil {
			t.Fatal(err)
		}
		tr := newPlayerTrackerWithDelay(seenPath, now, time.Hour)
		tr.ApplyPlayerList([]PlayerEntry{{ActionType: ActionAdd, UUID: "u1", Name: "Bob"}}, "Me")
		if err := tr.Close(); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{mutePath, seenPath} {
			keep := p + ".bad"
			if pinned {
				keep = p
			}
			if got, err := os.ReadFile(keep); err != nil || string(got) != string(damaged) {
				t.Fatalf("pinned=%v: damaged %s not kept at %s: %q %v", pinned, filepath.Base(p), keep, got, err)
			}
		}
	}
}

func TestRingBufferLatestTracksNewestSeqAfterEviction(t *testing.T) {
	rb := NewRingBuffer(2)
	if rb.Latest() != 0 {
		t.Fatalf("empty latest = %d", rb.Latest())
	}
	for i := 0; i < 5; i++ {
		rb.Add(ChatEntry{Message: "m"})
	}
	if rb.Latest() != 5 || rb.Len() != 2 {
		t.Fatalf("latest = %d len = %d, want 5 and 2", rb.Latest(), rb.Len())
	}
}
