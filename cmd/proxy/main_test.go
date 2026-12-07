package main

import (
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
