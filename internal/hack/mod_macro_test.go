package hack

import (
	"mcproxy/internal/nav"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type testDummyMod struct {
	*Base
	level *IntSetting
}

func newTestDummyMod(id string) *testDummyMod {
	b := NewBase(id, strings.ToUpper(id), CatOther, "dummy")
	return &testDummyMod{Base: b, level: b.Int("level", "Level", 1, 1, 10)}
}

func TestMacroModTickCommandsTriggersAndStopOnDisconnect(t *testing.T) {
	dir := t.TempDir()
	macrosJSON := `{
		"macros": [
			{
				"name": "farm",
				"trigger": {"type": "manual"},
				"steps": [
					{"type": "enable", "module": "dummy"},
					{"type": "cmd", "cmd": ".set dummy level 5"},
					{"type": "chat", "message": "farming now"}
				]
			},
			{
				"name": "onjoin_hi",
				"trigger": {"type": "on_join"},
				"steps": [
					{"type": "enable", "module": "dummy2"}
				]
			},
			{
				"name": "chat_alert",
				"trigger": {"type": "on_chat_match", "pattern": "^Alex: Watch out, Creeper!$"},
				"steps": [
					{"type": "disable", "module": "dummy"}
				]
			},
			{
				"name": "loop_forever",
				"steps": [
					{"type": "repeat", "until_stopped": true, "steps": [{"type": "wait", "ms": 100}]}
				]
			}
		]
	}`
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(macrosJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	ctx := &fakeCtx{}
	w := testWorld()
	w.Self.Name = "Steve"

	mac := NewMacroWithClock(clock)
	dummy := newTestDummyMod("dummy")
	dummy2 := newTestDummyMod("dummy2")
	mgr := NewManager(ctx, w, filepath.Join(dir, "hacks.json"), []Module{mac, dummy, dummy2})

	// Disabled path: OnTick and OnServerPacket do nothing.
	_ = mac.OnTick(ctx, w)
	mac.OnServerPacket(ctx, w, &packet.Text{Message: "creeper behind you"})
	if mac.Engine().RunningCount() != 0 {
		t.Fatalf("no macro should run while module is disabled")
	}

	// Enable macro module -> triggers on_join ("onjoin_hi")
	if err := mgr.SetEnabled("macro", true); err != nil {
		t.Fatal(err)
	}
	_ = mac.OnTick(ctx, w)
	if !dummy2.Enabled() {
		t.Fatalf("on_join macro did not enable dummy2")
	}

	// Run "farm" via chat command
	if handled, err := mgr.Command(".macro run farm"); !handled || err != nil {
		t.Fatalf(".macro run farm: handled=%v err=%v", handled, err)
	}
	// Step 1: enable dummy
	now = now.Add(50 * time.Millisecond)
	_ = mac.OnTick(ctx, w)
	if !dummy.Enabled() {
		t.Fatalf("expected dummy enabled")
	}
	// Step 2: .set dummy level 5
	now = now.Add(50 * time.Millisecond)
	_ = mac.OnTick(ctx, w)
	if dummy.level.Value != 5 {
		t.Fatalf("dummy.level = %d, want 5", dummy.level.Value)
	}
	// Step 3: chat "farming now"
	now = now.Add(50 * time.Millisecond)
	_ = mac.OnTick(ctx, w)
	texts := sentTo[*packet.Text](ctx.toServer)
	if len(texts) != 1 || texts[0].Message != "farming now" || texts[0].TextType != packet.TextTypeChat {
		t.Fatalf("sent chats = %+v", texts)
	}

	// Incoming chat matches "creeper" -> disables dummy
	mac.OnServerPacket(ctx, w, &packet.Text{TextType: packet.TextTypeChat, SourceName: "Alex§r", Message: "§eWatch out, Creeper!"})
	now = now.Add(50 * time.Millisecond)
	_ = mac.OnTick(ctx, w)
	if dummy.Enabled() {
		t.Fatalf("chat_alert macro did not disable dummy")
	}

	// Start infinite loop, then verify .panic stops all running macros.
	if handled, err := mgr.Command(".macro run loop_forever"); !handled || err != nil {
		t.Fatalf(".macro run loop_forever: handled=%v err=%v", handled, err)
	}
	if mac.Engine().RunningCount() != 1 {
		t.Fatalf("expected 1 running macro")
	}
	mgr.Panic()
	if mac.Enabled() || mac.Engine().RunningCount() != 0 {
		t.Fatalf("Panic did not stop macro module and running macros")
	}

	// Re-enable, start infinite loop again, then verify disconnect (mgr.Stop) stops it.
	if err := mgr.SetEnabled("macro", true); err != nil {
		t.Fatal(err)
	}
	if handled, err := mgr.Command(".macro run loop_forever"); !handled || err != nil {
		t.Fatalf(".macro run loop_forever: %v", err)
	}
	mgr.Stop()
	if mac.Engine().RunningCount() != 0 {
		t.Fatalf("Stop (disconnect) did not stop running macros")
	}
}

func TestMacroModWaypointConditionAndReload(t *testing.T) {
	dir := t.TempDir()
	wpJSON := `{"version":1,"targets":{"realm:1":[{"name":"home","x":10,"y":64,"z":10,"dimension":0}]}}`
	if err := os.WriteFile(filepath.Join(dir, "waypoints.json"), []byte(wpJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	macrosJSON := `{"macros":[{"name":"near_home","steps":[{"type":"if","condition":{"type":"within_radius","radius":5,"waypoint":"home"},"steps":[{"type":"enable","module":"dummy"}]}]}]}`
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(macrosJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ctx := &fakeCtx{}
	w := testWorld()
	w.Self.Pos = mgl32.Vec3{12, 64 + EyeHeight, 10} // feet at (12, 64, 10), dist 2 from home

	mac := NewMacroWithClock(func() time.Time { return now })
	store, err := nav.NewWaypointStore(filepath.Join(dir, "waypoints.json"))
	if err != nil {
		t.Fatal(err)
	}
	mac.SetWaypointStore(store, "realm:1") // as relay.handle does for the joined world
	dummy := newTestDummyMod("dummy")
	mgr := NewManager(ctx, w, filepath.Join(dir, "hacks.json"), []Module{mac, dummy})
	if err := mgr.SetEnabled("macro", true); err != nil {
		t.Fatal(err)
	}
	if handled, err := mgr.Command(".macro run near_home"); !handled || err != nil {
		t.Fatalf("run near_home: %v", err)
	}
	_ = mac.OnTick(ctx, w)
	if !dummy.Enabled() {
		t.Fatalf("within_radius waypoint condition should have enabled dummy")
	}

	// .macro list & .macro reload with invalid file keeps old definitions intact.
	if handled, err := mgr.Command(".macro list"); !handled || err != nil {
		t.Fatalf(".macro list: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(`{invalid`), 0o600); err != nil {
		t.Fatal(err)
	}
	if handled, err := mgr.Command(".macro reload"); !handled || err != nil {
		t.Fatalf(".macro reload: %v", err)
	}
	if len(mac.Engine().Status()) != 1 {
		t.Fatalf("invalid reload wiped previous definitions")
	}
}

// Regression test: macroEnv must block on Manager.mu rather than bypassing it with TryLock,
// and must defer cleanly via postTick when invoked inside tickOnce.
func TestMacroEnvConcurrentToggleRaceAndBlocking(t *testing.T) {
	dir := t.TempDir()
	macrosJSON := `{"macros":[{"name":"tick_toggle","steps":[{"type":"enable","module":"dummy"},{"type":"cmd","cmd":".set dummy level 7"}]}]}`
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(macrosJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ctx := &fakeCtx{}
	w := testWorld()
	mac := NewMacroWithClock(func() time.Time { return now })
	dummy := newTestDummyMod("dummy")
	mgr := NewManager(ctx, w, filepath.Join(dir, "hacks.json"), []Module{mac, dummy})

	// 1. Holding mgr.mu from another goroutine must block macroEnv mutations until released.
	env := macroEnv{mod: mac, ctx: ctx, w: w}
	mgr.mu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = env.SetModule("dummy", true)
		_ = env.ToggleModule("dummy")
		_ = env.RunCommand(".set dummy level 4")
	}()
	select {
	case <-done:
		mgr.mu.Unlock()
		t.Fatal("macroEnv mutated Manager while another goroutine held mgr.mu")
	case <-time.After(40 * time.Millisecond):
	}
	mgr.mu.Unlock()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("macroEnv did not resume after mgr.mu was released")
	}
	if dummy.Enabled() || dummy.level.Value != 4 {
		t.Fatalf("unexpected state after blocked env calls: enabled=%v level=%d", dummy.Enabled(), dummy.level.Value)
	}

	// 2. Inside tickOnce, macro steps execute without deadlocking and apply post-tick.
	if err := mgr.SetEnabled("macro", true); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Command(".macro run tick_toggle"); err != nil {
		t.Fatal(err)
	}
	mgr.tickOnce()
	now = now.Add(50 * time.Millisecond)
	mgr.tickOnce()
	if !dummy.Enabled() || dummy.level.Value != 7 {
		t.Fatalf("tickOnce macro steps did not apply post-tick: enabled=%v level=%d", dummy.Enabled(), dummy.level.Value)
	}

	// 3. Concurrent macroEnv calls and Manager operations must have zero races under -race.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 25 {
			_ = env.SetModule("dummy", i%2 == 0)
			_ = env.ToggleModule("dummy")
			if i%5 == 0 {
				_ = env.RunCommand(".set dummy level 3")
			}
			if i%17 == 0 {
				_ = env.RunCommand(".panic")
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 25 {
			_ = mgr.Toggle("dummy")
			_ = mgr.SetEnabled("dummy", i%3 == 0)
			_ = mgr.Infos()
			mgr.HandleClient(&packet.Text{Message: "hi"})
			mgr.tickOnce()
		}
	}()
	wg.Wait()
}

func TestMacroModConcurrentReloadAndOnEnable(t *testing.T) {
	dir := t.TempDir()
	macrosJSON := `{"macros":[{"name":"hello","trigger":{"type":"on_join"},"steps":[{"type":"wait","ms":50}]}]}`
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(macrosJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	mac := NewMacroWithClock(time.Now)
	mac.loadMu.Lock()
	mac.macrosPath = filepath.Join(dir, "macros.json")
	mac.loadMu.Unlock()

	ctx := &fakeCtx{}
	w := testWorld()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 50 {
			if err := mac.Reload(); err != nil {
				t.Errorf("Reload failed: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 50 {
			if err := mac.OnEnable(ctx, w); err != nil {
				t.Errorf("OnEnable failed: %v", err)
			}
		}
	}()
	wg.Wait()

	mac.loadMu.Lock()
	loaded := mac.loaded
	mac.loadMu.Unlock()
	if !loaded {
		t.Fatal("expected mac.loaded to be true after Reload/OnEnable")
	}
	if len(mac.Engine().Status()) != 1 {
		t.Fatalf("expected 1 loaded macro, got %d", len(mac.Engine().Status()))
	}
}

func TestMacroRunCommandTurnsTheModuleOn(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(`{"macros":[{"name":"farm","steps":[{"type":"wait","ms":1000}]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := &fakeCtx{}
	mac := NewMacro()
	mgr := NewManager(ctx, testWorld(), filepath.Join(dir, "hacks.json"), []Module{mac})
	if handled, err := mgr.Command(".macro run farm"); !handled || err != nil {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	if !mac.Enabled() || mac.Engine().RunningCount() != 1 || !strings.Contains(ctx.said[len(ctx.said)-1], "Started macro farm") {
		t.Fatalf("enabled=%v running=%d said=%v", mac.Enabled(), mac.Engine().RunningCount(), ctx.said)
	}
	if handled, err := mgr.Command(".macro run nope"); !handled || err != nil || !strings.Contains(ctx.said[len(ctx.said)-1], "nope") {
		t.Fatalf("unknown macro: handled=%v err=%v said=%v", handled, err, ctx.said)
	}

	// A broken file says what is wrong instead of "macro not found".
	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, "macros.json"), []byte(`{"macros":[{"name":"farm","steps":[{"type":"dance"}]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := NewMacro()
	mgr = NewManager(ctx, testWorld(), filepath.Join(bad, "hacks.json"), []Module{broken})
	if handled, err := mgr.Command(".macro run farm"); !handled || err != nil || broken.Enabled() || !strings.Contains(ctx.said[len(ctx.said)-1], "macros.json") {
		t.Fatalf("broken file: handled=%v err=%v enabled=%v said=%v", handled, err, broken.Enabled(), ctx.said)
	}
}
