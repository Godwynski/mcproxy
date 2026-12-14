package proxy

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// joinFake starts a fake upstream whose accepted conns are sent on the returned channel after StartGame,
// plus a proxy and a spawned client.
func joinFake(t *testing.T) (*Proxy, *minecraft.Conn, chan *minecraft.Conn) {
	t.Helper()
	upstream, err := minecraft.ListenConfig{AuthenticationDisabled: true}.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { upstream.Close() })
	conns := make(chan *minecraft.Conn, 1)
	go func() {
		c, err := upstream.Accept()
		if err != nil {
			return
		}
		conn := c.(*minecraft.Conn)
		if conn.StartGame(minecraft.GameData{}) == nil {
			conns <- conn
		}
	}()
	p := startProxy(t, upstream.Addr().String())
	client := dial(t, p.Addr().String())
	if err := client.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	return p, client, conns
}

// readUntilEnd collects chat text and transfers until the connection ends.
func readUntilEnd(c *minecraft.Conn) (texts []string, transfer *packet.Transfer, err error) {
	for {
		pk, err := c.ReadPacket()
		if err != nil {
			return texts, transfer, err
		}
		switch v := pk.(type) {
		case *packet.Text:
			texts = append(texts, v.Message)
		case *packet.Transfer:
			transfer = v
			return texts, transfer, nil
		}
	}
}

func TestAutoReconnectOnUpstreamDrop(t *testing.T) {
	p, client, conns := joinFake(t)
	within(t, conns, "upstream join").Close()
	texts, tr, err := readUntilEnd(client)
	if tr == nil {
		t.Fatalf("no Transfer, err=%v texts=%v", err, texts)
	}
	if tr.Address != "127.0.0.1" || int(tr.Port) != p.port() {
		t.Fatalf("transfer to %s:%d, want proxy port %d", tr.Address, tr.Port, p.port())
	}
	if len(texts) == 0 || !strings.Contains(texts[len(texts)-1], "reconnecting") {
		t.Fatalf("missing reconnect chat: %v", texts)
	}
}

func TestAutoReconnectLimit(t *testing.T) {
	p, _, conns := joinFake(t)
	allow := func(xuid string) bool { _, ok := p.nextAutoReconnect(xuid); return ok }
	_ = conns
	for i := 0; i < maxAutoReconnects; i++ {
		if !allow("x") {
			t.Fatalf("attempt %d denied", i+1)
		}
	}
	if allow("x") {
		t.Fatal("4th attempt within window allowed")
	}
	if !allow("other") {
		t.Fatal("limit must be per player")
	}
	old := autoReconnectWindow
	autoReconnectWindow = time.Millisecond
	defer func() { autoReconnectWindow = old }()
	time.Sleep(5 * time.Millisecond)
	if !allow("x") {
		t.Fatal("window should have expired")
	}
}

// After 3 drops inside the window the 4th is a plain disconnect.
func TestAutoReconnectFourthDropDisconnects(t *testing.T) {
	upstream, err := minecraft.ListenConfig{AuthenticationDisabled: true}.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { upstream.Close() })
	conns := make(chan *minecraft.Conn, 4)
	go func() {
		for {
			c, err := upstream.Accept()
			if err != nil {
				return
			}
			conn := c.(*minecraft.Conn)
			go func() {
				if conn.StartGame(minecraft.GameData{}) == nil {
					conns <- conn
				}
			}()
		}
	}()
	p := startProxy(t, upstream.Addr().String())
	for i := 1; i <= maxAutoReconnects+1; i++ {
		client := dial(t, p.Addr().String())
		if err := client.DoSpawn(); err != nil {
			t.Fatal(err)
		}
		within(t, conns, "upstream join").Close()
		_, tr, err := readUntilEnd(client)
		if i <= maxAutoReconnects {
			if tr == nil {
				t.Fatalf("drop %d: want Transfer, err=%v", i, err)
			}
			continue
		}
		var disc minecraft.DisconnectError
		if tr != nil || !errors.As(err, &disc) {
			t.Fatalf("drop %d: want plain disconnect, got transfer=%v err=%v", i, tr, err)
		}
	}
}

func TestAutoReconnectDisabled(t *testing.T) {
	p, client, conns := joinFake(t)
	p.SetAutoReconnect(false)
	within(t, conns, "upstream join").Close()
	_, tr, err := readUntilEnd(client)
	var disc minecraft.DisconnectError
	if tr != nil || !errors.As(err, &disc) {
		t.Fatalf("want plain disconnect, got transfer=%v err=%v", tr, err)
	}
}

// Player quits first: no reconnect budget is spent and the session ends cleanly.
func TestNoAutoReconnectWhenClientLeaves(t *testing.T) {
	p, client, conns := joinFake(t)
	up := within(t, conns, "upstream join")
	client.Close()
	deadline := time.Now().Add(timeout)
	for p.ActiveSessions() != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if p.ActiveSessions() != 0 {
		t.Fatal("session did not end")
	}
	up.Close()
	p.mu.RLock()
	n := len(p.reconnects)
	p.mu.RUnlock()
	if n != 0 {
		t.Fatalf("reconnect attempted for departed client: %v", p.reconnects)
	}
}
