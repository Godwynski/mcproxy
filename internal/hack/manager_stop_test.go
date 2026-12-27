package hack

import (
	"path/filepath"
	"testing"
	"time"
)

// A restore that finds the session gone writes hacks.json itself, so nothing of that session may be written after it.
func TestStopSavesBeforeItCountsAsStopped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")
	m := NewManager(&fakeCtx{}, testWorld(), path, All())
	m.Start()
	m.saveMu.Lock() // the disk is slow
	stopped, restored := make(chan struct{}), make(chan error, 1)
	go func() { m.Stop(); close(stopped) }()
	go func() {
		for !m.Stopped() {
			time.Sleep(time.Millisecond)
		}
		_, _, err := RestoreModulesFile(path, map[string]SavedModule{"fastmine": {Settings: map[string]string{"level": "7"}}})
		restored <- err
	}()
	time.Sleep(50 * time.Millisecond)
	m.saveMu.Unlock()
	<-stopped
	if err := <-restored; err != nil {
		t.Fatal(err)
	}
	saved, err := SavedModulesFile(path)
	if err != nil || saved["fastmine"].Settings["level"] != "7" {
		t.Fatalf("the leaving session wrote over the restore: %+v, err %v", saved["fastmine"], err)
	}
}

// Stop saves with the manager locked, so no other save may take the locks the other way round.
func TestStopWhileOthersSaveDoesNotHang(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")
	for range 10 {
		m := NewManager(&fakeCtx{}, testWorld(), path, All())
		m.Start()
		done := make(chan struct{}, 4)
		for _, work := range []func(){
			m.Stop,
			func() { _ = m.Set("fastmine", "level", "3") },
			func() { _, _, _ = m.RestoreModules(map[string]SavedModule{"fastmine": {}}) },
			func() { _ = SetSettingFile(path, "fastmine", "level", "4") },
		} {
			go func() { work(); done <- struct{}{} }()
		}
		for range 4 {
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("deadlock between a save and the end of the session")
			}
		}
	}
}
