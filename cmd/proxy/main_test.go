package main

import (
	"net"
	"testing"

	"mcproxy/internal/launcher"
	"mcproxy/internal/proxy"
)

func TestWireMuMuDeviceSetsWalkerWithoutLauncher(t *testing.T) {
	// Non-launcher run with a MuMu device serial: must wire the walker on Proxy.
	p := &proxy.Proxy{}
	dev := wireMuMuDevice(p, "127.0.0.1:16416", "mumu-relay")
	if dev == nil {
		t.Fatal("wireMuMuDevice returned nil for valid serial")
	}
	got, ok := p.Walker().(*launcher.MuMu)
	if !ok || got != dev {
		t.Fatalf("p.Walker() = %T (%v), want *launcher.MuMu (%v)", p.Walker(), p.Walker(), dev)
	}
	if got.Serial != "127.0.0.1:16416" || got.RelayPath != "mumu-relay" {
		t.Fatalf("walker = %+v, want serial=127.0.0.1:16416 relay=mumu-relay", got)
	}

	// Empty or whitespace serial: must leave walker nil so AutoWalk falls back to packet mode.
	for _, empty := range []string{"", "   "} {
		p2 := &proxy.Proxy{}
		if d := wireMuMuDevice(p2, empty, "mumu-relay"); d != nil {
			t.Fatalf("serial %q: got device %+v, want nil", empty, d)
		}
		if p2.Walker() != nil {
			t.Fatalf("serial %q: p2.Walker() = %v, want nil", empty, p2.Walker())
		}
	}
}

func TestListenControlBindsSynchronously(t *testing.T) {
	if ln, err := listenControl("0.0.0.0:0"); err == nil {
		_ = ln.Close()
		t.Fatal("expected non-loopback control address to be rejected")
	}

	ln, err := listenControl("127.0.0.1:0")
	if err != nil {
		t.Fatalf("listenControl on free port failed: %v", err)
	}
	defer ln.Close()

	// Binding the same address again must fail synchronously.
	if dup, err := listenControl(ln.Addr().String()); err == nil {
		_ = dup.Close()
		t.Fatalf("expected second bind on %s to fail synchronously", ln.Addr())
	}

	// Returned listener must already be bound and accepting connections.
	conn, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial bound control listener failed: %v", err)
	}
	_ = conn.Close()
}
