package proxy

import (
	"context"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/df-mc/go-nethernet"
	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestNetherNetFrontend(t *testing.T) {
	addr, conns := fakeServer(t, minecraft.GameData{UseBlockNetworkIDHashes: true})
	log := slog.New(slog.DiscardHandler)
	target, err := RakNetTarget(addr, log)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ListenNetherNet("127.0.0.1:0", filepath.Join(t.TempDir(), "nethernet.pem"), target, nil, log)
	if err != nil {
		t.Fatal(err)
	}
	proxies.Store(t.Name(), p)
	closed := false
	t.Cleanup(func() {
		if !closed {
			p.Close()
		}
	})
	served := make(chan error, 1)
	go func() { served <- p.Serve() }()

	network := minecraft.NetherNet{Log: log, Dialer: nethernet.Dialer{API: loopbackAPI()}}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	c, err := (minecraft.Dialer{ErrorLog: log}).DialContextNetwork(ctx, network, "http://"+p.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.DoSpawnContext(ctx); err != nil {
		t.Fatal(err)
	}
	server := within(t, conns, "client joining the upstream server")
	for _, state := range []string{"ON", "OFF"} {
		act(t, c, ".xray")
		if msg := next[*packet.Text](t, c).Message; !strings.Contains(msg, state) {
			t.Fatalf("expected %s, got %q", state, msg)
		}
	}
	chat(t, c, "hello")
	if msg := next[*packet.Text](t, server).Message; msg != "hello" {
		t.Fatalf("server received %q", msg)
	}
	c.Close()
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	if err := within(t, served, "listener shutdown"); err != nil {
		t.Fatal(err)
	}
	udp, err := net.ListenPacket("udp4", p.Addr().String())
	if err != nil {
		t.Fatalf("gameplay port still open after shutdown: %v", err)
	}
	udp.Close()
	tcp, err := net.Listen("tcp4", p.Addr().String())
	if err != nil {
		t.Fatalf("signaling port still open after shutdown: %v", err)
	}
	tcp.Close()
}

// A first join waits while you read "Trust this server?" in the game, and closing the proxy must not wait for it.
func TestJoinWaitsForTheTrustPrompt(t *testing.T) {
	parent, stop := context.WithCancel(t.Context())
	ctx, cancel := joinContext(parent, nil)
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("a join that never finishes would be kept for good")
	}
	if left := time.Until(deadline); left < time.Minute {
		t.Fatalf("only %v to answer the prompt", left)
	}
	stop()
	if ctx.Err() == nil {
		t.Fatal("closing the listener left the join waiting")
	}
}

func TestNetherNetFrontendRejectsPublicAndBusyAddresses(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	key := filepath.Join(t.TempDir(), "nethernet.pem")
	if p, err := ListenNetherNet("0.0.0.0:0", key, Target{}, nil, log); err == nil {
		p.Close()
		t.Fatal("accepted a non-loopback address")
	}
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	if p, err := ListenNetherNet(tcp.Addr().String(), key, Target{}, nil, log); err == nil {
		p.Close()
		t.Fatal("accepted a busy signaling port")
	}
	udp, err := net.ListenPacket("udp4", tcp.Addr().String())
	if err != nil {
		t.Fatalf("failed setup leaked the gameplay port: %v", err)
	}
	udp.Close()
}

// loopbackAPI keeps the test's WebRTC client on 127.0.0.1. Binding LAN
// interfaces or mDNS makes Windows Firewall ask for admin on every
// freshly built proxy.test.exe.
func loopbackAPI() *webrtc.API {
	settings := nethernet.NewSettingEngine()
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	return webrtc.NewAPI(webrtc.WithSettingEngine(settings))
}

func TestLoopbackAPIGathersOnlyLoopback(t *testing.T) {
	pc, err := loopbackAPI().NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	if _, err := pc.CreateDataChannel("x", nil); err != nil {
		t.Fatal(err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	done := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-done
	found := 0
	for _, line := range strings.Split(pc.LocalDescription().SDP, "\n") {
		if !strings.HasPrefix(line, "a=candidate:") {
			continue
		}
		found++
		if fields := strings.Fields(line); len(fields) < 5 || fields[4] != "127.0.0.1" {
			t.Errorf("non-loopback candidate: %s", line)
		}
	}
	if found == 0 {
		t.Fatal("no loopback candidate gathered")
	}
}
