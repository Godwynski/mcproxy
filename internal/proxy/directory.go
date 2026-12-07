package proxy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/realms"
	"golang.org/x/oauth2"
)

var (
	ErrRealmNotFound = errors.New("Realm is not available to this account")
	ErrRealmClosed   = errors.New("Realm is closed or expired")
)

type RealmDirectory struct {
	list   func(context.Context) ([]realms.Realm, error)
	active atomic.Pointer[realms.Realm]
	src    oauth2.TokenSource
	log    *slog.Logger
}

func OpenRealmDirectory(ctx context.Context, name string, src oauth2.TokenSource, log *slog.Logger) (*RealmDirectory, error) {
	return openRealmDirectory(ctx, name, realms.NewClient(src, nil).Realms, src, log)
}

func openRealmDirectory(ctx context.Context, name string, list func(context.Context) ([]realms.Realm, error), src oauth2.TokenSource, log *slog.Logger) (*RealmDirectory, error) {
	d := &RealmDirectory{list: list, src: src, log: log}
	entries, err := d.List(ctx)
	if err != nil {
		return nil, err
	}
	r, err := findRealm(entries, name)
	if err != nil {
		return nil, err
	}
	d.active.Store(&r)
	return d, nil
}

func (d *RealmDirectory) List(ctx context.Context) ([]realms.Realm, error) {
	entries, err := d.list(ctx)
	if err != nil {
		return nil, fmt.Errorf("list Realms: %w", err)
	}
	return entries, nil
}

func (d *RealmDirectory) ActiveID() int {
	return d.active.Load().ID
}

func (d *RealmDirectory) Select(ctx context.Context, id int) (realms.Realm, error) {
	entries, err := d.List(ctx)
	if err != nil {
		return realms.Realm{}, err
	}
	for _, r := range entries {
		if id != r.ID {
			continue
		}
		if r.Expired || r.State == "CLOSED" {
			return realms.Realm{}, ErrRealmClosed
		}
		d.active.Store(&r)
		return r, nil
	}
	return realms.Realm{}, ErrRealmNotFound
}

func (d *RealmDirectory) Target() Target {
	target := d.snapshot()
	target.Status = d
	target.current = d.snapshot
	return target
}

func (d *RealmDirectory) snapshot() Target {
	return realmTarget(*d.active.Load(), d.src, d.log)
}

func (d *RealmDirectory) ServerStatus(players, max int) minecraft.ServerStatus {
	status := minecraft.NewStatusProvider(d.active.Load().Name, "via proxy")
	return status.ServerStatus(players, max)
}
