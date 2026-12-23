package proxy

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func itemMove(t *testing.T, c *minecraft.Conn, id int32) {
	t.Helper()
	if err := c.WritePacket(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{{RequestID: id}}}); err != nil {
		t.Fatal(err)
	}
}

// The crafting-table dupe flow: arm, open the table (InventoryTransaction), move items, go idle.
// The cut must wait for the last move, forward every move, and never auto-reconnect.
func TestCutIdleFiresAfterLastItemMove(t *testing.T) {
	p, client, conns := joinFake(t)
	srv := within(t, conns, "upstream join")

	chat(t, client, ".cut idle 1")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "idle-armed (1s)") {
		t.Fatalf("arm reply = %q", msg)
	}
	// Opening the crafting table is a block interaction; it must not start the countdown.
	if err := client.WritePacket(&packet.InventoryTransaction{TransactionData: &protocol.NormalTransactionData{}}); err != nil {
		t.Fatal(err)
	}
	next[*packet.InventoryTransaction](t, srv)
	time.Sleep(1300 * time.Millisecond)
	chat(t, client, "table open")
	if msg := next[*packet.Text](t, srv).Message; msg != "table open" {
		t.Fatalf("session cut before any item move: %q", msg)
	}

	itemMove(t, client, -1) // stack into the grid
	if r := next[*packet.ItemStackRequest](t, srv); r.Requests[0].RequestID != -1 {
		t.Fatalf("first move not forwarded: %+v", r)
	}
	time.Sleep(600 * time.Millisecond)
	itemMove(t, client, -3) // filler into the freed slot restarts the countdown
	last := time.Now()
	if r := next[*packet.ItemStackRequest](t, srv); r.Requests[0].RequestID != -3 {
		t.Fatalf("second move not forwarded: %+v", r)
	}

	_, tr, err := readUntilEnd(client)
	elapsed := time.Since(last)
	if tr != nil {
		t.Fatalf("auto-reconnect must not fire after idle cut, got Transfer %+v", tr)
	}
	var disc minecraft.DisconnectError
	if !errors.As(err, &disc) || !strings.Contains(disc.Error(), "Cut at +1000ms") {
		t.Fatalf("client disconnect = %v, want idle cut message", err)
	}
	if elapsed < 900*time.Millisecond {
		t.Fatalf("idle cut fired %v after the last move, want >= 1s", elapsed)
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(p.reconnects) != 0 {
		t.Fatalf("auto-reconnect budget spent on idle cut: %v", p.reconnects)
	}
}

func TestCutIdleOffAndReplaceDisarm(t *testing.T) {
	for _, disarm := range []string{".cut off", ".cut 5000"} {
		t.Run(disarm, func(t *testing.T) {
			client, srv := join(t, minecraft.GameData{})
			chat(t, client, ".cut idle 1")
			next[*packet.Text](t, client)
			itemMove(t, client, -1)
			next[*packet.ItemStackRequest](t, srv)

			chat(t, client, disarm) // pending countdown must be cancelled
			next[*packet.Text](t, client)
			if disarm == ".cut 5000" {
				chat(t, client, ".cut off")
				next[*packet.Text](t, client)
			}
			time.Sleep(1500 * time.Millisecond)
			chat(t, client, "still here")
			if msg := next[*packet.Text](t, srv).Message; msg != "still here" {
				t.Fatalf("session cut after %s: %q", disarm, msg)
			}
		})
	}
}

func TestCutIdleValidationAndStatus(t *testing.T) {
	client, _ := join(t, minecraft.GameData{})
	for _, bad := range []string{"0", "61", "-1", "abc"} {
		chat(t, client, ".cut idle "+bad)
		if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Invalid idle time") {
			t.Fatalf(".cut idle %s reply = %q", bad, msg)
		}
	}
	chat(t, client, ".cut")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "Cut: off") {
		t.Fatalf("rejected idle arm left state armed: %q", msg)
	}
	chat(t, client, ".cut idle")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "idle-armed (12s)") {
		t.Fatalf("default idle reply = %q", msg)
	}
	chat(t, client, ".cut")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "idle-armed (12s after your last item move)") {
		t.Fatalf("status = %q", msg)
	}
	chat(t, client, ".cut off")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "disarmed") {
		t.Fatalf("off reply = %q", msg)
	}
}

func TestCutIdleRefusedWithoutPrivateAccess(t *testing.T) {
	c, srv, _ := joinWithStores(t, minecraft.GameData{}, "", false, login.IdentityData{DisplayName: "Tester"}, nil, nil)
	chat(t, c, ".cut idle 1")
	if msg := next[*packet.Text](t, c).Message; !strings.Contains(msg, "Private modules disabled") {
		t.Fatalf("reply = %q, want private modules disabled", msg)
	}
	itemMove(t, c, -1)
	next[*packet.ItemStackRequest](t, srv)
	time.Sleep(1300 * time.Millisecond)
	chat(t, c, "alive")
	if msg := next[*packet.Text](t, srv).Message; msg != "alive" {
		t.Fatalf("refused idle arm still cut the session: %q", msg)
	}
}

func TestCutIdleDisarmedOnSessionTeardown(t *testing.T) {
	p, client, conns := joinFake(t)
	srv := within(t, conns, "upstream join")

	chat(t, client, ".cut idle 1")
	if msg := next[*packet.Text](t, client).Message; !strings.Contains(msg, "idle-armed (1s)") {
		t.Fatalf("arm reply = %q", msg)
	}
	itemMove(t, client, -1)
	next[*packet.ItemStackRequest](t, srv)

	s := p.activeSession()
	if s == nil {
		t.Fatal("expected active session")
	}
	s.mu.Lock()
	hasTimer := s.cutIdleTimer != nil && s.cutIdle > 0
	s.mu.Unlock()
	if !hasTimer {
		t.Fatal("expected idle cut timer to be armed after item move")
	}
	if st, err := p.LiveState(); err != nil || !slices.Contains(st.Jobs, "cut") || !strings.HasPrefix(st.Cut, "idle") {
		t.Fatalf("idle cut missing from the running jobs: %v %q err=%v", st.Jobs, st.Cut, err)
	}

	_ = client.Close()
	waitForSessions(t, p, 0)

	s.mu.Lock()
	idle, timer, triggered := s.cutIdle, s.cutIdleTimer, s.cutTriggered
	s.mu.Unlock()
	if idle != 0 || timer != nil || triggered {
		t.Fatalf("idle cut not disarmed on teardown: idle=%v timer=%v triggered=%v", idle, timer, triggered)
	}
}

func TestProxyPrunesExpiredReconnectsAndCarry(t *testing.T) {
	p := &Proxy{
		autoReconnect: true,
		reconnects: map[string][]time.Time{
			"expired": {time.Now().Add(-autoReconnectWindow - time.Second)},
			"mixed":   {time.Now().Add(-autoReconnectWindow - time.Second), time.Now()},
		},
		carry: map[string]xrayCarry{
			"old|t1": {on: true, until: time.Now().Add(-time.Second)},
			"new|t1": {on: true, until: time.Now().Add(time.Minute)},
		},
	}

	if _, ok := p.nextAutoReconnect("fresh"); !ok {
		t.Fatal("expected fresh reconnect to be allowed")
	}
	p.mu.RLock()
	_, hasExpired := p.reconnects["expired"]
	mixedLen := len(p.reconnects["mixed"])
	p.mu.RUnlock()
	if hasExpired || mixedLen != 1 {
		t.Fatalf("reconnects not pruned: hasExpired=%v mixedLen=%d", hasExpired, mixedLen)
	}

	p.putXrayCarry("cur", "t2", xrayCarry{on: true})
	p.mu.RLock()
	_, hasOld := p.carry["old|t1"]
	_, hasNew := p.carry["new|t1"]
	p.mu.RUnlock()
	if hasOld || !hasNew {
		t.Fatalf("carry not pruned: hasOld=%v hasNew=%v", hasOld, hasNew)
	}
}
