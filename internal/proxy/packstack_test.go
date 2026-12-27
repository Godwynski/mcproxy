package proxy

import (
	"bytes"
	"net"
	"sync"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/clientpack"
)

// The 1.26.70 Android client fails with "Resource pack failed to load" when the stack carries
// gophertunnel's built-in 44244b83-…/0.0.1 entry next to a server pack. The proxy's stack must hold
// only its own fog pack, and a client must still get through the pack exchange and spawn.
func TestProxyResourcePackStackHoldsOnlyFogPack(t *testing.T) {
	upstream, err := minecraft.ListenConfig{AuthenticationDisabled: true}.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { upstream.Close() })
	go func() {
		c, err := upstream.Accept()
		if err == nil {
			_ = c.(*minecraft.Conn).StartGame(minecraft.GameData{})
		}
	}()
	p := startProxy(t, upstream.Addr().String())

	var (
		mu     sync.Mutex
		stacks []packet.ResourcePackStack
	)
	d := minecraft.Dialer{PacketFunc: func(h packet.Header, payload []byte, src, _ net.Addr) {
		if h.PacketID != packet.IDResourcePackStack || src.String() != p.Addr().String() {
			return
		}
		var pk packet.ResourcePackStack
		pk.Marshal(protocol.NewReader(bytes.NewReader(payload), 0, false))
		mu.Lock()
		stacks = append(stacks, pk)
		mu.Unlock()
	}}
	c, err := d.DialTimeout("raknet", p.Addr().String(), timeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.DoSpawn(); err != nil {
		t.Fatalf("client should spawn through the proxy: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(stacks) != 1 {
		t.Fatalf("want exactly one ResourcePackStack from the proxy, got %d", len(stacks))
	}
	packs := stacks[0].TexturePacks
	if len(packs) != 1 || packs[0].UUID != clientpack.UUID {
		t.Fatalf("stack should hold only the fog pack %s, got %+v", clientpack.UUID, packs)
	}
	if !stacks[0].TexturePackRequired {
		t.Fatal("fog pack should stay required")
	}
}
