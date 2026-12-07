package hack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/nav"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func runWithDeadline(t *testing.T, label string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s deadlocked (timed out after 2s)", label)
	}
}

type reentrantTickMod struct {
	*Base
	mgr *Manager
	fn  func(mgr *Manager)
}

func (m *reentrantTickMod) OnTick(Ctx, *World) error {
	if m.fn != nil {
		m.fn(m.mgr)
	}
	return nil
}

// Regression test for Item 1: Manager re-entry from inside OnTick while mgr.mu is held.
func TestManagerReentryFromOnTickQueuedPostTick(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	dummy := newTestDummyMod("dummy")
	dummy2 := newTestDummyMod("dummy2")
	reMod := &reentrantTickMod{
		Base: NewBase("remod", "ReMod", CatOther, "reentrant test"),
	}
	mgr := NewManager(ctx, w, "", []Module{reMod, dummy, dummy2})
	reMod.mgr = mgr
	_ = mgr.SetEnabled("remod", true)

	reMod.fn = func(m *Manager) {
		_ = m.SetEnabled("dummy", true)
		_, _ = m.Command(".t dummy2")
		_ = m.Set("dummy", "level", "7")
	}

	runWithDeadline(t, "tickOnce with re-entrant Manager calls", func() {
		mgr.tickOnce()
	})

	if !dummy.Enabled() {
		t.Fatal("queued SetEnabled(dummy, true) did not run after tick")
	}
	if !dummy2.Enabled() {
		t.Fatal("queued Command(.t dummy2) did not run after tick")
	}
	if dummy.level.Value != 7 {
		t.Fatalf("queued Set(dummy, level, 7) = %d, want 7", dummy.level.Value)
	}

	// Re-entrant Panic from OnTick also queues cleanly without deadlock.
	reMod.fn = func(m *Manager) { m.Panic() }
	runWithDeadline(t, "tickOnce with re-entrant Panic", func() {
		mgr.tickOnce()
	})
	if reMod.Enabled() || dummy.Enabled() || dummy2.Enabled() {
		t.Fatal("queued Panic did not disable all modules")
	}
}

// Regression test for Item 1 + Item 8: self-affecting macro steps run through Manager.tickOnce without deadlock.
func TestMacroModSelfAffectingStepsThroughTickOnce(t *testing.T) {
	dir := t.TempDir()
	macrosJSON := `{
		"macros": [
			{"name": "off_self", "steps": [{"type": "disable", "module": "macro"}]},
			{"name": "tog_self", "steps": [{"type": "toggle", "module": "macro"}]},
			{"name": "panic_self", "steps": [{"type": "cmd", "cmd": ".panic"}]},
			{"name": "stop_self", "steps": [{"type": "cmd", "cmd": ".macro stop"}, {"type": "wait", "ms": 100}]},
			{"name": "reload_self", "steps": [{"type": "cmd", "cmd": ".macro reload"}]}
		]
	}`
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(macrosJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ctx := &fakeCtx{}
	w := testWorld()
	mac := NewMacroWithClock(clock)
	dummy := newTestDummyMod("dummy")
	mgr := NewManager(ctx, w, filepath.Join(dir, "hacks.json"), []Module{mac, dummy})
	t.Cleanup(mgr.Stop)

	for _, tc := range []struct {
		macro      string
		wantMacOn  bool
		wantRunCnt int
	}{
		{"off_self", false, 0},
		{"tog_self", false, 0},
		{"panic_self", false, 0},
		{"stop_self", true, 0},
		{"reload_self", true, 0},
	} {
		t.Run(tc.macro, func(t *testing.T) {
			_ = mgr.SetEnabled("macro", true)
			_ = mgr.SetEnabled("dummy", true)
			if err := mac.Engine().Start(tc.macro); err != nil {
				t.Fatal(err)
			}
			now = now.Add(TickInterval)
			runWithDeadline(t, tc.macro, func() {
				mgr.tickOnce()
			})
			if mac.Enabled() != tc.wantMacOn {
				t.Fatalf("%s: mac.Enabled() = %v, want %v", tc.macro, mac.Enabled(), tc.wantMacOn)
			}
			if got := mac.Engine().RunningCount(); got != tc.wantRunCnt {
				t.Fatalf("%s: RunningCount() = %d, want %d", tc.macro, got, tc.wantRunCnt)
			}
			if tc.macro == "panic_self" && dummy.Enabled() {
				t.Fatalf("panic_self left dummy enabled")
			}
		})
	}
}

// Regression test for Item 2: ChestIndex does not write to disk on the packet path; debounces and flushes on disable.
func TestChestIndexDebouncedNoPacketPathIO(t *testing.T) {
	dir := t.TempDir()
	hacksPath := filepath.Join(dir, "hacks.json")
	chestPath := filepath.Join(dir, "chestindex.json")

	w := testWorld()
	w.ItemNames[30] = "minecraft:diamond"
	mod := newChestIndexWithDelay(80 * time.Millisecond)
	mgr := NewManager(&fakeCtx{}, w, hacksPath, []Module{mod})
	t.Cleanup(mgr.Stop)
	_ = mgr.SetEnabled("chestindex", true)

	// Open a container: file must NOT exist immediately after OnServerPacket.
	openAndIndex(mgr, 1, protocol.BlockPos{1, 64, 1}, item(30, 5))
	if _, err := os.Stat(chestPath); !os.IsNotExist(err) {
		t.Fatalf("chestindex.json was written synchronously on packet path (stat err=%v)", err)
	}

	// After debounce window elapses, background flusher writes it.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(chestPath); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, err := os.Stat(chestPath); err != nil {
		t.Fatalf("debounced chestindex.json not written: %v", err)
	}

	// Update again and disable immediately -> OnDisable flushes synchronously.
	openAndIndex(mgr, 2, protocol.BlockPos{2, 64, 2}, item(30, 99))
	_ = mgr.SetEnabled("chestindex", false)

	mod2 := NewChestIndex()
	_ = NewManager(&fakeCtx{}, testWorld(), hacksPath, []Module{mod2})
	if got := mod2.Search("diamond", nil); len(got) != 2 {
		t.Fatalf("reloaded after OnDisable flush = %d containers, want 2", len(got))
	}
}

// Regression test for Item 2: ChatLog does not write to disk on the packet path; flushes on disable.
func TestChatLogDebouncedNoPacketPathIO(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	m := newChatLogWithClock(func() time.Time { return now }, 0)
	m.setConfigDir(dir)
	m.setEnabled(true)

	ctx := &fakeCtx{}
	w := testWorld()
	m.OnServerPacket(ctx, w, &packet.Text{
		TextType:   packet.TextTypeChat,
		SourceName: "Alice",
		Message:    "deferred log line",
	})

	logPath := filepath.Join(dir, "logs", "chat", "2026-11-23.log")
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("chat log file was written synchronously on packet path (stat err=%v)", err)
	}

	// OnDisable flushes immediately.
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("chat log missing after OnDisable flush: %v", err)
	}
	if !strings.Contains(string(data), "deferred log line") {
		t.Fatalf("chat log content = %q", string(data))
	}
}

// Regression test for Item 3: StorageESP amortizes block scans to <=1500 reads/tick and resumes.
func TestStorageESPAmortizedScanBudgetAndResume(t *testing.T) {
	w := testWorld()
	var readsThisTick int
	var totalReads int
	farChest := storageespPos{15, 64, 15}
	w.BlockAt = func(x, y, z int32) (string, bool) {
		readsThisTick++
		totalReads++
		if x == farChest.x && y == farChest.y && z == farChest.z {
			return "minecraft:chest", true
		}
		return "minecraft:air", true
	}

	ctx := &fakeCtx{}
	m := NewStorageESP()
	_ = m.walls.Set("false")
	_ = m.OnEnable(ctx, w)

	found := false
	for tick := 0; tick < 30; tick++ {
		readsThisTick = 0
		_ = m.OnTick(ctx, w)
		if readsThisTick > storageespScanBudget {
			t.Fatalf("tick %d performed %d block reads, exceeding budget %d", tick, readsThisTick, storageespScanBudget)
		}
		if byDim := m.seen[0]; byDim != nil {
			if _, ok := byDim[farChest]; ok {
				found = true
			}
		}
		if !m.scanActive && found {
			break
		}
	}
	if !found {
		t.Fatalf("amortized scan never found far chest at %+v (totalReads=%d)", farChest, totalReads)
	}
	wantVolume := (2*storageespScanMaxH + 1) * (2*storageespScanMaxH + 1) * (2*storageespScanMaxV + 1)
	if totalReads != wantVolume {
		t.Fatalf("full amortized scan read %d blocks, want %d", totalReads, wantVolume)
	}
}

// Regression test for Item 3: StorageESP evicts seen entries > 2*range and enforces hard cap 2000.
func TestStorageESPSeenDistanceEvictionAndHardCap(t *testing.T) {
	w := testWorld()
	ctx := &fakeCtx{}
	m := NewStorageESP()
	_ = m.rangeS.Set("16") // 2*range = 32
	_ = m.OnEnable(ctx, w)

	// Record one nearby chest and one beyond 2*range (dist 40 > 32).
	m.record(0, storageespPos{5, 64, 0}, storageespChest)
	m.record(0, storageespPos{40, 64, 0}, storageespChest)
	_ = m.OnTick(ctx, w)
	if _, ok := m.seen[0][storageespPos{40, 64, 0}]; ok {
		t.Fatal("entry beyond 2*range was not evicted")
	}
	if _, ok := m.seen[0][storageespPos{5, 64, 0}]; !ok {
		t.Fatal("nearby entry was wrongly evicted")
	}

	// Hard cap: inserting 2500 chests within 2*range must never exceed 2000.
	_ = m.rangeS.Set("64")
	for x := int32(0); x < 50; x++ {
		for z := int32(0); z < 50; z++ {
			m.record(0, storageespPos{x, 64, z}, storageespChest)
		}
	}
	if got := m.totalSeen(); got > storageespMaxSeen {
		t.Fatalf("totalSeen after 2500 records = %d, want <= %d", got, storageespMaxSeen)
	}
	m.evictSeen(w)
	if got := m.totalSeen(); got > storageespMaxSeen {
		t.Fatalf("totalSeen after evictSeen = %d, want <= %d", got, storageespMaxSeen)
	}
}

// Regression test for Item 4: Macro waypoint condition caches waypoints.json by mtime (stat <= once/2s) and supports nav.WaypointStore.
func TestMacroWaypointCacheMtimeAndStoreInjection(t *testing.T) {
	dir := t.TempDir()
	wpPath := filepath.Join(dir, "waypoints.json")
	wpJSON1 := `{"version":1,"targets":{"realm:1":[{"name":"home","x":10,"y":64,"z":10,"dimension":0}]}}`
	if err := os.WriteFile(wpPath, []byte(wpJSON1), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	mac := NewMacroWithClock(func() time.Time { return now })
	mac.setConfigDir(dir)
	w := testWorld()
	env := macroEnv{mod: mac, ctx: &fakeCtx{}, w: w}

	// Repeated lookups within 2s must stat and read only once.
	for range 10 {
		x, y, z, ok := env.Waypoint("home")
		if !ok || x != 10 || y != 64 || z != 10 {
			t.Fatalf("Waypoint(home) = (%v,%v,%v,%v), want (10,64,10,true)", x, y, z, ok)
		}
		now = now.Add(50 * time.Millisecond)
	}
	if mac.wpStatCount != 1 || mac.wpReadCount != 1 {
		t.Fatalf("within 2s: statCount=%d readCount=%d, want 1, 1", mac.wpStatCount, mac.wpReadCount)
	}

	// After 2s with unchanged file: stat increments, read does NOT increment.
	now = now.Add(2 * time.Second)
	if _, _, _, ok := env.Waypoint("home"); !ok {
		t.Fatal("expected cached waypoint hit after unchanged stat")
	}
	if mac.wpStatCount != 2 || mac.wpReadCount != 1 {
		t.Fatalf("unchanged after 2s: statCount=%d readCount=%d, want 2, 1", mac.wpStatCount, mac.wpReadCount)
	}

	// Modify file + advance 2s: cache refreshes with new coordinates.
	wpJSON2 := `{"version":1,"targets":{"realm:1":[{"name":"home","x":99,"y":70,"z":-5,"dimension":0}]}}`
	if err := os.WriteFile(wpPath, []byte(wpJSON2), 0o600); err != nil {
		t.Fatal(err)
	}
	futureMtime := time.Now().Add(5 * time.Second)
	_ = os.Chtimes(wpPath, futureMtime, futureMtime)
	now = now.Add(2 * time.Second)
	x, y, z, ok := env.Waypoint("home")
	if !ok || x != 99 || y != 70 || z != -5 {
		t.Fatalf("updated Waypoint(home) = (%v,%v,%v,%v), want (99,70,-5,true)", x, y, z, ok)
	}
	if mac.wpReadCount != 2 {
		t.Fatalf("readCount after file change = %d, want 2", mac.wpReadCount)
	}

	// Injected in-memory nav.WaypointStore bypasses disk completely.
	store, err := nav.NewWaypointStore("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add("realm:1", "base", 50, 64, 50, 0); err != nil {
		t.Fatal(err)
	}
	mac.SetWaypointStore(store, "realm:1")
	now = now.Add(10 * time.Second)
	x, y, z, ok = env.Waypoint("base")
	if !ok || x != 50 || y != 64 || z != 50 {
		t.Fatalf("store Waypoint(base) = (%v,%v,%v,%v), want (50,64,50,true)", x, y, z, ok)
	}
	if mac.wpReadCount != 2 {
		t.Fatalf("store lookup touched disk: readCount=%d, want 2", mac.wpReadCount)
	}
}

// Regression test for Item 5: Macro chat fills XUID+SourceName and enforces 2s env-level rate limit.
func TestMacroChatXUIDAndEnvRateLimit(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	mac := NewMacroWithClock(func() time.Time { return now })
	ctx := &fakeCtx{}
	w := testWorld()

	// World learns Self.Name and Self.XUID from PlayerList matching Self.UniqueID.
	w.ObserveServer(&packet.PlayerList{
		Entries: []protocol.PlayerListEntry{
			{
				ActionType:     protocol.PlayerListActionAdd,
				UUID:           uuid.New(),
				EntityUniqueID: w.Self.UniqueID,
				Username:       "StevePlayer",
				XUID:           "2535412345678901",
			},
		},
	})
	if w.Self.Name != "StevePlayer" || w.Self.XUID != "2535412345678901" {
		t.Fatalf("World.Self = %+v, want Name=StevePlayer XUID=2535412345678901", w.Self)
	}

	env := macroEnv{mod: mac, ctx: ctx, w: w}
	if err := env.SendChat("hello 1"); err != nil {
		t.Fatalf("first SendChat failed: %v", err)
	}
	texts := sentTo[*packet.Text](ctx.toServer)
	if len(texts) != 1 || texts[0].SourceName != "StevePlayer" || texts[0].XUID != "2535412345678901" || texts[0].Message != "hello 1" {
		t.Fatalf("sent text = %+v", texts)
	}

	// Second SendChat within 2s must be rejected at the env level.
	now = now.Add(1500 * time.Millisecond)
	if err := env.SendChat("too fast"); err == nil {
		t.Fatal("expected env-level rate limit error for SendChat < 2s")
	}
	if len(sentTo[*packet.Text](ctx.toServer)) != 1 {
		t.Fatal("rate-limited chat packet was still sent")
	}

	// After 2s total, SendChat succeeds again.
	now = now.Add(500 * time.Millisecond)
	if err := env.SendChat("hello 2"); err != nil {
		t.Fatalf("SendChat after 2s failed: %v", err)
	}
	if len(sentTo[*packet.Text](ctx.toServer)) != 2 {
		t.Fatalf("expected 2 chat packets sent, got %d", len(sentTo[*packet.Text](ctx.toServer)))
	}
}

// Regression test for Item 7: Social tracks online/range players while disabled without alerting,
// so enabling Social mid-session preserves online players for /api/players and .players.
func TestSocialEnabledMidSessionTracksOnlinePlayersWithoutAlerts(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	sm := newSocialWithClock(func() time.Time { return now })
	ctx := &fakeCtx{}
	w := testWorld()
	w.Self.Name = "Me"
	mgr := NewManager(ctx, w, "", []Module{sm})
	t.Cleanup(mgr.Stop)

	aliceID := uuid.New()
	bobID := uuid.New()

	// Social is DISABLED at join time when initial PlayerList and AddPlayer arrive.
	mgr.HandleServer(&packet.PlayerList{
		Entries: []protocol.PlayerListEntry{
			{ActionType: protocol.PlayerListActionAdd, UUID: aliceID, Username: "Alice"},
		},
	})
	mgr.HandleServer(&packet.AddPlayer{
		EntityRuntimeID: 10,
		Username:        "Alice",
		Position:        mgl32.Vec3{5, 64, 5},
		AbilityData:     protocol.AbilityData{EntityUniqueID: 100},
	})

	// No alerts while disabled.
	if len(ctx.said) != 0 || len(sentTo[*packet.PlaySound](ctx.toClient)) != 0 {
		t.Fatalf("disabled social emitted alerts: said=%v sounds=%d", ctx.said, len(sentTo[*packet.PlaySound](ctx.toClient)))
	}

	// Snapshot already has Alice online and in range.
	snap := sm.Snapshot()
	if len(snap) != 1 || snap[0].Name != "Alice" || !snap[0].Online || !snap[0].InRange {
		t.Fatalf("Snapshot while disabled = %+v, want Alice online+inRange", snap)
	}

	// Enable Social mid-session -> Alice is still online; Bob joining now alerts!
	_ = mgr.SetEnabled("social", true)
	ctx.said = nil
	mgr.HandleServer(&packet.PlayerList{
		Entries: []protocol.PlayerListEntry{
			{ActionType: protocol.PlayerListActionAdd, UUID: bobID, Username: "Bob"},
		},
	})
	if len(ctx.said) != 1 || !strings.Contains(ctx.said[0], "Bob") {
		t.Fatalf("expected Bob join alert after enabling social, got %v", ctx.said)
	}
	if snap2 := sm.Snapshot(); len(snap2) != 2 {
		t.Fatalf("Snapshot after mid-session enable = %+v, want Alice and Bob", snap2)
	}
}

// Regression test for Item 8: Manager.Panic stops all modules and all running macros (and
// Manager.Command(".panic") leaves .panic unhandled so proxy session.panicLocked runs first).
func TestPanicStopsModulesAndMacrosAndLeavesSessionPanicUnhandled(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(`{"macros":[{"name":"bg","steps":[{"type":"repeat","until_stopped":true,"steps":[{"type":"wait","ms":100}]}]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := &fakeCtx{}
	w := testWorld()
	mac := NewMacro()
	dummy := newTestDummyMod("dummy")
	mgr := NewManager(ctx, w, filepath.Join(dir, "hacks.json"), []Module{mac, dummy})
	t.Cleanup(mgr.Stop)

	_ = mgr.SetEnabled("macro", true)
	_ = mgr.SetEnabled("dummy", true)
	if err := mac.Engine().Start("bg"); err != nil {
		t.Fatal(err)
	}

	if handled, err := mgr.Command(".panic"); handled || err != nil {
		t.Fatalf("Command(.panic) = (%v, %v), want (false, nil) so proxy session handles .panic", handled, err)
	}
	mgr.Panic()
	if mac.Enabled() || dummy.Enabled() || mac.Engine().RunningCount() != 0 {
		t.Fatalf("Panic did not stop modules/macros: mac=%v dummy=%v running=%d",
			mac.Enabled(), dummy.Enabled(), mac.Engine().RunningCount())
	}
}
