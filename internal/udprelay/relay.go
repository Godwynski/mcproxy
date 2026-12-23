// Package udprelay forwards UDP datagrams between local clients and one upstream address.
// It runs inside the emulator so Minecraft can reach the proxy via 127.0.0.1: Android's
// local-network restriction blocks the app from 10.0.2.2, but not loopback or the adb shell.
package udprelay

import (
	"errors"
	"log"
	"net"
	"os"
	"sync"
	"time"
)

// idle is how long a client mapping lives without traffic.
const idle = 2 * time.Minute

// Serve relays datagrams from clients on conn to upstream and back until conn is closed.
func Serve(conn net.PacketConn, upstream *net.UDPAddr, logf func(string, ...any)) error {
	if logf == nil {
		logf = log.Printf
	}
	var mu sync.Mutex
	peers := map[string]*net.UDPConn{}
	buf := make([]byte, 65535)
	for {
		n, client, err := conn.ReadFrom(buf)
		if err != nil {
			mu.Lock()
			for _, p := range peers {
				p.Close()
			}
			mu.Unlock()
			return err
		}
		key := client.String()
		mu.Lock()
		up, ok := peers[key]
		if !ok {
			up, err = net.DialUDP("udp", nil, upstream)
			if err != nil {
				mu.Unlock()
				logf("dial upstream: %v", err)
				continue
			}
			peers[key] = up
			logf("new client %s -> %s", key, upstream)
			go func() {
				b := make([]byte, 65535)
				for {
					_ = up.SetReadDeadline(time.Now().Add(idle))
					n, err := up.Read(b)
					if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, net.ErrClosed) {
						break
					}
					if err != nil { // "refused" while the proxy restarts: keep the client, its next datagram tries again
						time.Sleep(10 * time.Millisecond)
						continue
					}
					_, _ = conn.WriteTo(b[:n], client)
				}
				mu.Lock()
				delete(peers, key)
				mu.Unlock()
				up.Close()
				logf("client %s gone", key)
			}()
		}
		mu.Unlock()
		_, _ = up.Write(buf[:n])
	}
}
