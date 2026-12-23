package proxy

import (
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/nav"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestCutAfterTransactionWithDelay(t *testing.T) {
	p, client, conns := joinFake(t)
	srv := within(t, conns, "upstream join")

	chat(t, client, ".cut 120")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "armed (+120ms)") {
		t.Fatalf("arm reply = %q", msg)
	}

	// Plain chat must pass through without triggering the cut.
	chat(t, client, "still alive")
	if msg := next[*packet.Text](t, srv).Message; msg != "still alive" {
		t.Fatalf("server chat = %q", msg)
	}

	// Send ItemStackRequest: must reach upstream, then cut after ~120ms without auto-reconnect.
	start := time.Now()
	if err := client.WritePacket(&packet.ItemStackRequest{
		Requests: []protocol.ItemStackRequest{{RequestID: -1}},
	}); err != nil {
		t.Fatal(err)
	}
	req := next[*packet.ItemStackRequest](t, srv)
	if len(req.Requests) != 1 || req.Requests[0].RequestID != -1 {
		t.Fatalf("unexpected forwarded ItemStackRequest: %+v", req)
	}

	_, tr, err := readUntilEnd(client)
	elapsed := time.Since(start)
	if tr != nil {
		t.Fatalf("auto-reconnect must not fire after deliberate cut, got Transfer %+v", tr)
	}
	var disc minecraft.DisconnectError
	if !errors.As(err, &disc) || !strings.Contains(disc.Error(), "Cut at +120ms. Rejoin to check.") {
		t.Fatalf("client disconnect = %v, want Cut at +120ms message", err)
	}
	if elapsed < 100*time.Millisecond {
		t.Fatalf("cut fired too early: %v, want >= 100ms", elapsed)
	}

	p.mu.RLock()
	reconnCount := len(p.reconnects)
	p.mu.RUnlock()
	if reconnCount != 0 {
		t.Fatalf("auto-reconnect budget spent on deliberate cut: %v", p.reconnects)
	}
}

func TestCutNowAndNoAutoReconnect(t *testing.T) {
	p, client, conns := joinFake(t)
	_ = within(t, conns, "upstream join")

	chat(t, client, ".cut now")
	_, tr, err := readUntilEnd(client)
	if tr != nil {
		t.Fatalf("auto-reconnect fired on .cut now: %+v", tr)
	}
	var disc minecraft.DisconnectError
	if !errors.As(err, &disc) || !strings.Contains(disc.Error(), "Cut at +0ms. Rejoin to check.") {
		t.Fatalf("client disconnect = %v, want Cut at +0ms message", err)
	}
	p.mu.RLock()
	reconnCount := len(p.reconnects)
	p.mu.RUnlock()
	if reconnCount != 0 {
		t.Fatalf("auto-reconnect budget spent: %v", p.reconnects)
	}
}

// The launcher's Cut button does what it says, so it must not answer with an error.
func TestCutFromTheLauncherSucceeds(t *testing.T) {
	p, client, conns := joinFake(t)
	_ = within(t, conns, "upstream join")
	inSession := func() int {
		p.mu.RLock()
		defer p.mu.RUnlock()
		return len(p.sessions)
	}
	waitFor := func(n int) {
		t.Helper()
		for end := time.Now().Add(timeout); inSession() != n; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%d players in the session, want %d", inSession(), n)
			}
		}
	}
	waitFor(1)
	if err := p.RunCommand(".cut now"); err != nil {
		t.Fatalf("Cut now answered with an error: %v", err)
	}
	if lines := p.Feed(0); len(lines) == 0 || lines[len(lines)-1].Text != "Cut at +0ms. Rejoin to check." {
		t.Fatalf("the launcher's log does not say the connection was cut: %+v", lines)
	}
	if _, tr, err := readUntilEnd(client); tr != nil || err == nil {
		t.Fatalf("the player is still connected or was sent on: transfer=%+v err=%v", tr, err)
	}
	waitFor(0)
	if err := p.RunCommand(".cut now"); !errors.Is(err, ErrNotInGame) {
		t.Fatalf("cut without a player = %v, want ErrNotInGame", err)
	}
}

func TestCutOffDisarms(t *testing.T) {
	client, srv := join(t, minecraft.GameData{})

	chat(t, client, ".cut 0")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "armed (+0ms)") {
		t.Fatalf("arm reply = %q", msg)
	}
	chat(t, client, ".cut off")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "disarmed") {
		t.Fatalf("disarm reply = %q", msg)
	}

	// InventoryTransaction must forward normally and NOT cut.
	if err := client.WritePacket(&packet.InventoryTransaction{
		TransactionData: &protocol.NormalTransactionData{},
	}); err != nil {
		t.Fatal(err)
	}
	next[*packet.InventoryTransaction](t, srv)

	chat(t, client, "after disarm")
	if msg := next[*packet.Text](t, srv).Message; msg != "after disarm" {
		t.Fatalf("expected session alive after disarm, got %q", msg)
	}
}

func TestCutBoundsValidation(t *testing.T) {
	client, srv := join(t, minecraft.GameData{})

	chat(t, client, ".cut")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Cut: off") || !strings.Contains(msg, "Usage:") {
		t.Fatalf("status reply = %q", msg)
	}

	for _, bad := range []string{"-1", "-500", "5001", "999999", "abc", "12.5"} {
		chat(t, client, ".cut "+bad)
		msg := next[*packet.Text](t, client).Message
		if !strings.Contains(msg, "Invalid cut delay") {
			t.Fatalf(".cut %s reply = %q, want invalid delay error", bad, msg)
		}
	}

	// Boundary valid values: 5000 and 0.
	chat(t, client, ".cut 5000")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "armed (+5000ms)") {
		t.Fatalf(".cut 5000 reply = %q", msg)
	}
	chat(t, client, ".cut")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Cut: armed (+5000ms") {
		t.Fatalf(".cut armed status = %q", msg)
	}
	chat(t, client, ".cut off")
	next[*packet.Text](t, client)

	chat(t, client, ".cut on")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "armed (+0ms)") {
		t.Fatalf(".cut on reply = %q", msg)
	}
	chat(t, client, ".cut off")
	next[*packet.Text](t, client)

	chat(t, client, "still connected")
	if msg := next[*packet.Text](t, srv).Message; msg != "still connected" {
		t.Fatalf("unexpected server chat %q", msg)
	}
}

func TestDropCutSendsDropThenCuts(t *testing.T) {
	p, client, conns := joinFake(t)
	srv := within(t, conns, "upstream join")

	// Empty hand: .dropcut must refuse and keep the session open.
	chat(t, client, ".dropcut")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Not holding an item") {
		t.Fatalf("empty hand reply = %q", msg)
	}

	// Populate hotbar slot 2 and select it.
	held := protocol.ItemInstance{
		StackNetworkID: 77,
		Stack: protocol.ItemStack{
			ItemType: protocol.ItemType{NetworkID: 310},
			Count:    16,
		},
	}
	content := make([]protocol.ItemInstance, 9)
	content[2] = held
	if err := srv.WritePacket(&packet.InventoryContent{
		WindowID: protocol.WindowIDInventory,
		Content:  content,
	}); err != nil {
		t.Fatal(err)
	}
	next[*packet.InventoryContent](t, client)

	if err := client.WritePacket(&packet.MobEquipment{
		WindowID:   protocol.WindowIDInventory,
		HotBarSlot: 2,
		NewItem:    held,
	}); err != nil {
		t.Fatal(err)
	}
	next[*packet.MobEquipment](t, srv)

	// Trigger .dropcut: upstream must receive the balanced drop transaction, then client disconnects without Transfer.
	chat(t, client, ".dropcut")

	tx := next[*packet.InventoryTransaction](t, srv)
	if _, ok := tx.TransactionData.(*protocol.NormalTransactionData); !ok {
		t.Fatalf("TransactionData = %T, want *protocol.NormalTransactionData", tx.TransactionData)
	}
	if len(tx.Actions) != 2 {
		t.Fatalf("drop transaction actions = %d, want 2", len(tx.Actions))
	}
	worldAct, contAct := tx.Actions[0], tx.Actions[1]
	if worldAct.SourceType != protocol.InventoryActionSourceWorld || worldAct.InventorySlot != 0 || worldAct.NewItem.Stack.NetworkID != 310 || worldAct.NewItem.Stack.Count != 16 {
		t.Fatalf("unexpected world drop action: %+v", worldAct)
	}
	winID, hasWin := contAct.WindowID.Value()
	if contAct.SourceType != protocol.InventoryActionSourceContainer || !hasWin || winID != protocol.WindowIDInventory || contAct.InventorySlot != 2 || contAct.OldItem.Stack.NetworkID != 310 || contAct.NewItem.Stack.Count != 0 {
		t.Fatalf("unexpected container remove action: %+v", contAct)
	}

	_, tr, err := readUntilEnd(client)
	if tr != nil {
		t.Fatalf("auto-reconnect must not fire on .dropcut, got Transfer %+v", tr)
	}
	var disc minecraft.DisconnectError
	if !errors.As(err, &disc) || !strings.Contains(disc.Error(), "Cut at +0ms. Rejoin to check.") {
		t.Fatalf("client disconnect = %v, want Cut at +0ms message", err)
	}
	p.mu.RLock()
	reconnCount := len(p.reconnects)
	p.mu.RUnlock()
	if reconnCount != 0 {
		t.Fatalf("auto-reconnect budget spent on .dropcut: %v", p.reconnects)
	}
}

func TestWaypointBeaconsDrawClampRemoveAndToggle(t *testing.T) {
	dir := t.TempDir()
	waypoints, err := nav.NewWaypointStore(filepath.Join(dir, "waypoints.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := waypoints.Add("realm:500", "Far", 200, 64, 0, nav.DimensionOverworld); err != nil {
		t.Fatal(err)
	}
	if _, err := waypoints.Add("realm:500", "NetherHub", 10, 64, 10, nav.DimensionNether); err != nil {
		t.Fatal(err)
	}

	client, srv, _ := joinWithStores(t, minecraft.GameData{
		EntityRuntimeID: 10,
		Dimension:       nav.DimensionOverworld,
		PlayerPosition:  mgl32.Vec3{0, 64, 0},
	}, "realm:500", false, login.IdentityData{DisplayName: "Tester"}, nil, waypoints)

	// Adding a local waypoint immediately triggers a beacon sync for the current dimension.
	chat(t, client, ".wp add Home")
	shapes := next[*packet.PrimitiveShapes](t, client)
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Saved waypoint") {
		t.Fatalf("wp add = %q", msg)
	}

	found := map[string]protocol.PrimitiveShape{}
	for _, sh := range shapes.Shapes {
		ts, ok := sh.ExtraShapeData.(*protocol.TextShape)
		if !ok {
			continue
		}
		if ts.DepthTest {
			t.Fatalf("beacon %q must have DepthTest=false", ts.Text)
		}
		found[ts.Text] = sh
	}
	if _, ok := found["Home 0m"]; !ok {
		t.Fatalf("missing Home 0m beacon in %v", found)
	}
	farShape, ok := found["Far 200m"]
	if !ok {
		t.Fatalf("missing Far 200m beacon in %v", found)
	}
	if len(found) != 2 {
		t.Fatalf("expected 2 Overworld beacons (no NetherHub), got %v", found)
	}
	if scale, ok := farShape.Scale.Value(); !ok || scale < 1.5 {
		t.Fatalf("ordinary waypoint scale = %v, want at least 1.5", scale)
	}
	farLoc, _ := farShape.Location.Value()
	clampedDist := math.Hypot(float64(farLoc.X()), float64(farLoc.Z()))
	if math.Abs(clampedDist-64.0) > 0.5 || farLoc.X() <= 0 {
		t.Fatalf("Far beacon location = %v (dist %.2f), want clamped to ~64 blocks along +X", farLoc, clampedDist)
	}

	chat(t, client, ".wp select Far")
	selectedShapes := next[*packet.PrimitiveShapes](t, client)
	if len(selectedShapes.Shapes) != 1 {
		t.Fatalf("select should redraw just the selected waypoint, got %+v", selectedShapes.Shapes)
	}
	selected := selectedShapes.Shapes[0]
	if scale, ok := selected.Scale.Value(); !ok || scale < 2.5 || selected.NetworkID != farShape.NetworkID {
		t.Fatalf("selected waypoint should grow in place, got scale %v and ID %d", scale, selected.NetworkID)
	}
	if colour, _ := selected.Colour.Value(); colour != beaconColorSelected {
		t.Fatalf("selected waypoint colour = %v, want gold", colour)
	}
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Selected waypoint") {
		t.Fatalf("wp select reply = %q", msg)
	}

	// Recording a death draws a Death beacon immediately.
	if err := srv.WritePacket(&packet.DeathInfo{}); err != nil {
		t.Fatal(err)
	}
	next[*packet.DeathInfo](t, client)
	deathShapes := next[*packet.PrimitiveShapes](t, client)
	sawDeath := false
	for _, sh := range deathShapes.Shapes {
		if ts, ok := sh.ExtraShapeData.(*protocol.TextShape); ok && strings.HasPrefix(ts.Text, "Death ") && !ts.DepthTest {
			sawDeath = true
		}
	}
	if !sawDeath {
		t.Fatalf("expected Death beacon after DeathInfo, got %+v", deathShapes.Shapes)
	}

	// Moving > 4 blocks redraws beacons with updated distances.
	if err := client.WritePacket(&packet.PlayerAuthInput{
		Position: mgl32.Vec3{10, 64 + nav.PlayerEyeHeight, 0},
	}); err != nil {
		t.Fatal(err)
	}
	moveShapes := next[*packet.PrimitiveShapes](t, client)
	sawUpdatedHome := false
	for _, sh := range moveShapes.Shapes {
		if ts, ok := sh.ExtraShapeData.(*protocol.TextShape); ok && ts.Text == "Home 10m" {
			sawUpdatedHome = true
		}
	}
	if !sawUpdatedHome {
		t.Fatalf("expected Home 10m after moving 10 blocks, got %+v", moveShapes.Shapes)
	}

	// .wp beacons off removes all 3 active beacons (Home, Far, Death).
	chat(t, client, ".wp beacons off")
	offShapes := next[*packet.PrimitiveShapes](t, client)
	if len(offShapes.Shapes) != 3 {
		t.Fatalf("expected 3 beacon removals on .wp beacons off, got %d", len(offShapes.Shapes))
	}
	for _, sh := range offShapes.Shapes {
		if _, hasType := sh.Type.Value(); hasType {
			t.Fatalf("expected LastShape removal, got %+v", sh)
		}
	}
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "OFF") {
		t.Fatalf("beacons off reply = %q", msg)
	}

	// .wp beacons on redraws all 3 beacons.
	chat(t, client, ".wp beacons on")
	onShapes := next[*packet.PrimitiveShapes](t, client)
	if len(onShapes.Shapes) != 3 {
		t.Fatalf("expected 3 beacons redrawn on .wp beacons on, got %d", len(onShapes.Shapes))
	}
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "ON") {
		t.Fatalf("beacons on reply = %q", msg)
	}

	// Dimension change removes all active beacons.
	if err := srv.WritePacket(&packet.ChangeDimension{
		Dimension: nav.DimensionNether,
		Position:  mgl32.Vec3{0, 64, 0},
	}); err != nil {
		t.Fatal(err)
	}
	next[*packet.ChangeDimension](t, client)
	dimClear := next[*packet.PrimitiveShapes](t, client)
	if len(dimClear.Shapes) != 3 {
		t.Fatalf("expected 3 beacon removals on ChangeDimension, got %d", len(dimClear.Shapes))
	}
	for _, sh := range dimClear.Shapes {
		if _, hasType := sh.Type.Value(); hasType {
			t.Fatalf("expected LastShape removal on ChangeDimension, got %+v", sh)
		}
	}

	// Moving in the Nether draws the NetherHub beacon, then disconnecting removes it.
	if err := client.WritePacket(&packet.PlayerAuthInput{
		Position: mgl32.Vec3{0, 64 + nav.PlayerEyeHeight, 0},
	}); err != nil {
		t.Fatal(err)
	}
	netherShapes := next[*packet.PrimitiveShapes](t, client)
	if len(netherShapes.Shapes) != 1 {
		t.Fatalf("expected 1 Nether beacon, got %d", len(netherShapes.Shapes))
	}
	srv.Close()
	discClear := next[*packet.PrimitiveShapes](t, client)
	if len(discClear.Shapes) != 1 {
		t.Fatalf("expected 1 beacon removal on disconnect, got %d", len(discClear.Shapes))
	}
	if _, hasType := discClear.Shapes[0].Type.Value(); hasType {
		t.Fatalf("expected LastShape removal on disconnect, got %+v", discClear.Shapes[0])
	}
}
