package proxy

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/realms"
)

func TestRealmDirectorySelection(t *testing.T) {
	ctx := t.Context()
	var apiError error
	d, err := openRealmDirectory(ctx, "Example", func(context.Context) ([]realms.Realm, error) {
		return []realms.Realm{
			{ID: 1, Name: "Example", State: "OPEN"},
			{ID: 2, Name: "Second", State: "OPEN"},
			{ID: 3, Name: "Second", State: "OPEN"},
			{ID: 4, Name: "Closed", State: "CLOSED"},
			{ID: 5, Name: "Expired", State: "OPEN", Expired: true},
		}, apiError
	}, nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	target := d.Target()
	initial := target.snapshot()
	if d.ActiveID() != 1 || initial.Name != "Realm Example" {
		t.Fatalf("unexpected initial target %v", initial.Name)
	}
	for _, id := range []int{0, 4, 5, 999} {
		if _, err := d.Select(ctx, id); err == nil || d.ActiveID() != 1 {
			t.Fatalf("unavailable realm %d changed the active target: %v", id, err)
		}
	}
	r, err := d.Select(ctx, 3)
	if err != nil || r.ID != 3 || d.ActiveID() != 3 {
		t.Fatalf("duplicate display names must be selected by ID: %v, %v", r.ID, err)
	}
	if initial.Name != "Realm Example" || target.snapshot().Name != "Realm Second" {
		t.Fatal("selected realm should affect new connections only")
	}
	if s := target.Status.ServerStatus(0, 1); s.ServerName != "Second" {
		t.Fatalf("server list still shows %q", s.ServerName)
	}
	apiError = errors.New("upstream unavailable")
	if _, err := d.Select(ctx, 1); !errors.Is(err, apiError) || d.ActiveID() != 3 {
		t.Fatalf("API failure changed selection: %v", err)
	}
}

func TestRealmDirectoryRequiresConfiguredRealm(t *testing.T) {
	_, err := openRealmDirectory(t.Context(), "missing", func(context.Context) ([]realms.Realm, error) {
		return []realms.Realm{{ID: 1, Name: "Example"}}, nil
	}, nil, slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("want missing realm error, got %v", err)
	}
}
