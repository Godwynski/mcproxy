package hack

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestSocialJoinLeaveDiffingAndFriendHighlight(t *testing.T) {
	oldFriends := Friends
	Friends = map[string]bool{"bob": true}
	defer func() { Friends = oldFriends }()

	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	m := newSocialWithClock(func() time.Time { return now })
	m.setConfigDir(t.TempDir())
	m.setEnabled(true)

	ctx := &fakeCtx{}
	w := testWorld()
	w.Self.Name = "Me"

	aliceID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	bobID := uuid.MustParse("22222222-2222-2222-2222-222222222222")
	meID := uuid.MustParse("33333333-3333-3333-3333-333333333333")
	unknownID := uuid.MustParse("44444444-4444-4444-4444-444444444444")

	// Join Alice, Bob (friend), and self (should be skipped).
	m.OnServerPacket(ctx, w, &packet.PlayerList{
		Entries: []protocol.PlayerListEntry{
			{ActionType: protocol.PlayerListActionAdd, UUID: aliceID, Username: "Alice"},
			{ActionType: protocol.PlayerListActionAdd, UUID: bobID, Username: "Bob"},
			{ActionType: protocol.PlayerListActionAdd, UUID: meID, Username: "Me"},
		},
	})
	if len(ctx.said) != 2 {
		t.Fatalf("got %d alerts (%v), want 2", len(ctx.said), ctx.said)
	}
	if !strings.Contains(ctx.said[0], "Alice") || strings.Contains(ctx.said[0], "[Friend]") {
		t.Fatalf("alice alert = %q", ctx.said[0])
	}
	if !strings.Contains(ctx.said[1], "[Friend]") || !strings.Contains(ctx.said[1], "Bob") {
		t.Fatalf("bob friend alert = %q", ctx.said[1])
	}
	if len(sentTo[*packet.PlaySound](ctx.toClient)) != 1 {
		t.Fatalf("expected 1 PlaySound for join batch, got %d", len(sentTo[*packet.PlaySound](ctx.toClient)))
	}

	// Duplicate add for Alice must not re-alert; unknown remove must not alert.
	ctx.said = nil
	ctx.toClient = nil
	m.OnServerPacket(ctx, w, &packet.PlayerList{
		Entries: []protocol.PlayerListEntry{
			{ActionType: protocol.PlayerListActionAdd, UUID: aliceID, Username: "Alice"},
			{ActionType: protocol.PlayerListActionRemove, UUID: unknownID},
		},
	})
	if len(ctx.said) != 0 || len(ctx.toClient) != 0 {
		t.Fatalf("duplicate add / unknown remove alerted: said=%v packets=%d", ctx.said, len(ctx.toClient))
	}

	// Leave Bob with sound off.
	m.sound.Value = false
	now = now.Add(5 * time.Minute)
	m.OnServerPacket(ctx, w, &packet.PlayerList{
		Entries: []protocol.PlayerListEntry{
			{ActionType: protocol.PlayerListActionRemove, UUID: bobID},
		},
	})
	if len(ctx.said) != 1 || !strings.Contains(ctx.said[0], "[Friend]") || !strings.Contains(ctx.said[0], "left") {
		t.Fatalf("bob leave alert = %v", ctx.said)
	}
	if len(sentTo[*packet.PlaySound](ctx.toClient)) != 0 {
		t.Fatalf("sound=false still sent PlaySound")
	}

	// Disabled alert_joins / alert_leaves suppresses alerts while still tracking state.
	ctx.said = nil
	m.alertLeaves.Value = false
	m.OnServerPacket(ctx, w, &packet.PlayerList{
		Entries: []protocol.PlayerListEntry{
			{ActionType: protocol.PlayerListActionRemove, UUID: aliceID},
		},
	})
	if len(ctx.said) != 0 {
		t.Fatalf("alert_leaves=false still alerted: %v", ctx.said)
	}
	if got := m.tracker.Online(IsFriend); len(got) != 0 {
		t.Fatalf("expected 0 online after both left, got %+v", got)
	}
}

func TestSocialRenderRangeAndCommandsAndPersistence(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 23, 14, 0, 0, 0, time.UTC)
	m := newSocialWithClock(func() time.Time { return now })
	m.setConfigDir(dir)
	m.setEnabled(true)
	m.alertRange.Value = true
	m.sound.Value = false

	ctx := &fakeCtx{}
	w := testWorld()
	w.Self.Name = "Me"

	charlieID := uuid.MustParse("55555555-5555-5555-5555-555555555555")
	m.OnServerPacket(ctx, w, &packet.PlayerList{
		Entries: []protocol.PlayerListEntry{
			{ActionType: protocol.PlayerListActionAdd, UUID: charlieID, Username: "Charlie"},
		},
	})
	ctx.said = nil

	// Enter and leave render range.
	m.OnServerPacket(ctx, w, &packet.AddPlayer{
		EntityRuntimeID: 10,
		Username:        "Charlie",
		Position:        mgl32.Vec3{10, 64, 10},
		AbilityData:     protocol.AbilityData{EntityUniqueID: 100},
	})
	if len(ctx.said) != 1 || !strings.Contains(ctx.said[0], "Charlie§r is near enough to see") {
		t.Fatalf("enter range alert = %v", ctx.said)
	}

	// .players shows Charlie.
	ctx.said = nil
	if err := m.HandleCommand(ctx, w, ".players", nil); err != nil {
		t.Fatal(err)
	}
	if len(ctx.said) != 1 || !strings.Contains(ctx.said[0], "Charlie") {
		t.Fatalf(".players output = %v", ctx.said)
	}

	// Leave render range.
	ctx.said = nil
	m.OnServerPacket(ctx, w, &packet.RemoveActor{EntityUniqueID: 100})
	if len(ctx.said) != 1 || !strings.Contains(ctx.said[0], "Charlie§r is out of sight") {
		t.Fatalf("leave range alert = %v", ctx.said)
	}

	// Leave Realm so Charlie is offline, then reload in a fresh module instance to verify persistence.
	now = now.Add(10 * time.Minute)
	m.OnServerPacket(ctx, w, &packet.PlayerList{
		Entries: []protocol.PlayerListEntry{
			{ActionType: protocol.PlayerListActionRemove, UUID: charlieID},
		},
	})
	_ = m.OnDisable(ctx, w)

	later := now.Add(3 * time.Minute)
	m2 := newSocialWithClock(func() time.Time { return later })
	m2.setConfigDir(dir)
	ctx2 := &fakeCtx{}
	if err := m2.HandleCommand(ctx2, w, ".seen", []string{"charlie"}); err != nil {
		t.Fatal(err)
	}
	if len(ctx2.said) != 1 || !strings.Contains(ctx2.said[0], "Charlie") || !strings.Contains(ctx2.said[0], "3m0s ago ("+now.Local().Format("Jan 2, 15:04")+")") {
		t.Fatalf(".seen persisted output = %v", ctx2.said)
	}

	// Unknown player .seen
	ctx2.said = nil
	if err := m2.HandleCommand(ctx2, w, ".seen", []string{"Nobody"}); err != nil {
		t.Fatal(err)
	}
	if len(ctx2.said) != 1 || !strings.Contains(ctx2.said[0], `"Nobody" has not been seen`) {
		t.Fatalf(".seen unknown = %v", ctx2.said)
	}

	// Disabled module receives no OnServerPacket via Manager.
	mgr := NewManager(ctx2, w, filepath.Join(dir, "hacks.json"), []Module{m2})
	ctx2.said = nil
	mgr.HandleServer(&packet.PlayerList{
		Entries: []protocol.PlayerListEntry{
			{ActionType: protocol.PlayerListActionAdd, UUID: charlieID, Username: "Charlie"},
		},
	})
	if len(ctx2.said) != 0 {
		t.Fatalf("disabled social module alerted: %v", ctx2.said)
	}
}
