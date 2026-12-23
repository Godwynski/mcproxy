package hack

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestChatLogDailyRotationAndSizeCap(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 23, 23, 59, 50, 0, time.UTC)
	m := newChatLogWithClock(func() time.Time { return now }, 120)
	m.setConfigDir(dir)
	m.setEnabled(true)
	defer m.OnDisable(&fakeCtx{}, testWorld())

	ctx := &fakeCtx{}
	w := testWorld()

	// Write one message before midnight.
	out, drop := m.OnServerPacket(ctx, w, &packet.Text{
		TextType:   packet.TextTypeChat,
		SourceName: "Alice",
		Message:    "hello day one",
	})
	if drop || out == nil {
		t.Fatalf("normal chat was dropped")
	}

	// Exceed size cap on day one (120 bytes): further writes on day one should be capped.
	m.OnServerPacket(ctx, w, &packet.Text{
		TextType:   packet.TextTypeChat,
		SourceName: "Alice",
		Message:    strings.Repeat("x", 100),
	})
	_ = m.Flush()
	day1Path := filepath.Join(dir, "logs", "chat", "2026-11-23.log")
	day1Data, err := os.ReadFile(day1Path)
	if err != nil {
		t.Fatalf("read day1 log: %v", err)
	}
	if int64(len(day1Data)) > 120 {
		t.Fatalf("day1 log exceeded size cap: %d bytes", len(day1Data))
	}
	if !strings.Contains(string(day1Data), "hello day one") {
		t.Fatalf("day1 log missing message: %q", string(day1Data))
	}

	// Cross midnight -> rotates to 2026-11-24.log with fresh cap.
	now = time.Date(2026, 11, 24, 0, 0, 5, 0, time.UTC)
	m.OnServerPacket(ctx, w, &packet.Text{
		TextType: packet.TextTypeSystem,
		Message:  "hello day two",
	})
	_ = m.Flush()
	day2Path := filepath.Join(dir, "logs", "chat", "2026-11-24.log")
	day2Data, err := os.ReadFile(day2Path)
	if err != nil {
		t.Fatalf("read day2 log: %v", err)
	}
	if !strings.Contains(string(day2Data), "[system]") || !strings.Contains(string(day2Data), "hello day two") {
		t.Fatalf("day2 log = %q", string(day2Data))
	}

	// Ephemeral HUD/actionbar packets must not be logged or buffered.
	beforeEntries, _ := m.Recent(0)
	m.OnServerPacket(ctx, w, &packet.Text{TextType: packet.TextTypeTip, Message: "HUD tick"})
	m.OnServerPacket(ctx, w, &packet.Text{TextType: packet.TextTypePopup, Message: "Popup"})
	afterEntries, _ := m.Recent(0)
	if len(afterEntries) != len(beforeEntries) {
		t.Fatalf("ephemeral TextTypeTip/Popup were buffered: before=%d after=%d", len(beforeEntries), len(afterEntries))
	}
}

func TestChatLogMuteMatchingCaseInsensitivityAndPersistence(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 23, 15, 0, 0, 0, time.UTC)
	m := newChatLogWithClock(func() time.Time { return now }, 0)
	m.setConfigDir(dir)
	m.setEnabled(true)
	defer m.OnDisable(&fakeCtx{}, testWorld())

	ctx := &fakeCtx{}
	w := testWorld()

	// Mute via .mute command and verify atomic persistence by loading a fresh module.
	if err := m.HandleCommand(ctx, w, ".mute", []string{"Griefer"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "social_mutes.json")); err != nil {
		t.Fatalf("mutes file not written: %v", err)
	}

	m2 := newChatLogWithClock(func() time.Time { return now }, 0)
	m2.setConfigDir(dir)
	m2.setEnabled(true)
	defer m2.OnDisable(ctx, w)

	// Case-insensitive + Bedrock formatting code match on player name.
	_, drop := m2.OnServerPacket(ctx, w, &packet.Text{
		TextType:   packet.TextTypeChat,
		SourceName: "§cGRIEFER§r",
		Message:    "buy cheap items",
	})
	if !drop {
		t.Fatalf("muted player message was not dropped")
	}

	// muted_words setting (case-insensitive, comma-separated).
	if err := m2.mutedWords.Set("spam, FREE DIAMONDS"); err != nil {
		t.Fatal(err)
	}
	_, drop = m2.OnServerPacket(ctx, w, &packet.Text{
		TextType:   packet.TextTypeChat,
		SourceName: "NormalPlayer",
		Message:    "Check out §efree diamonds§r here!",
	})
	if !drop {
		t.Fatalf("muted_words message was not dropped")
	}

	// Non-matching message passes through.
	out, drop := m2.OnServerPacket(ctx, w, &packet.Text{
		TextType:   packet.TextTypeChat,
		SourceName: "NormalPlayer",
		Message:    "gg everyone",
	})
	if drop || out == nil {
		t.Fatalf("non-muted message was dropped")
	}

	// Verify muted messages were still logged with [muted] tag.
	_ = m2.Flush()
	logData, err := os.ReadFile(filepath.Join(dir, "logs", "chat", "2026-11-23.log"))
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	logText := string(logData)
	if strings.Count(logText, "[muted]") != 2 {
		t.Fatalf("expected 2 [muted] log lines, got:\n%s", logText)
	}
	if !strings.Contains(logText, "gg everyone") {
		t.Fatalf("missing non-muted line in log:\n%s", logText)
	}

	// Unmute player and verify they pass through again.
	if err := m2.HandleCommand(ctx, w, ".unmute", []string{"griefer"}); err != nil {
		t.Fatal(err)
	}
	_, drop = m2.OnServerPacket(ctx, w, &packet.Text{
		TextType:   packet.TextTypeChat,
		SourceName: "Griefer",
		Message:    "sorry",
	})
	if drop {
		t.Fatalf("unmuted player message was still dropped")
	}
}

func TestChatLogRingBufferBoundsAndDisabledPath(t *testing.T) {
	now := time.Date(2026, 11, 23, 16, 0, 0, 0, time.UTC)
	m := newChatLogWithClock(func() time.Time { return now }, 0)
	m.setEnabled(true)

	ctx := &fakeCtx{}
	w := testWorld()

	for i := 1; i <= 350; i++ {
		m.OnServerPacket(ctx, w, &packet.Text{
			TextType:   packet.TextTypeChat,
			SourceName: "User",
			Message:    fmt.Sprintf("msg-%d", i),
		})
	}

	all, next := m.Recent(0)
	if len(all) != 300 {
		t.Fatalf("ring buffer len = %d, want 300", len(all))
	}
	if next != 350 {
		t.Fatalf("next seq = %d, want 350", next)
	}
	if all[0].Seq != 51 || all[0].Message != "msg-51" {
		t.Fatalf("oldest entry = %+v, want seq 51 msg-51", all[0])
	}
	if all[299].Seq != 350 || all[299].Message != "msg-350" {
		t.Fatalf("newest entry = %+v, want seq 350 msg-350", all[299])
	}

	tail, next2 := m.Recent(348)
	if len(tail) != 2 || next2 != 350 || tail[0].Seq != 349 || tail[1].Seq != 350 {
		t.Fatalf("Recent(348) = %+v next=%d", tail, next2)
	}

	empty, next3 := m.Recent(350)
	if len(empty) != 0 || next3 != 350 {
		t.Fatalf("Recent(350) = %+v next=%d", empty, next3)
	}

	// Disabled module does not buffer or drop via Manager.
	mOff := newChatLogWithClock(func() time.Time { return now }, 0)
	_, _ = mOff.mutes.Mute("Griefer")
	mgr := NewManager(ctx, w, "", []Module{mOff})
	_, dropped := mgr.HandleServer(&packet.Text{
		TextType:   packet.TextTypeChat,
		SourceName: "Griefer",
		Message:    "should pass while disabled",
	})
	if dropped {
		t.Fatalf("disabled chatlog module dropped packet")
	}
	if entries, _ := mOff.Recent(0); len(entries) != 0 {
		t.Fatalf("disabled chatlog buffered %d entries", len(entries))
	}
}

func TestChatNamesLoseTheirFormatting(t *testing.T) {
	resetFriendsForTest(t)
	AddFriend("Alex")
	m, w := NewChatLog(), testWorld()
	m.setEnabled(true)
	defer m.OnDisable(&fakeCtx{}, w)
	if _, drop := m.OnServerPacket(&fakeCtx{}, w, &packet.Text{TextType: packet.TextTypeChat, SourceName: "Alex§r", Message: "hi"}); drop {
		t.Fatal("normal chat was dropped")
	}
	got, _ := m.Recent(0)
	if len(got) != 1 || got[0].Sender != "Alex" || !got[0].Friend {
		t.Fatalf("chat entry %+v, want Alex as a friend", got)
	}
	w.ObserveClient(&packet.Text{TextType: packet.TextTypeChat, SourceName: "Me§r", Message: "yo"})
	if w.Self.Name != "Me" {
		t.Fatalf("own name %q, want Me", w.Self.Name)
	}
}
