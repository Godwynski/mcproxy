package proxy

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"github.com/sandertv/gophertunnel/minecraft/realms"
)

func TestRelayStartupPacketsStayLocal(t *testing.T) {
	observed := make(chan packet.ServerBoundLoadingScreen, 12)
	packResponses := make(chan uint32, 8)
	upstream, err := (minecraft.ListenConfig{
		AuthenticationDisabled: true,
		PacketFunc: func(h packet.Header, payload []byte, _, _ net.Addr) {
			if h.PacketID == packet.IDServerBoundLoadingScreen {
				var loading packet.ServerBoundLoadingScreen
				loading.Marshal(protocol.NewReader(bytes.NewReader(payload), 0, false))
				observed <- loading
			}
			if h.PacketID == packet.IDResourcePackClientResponse {
				var response packet.ResourcePackClientResponse
				response.Marshal(protocol.NewReader(bytes.NewReader(payload), 0, false))
				packResponses <- response.Response
			}
		},
	}).Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { upstream.Close() })
	upstreamDone := make(chan error, 1)
	go func() {
		c, err := upstream.Accept()
		if err == nil {
			conn := c.(*minecraft.Conn)
			err = conn.StartGame(minecraft.GameData{})
			if err == nil {
				_, err = readText(conn)
			}
		}
		upstreamDone <- err
	}()
	p := startProxy(t, upstream.Addr().String())
	c := dial(t, p.Addr().String())
	if err := c.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []int32{packet.LoadingScreenTypeStart, packet.LoadingScreenTypeEnd} {
		if err := c.WritePacket(&packet.ServerBoundLoadingScreen{Type: kind}); err != nil {
			t.Fatal(err)
		}
		// An ID of zero is still present and belongs to a dimension change.
		if err := c.WritePacket(&packet.ServerBoundLoadingScreen{Type: kind, LoadingScreenID: protocol.Option(uint32(0))}); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.WritePacket(&packet.ResourcePackClientResponse{Response: packet.PackResponseCompleted}); err != nil {
		t.Fatal(err)
	}
	chat(t, c, "after loading")
	if err := within(t, upstreamDone, "chat after loading packets"); err != nil {
		t.Fatal(err)
	}
	var initial, tagged []int32
	for len(observed) > 0 {
		loading := <-observed
		if id, ok := loading.LoadingScreenID.Value(); ok {
			if id != 0 {
				t.Fatalf("loading screen ID changed to %d", id)
			}
			tagged = append(tagged, loading.Type)
		} else {
			initial = append(initial, loading.Type)
		}
	}
	check := func(name string, got []int32) {
		t.Helper()
		if len(got) != 2 || got[0] != packet.LoadingScreenTypeStart || got[1] != packet.LoadingScreenTypeEnd {
			t.Errorf("%s should have one start and one end, got %v", name, got)
		}
	}
	check("initial loading", initial)
	check("dimension loading", tagged)
	var responses []uint32
	for len(packResponses) > 0 {
		responses = append(responses, <-packResponses)
	}
	if !slices.Equal(responses, []uint32{packet.PackResponseAllPacksDownloaded, packet.PackResponseCompleted}) {
		t.Fatalf("upstream should complete its resource pack negotiation once, got %v", responses)
	}
}

const timeout = 20 * time.Second

func TestRelayPreservesCustomLoginSkin(t *testing.T) {
	upstream, err := minecraft.ListenConfig{AuthenticationDisabled: true}.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { upstream.Close() })
	skin := login.ClientData{
		SkinID:          "custom-slim-skin",
		ArmSize:         "slim",
		SkinImageWidth:  64,
		SkinImageHeight: 64,
		SkinData:        base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{60, 120, 180, 255}, 64*64)),
	}
	incoming := make(chan login.ClientData, 1)
	go func() {
		c, err := upstream.Accept()
		if err == nil {
			conn := c.(*minecraft.Conn)
			incoming <- conn.ClientData()
			_ = conn.StartGame(minecraft.GameData{})
		}
	}()
	p := startProxy(t, upstream.Addr().String())
	c, err := (minecraft.Dialer{ClientData: skin}).DialTimeout("raknet", p.Addr().String(), timeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	got := within(t, incoming, "upstream custom skin")
	if got.SkinID != skin.SkinID || got.SkinData != skin.SkinData || got.ArmSize != skin.ArmSize ||
		got.SkinImageWidth != skin.SkinImageWidth || got.SkinImageHeight != skin.SkinImageHeight {
		t.Fatalf("upstream did not receive the same custom skin: ID=%q, size=%dx%d, arms=%q",
			got.SkinID, got.SkinImageWidth, got.SkinImageHeight, got.ArmSize)
	}
	if err := c.DoSpawn(); err != nil {
		t.Fatal(err)
	}
}

func startProxy(t *testing.T, remote string) *Proxy {
	t.Helper()
	target, err := RakNetTarget(remote, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return startProxyTarget(t, target)
}

func startProxyTarget(t *testing.T, target Target) *Proxy {
	t.Helper()
	p, err := Listen("127.0.0.1:0", target, nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	proxies.Store(t.Name(), p)
	go p.Serve()
	return p
}

func dial(t *testing.T, addr string) *minecraft.Conn {
	t.Helper()
	c, err := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: "Tester"}}.DialTimeout("raknet", addr, timeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// readText reads packets until a Text packet arrives or the connection ends.
func readText(c *minecraft.Conn) (string, error) {
	for {
		pk, err := c.ReadPacket()
		if err != nil {
			return "", err
		}
		if txt, ok := pk.(*packet.Text); ok {
			return txt.Message, nil
		}
	}
}

func within[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

// Real client -> proxy -> real upstream server: spawn, chat both ways, kick reason reaches the client.
func TestRelayEndToEnd(t *testing.T) {
	upstream, err := minecraft.ListenConfig{AuthenticationDisabled: true}.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()

	type joined struct {
		name, chat string
		err        error
	}
	serverSaw := make(chan joined, 1)
	kick := make(chan struct{})
	go func() {
		c, err := upstream.Accept()
		if err != nil {
			serverSaw <- joined{err: err}
			return
		}
		conn := c.(*minecraft.Conn)
		if err := conn.StartGame(minecraft.GameData{}); err != nil {
			serverSaw <- joined{err: err}
			return
		}
		msg, err := readText(conn)
		serverSaw <- joined{name: conn.IdentityData().DisplayName, chat: msg, err: err}
		_ = conn.WritePacket(&packet.Text{TextType: packet.TextTypeRaw, Message: "hello client"})
		<-kick
		_ = upstream.Disconnect(conn, "server closing")
	}()

	p := startProxy(t, upstream.Addr().String())
	client := dial(t, p.Addr().String())
	if err := client.DoSpawn(); err != nil {
		t.Fatalf("spawn through proxy: %v", err)
	}

	if err := client.WritePacket(&packet.Text{TextType: packet.TextTypeChat, SourceName: "Tester", Message: "hello server"}); err != nil {
		t.Fatal(err)
	}
	got := within(t, serverSaw, "upstream to receive chat")
	if got.err != nil || got.chat != "hello server" || got.name != "Tester" {
		t.Fatalf("upstream saw %+v", got)
	}

	if msg, err := readText(client); err != nil || msg != "hello client" {
		t.Fatalf("client got %q, %v; want hello client", msg, err)
	}

	close(kick)
	_, err = readText(client)
	var disc minecraft.DisconnectError
	if !errors.As(err, &disc) || !strings.Contains(disc.Error(), "server closing") {
		t.Fatalf("client should see the server's kick reason, got %v", err)
	}
}

// When the upstream is down, the player gets a disconnect screen saying why instead of hanging.
func TestRelayUpstreamDown(t *testing.T) {
	dead, err := minecraft.ListenConfig{AuthenticationDisabled: true}.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := dead.Addr().String()
	dead.Close()
	defer func(d time.Duration) { dialTimeout = d }(dialTimeout)
	dialTimeout = 2 * time.Second

	p := startProxy(t, addr)
	start := time.Now()
	_, err = minecraft.Dialer{}.DialTimeout("raknet", p.Addr().String(), timeout)
	if time.Since(start) > dialTimeout+5*time.Second {
		t.Fatalf("player waited %v; dial timeout not applied", time.Since(start))
	}
	var disc minecraft.DisconnectError
	if !errors.As(err, &disc) || !strings.Contains(disc.Error(), "Proxy could not join "+addr) {
		t.Fatalf("want proxy disconnect message, got %v", err)
	}
}

func TestListenErrors(t *testing.T) {
	if _, err := RakNetTarget("no-port-here", slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("bad remote address accepted")
	}
	p := startProxy(t, "127.0.0.1:19132")
	if _, err := Listen(p.Addr().String(), Target{Name: "x"}, nil, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("listening on a port already in use should fail")
	}
}

// A target that can't be resolved (e.g. Realms API down) shows the reason to the player.
func TestRelayResolveFails(t *testing.T) {
	p := startProxyTarget(t, Target{Name: "Realm Test", Resolve: func(context.Context) (minecraft.Network, string, error) {
		return nil, "", errors.New("realm is closed")
	}})
	_, err := minecraft.Dialer{}.DialTimeout("raknet", p.Addr().String(), timeout)
	var disc minecraft.DisconnectError
	if !errors.As(err, &disc) || !strings.Contains(disc.Error(), "Proxy could not join Realm Test") || !strings.Contains(disc.Error(), "realm is closed") {
		t.Fatalf("got %v", err)
	}
}

func TestFindRealm(t *testing.T) {
	list := []realms.Realm{{ID: 1, Name: "Example Realm"}, {ID: 2, Name: "Other"}}
	if r, err := findRealm(list, " example realm "); err != nil || r.ID != 1 {
		t.Fatalf("got %+v, %v", r, err)
	}
	if _, err := findRealm(list, "nope"); err == nil || !strings.Contains(err.Error(), `"Example Realm", "Other"`) {
		t.Fatalf("missing realm error should list names, got %v", err)
	}
	if _, err := findRealm(nil, "x"); err == nil || !strings.Contains(err.Error(), "no Realms") {
		t.Fatalf("got %v", err)
	}
}

func TestServeReturnsNilAfterClose(t *testing.T) {
	p, err := Listen("127.0.0.1:0", Target{Name: "x"}, nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- p.Serve() }()
	p.Close()
	if err := within(t, served, "Serve to return"); err != nil {
		t.Fatalf("Serve after Close = %v, want nil", err)
	}
}

// conflictServer refuses the first n joins the way a server does that still counts the player as online.
func conflictServer(t *testing.T, n int, reason int32) (addr string, joins *atomic.Int32) {
	t.Helper()
	upstream, err := minecraft.ListenConfig{AuthenticationDisabled: true}.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { upstream.Close() })
	joins = new(atomic.Int32)
	go func() {
		for {
			c, err := upstream.Accept()
			if err != nil {
				return
			}
			conn := c.(*minecraft.Conn)
			if int(joins.Add(1)) <= n {
				_ = conn.WritePacket(&packet.Disconnect{Reason: reason, Message: "refused"})
				_ = conn.Flush()
				continue
			}
			go func() { _ = conn.StartGame(minecraft.GameData{}) }()
		}
	}()
	return upstream.Addr().String(), joins
}

func TestRelayWaitsOutItsOwnStaleSession(t *testing.T) {
	defer func(w []time.Duration) { staleSessionWaits = w }(staleSessionWaits)
	staleSessionWaits = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond}
	for name, tc := range map[string]struct {
		refusals  int
		reason    int32
		wantJoins int32
		wantErr   string
	}{
		"gone after two tries":  {2, packet.DisconnectReasonServerIdConflict, 3, ""},
		"really playing there":  {99, packet.DisconnectReasonServerIdConflict, 3, "Proxy could not join"},
		"refused for something": {99, packet.DisconnectReasonNotAllowed, 1, "Proxy could not join"},
	} {
		t.Run(name, func(t *testing.T) {
			addr, joins := conflictServer(t, tc.refusals, tc.reason)
			client, err := minecraft.Dialer{}.DialTimeout("raknet", startProxy(t, addr).Addr().String(), timeout)
			if err == nil {
				defer client.Close()
			}
			if got := joins.Load(); got != tc.wantJoins {
				t.Errorf("the server saw %d joins, want %d", got, tc.wantJoins)
			}
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}
