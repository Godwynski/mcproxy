package hack

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMacroStartsWhenARealJobEndsButNotOnDisconnect(t *testing.T) {
	dir := t.TempDir()
	raw := `{"macros":[{"name":"next","trigger":{"type":"on_job_done","job":"tunnel"},"steps":[{"type":"enable","module":"dummy"}]}]}`
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	join := func() (*Manager, *AutoTunnel, *testDummyMod, *MacroMod, func(time.Duration)) {
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		mac, at, dummy := NewMacroWithClock(func() time.Time { return now }), NewAutoTunnel(), newTestDummyMod("dummy")
		mgr := NewManager(&fakeCtx{}, testWorld(), filepath.Join(dir, "hacks.json"), []Module{mac, at, dummy})
		if err := mgr.SetEnabled("macro", true); err != nil {
			t.Fatal(err)
		}
		at.setEnabled(true)
		at.state, at.boreMode = tunnelStateActive, true
		return mgr, at, dummy, mac, func(d time.Duration) {
			for end := now.Add(d); now.Before(end); {
				now = now.Add(50 * time.Millisecond)
				if err := mac.OnTick(mgr.ctx, mgr.world); err != nil {
					t.Fatal(err)
				}
			}
		}
	}

	_, at, dummy, _, tick := join()
	tick(2 * time.Second)
	if dummy.Enabled() {
		t.Fatal("macro ran while the 3x3 tunnel was still going")
	}
	at.setEnabled(false)
	tick(3 * time.Second)
	if !dummy.Enabled() {
		t.Fatal("macro did not run after the tunnel ended")
	}

	mgr, _, dummy, mac, tick := join()
	tick(2 * time.Second)
	mgr.Stop()
	tick(3 * time.Second)
	if dummy.Enabled() || mac.Engine().Status()[0].Runs != 0 {
		t.Fatal("macro ran because of a disconnect")
	}
}
