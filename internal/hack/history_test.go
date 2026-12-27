package hack

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
)

func TestHistoryMergesCapsAndClears(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")
	if runs, err := ReadHistory(path); err != nil || len(runs) != 0 {
		t.Fatal(runs, err)
	}
	run := func(at int64) JobRun { return JobRun{ID: "miner", At: at, Ms: 5000} }
	long := JobRun{ID: "tunnel", At: 10, Ms: 2000, Why: strings.Repeat("é", 300)}
	runs, err := AddHistory(path, run(1000), long, run(1000), JobRun{ID: "miner", At: 2, Ms: 1999}, JobRun{At: 3, Ms: 9000}, JobRun{ID: "x", Ms: 9000})
	if err != nil || len(runs) != 2 || runs[0].At != 1000 || len([]rune(runs[1].Why)) != historyTextMax {
		t.Fatalf("%v %+v", err, runs)
	}
	for i := range historyMax + 5 {
		if runs, err = AddHistory(path, run(int64(20000+i))); err != nil {
			t.Fatal(err)
		}
	}
	if len(runs) != historyMax || runs[0].At != int64(20000+historyMax+4) {
		t.Fatal(len(runs), runs[0])
	}
	removed, err := ClearHistory(path)
	if err != nil || len(removed) != historyMax {
		t.Fatal(len(removed), err)
	}
	if runs, _ := ReadHistory(path); len(runs) != 0 {
		t.Fatal(runs)
	}
}

func TestHistoryWithNowhereToSave(t *testing.T) {
	runs, err := AddHistory("", JobRun{ID: "miner", At: 1, Ms: 5000})
	if err != nil || len(runs) != 0 {
		t.Fatal(runs, err)
	}
}

// followRig drives the job follower with a clock of its own; the Surface module is the job.
func followRig(t *testing.T) (*Manager, *Surface, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hacks.json")
	sf := NewSurface()
	m := NewManager(&fakeCtx{}, &World{}, path, []Module{sf})
	return m, sf, path
}

func setRunning(sf *Surface, on bool) { sf.setEnabled(on); sf.active = on }

func TestJobFollowerRecordsAStoppedJobAndWhy(t *testing.T) {
	m, sf, _ := followRig(t)
	t0 := time.UnixMilli(1_000_000)
	follow := func(after time.Duration) []JobRun {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.followJobsLocked(t0.Add(after))
	}
	_ = m.ctx.Say("Surface: mining up.")
	setRunning(sf, true)
	follow(0)
	setRunning(sf, false)
	_ = m.ctx.Say("§cSurface: §rlava above, stopped.")
	_ = m.ctx.Say("Surface OFF")
	if done := follow(5 * time.Second); len(done) != 0 {
		t.Fatal("recorded before it settled", done)
	}
	done := follow(7 * time.Second)
	want := JobRun{ID: "surface", At: t0.UnixMilli(), Ms: 5000, Why: "Surface: lava above, stopped."}
	if len(done) != 1 || done[0] != want {
		t.Fatalf("got %+v", done)
	}
	if again := follow(20 * time.Second); len(again) != 0 {
		t.Fatal(again)
	}
}

func TestJobFollowerJoinsAShortGap(t *testing.T) {
	m, sf, _ := followRig(t)
	t0 := time.UnixMilli(1_000_000)
	var done []JobRun
	for _, step := range []struct {
		at time.Duration
		on bool
	}{{0, true}, {3 * time.Second, false}, {3500 * time.Millisecond, true}, {8 * time.Second, false}, {10 * time.Second, false}} {
		setRunning(sf, step.on)
		m.mu.Lock()
		done = append(done, m.followJobsLocked(t0.Add(step.at))...)
		m.mu.Unlock()
	}
	if len(done) != 1 || done[0].Ms != 8000 || done[0].Why != "" {
		t.Fatalf("got %+v", done)
	}
}

func TestDisconnectFinishesOnlyWhatStopped(t *testing.T) {
	for _, stopped := range []bool{true, false} {
		m, sf, path := followRig(t)
		setRunning(sf, true)
		m.mu.Lock()
		m.followJobsLocked(time.Now().Add(-10 * time.Second))
		m.mu.Unlock()
		if stopped {
			setRunning(sf, false) // it stopped just before the connection went
		}
		m.Stop()
		runs, err := ReadHistory(path)
		if err != nil || (len(runs) == 1) != stopped {
			t.Fatalf("stopped=%v: %+v %v", stopped, runs, err)
		}
	}
}

func TestTickWritesTheHistory(t *testing.T) {
	m, sf, path := followRig(t)
	setRunning(sf, true)
	m.mu.Lock()
	m.followJobsLocked(time.Now().Add(-10 * time.Second))
	setRunning(sf, false)
	m.followJobsLocked(time.Now().Add(-5 * time.Second))
	m.mu.Unlock()
	m.tickOnce()
	if runs, err := ReadHistory(path); err != nil || len(runs) != 1 {
		t.Fatal(runs, err)
	}
}

func TestPresetExportImport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hacks.json")
	m := NewManager(&fakeCtx{}, &World{}, path, All())
	if err := m.SavePreset("my base"); err != nil {
		t.Fatal(err)
	}
	data, err := ExportPreset(path, "my base")
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "hacks.json")
	name, skipped, err := ImportPreset(other, data, false)
	if err != nil || name != "my base" || len(skipped) != 0 {
		t.Fatal(name, skipped, err)
	}
	if again, err := ExportPreset(other, "my base"); err != nil || string(again) != string(data) {
		t.Fatal("the copy differs", err)
	}
	if _, _, err := ImportPreset(other, data, false); !errors.Is(err, ErrPresetExists) {
		t.Fatal(err)
	}
	if _, _, err := ImportPreset(other, data, true); err != nil {
		t.Fatal(err)
	}
	if _, err := ExportPreset(path, "nope"); !errors.Is(err, ErrPresetNotFound) {
		t.Fatal(err)
	}
}

func TestPresetImportRefusesAndSkips(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")
	for _, bad := range []string{"", "{}", "[1]", `{"mcproxy_preset":2,"name":"a","modules":{"surface":{}}}`, `{"mcproxy_preset":1,"name":"a"}`, `{"mcproxy_preset":1,"name":"a","modules":{"nope":{}}}`} {
		if _, _, err := ImportPreset(path, []byte(bad), false); !errors.Is(err, ErrPresetFile) {
			t.Fatal(bad, err)
		}
	}
	if _, _, err := ImportPreset(path, []byte(`{"mcproxy_preset":1,"name":"../x","modules":{"surface":{}}}`), false); !errors.Is(err, ErrInvalidPresetName) {
		t.Fatal(err)
	}
	if _, err := os.Stat(PresetsPath(path)); !os.IsNotExist(err) {
		t.Fatal("a refused file was saved", err)
	}
	_, skipped, err := ImportPreset(path, []byte(`{"mcproxy_preset":1,"name":"a","modules":{"nope":{"enabled":true},"killaura":{"enabled":true,"settings":{"bogus":"1","range":"words"}}}}`), false)
	want := "module nope|setting killaura.bogus|setting killaura.range"
	if err != nil || strings.Join(skipped, "|") != want {
		t.Fatalf("%q %v", skipped, err)
	}
}

// Once an area is done its status line only names the selection, so the history keeps the last one from
// while it was mined.
func TestHistoryKeepsTheProgressOfAnArea(t *testing.T) {
	m := NewManager(&fakeCtx{}, NewWorld(minecraft.GameData{}), filepath.Join(t.TempDir(), "hacks.json"), All())
	dm := m.byID["diamondminer"].(*DiamondMiner)
	mining := func(on bool) {
		dm.setEnabled(on)
		dm.area.set, dm.area.active, dm.blocksBroken = true, on, 500
		dm.state = minerStateHalted + 1
	}
	follow := func(at int64) []JobRun {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.followJobsLocked(time.UnixMilli(1_000_000 + at))
	}
	mining(true)
	follow(0)
	mining(false)
	follow(5000)
	done := follow(8000)
	if len(done) != 1 || done[0].ID != "area" || !strings.Contains(done[0].Status, "500 mined") {
		t.Fatalf("got %+v, want the area with its 500 mined", done)
	}
}
