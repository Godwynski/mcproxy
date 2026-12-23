package hack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func resetFriendsForTest(t *testing.T) {
	t.Helper()
	friendsMu.Lock()
	old := Friends
	Friends = map[string]bool{}
	friendsMu.Unlock()
	t.Cleanup(func() {
		friendsMu.Lock()
		Friends = old
		friendsMu.Unlock()
	})
}

func TestFriendsCommandsAndPersistenceRoundTrip(t *testing.T) {
	resetFriendsForTest(t)

	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "hacks.json")
	friendsPath := filepath.Join(dir, "friends.json")

	ctx := &fakeCtx{}
	w := testWorld()
	m := NewManager(ctx, w, settingsPath, []Module{NewFriendsModule()})

	// .friend works even while the module is disabled.
	handled, err := m.Command(".friend list")
	if !handled || err != nil {
		t.Fatalf(".friend list: handled=%v err=%v", handled, err)
	}
	if len(ctx.said) == 0 || !strings.Contains(ctx.said[0], "(none)") {
		t.Fatalf("empty list output = %v, want (none)", ctx.said)
	}

	// Add two friends with mixed case and spaces.
	ctx.said = nil
	for _, cmd := range []string{".friend add Alice", ".friend add Bob"} {
		handled, err := m.Command(cmd)
		if !handled || err != nil {
			t.Fatalf("%s: handled=%v err=%v", cmd, handled, err)
		}
	}
	if !IsFriend("alice") || !IsFriend("ALICE") || !IsFriend("Bob") || IsFriend("Charlie") {
		t.Fatalf("IsFriend checks failed: %v", ListFriends())
	}

	// Duplicate add is rejected gracefully.
	ctx.said = nil
	_, _ = m.Command(".friend add alice")
	if len(ctx.said) == 0 || !strings.Contains(ctx.said[0], "already") {
		t.Fatalf("duplicate add output = %v, want already", ctx.said)
	}

	// Verify friends.json exists next to hacks.json and no leftover .tmp file.
	if _, err := os.Stat(friendsPath); err != nil {
		t.Fatalf("friends.json not created: %v", err)
	}
	if _, err := os.Stat(friendsPath + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("leftover tmp file: %v", err)
	}

	// List prints sorted friends.
	ctx.said = nil
	_, _ = m.Command(".friend list")
	if len(ctx.said) == 0 || !strings.Contains(ctx.said[0], "alice, bob") {
		t.Fatalf("list output = %v, want alice, bob", ctx.said)
	}

	// Clear in-memory map and create a fresh Manager pointing at the same settingsPath.
	friendsMu.Lock()
	Friends = map[string]bool{}
	friendsMu.Unlock()
	if IsFriend("alice") {
		t.Fatalf("expected in-memory Friends cleared")
	}

	m2 := NewManager(ctx, w, settingsPath, []Module{NewFriendsModule()})
	if !IsFriend("alice") || !IsFriend("bob") {
		t.Fatalf("persistence round-trip failed: got %v", ListFriends())
	}

	// Remove friend and verify persisted removal.
	ctx.said = nil
	_, _ = m2.Command(".friend remove Alice")
	if IsFriend("alice") || !IsFriend("bob") {
		t.Fatalf("after remove: %v", ListFriends())
	}

	// Remove missing friend reports not found.
	ctx.said = nil
	_, _ = m2.Command(".friend remove Nobody")
	if len(ctx.said) == 0 || !strings.Contains(ctx.said[0], "not in your friends") {
		t.Fatalf("remove missing output = %v", ctx.said)
	}

	// Usage on missing/bad args.
	ctx.said = nil
	_, _ = m2.Command(".friend")
	_, _ = m2.Command(".friend add")
	_, _ = m2.Command(".friend remove")
	_, _ = m2.Command(".friend bogus")
	if len(ctx.said) != 4 {
		t.Fatalf("expected 4 usage replies, got %d: %v", len(ctx.said), ctx.said)
	}

	// Reload again to confirm Alice stayed removed.
	friendsMu.Lock()
	Friends = map[string]bool{}
	friendsMu.Unlock()
	_ = NewManager(ctx, w, settingsPath, []Module{NewFriendsModule()})
	if IsFriend("alice") || !IsFriend("bob") {
		t.Fatalf("post-remove reload failed: %v", ListFriends())
	}
}

func TestFriendsIgnoreSettingInCombatAndRadar(t *testing.T) {
	resetFriendsForTest(t)
	AddFriend("Buddy")

	w := testWorld()
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1))
	spawnPlayer(w, 10, "Buddy", mgl32.Vec3{0, 65.62, 2.0})

	// KillAura skips Buddy by default (ignore_friends=true), hits when ignore_friends=false.
	ka := NewKillAura()
	ka.setEnabled(true)
	_ = ka.cps.Set("20")
	ka.who.players.Value = true
	ctx := &fakeCtx{}
	_ = ka.OnTick(ctx, w)
	if len(sentTo[*packet.InventoryTransaction](ctx.toServer)) != 0 {
		t.Fatalf("KillAura hit friend with default ignore_friends=true")
	}
	_ = ka.who.ignoreFriends.Set("false")
	_ = ka.OnTick(ctx, w)
	if len(sentTo[*packet.InventoryTransaction](ctx.toServer)) != 1 {
		t.Fatalf("KillAura did not hit friend when ignore_friends=false")
	}

	// TriggerBot skips Buddy by default, hits when ignore_friends=false.
	tb := NewTriggerBot()
	tb.setEnabled(true)
	_ = tb.cps.Set("20")
	ctx = &fakeCtx{}
	_ = tb.OnTick(ctx, w)
	if len(sentTo[*packet.InventoryTransaction](ctx.toServer)) != 0 {
		t.Fatalf("TriggerBot hit friend with default ignore_friends=true")
	}
	_ = tb.who.ignoreFriends.Set("false")
	_ = tb.OnTick(ctx, w)
	if len(sentTo[*packet.InventoryTransaction](ctx.toServer)) != 1 {
		t.Fatalf("TriggerBot did not hit friend when ignore_friends=false")
	}

	// Radar skips Buddy by default, prints Buddy when ignore_friends=false.
	rad := NewRadar()
	rad.setEnabled(true)
	_ = rad.interval.Set("1")
	ctx = &fakeCtx{}
	for range 20 {
		_ = rad.OnTick(ctx, w)
	}
	if len(ctx.said) != 0 {
		t.Fatalf("Radar reported friend with default ignore_friends=true: %v", ctx.said)
	}
	_ = rad.who.ignoreFriends.Set("false")
	for range 20 {
		_ = rad.OnTick(ctx, w)
	}
	if len(ctx.said) != 1 || !strings.Contains(ctx.said[0], "Buddy") {
		t.Fatalf("Radar did not report friend when ignore_friends=false: %v", ctx.said)
	}
}

func TestFriendsDistinctColorsInESPTracersNametags(t *testing.T) {
	resetFriendsForTest(t)
	AddFriend("Alice")

	w := testWorld()
	spawnPlayer(w, 10, "Alice", mgl32.Vec3{10, 64 + EyeHeight, 0})
	spawnPlayer(w, 11, "Enemy", mgl32.Vec3{-10, 64 + EyeHeight, 0})

	// ESP: Alice is cyan (espColorFriend), Enemy is red (espColorPlayer).
	esp := NewESP()
	ctx := &fakeCtx{}
	_ = esp.OnEnable(ctx, w)
	_ = esp.OnTick(ctx, w)
	boxes, _ := espSplit(espCollectShapes(t, ctx.toClient))
	if col, _ := boxes[espShapeID(10)].Colour.Value(); col != espColorFriend {
		t.Fatalf("ESP friend color = %v, want %v", col, espColorFriend)
	}
	if col, _ := boxes[espShapeID(11)].Colour.Value(); col != espColorPlayer {
		t.Fatalf("ESP non-friend color = %v, want %v", col, espColorPlayer)
	}

	// ESP with ignore_friends=true hides Alice.
	ctx.toClient = nil
	_ = esp.who.ignoreFriends.Set("true")
	_ = esp.OnTick(ctx, w)
	_ = esp.OnTick(ctx, w)
	boxes, _ = espSplit(espCollectShapes(t, ctx.toClient))
	if rm, ok := boxes[espShapeID(10)]; !ok {
		t.Fatalf("expected ESP removal for friend when ignore_friends=true")
	} else if _, hasType := rm.Type.Value(); hasType {
		t.Fatalf("expected removal shape with unset Type")
	}

	// Tracers: Alice is cyan (tracersColorFriend), Enemy is red (tracersColorPlayer).
	tr := NewTracers()
	ctx = &fakeCtx{}
	_ = tr.OnEnable(ctx, w)
	_ = tr.OnTick(ctx, w)
	tByID := map[uint64]protocol.PrimitiveShape{}
	for _, s := range tracersCollectShapes(t, ctx.toClient) {
		tByID[s.NetworkID] = s
	}
	if col, _ := tByID[tracersShapeID(10)].Colour.Value(); col != tracersColorFriend {
		t.Fatalf("Tracers friend color = %v, want %v", col, tracersColorFriend)
	}
	if col, _ := tByID[tracersShapeID(11)].Colour.Value(); col != tracersColorPlayer {
		t.Fatalf("Tracers non-friend color = %v, want %v", col, tracersColorPlayer)
	}

	// Nametags: Alice gets cyan colour and §b prefix, Enemy gets white and no §b.
	nt := NewNametags()
	ctx = &fakeCtx{}
	_ = nt.OnEnable(ctx, w)
	_ = nt.OnTick(ctx, w)
	nByID := map[uint64]protocol.PrimitiveShape{}
	for _, s := range nametagsCollectShapes(t, ctx.toClient) {
		nByID[s.NetworkID] = s
	}
	if col, _ := nByID[nametagsShapeID(10)].Colour.Value(); col != nametagsColorFriend {
		t.Fatalf("Nametags friend color = %v, want %v", col, nametagsColorFriend)
	}
	aliceText := nByID[nametagsShapeID(10)].ExtraShapeData.(*protocol.TextShape).Text
	if !strings.HasPrefix(aliceText, "§bAlice§r") {
		t.Fatalf("Nametags friend text = %q, want §bAlice§r prefix", aliceText)
	}
	if col, _ := nByID[nametagsShapeID(11)].Colour.Value(); col != nametagsColorDefault {
		t.Fatalf("Nametags non-friend color = %v, want %v", col, nametagsColorDefault)
	}
}

func TestFriendsAreKnownWithColouredNames(t *testing.T) {
	oldFriends := Friends
	Friends = map[string]bool{"bob": true}
	defer func() { Friends = oldFriends }()
	if !IsFriend("§6 Bob§r") {
		t.Error("a friend with a coloured name was not recognised")
	}
	if IsFriend("§a") || IsFriend("") || IsFriend("§6Bobby") {
		t.Error("an empty or different name counts as a friend")
	}
}
