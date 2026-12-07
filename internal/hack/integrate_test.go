package hack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestMacroCmdPresetLoadEndToEnd(t *testing.T) {
	dir := t.TempDir()
	hacksPath := filepath.Join(dir, "hacks.json")

	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	ctx := &fakeCtx{}
	w := testWorld()
	mm := NewMacroWithClock(clock)
	fb := NewFullbright()
	ka := NewKillAura()
	m := NewManager(ctx, w, hacksPath, []Module{mm, fb, ka})

	// Configure and save preset "night": fullbright ON, killaura OFF, macro ON.
	if err := m.SetEnabled("macro", true); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled("fullbright", true); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled("killaura", false); err != nil {
		t.Fatal(err)
	}
	if err := m.SavePreset("night"); err != nil {
		t.Fatal(err)
	}

	// Flip states away from the preset.
	if err := m.SetEnabled("fullbright", false); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled("killaura", true); err != nil {
		t.Fatal(err)
	}

	// Write macros.json with a cmd step that loads preset "night" and another that loads a missing preset.
	macrosJSON := `{
  "macros": [
    {
      "name": "load_night",
      "steps": [
        { "type": "cmd", "cmd": ".preset load night" }
      ]
    },
    {
      "name": "load_missing",
      "steps": [
        { "type": "cmd", "cmd": ".preset load does_not_exist" }
      ]
    }
  ]
}`
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(macrosJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mm.Reload(); err != nil {
		t.Fatal(err)
	}

	// Run load_night through the real Manager with m.mu held (matching tickLoop).
	if handled, err := m.Command(".macro run load_night"); !handled || err != nil {
		t.Fatalf(".macro run load_night: handled=%v err=%v", handled, err)
	}
	m.mu.Lock()
	if err := mm.OnTick(ctx, w); err != nil {
		m.mu.Unlock()
		t.Fatal(err)
	}
	m.mu.Unlock()

	if !fb.Enabled() {
		t.Fatalf("expected fullbright ON after macro .preset load night")
	}
	if ka.Enabled() {
		t.Fatalf("expected killaura OFF after macro .preset load night")
	}

	// Error case: loading a missing preset records an error without deadlocking.
	now = now.Add(TickInterval)
	if handled, err := m.Command(".macro run load_missing"); !handled || err != nil {
		t.Fatalf(".macro run load_missing: handled=%v err=%v", handled, err)
	}
	m.mu.Lock()
	_ = mm.OnTick(ctx, w)
	m.mu.Unlock()
	var missingErr string
	for _, st := range mm.Engine().Status() {
		if st.Name == "load_missing" {
			missingErr = st.LastError
		}
	}
	if !strings.Contains(missingErr, "preset not found") {
		t.Fatalf("expected preset not found error, got %q", missingErr)
	}
}

func TestPanicDisablesModulesAndStopsMacros(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	ctx := &fakeCtx{}
	w := testWorld()
	mm := NewMacroWithClock(clock)
	fb := NewFullbright()
	ka := NewKillAura()
	m := NewManager(ctx, w, filepath.Join(dir, "hacks.json"), []Module{mm, fb, ka})

	macrosJSON := `{
  "macros": [
    {
      "name": "loop_chat",
      "steps": [
        {
          "type": "repeat",
          "until_stopped": true,
          "steps": [
            { "type": "wait", "ms": 100 },
            { "type": "enable", "module": "fullbright" }
          ]
        }
      ]
    }
  ]
}`
	if err := os.WriteFile(filepath.Join(dir, "macros.json"), []byte(macrosJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mm.Reload(); err != nil {
		t.Fatal(err)
	}

	_ = m.SetEnabled("macro", true)
	_ = m.SetEnabled("fullbright", true)
	_ = m.SetEnabled("killaura", true)
	if err := mm.Engine().Start("loop_chat"); err != nil {
		t.Fatal(err)
	}

	// Verify macro is running before panic.
	runningBefore := false
	for _, st := range mm.Engine().Status() {
		if st.Name == "loop_chat" && st.Running {
			runningBefore = true
		}
	}
	if !runningBefore {
		t.Fatal("expected loop_chat to be running before Panic")
	}

	// Panic must disable all modules AND stop all running macros.
	m.Panic()

	for _, mod := range m.Modules() {
		if mod.Enabled() {
			t.Fatalf("module %s still enabled after Panic", mod.ID())
		}
	}
	for _, st := range mm.Engine().Status() {
		if st.Running {
			t.Fatalf("macro %s still running after Panic", st.Name)
		}
	}

	// Edge case: even if MacroMod was disabled while an engine run was started, Panic still stops it.
	if err := mm.Engine().Start("loop_chat"); err != nil {
		t.Fatal(err)
	}
	m.Panic()
	for _, st := range mm.Engine().Status() {
		if st.Running {
			t.Fatalf("macro %s still running after Panic with disabled MacroMod", st.Name)
		}
	}
}

func TestFriendsSharedAcrossSocialAndChatLog(t *testing.T) {
	friendsMu.Lock()
	orig := Friends
	Friends = map[string]bool{}
	friendsMu.Unlock()
	t.Cleanup(func() {
		friendsMu.Lock()
		Friends = orig
		friendsMu.Unlock()
	})

	dir := t.TempDir()
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	ctx := &fakeCtx{}
	w := testWorld()
	w.Self.Name = "SelfPlayer"
	fm := NewFriendsModule()
	sm := newSocialWithClock(clock)
	cm := newChatLogWithClock(clock, 1024*1024)
	m := NewManager(ctx, w, filepath.Join(dir, "hacks.json"), []Module{fm, sm, cm})
	t.Cleanup(m.Stop)
	_ = m.SetEnabled("social", true)
	_ = m.SetEnabled("chatlog", true)

	// Add friend via FriendsModule command (single source of truth).
	if handled, err := m.Command(".friend add Alice"); !handled || err != nil {
		t.Fatalf(".friend add Alice: handled=%v err=%v", handled, err)
	}

	// Friend joins and leaves: Social highlights both and sets Friend=true in Snapshot.
	aliceID := uuid.New()
	bobID := uuid.New()
	m.HandleServer(&packet.PlayerList{
		Entries: []protocol.PlayerListEntry{
			{ActionType: protocol.PlayerListActionAdd, UUID: aliceID, Username: "Alice"},
			{ActionType: protocol.PlayerListActionAdd, UUID: bobID, Username: "Bob"},
		},
	})
	snap := sm.Snapshot()
	byName := map[string]bool{}
	for _, rec := range snap {
		byName[rec.Name] = rec.Friend
	}
	if !byName["Alice"] || byName["Bob"] {
		t.Fatalf("unexpected friend flags in Snapshot: %+v", byName)
	}

	// Chat from friend vs non-friend carries Friend flag in ChatEntry.
	m.HandleServer(&packet.Text{TextType: packet.TextTypeChat, SourceName: "Alice", Message: "hey"})
	m.HandleServer(&packet.Text{TextType: packet.TextTypeChat, SourceName: "Bob", Message: "yo"})
	entries, _ := cm.Recent(0)
	if len(entries) != 2 || !entries[0].Friend || entries[1].Friend {
		t.Fatalf("unexpected ChatEntry friend flags: %+v", entries)
	}

	// Leave alert for Alice also highlights [Friend].
	ctx.said = nil
	m.HandleServer(&packet.PlayerList{
		Entries: []protocol.PlayerListEntry{{ActionType: protocol.PlayerListActionRemove, UUID: aliceID}},
	})
	if len(ctx.said) == 0 || !strings.Contains(ctx.said[0], "[Friend] Alice") {
		t.Fatalf("expected friend leave highlight, got %v", ctx.said)
	}
}
