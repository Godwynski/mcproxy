package hack

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type fakeWalker struct {
	mu    sync.Mutex
	calls []bool
	err   error
}

func (f *fakeWalker) HoldForward(on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, on)
	return f.err
}

func (f *fakeWalker) last(t *testing.T, want bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		n := len(f.calls)
		var got bool
		if n > 0 {
			got = f.calls[n-1]
		}
		f.mu.Unlock()
		if n > 0 && got == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t.Fatalf("walker calls = %v, want last %v", f.calls, want)
}

func waitDisabled(t *testing.T, m *Manager, id string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, info := range m.Infos() { // under the manager lock: the whole toggle has finished
			if info.ID == id && !info.Enabled {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s still enabled", id)
}

func newWalkMgr(t *testing.T, walker Walker) (*Manager, *AutoWalk, *fakeCtx) {
	t.Helper()
	w := testWorld()
	ctx := &fakeCtx{}
	aw := NewAutoWalk()
	if walker != nil {
		aw.SetWalker(walker, nil)
	}
	m := NewManager(ctx, w, "", []Module{aw})
	return m, aw, ctx
}

func TestAutoWalkHoldsKeyAndStopsWhenPlayerReleasesW(t *testing.T) {
	fw := &fakeWalker{}
	m, _, ctx := newWalkMgr(t, fw)
	if err := m.SetEnabled("autowalk", true); err != nil {
		t.Fatal(err)
	}
	fw.last(t, true)
	if countSaid(ctx.saidCopy(), "AutoWalk: press S") != 1 {
		t.Fatalf("no feedback: %v", ctx.saidCopy())
	}
	pos := m.World().Self.Pos
	// Before forward input shows up (adb latency) nothing stops it.
	for tick := uint64(1); tick <= 10; tick++ {
		m.HandleClient(authInput(pos, tick))
	}
	if mod, _ := m.Module("autowalk"); !mod.Enabled() {
		t.Fatal("stopped before forward input was ever seen")
	}
	// Walking...
	for tick := uint64(11); tick <= 20; tick++ {
		out, _ := m.HandleClient(authInput(pos, tick, packet.InputFlagUp))
		if p := out.(*packet.PlayerAuthInput); p.MoveVector.Y() != 0 {
			t.Fatal("emulator mode must not rewrite input")
		}
	}
	// ...then the player taps W (their release lifts our hold too): forward vanishes.
	for tick := uint64(21); tick <= 21+autowalkStopTicks; tick++ {
		m.HandleClient(authInput(pos, tick))
	}
	waitDisabled(t, m, "autowalk")
	fw.last(t, false)
}

func TestAutoWalkStopsOnBackKey(t *testing.T) {
	fw := &fakeWalker{}
	m, _, _ := newWalkMgr(t, fw)
	_ = m.SetEnabled("autowalk", true)
	fw.last(t, true)
	m.HandleClient(authInput(m.World().Self.Pos, 1, packet.InputFlagDown))
	waitDisabled(t, m, "autowalk")
	fw.last(t, false)
}

func TestAutoWalkPacketModeInjectsForward(t *testing.T) {
	m, _, ctx := newWalkMgr(t, nil)
	_ = m.SetEnabled("autowalk", true)
	if countSaid(ctx.saidCopy(), "packet mode") != 1 {
		t.Fatalf("packet-mode warning missing: %v", ctx.saidCopy())
	}
	out, _ := m.HandleClient(authInput(m.World().Self.Pos, 1))
	p := out.(*packet.PlayerAuthInput)
	if !p.InputData.Load(packet.InputFlagUp) || p.MoveVector.Y() != 1 || p.RawMoveVector.Y() != 1 {
		t.Fatalf("forward not injected: up=%v move=%v raw=%v", p.InputData.Load(packet.InputFlagUp), p.MoveVector, p.RawMoveVector)
	}
	_ = m.SetEnabled("autowalk", false)
	out, _ = m.HandleClient(authInput(m.World().Self.Pos, 2))
	if p := out.(*packet.PlayerAuthInput); p.InputData.Load(packet.InputFlagUp) || p.MoveVector.Y() != 0 {
		t.Fatal("still injecting after disable")
	}
}

func TestAutoWalkReleasesOnSessionStopAndDeath(t *testing.T) {
	fw := &fakeWalker{}
	m, _, _ := newWalkMgr(t, fw)
	_ = m.SetEnabled("autowalk", true)
	fw.last(t, true)
	m.Stop() // disconnect
	fw.last(t, false)

	fw2 := &fakeWalker{}
	m2, _, _ := newWalkMgr(t, fw2)
	_ = m2.SetEnabled("autowalk", true)
	fw2.last(t, true)
	m2.World().Self.Dead = true
	m2.HandleClient(authInput(m2.World().Self.Pos, 1, packet.InputFlagUp))
	waitDisabled(t, m2, "autowalk")
	fw2.last(t, false)
}

func TestAutoWalkNeverResumesOnJoinAndReportsDeviceErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hacks.json")
	m := NewManager(&fakeCtx{}, testWorld(), path, []Module{NewAutoWalk()})
	_ = m.SetEnabled("autowalk", true) // saved as enabled
	m.Stop()

	var mu sync.Mutex
	var gotErr error
	aw := NewAutoWalk()
	aw.SetWalker(&fakeWalker{err: errors.New("adb gone")}, func(err error) { mu.Lock(); gotErr = err; mu.Unlock() })
	m2 := NewManager(&fakeCtx{}, testWorld(), path, []Module{aw})
	m2.Start()
	defer m2.Stop()
	if aw.Enabled() {
		t.Fatal("AutoWalk resumed on join")
	}
	_ = m2.SetEnabled("autowalk", true)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		e := gotErr
		mu.Unlock()
		if e != nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("device error not reported")
}

type fakeConfiguredWalker struct {
	mu    sync.Mutex
	reqs  []WalkRequest
	err   error
	delay time.Duration
}

func (f *fakeConfiguredWalker) HoldForward(on bool) error {
	return f.HoldForwardWith(WalkRequest{On: on})
}

func (f *fakeConfiguredWalker) HoldForwardWith(req WalkRequest) error {
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, req)
	return f.err
}

func (f *fakeConfiguredWalker) waitCount(t *testing.T, n int) []WalkRequest {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		if len(f.reqs) >= n {
			cp := append([]WalkRequest(nil), f.reqs...)
			f.mu.Unlock()
			return cp
		}
		f.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t.Fatalf("walker requests = %+v, want at least %d", f.reqs, n)
	return nil
}

func TestAutoWalkPassesClientInputModeAndTouchSettingsToWalker(t *testing.T) {
	cw := &fakeConfiguredWalker{}
	m, _, _ := newWalkMgr(t, cw)

	// Client plays in Touch mode while AutoWalk is still disabled -> World tracks InputMode.
	in := authInput(m.World().Self.Pos, 1)
	in.InputMode = packet.InputModeTouch
	m.HandleClient(in)

	if err := m.Set("autowalk", "touch_x", "0.20"); err != nil {
		t.Fatal(err)
	}
	if err := m.Set("autowalk", "touch_y", "0.70"); err != nil {
		t.Fatal(err)
	}
	if err := m.Set("autowalk", "touch_drag", "0.10"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled("autowalk", true); err != nil {
		t.Fatal(err)
	}
	reqs := cw.waitCount(t, 1)
	if !reqs[0].On || reqs[0].InputMode != packet.InputModeTouch || reqs[0].Mode != "auto" ||
		reqs[0].TouchX != 0.20 || reqs[0].TouchY != 0.70 || reqs[0].TouchDrag != 0.10 {
		t.Fatalf("unexpected touch walk request: %+v", reqs[0])
	}
	_ = m.SetEnabled("autowalk", false)
	reqs = cw.waitCount(t, 2)
	if reqs[1].On {
		t.Fatalf("expected release request, got %+v", reqs[1])
	}

	// Switch client to Keyboard+Mouse mode -> AutoWalk passes InputModeMouse.
	inMouse := authInput(m.World().Self.Pos, 2)
	inMouse.InputMode = packet.InputModeMouse
	m.HandleClient(inMouse)
	_ = m.SetEnabled("autowalk", true)
	reqs = cw.waitCount(t, 3)
	if !reqs[2].On || reqs[2].InputMode != packet.InputModeMouse {
		t.Fatalf("expected InputModeMouse request, got %+v", reqs[2])
	}
	_ = m.SetEnabled("autowalk", false)
}

func TestAutoWalkPacketModeSettingBypassesWalker(t *testing.T) {
	cw := &fakeConfiguredWalker{}
	m, _, ctx := newWalkMgr(t, cw)
	if err := m.Set("autowalk", "mode", "packet"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled("autowalk", true); err != nil {
		t.Fatal(err)
	}
	if countSaid(ctx.saidCopy(), "packet mode") != 1 {
		t.Fatalf("expected packet mode message, got %v", ctx.saidCopy())
	}
	out, _ := m.HandleClient(authInput(m.World().Self.Pos, 1))
	p := out.(*packet.PlayerAuthInput)
	if !p.InputData.Load(packet.InputFlagUp) || p.MoveVector.Y() != 1 {
		t.Fatalf("packet mode did not inject forward: up=%v move=%v", p.InputData.Load(packet.InputFlagUp), p.MoveVector)
	}
	_ = m.SetEnabled("autowalk", false)
	cw.mu.Lock()
	n := len(cw.reqs)
	cw.mu.Unlock()
	if n != 0 {
		t.Fatalf("packet mode must not call device walker, got %d calls", n)
	}
}

func TestAutoWalkDeviceErrorAutoDisablesAndReportsToChat(t *testing.T) {
	cw := &fakeConfiguredWalker{err: errors.New("adb offline")}
	m, aw, ctx := newWalkMgr(t, cw)
	_ = m.SetEnabled("autowalk", true)
	waitDisabled(t, m, "autowalk")
	if aw.Enabled() {
		t.Fatal("AutoWalk stayed enabled after device error")
	}
	if countSaid(ctx.saidCopy(), "AutoWalk error: adb offline") != 1 {
		t.Fatalf("expected chat error feedback, got %v", ctx.saidCopy())
	}
}

func TestAutoWalkSessionStopWaitsForReleaseCompletion(t *testing.T) {
	cw := &fakeConfiguredWalker{delay: 40 * time.Millisecond}
	m, _, _ := newWalkMgr(t, cw)
	_ = m.SetEnabled("autowalk", true)
	cw.waitCount(t, 1)
	m.Stop()
	// By the time Stop() returns, HoldForwardWith(On: false) must already have completed.
	cw.mu.Lock()
	defer cw.mu.Unlock()
	if len(cw.reqs) < 2 || cw.reqs[len(cw.reqs)-1].On {
		t.Fatalf("session Stop returned before release finished: %+v", cw.reqs)
	}
}
