package proxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/supervise"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/oauth2"
)

func TestHealthSnapshotFlagsConfirmedSignInFailures(t *testing.T) {
	p := &Proxy{}
	p.setUpstreamState("error", fmt.Errorf("upstream: %w", &oauth2.RetrieveError{ErrorCode: "invalid_grant"}))
	if !p.HealthSnapshot().SignInFailed {
		t.Fatal("wrapped Microsoft sign-in rejection was lost")
	}
	p.setUpstreamState("error", &oauth2.RetrieveError{ErrorCode: "temporarily_unavailable"})
	if p.HealthSnapshot().SignInFailed {
		t.Fatal("temporary provider failure was reported as a sign-in rejection")
	}
	p.setUpstreamState("error", errors.New("sign-in server timed out"))
	if p.HealthSnapshot().SignInFailed {
		t.Fatal("error text alone was treated as proof of a sign-in rejection")
	}
	p.setUpstreamState("error", &oauth2.RetrieveError{ErrorCode: "interaction_required"})
	p.setUpstreamState("connected", nil)
	if p.HealthSnapshot().SignInFailed {
		t.Fatal("connected session retained the previous sign-in failure")
	}
}

func waitForSessions(t *testing.T, p *Proxy, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for p.ActiveSessions() != want && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if p.ActiveSessions() != want {
		t.Fatalf("expected %d active sessions, got %d", want, p.ActiveSessions())
	}
}

func TestIsReconnectableErrorClassification(t *testing.T) {
	if isReconnectableError(nil) {
		t.Fatal("nil error should not reconnect")
	}
	if isReconnectableError(minecraft.DisconnectError("kicked by operator")) {
		t.Fatal("deliberate kick must not reconnect")
	}
	if isReconnectableError(&supervise.PanicError{Name: "test", Value: "boom"}) {
		t.Fatal("panic error must not reconnect")
	}
	if isReconnectableError(clientError{err: errors.New("client write failed")}) {
		t.Fatal("client write error must not reconnect")
	}
	if !isReconnectableError(errors.New("read packet: nethernet: ICE transport entered unrecoverable state: failed")) {
		t.Fatal("ICE transport failure must reconnect")
	}
	if !isReconnectableError(upstreamError{err: errors.New("write packet: i/o timeout")}) {
		t.Fatal("upstream write timeout must reconnect")
	}
}

func TestAutoReconnectBackoffAndHealthMetrics(t *testing.T) {
	p, client, conns := joinFake(t)
	p.SetReconnectPolicy(2, supervise.Backoff{
		Initial: 60 * time.Millisecond,
		Max:     200 * time.Millisecond,
		Factor:  2,
		Jitter:  0,
	})
	waitForSessions(t, p, 1)

	snap := p.HealthSnapshot()
	if snap.ActiveSessions != 1 || snap.UpstreamState != "connected" || snap.ReconnectCount != 0 {
		t.Fatalf("unexpected connected snapshot: %+v", snap)
	}

	start := time.Now()
	within(t, conns, "upstream join").Close()
	texts, tr, err := readUntilEnd(client)
	elapsed := time.Since(start)
	if tr == nil {
		t.Fatalf("expected Transfer after backoff, err=%v texts=%v", err, texts)
	}
	if elapsed < 50*time.Millisecond {
		t.Fatalf("reconnect happened too fast (%v); backoff not applied", elapsed)
	}
	if len(texts) == 0 || !strings.Contains(texts[len(texts)-1], "attempt 1/2") {
		t.Fatalf("expected attempt counter in chat message, got %v", texts)
	}

	snap = p.HealthSnapshot()
	if snap.ReconnectCount != 1 {
		t.Fatalf("expected ReconnectCount=1, got %+v", snap)
	}
}

func TestDeliberateKickDoesNotReconnect(t *testing.T) {
	upstream, err := minecraft.ListenConfig{AuthenticationDisabled: true}.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { upstream.Close() })
	go func() {
		c, err := upstream.Accept()
		if err != nil {
			return
		}
		conn := c.(*minecraft.Conn)
		if conn.StartGame(minecraft.GameData{}) == nil {
			time.Sleep(50 * time.Millisecond)
			_ = upstream.Disconnect(conn, "You were kicked")
		}
	}()

	p := startProxy(t, upstream.Addr().String())
	p.SetReconnectPolicy(3, supervise.Backoff{Initial: 10 * time.Millisecond, Max: 20 * time.Millisecond, Factor: 2})
	client := dial(t, p.Addr().String())
	if err := client.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	_, tr, err := readUntilEnd(client)
	var disc minecraft.DisconnectError
	if tr != nil || !errors.As(err, &disc) || !strings.Contains(disc.Error(), "You were kicked") {
		t.Fatalf("kick should disconnect without Transfer, got tr=%v err=%v", tr, err)
	}
	if p.HealthSnapshot().ReconnectCount != 0 {
		t.Fatalf("kick must not increment reconnect count: %+v", p.HealthSnapshot())
	}
}

func TestPanicIsolationKeepsOtherSessionsAlive(t *testing.T) {
	upstream, err := minecraft.ListenConfig{AuthenticationDisabled: true}.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { upstream.Close() })
	go func() {
		for {
			c, err := upstream.Accept()
			if err != nil {
				return
			}
			conn := c.(*minecraft.Conn)
			go func() {
				if conn.StartGame(minecraft.GameData{}) != nil {
					return
				}
				for {
					pk, err := conn.ReadPacket()
					if err != nil {
						return
					}
					if txt, ok := pk.(*packet.Text); ok {
						_ = conn.WritePacket(&packet.Text{TextType: packet.TextTypeRaw, Message: "echo:" + txt.Message})
					}
				}
			}()
		}
	}()

	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, nil))
	target, err := RakNetTarget(upstream.Addr().String(), log)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Listen("127.0.0.1:0", target, nil, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })

	// Trigger a panic only when a client sends the exact message "trigger-panic".
	p.onClientPacket = func(pk packet.Packet) {
		if txt, ok := pk.(*packet.Text); ok && txt.Message == "trigger-panic" {
			panic("simulated handler crash")
		}
	}
	go p.Serve()

	dialNamed := func(name string) *minecraft.Conn {
		c, err := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: name, XUID: name}}.DialTimeout("raknet", p.Addr().String(), timeout)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		if err := c.DoSpawn(); err != nil {
			t.Fatal(err)
		}
		return c
	}

	c1 := dialNamed("Victim")
	c2 := dialNamed("Survivor")
	waitForSessions(t, p, 2)

	// Crash c1's session goroutine.
	if err := c1.WritePacket(&packet.Text{TextType: packet.TextTypeChat, SourceName: "Victim", Message: "trigger-panic"}); err != nil {
		t.Fatal(err)
	}
	_, tr, err := readUntilEnd(c1)
	var disc minecraft.DisconnectError
	if tr != nil || !errors.As(err, &disc) || !strings.Contains(disc.Error(), "internal error") {
		t.Fatalf("panicking client should receive clean disconnect, got tr=%v err=%v", tr, err)
	}

	// Wait for c1 to be removed while c2 remains active.
	deadline := time.Now().Add(5 * time.Second)
	for p.ActiveSessions() != 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if p.ActiveSessions() != 1 {
		t.Fatalf("expected 1 remaining session, got %d", p.ActiveSessions())
	}

	// Verify stack trace was logged.
	logged := logBuf.String()
	for _, want := range []string{"recovered panic", "simulated handler crash", "session.client_to_server"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("log missing %q:\n%s", want, logged)
		}
	}

	// Survivor c2 still relays traffic through the proxy.
	if err := c2.WritePacket(&packet.Text{TextType: packet.TextTypeChat, SourceName: "Survivor", Message: "still-here"}); err != nil {
		t.Fatal(err)
	}
	msg, err := readText(c2)
	if err != nil || msg != "echo:still-here" {
		t.Fatalf("survivor session broken after sibling panic: msg=%q err=%v", msg, err)
	}

	// New client can still join the proxy.
	c3 := dialNamed("Newcomer")
	if err := c3.WritePacket(&packet.Text{TextType: packet.TextTypeChat, SourceName: "Newcomer", Message: "fresh"}); err != nil {
		t.Fatal(err)
	}
	msg, err = readText(c3)
	if err != nil || msg != "echo:fresh" {
		t.Fatalf("newcomer failed after sibling panic: msg=%q err=%v", msg, err)
	}
}

func TestGracefulShutdownDisconnectsClientsAndRejectsNew(t *testing.T) {
	p, client, conns := joinFake(t)
	_ = within(t, conns, "upstream join")
	waitForSessions(t, p, 1)

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	shutDone := make(chan error, 1)
	go func() { shutDone <- p.Shutdown(shutCtx) }()

	// Connected client must receive the shutdown disconnect message (not a Transfer).
	_, tr, err := readUntilEnd(client)
	var disc minecraft.DisconnectError
	if tr != nil || !errors.As(err, &disc) || !strings.Contains(disc.Error(), "shutting down") {
		t.Fatalf("want shutdown disconnect, got tr=%v err=%v", tr, err)
	}

	if err := within(t, shutDone, "Shutdown to complete"); err != nil {
		t.Fatalf("Shutdown returned error: %v", err)
	}
	if p.ActiveSessions() != 0 {
		t.Fatalf("expected 0 active sessions after Shutdown, got %d", p.ActiveSessions())
	}

	// New connections must be rejected after Shutdown.
	_, err = minecraft.Dialer{}.DialTimeout("raknet", p.Addr().String(), 500*time.Millisecond)
	if err == nil {
		t.Fatal("proxy accepted new connection after Shutdown")
	}
}

func TestAutoReconnectClosesClientBeforeDrain(t *testing.T) {
	p, client, conns := joinFake(t)
	p.SetReconnectPolicy(2, supervise.Backoff{Initial: 10 * time.Millisecond, Max: 20 * time.Millisecond, Factor: 2})
	waitForSessions(t, p, 1)

	// Drop upstream while keeping the client connection open after reading Transfer.
	within(t, conns, "upstream join").Close()
	_, tr, err := readUntilEnd(client)
	if tr == nil {
		t.Fatalf("want Transfer, got err=%v", err)
	}

	// Even though client has not called Close(), handle() must close conn before drain()
	// so the session exits and ActiveSessions drops to 0 promptly.
	deadline := time.Now().Add(2 * time.Second)
	for p.ActiveSessions() != 0 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if p.ActiveSessions() != 0 {
		t.Fatalf("auto-reconnect hung in drain(): ActiveSessions=%d", p.ActiveSessions())
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := p.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown after auto-reconnect hung: %v", err)
	}
}

func TestShutdownCancelsMidDialAndMidSpawn(t *testing.T) {
	t.Run("mid-dial", func(t *testing.T) {
		resolveStarted := make(chan struct{}, 1)
		resolveCancelled := make(chan struct{}, 1)
		target := Target{
			Name: "HangingUpstream",
			Resolve: func(ctx context.Context) (minecraft.Network, string, error) {
				select {
				case resolveStarted <- struct{}{}:
				default:
				}
				<-ctx.Done()
				select {
				case resolveCancelled <- struct{}{}:
				default:
				}
				return nil, "", ctx.Err()
			},
		}
		p, err := Listen("127.0.0.1:0", target, nil, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.Close() })
		go p.Serve()

		// Client dials proxy; proxy enters p.dial and blocks in Resolve.
		go func() {
			c, err := minecraft.Dialer{}.DialTimeout("raknet", p.Addr().String(), 2*time.Second)
			if err == nil {
				_ = c.Close()
			}
		}()

		select {
		case <-resolveStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("proxy never entered Resolve")
		}

		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := p.Shutdown(shutCtx); err != nil {
			t.Fatalf("Shutdown hung mid-dial: %v", err)
		}
		select {
		case <-resolveCancelled:
		case <-time.After(time.Second):
			t.Fatal("Resolve context was not cancelled by Shutdown")
		}
	})

	t.Run("mid-spawn", func(t *testing.T) {
		upstream, err := minecraft.ListenConfig{AuthenticationDisabled: true}.Listen("raknet", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { upstream.Close() })

		accepted := make(chan *minecraft.Conn, 1)
		go func() {
			c, err := upstream.Accept()
			if err != nil {
				return
			}
			// Deliberately never call StartGame so the proxy's DoSpawnContext blocks.
			accepted <- c.(*minecraft.Conn)
		}()

		p := startProxy(t, upstream.Addr().String())
		clientDone := make(chan struct{})
		go func() {
			defer close(clientDone)
			c, err := minecraft.Dialer{}.DialTimeout("raknet", p.Addr().String(), 2*time.Second)
			if err == nil {
				_ = c.DoSpawn()
				_ = c.Close()
			}
		}()

		upConn := within(t, accepted, "upstream accept")
		defer upConn.Close()

		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := p.Shutdown(shutCtx); err != nil {
			t.Fatalf("Shutdown hung mid-spawn: %v", err)
		}
	})
}

func TestSessionStartCarriedXrayNoRace(t *testing.T) {
	addr, conns := fakeServer(t, minecraft.GameData{
		EntityRuntimeID:         7,
		UseBlockNetworkIDHashes: true,
	})
	p := startProxy(t, addr)
	p.putXrayCarry("carry-xuid", p.target.ID, xrayCarry{on: true, style: "glass"})

	stopReaders := make(chan struct{})
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			select {
			case <-stopReaders:
				return
			default:
				_ = p.ActiveModuleCatalog()
			}
		}
	}()

	client, err := minecraft.Dialer{
		IdentityData: login.IdentityData{DisplayName: "CarryPlayer", XUID: "carry-xuid"},
	}.DialTimeout("raknet", p.Addr().String(), timeout)
	if err != nil {
		close(stopReaders)
		<-readerDone
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	if err := client.DoSpawn(); err != nil {
		close(stopReaders)
		<-readerDone
		t.Fatal(err)
	}
	_ = within(t, conns, "upstream join")
	waitForSessions(t, p, 1)
	close(stopReaders)
	<-readerDone
}
