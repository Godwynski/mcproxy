package proxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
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

func TestServeShutdownWaitGroupNoRace(t *testing.T) {
	addr, _ := fakeServer(t, minecraft.GameData{})
	for range 12 {
		target, err := RakNetTarget(addr, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		p, err := Listen("127.0.0.1:0", target, nil, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		serveDone := make(chan error, 1)
		go func() { serveDone <- p.Serve() }()

		var dialWG sync.WaitGroup
		for range 4 {
			dialWG.Add(1)
			go func() {
				defer dialWG.Done()
				c, err := minecraft.Dialer{}.DialTimeout("raknet", p.Addr().String(), 250*time.Millisecond)
				if err == nil {
					_ = c.Close()
				}
			}()
		}

		time.Sleep(10 * time.Millisecond)
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = p.Shutdown(shutCtx)
		cancel()
		dialWG.Wait()
		<-serveDone
	}
}

func TestAutoBuildReleasedBeforeReconnectBackoff(t *testing.T) {
	addr, conns := fakeServer(t, minecraft.GameData{
		EntityRuntimeID:         7,
		UseBlockNetworkIDHashes: true,
	})
	p := startProxy(t, addr)
	p.SetDataDir(t.TempDir())
	p.SetReconnectPolicy(2, supervise.Backoff{
		Initial: 5 * time.Second,
		Max:     5 * time.Second,
		Factor:  2,
		Jitter:  0,
	})

	client, err := minecraft.Dialer{
		IdentityData: login.IdentityData{DisplayName: "Builder", XUID: "builder-xuid"},
	}.DialTimeout("raknet", p.Addr().String(), timeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	if err := client.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	up := within(t, conns, "upstream join")
	waitForSessions(t, p, 1)

	p.mu.RLock()
	ownersBefore := len(p.autoBuildOwners)
	p.mu.RUnlock()
	if ownersBefore != 1 {
		t.Fatalf("expected 1 AutoBuild owner while connected, got %d", ownersBefore)
	}

	// Drop upstream so handle() enters the 5s reconnect backoff.
	_ = up.Close()
	msg, err := readText(client)
	if err != nil || !strings.Contains(msg, "reconnecting") {
		t.Fatalf("expected reconnect notice, got msg=%q err=%v", msg, err)
	}

	// Ownership, session registration, and hacks must already be released during backoff.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		p.mu.RLock()
		owners := len(p.autoBuildOwners)
		p.mu.RUnlock()
		if owners == 0 && p.ActiveSessions() == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.mu.RLock()
	ownersDuring := len(p.autoBuildOwners)
	p.mu.RUnlock()
	if ownersDuring != 0 {
		t.Fatalf("AutoBuild owner still held during reconnect backoff: %d", ownersDuring)
	}
	if p.ActiveSessions() != 0 {
		t.Fatalf("session still registered during reconnect backoff: %d", p.ActiveSessions())
	}
	if st := p.HealthSnapshot().UpstreamState; st != "reconnecting" {
		t.Fatalf("UpstreamState = %q, want reconnecting", st)
	}
}

func TestRunSessionLoopsDrainWaitsForBothIOLoopsAfterHUDPanic(t *testing.T) {
	log := slog.New(slog.DiscardHandler)

	t.Run("hud-panics-second", func(t *testing.T) {
		c2sDone := make(chan struct{})
		releaseS2C := make(chan struct{})
		hudFn := func() {
			<-c2sDone
			panic("hud boom")
		}
		c2sFn := func() error {
			defer close(c2sDone)
			return errors.New("c2s closed")
		}
		s2cFn := func() error {
			<-releaseS2C
			return errors.New("s2c closed")
		}
		_, _, drain, hudDone := runSessionLoops(log, hudFn, c2sFn, s2cFn)
		<-hudDone

		drained := make(chan struct{})
		go func() {
			drain()
			close(drained)
		}()
		select {
		case <-drained:
			t.Fatal("drain returned while serverToClient was still running after hud panic")
		case <-time.After(50 * time.Millisecond):
		}
		close(releaseS2C)
		select {
		case <-drained:
		case <-time.After(time.Second):
			t.Fatal("drain did not return after serverToClient exited")
		}
	})

	t.Run("hud-panics-first", func(t *testing.T) {
		releaseC2S := make(chan struct{})
		releaseS2C := make(chan struct{})
		firstErr, _, drain, _ := runSessionLoops(
			log,
			func() { panic("hud first boom") },
			func() error { <-releaseC2S; return nil },
			func() error { <-releaseS2C; return nil },
		)
		var panicErr *supervise.PanicError
		if !errors.As(firstErr, &panicErr) {
			t.Fatalf("expected panic error from hud, got %v", firstErr)
		}
		drained := make(chan struct{})
		go func() {
			drain()
			close(drained)
		}()
		close(releaseC2S)
		select {
		case <-drained:
			t.Fatal("drain returned with only one I/O loop exited")
		case <-time.After(50 * time.Millisecond):
		}
		close(releaseS2C)
		select {
		case <-drained:
		case <-time.After(time.Second):
			t.Fatal("drain did not return after both I/O loops exited")
		}
	})
}
