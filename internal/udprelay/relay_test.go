package udprelay

import (
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func listen(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// Two clients through the relay each get their own upstream replies back.
func TestRelayRoundTrip(t *testing.T) {
	upstream := listen(t)
	go func() { // echo server that prefixes replies
		b := make([]byte, 1500)
		for {
			n, from, err := upstream.ReadFrom(b)
			if err != nil {
				return
			}
			upstream.WriteTo(append([]byte("echo:"), b[:n]...), from)
		}
	}()

	front := listen(t)
	done := make(chan error, 1)
	go func() { done <- Serve(front, upstream.LocalAddr().(*net.UDPAddr), func(string, ...any) {}) }()

	for _, msg := range []string{"alpha", "beta"} {
		c, err := net.DialUDP("udp", nil, front.LocalAddr().(*net.UDPAddr))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		for i := 0; i < 2; i++ { // second datagram reuses the client's mapping
			c.Write([]byte(msg))
			c.SetReadDeadline(time.Now().Add(5 * time.Second))
			b := make([]byte, 1500)
			n, err := c.Read(b)
			if err != nil || string(b[:n]) != "echo:"+msg {
				t.Fatalf("got %q, %v; want echo:%s", b[:n], err, msg)
			}
		}
	}

	front.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Serve should return the read error after close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not stop after close")
	}
}

// While the proxy is down every datagram is refused: the client stays one client (no log flood)
// and talks again as soon as the proxy is back.
func TestRelayKeepsClientsWhileTheProxyRestarts(t *testing.T) {
	down := listen(t)
	addr := down.LocalAddr().(*net.UDPAddr)
	down.Close()

	front := listen(t)
	var added atomic.Int32
	go Serve(front, addr, func(format string, _ ...any) {
		if strings.HasPrefix(format, "new client") {
			added.Add(1)
		}
	})
	c, err := net.DialUDP("udp", nil, front.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for range 5 {
		c.Write([]byte("lost"))
		time.Sleep(30 * time.Millisecond)
	}

	up, err := net.ListenUDP("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	c.Write([]byte("back"))
	b := make([]byte, 1500)
	up.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, from, err := up.ReadFrom(b)
	if err != nil || string(b[:n]) != "back" {
		t.Fatalf("proxy got %q, %v", b[:n], err)
	}
	up.WriteTo([]byte("hello"), from)
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err = c.Read(b); err != nil || string(b[:n]) != "hello" {
		t.Fatalf("client got %q, %v", b[:n], err)
	}
	if added.Load() != 1 {
		t.Fatalf("the same client was added %d times", added.Load())
	}
}
