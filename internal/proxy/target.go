package proxy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/df-mc/go-playfab/v2"
	"github.com/df-mc/go-xsapi/v2/xal/nsal"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/auth"
	"github.com/sandertv/gophertunnel/minecraft/p2p"
	"github.com/sandertv/gophertunnel/minecraft/realms"
	"github.com/sandertv/gophertunnel/minecraft/service"
	"golang.org/x/oauth2"
)

// Target is where the proxy sends players.
type Target struct {
	ID      string // stable scope identifier, e.g. "realm:12345" or "server:host:port"
	Name    string
	IsRealm bool
	RealmID int
	Status  minecraft.ServerStatusProvider
	Resolve func(ctx context.Context) (minecraft.Network, string, error) // called once per join
	current func() Target
}

func (t Target) snapshot() Target {
	if t.current != nil {
		return t.current()
	}
	return t
}

// RakNetTarget is a server at host:port; the server list mirrors its status.
func RakNetTarget(addr string, log *slog.Logger) (Target, error) {
	status, err := minecraft.NewForeignStatusProvider(addr)
	if err != nil {
		return Target{}, err
	}
	return Target{
		ID:     "server:" + strings.ToLower(strings.TrimSpace(addr)),
		Name:   addr,
		Status: status,
		Resolve: func(context.Context) (minecraft.Network, string, error) {
			return minecraft.RakNet{Logger: log}, addr, nil
		},
	}, nil
}

// NetherNetTarget is a dedicated server at host:port that only speaks NetherNet (BDS 1.26+ default):
// HTTP signaling on the TCP port, then WebRTC gameplay over UDP.
func NetherNetTarget(addr string, log *slog.Logger) Target {
	addr = strings.TrimSpace(addr)
	return Target{
		ID:     "server:" + strings.ToLower(addr),
		Name:   addr,
		Status: minecraft.NewStatusProvider(addr, "via proxy"),
		Resolve: func(context.Context) (minecraft.Network, string, error) {
			return minecraft.NetherNet{Log: log}, "http://" + addr, nil
		},
	}
}

// RealmTarget is the Realm called name, reached over NetherNet with JSON-RPC signaling as vanilla does.
func RealmTarget(ctx context.Context, name string, src oauth2.TokenSource, log *slog.Logger) (Target, error) {
	list, err := realms.NewClient(src, nil).Realms(ctx)
	if err != nil {
		return Target{}, fmt.Errorf("list realms: %w", err)
	}
	r, err := findRealm(list, name)
	if err != nil {
		return Target{}, err
	}
	return realmTarget(r, src, log), nil
}

func realmTarget(r realms.Realm, src oauth2.TokenSource, log *slog.Logger) Target {
	id := ""
	if r.ID > 0 {
		id = fmt.Sprintf("realm:%d", r.ID)
	}
	return Target{
		ID:      id,
		Name:    "Realm " + r.Name,
		IsRealm: true,
		RealmID: r.ID,
		Status:  minecraft.NewStatusProvider(r.Name, "via proxy"),
		Resolve: func(ctx context.Context) (minecraft.Network, string, error) {
			// Asked per join: the Realms API hands out a fresh address and wakes the realm.
			addr, err := r.Address(ctx)
			if err != nil {
				return nil, "", fmt.Errorf("realm address: %w", err)
			}
			return realms.Networks{
				NetherNet:     minecraft.NetherNet{Log: log},
				DialSignaling: func(ctx context.Context) (minecraft.SignalingConn, error) { return dialSignaling(ctx, src, log) },
			}.Realm(addr.NetworkProtocol, addr.Address)
		},
	}
}

func findRealm(list []realms.Realm, name string) (realms.Realm, error) {
	names := make([]string, 0, len(list))
	for _, r := range list {
		if strings.EqualFold(strings.TrimSpace(r.Name), strings.TrimSpace(name)) {
			return r, nil
		}
		names = append(names, fmt.Sprintf("%q", r.Name))
	}
	if len(names) == 0 {
		return realms.Realm{}, errors.New("this account has no Realms")
	}
	return realms.Realm{}, fmt.Errorf("no Realm named %q; available: %s", name, strings.Join(names, ", "))
}

// dialSignaling opens the JSON-RPC signaling service with a Minecraft service token for src's account.
func dialSignaling(ctx context.Context, src oauth2.TokenSource, log *slog.Logger) (minecraft.SignalingConn, error) {
	discovery, err := service.Default(ctx)
	if err != nil {
		return nil, fmt.Errorf("discover services: %w", err)
	}
	env := new(service.AuthorizationEnvironment)
	if err := discovery.Environment(env); err != nil {
		return nil, fmt.Errorf("auth environment: %w", err)
	}
	ts, err := env.NewTokenSource(ctx, nsal.NewResolver(auth.ContextSession(ctx, src)), service.TokenSourceConfig{
		PlayFab: playfab.ClientConfig{CreateAccount: true},
	})
	if err != nil {
		return nil, fmt.Errorf("playfab login: %w", err)
	}
	conn, err := p2p.DialClientSignaling(ctx, ts, p2p.ClientSignalingOptions{Log: log})
	if err != nil {
		ts.Close()
		return nil, fmt.Errorf("signaling: %w", err)
	}
	return signalingConn{conn, ts}, nil
}

// signalingConn keeps the token source (and its PlayFab client) alive as long as the signaling connection.
type signalingConn struct {
	p2p.SignalingConn
	ts *service.ManagedTokenSource
}

func (c signalingConn) Close() error {
	return errors.Join(c.SignalingConn.Close(), c.ts.Close())
}
