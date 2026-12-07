// Command realms signs in (sharing the proxy's token cache) and lists your Realms
// with the address and transport the Realms API hands out for joining.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"log/slog"

	"mcproxy/internal/auth"
	"mcproxy/internal/proxy"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/realms"
)

func main() {
	token := flag.String("token", "token.json", "token cache path")
	join := flag.String("join", "", "test-join this Realm headlessly (spawn, report, leave)")
	flag.Parse()
	run := run
	if *join != "" {
		run = func(t string) error { return testJoin(t, *join) }
	}
	if err := run(*token); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func testJoin(tokenPath, name string) error {
	src, err := auth.TokenSource(tokenPath, os.Stdout)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	target, err := proxy.RealmTarget(ctx, name, src, log)
	if err != nil {
		return err
	}
	network, addr, err := target.Resolve(ctx)
	if err != nil {
		return err
	}
	fmt.Println("dialing", target.Name, "at", addr)
	conn, err := minecraft.Dialer{TokenSource: src}.DialContextNetwork(ctx, network, addr)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer conn.Close()
	if err := conn.DoSpawn(); err != nil {
		return fmt.Errorf("spawn: %w", err)
	}
	gd := conn.GameData()
	fmt.Printf("SPAWNED world=%q seed=%d spawn=%v baseVersion=%q clientGen=%v blockIDHashes=%v pos=%v\n",
		gd.WorldName, gd.WorldSeed, gd.WorldSpawn, gd.BaseGameVersion, gd.ClientSideGeneration, gd.UseBlockNetworkIDHashes, gd.PlayerPosition)
	return nil
}

func run(tokenPath string) error {
	src, err := auth.TokenSource(tokenPath, os.Stdout)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c := realms.NewClient(src, nil)
	list, err := c.Realms(ctx)
	if err != nil {
		return fmt.Errorf("list realms: %w", err)
	}
	if len(list) == 0 {
		fmt.Println("No Realms on this account.")
	}
	for _, r := range list {
		fmt.Printf("Realm %q id=%d owner=%s state=%s expired=%v\n", r.Name, r.ID, r.Owner, r.State, r.Expired)
		addr, err := r.Address(ctx)
		if err != nil {
			fmt.Printf("  address: error: %v\n", err)
			continue
		}
		fmt.Printf("  address=%s transport=%s\n", addr.Address, addr.NetworkProtocol)
	}
	return nil
}
