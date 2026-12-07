// Command probe (temporary diagnostic) joins the Realm headlessly, sends one candidate
// client packet after spawn, and reports whether the Realm kicks.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"mcproxy/internal/auth"
	"mcproxy/internal/proxy"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/oauth2"
)

func main() {
	src, err := auth.TokenSource("token.json", os.Stdout)
	if err != nil {
		panic(err)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	ctx := context.Background()
	target, err := proxy.RealmTarget(ctx, "Example Realm", src, log)
	if err != nil {
		panic(err)
	}
	cases := []struct {
		name string
		pks  func(rid uint64) []packet.Packet
	}{
		{"idle", func(uint64) []packet.Packet { return nil }},
		{"loading-screen start+end", func(uint64) []packet.Packet {
			return []packet.Packet{&packet.ServerBoundLoadingScreen{Type: packet.LoadingScreenTypeStart}, &packet.ServerBoundLoadingScreen{Type: packet.LoadingScreenTypeEnd}}
		}},
		{"request chunk radius", func(uint64) []packet.Packet {
			return []packet.Packet{&packet.RequestChunkRadius{ChunkRadius: 8, MaxChunkRadius: 8}}
		}},
		{"set local player initialised", func(rid uint64) []packet.Packet {
			return []packet.Packet{&packet.SetLocalPlayerAsInitialised{EntityRuntimeID: rid}}
		}},
	}
	for _, c := range cases {
		if len(os.Args) > 1 && os.Args[1] != c.name {
			continue
		}
		fmt.Printf("%-30s ", c.name)
		fmt.Println(try(ctx, target, src, c.pks))
		time.Sleep(3 * time.Second)
	}
}

func try(ctx context.Context, target proxy.Target, src oauth2.TokenSource, pks func(uint64) []packet.Packet) string {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	network, addr, err := target.Resolve(ctx)
	if err != nil {
		return "resolve: " + err.Error()
	}
	conn, err := minecraft.Dialer{TokenSource: src}.DialContextNetwork(ctx, network, addr)
	if err != nil {
		return "dial: " + err.Error()
	}
	defer conn.Close()
	if err := conn.DoSpawn(); err != nil {
		return "spawn: " + err.Error()
	}
	for _, pk := range pks(conn.GameData().EntityRuntimeID) {
		_ = conn.WritePacket(pk)
	}
	_ = conn.Flush()
	deadline := time.Now().Add(5 * time.Second)
	n := 0
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		if _, err := conn.ReadPacket(); err != nil {
			var disc minecraft.DisconnectError
			if errors.As(err, &disc) {
				return fmt.Sprintf("KICKED after %d packets: %s", n, disc.Error())
			}
			if n > 0 && time.Now().After(deadline.Add(-50*time.Millisecond)) {
				break
			}
			return fmt.Sprintf("read error after %d packets: %v", n, err)
		}
		n++
	}
	return fmt.Sprintf("OK (still connected, %d packets received)", n)
}
