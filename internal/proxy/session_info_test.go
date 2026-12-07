package proxy

import (
	"errors"
	"testing"
	"time"

	"mcproxy/internal/nav"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestProxySessionInfo(t *testing.T) {
	now := time.Now()
	p := &Proxy{
		maxReconnects: 3,
		reconnects: map[string][]time.Time{
			"x": {now.Add(-30 * time.Second), now.Add(-5 * time.Minute)},
		},
	}
	got := p.SessionInfo()
	if got.RecentReconnects != 1 || got.ReconnectLimit != 3 || got.ReconnectWindowSeconds != 120 || got.Player != "" {
		t.Fatalf("SessionInfo() = %+v, want RecentReconnects=1 ReconnectLimit=3 ReconnectWindowSeconds=120 Player=\"\"", got)
	}

	var zero Proxy
	zeroInfo := zero.SessionInfo()
	if zeroInfo.ReconnectLimit != maxAutoReconnects || zeroInfo.RecentReconnects != 0 || zeroInfo.ReconnectWindowSeconds != 120 {
		t.Fatalf("zero Proxy SessionInfo() = %+v, want ReconnectLimit=%d", zeroInfo, maxAutoReconnects)
	}
}

func TestLauncherHUDTargetsReuseLiveSessionGuidance(t *testing.T) {
	const target = "realm:1"
	store, err := nav.NewWaypointStore("")
	if err != nil {
		t.Fatal(err)
	}
	wp, err := store.Add(target, "Home", 10, 64, -6, 0)
	if err != nil {
		t.Fatal(err)
	}
	tracker := nav.NewTracker()
	s := &session{target: Target{ID: target}, waypoints: store, nav: tracker}
	p := &Proxy{sessions: map[*session]struct{}{s: {}}, waypoints: store}
	if err := p.WorldSelectWaypoint(target, wp.ID, false); err == nil || s.selectedWP != nil {
		t.Fatalf("private session restriction bypassed: %v", err)
	}
	s.privateAllowed = true
	if err := p.WorldSelectWaypoint("realm:2", wp.ID, false); !errors.Is(err, ErrNotInGame) {
		t.Fatalf("stale target selected: %v", err)
	}
	if err := p.WorldSelectWaypoint(target, wp.ID, false); err != nil || s.selectedWP == nil || *s.selectedWP != wp {
		t.Fatalf("saved waypoint was not set: %v, %+v", err, s.selectedWP)
	}
	renamed, err := p.WorldRenameWaypoint(target, wp.ID, "Cabin")
	if err != nil || renamed.ID != wp.ID || s.selectedWP.Name != "Cabin" {
		t.Fatalf("renaming lost the live HUD target: %v, %+v", err, s.selectedWP)
	}
	if err := p.WorldSelectWaypoint(target, "", true); !errors.Is(err, nav.ErrWaypointNotFound) || s.selectedWP.Name != "Cabin" {
		t.Fatalf("missing death should retain previous target: %v, %+v", err, s.selectedWP)
	}
	tracker.ObserveServerPacket(&packet.StartGame{EntityRuntimeID: 7, PlayerPosition: mgl32.Vec3{3, 63, 4}}, time.Now())
	tracker.ObserveServerPacket(&packet.DeathInfo{}, time.Now())
	if err := p.WorldSelectWaypoint(target, "", true); err != nil || s.selectedWP.Name != "Last death" || s.selectedWP.X != 3 || len(store.List(target)) != 1 {
		t.Fatalf("death guidance failed: %v, %+v", err, s.selectedWP)
	}
}

func TestWorldMapMetaAndSelectUsePersistedLastDeathAcrossRestart(t *testing.T) {
	const target = "realm:12345678"
	path := t.TempDir() + "/waypoints.json"
	store, err := nav.NewWaypointStore(path)
	if err != nil {
		t.Fatal(err)
	}
	wantDeath := nav.DeathLocation{
		X:         244.5,
		Y:         -27,
		Z:         -2515.7,
		Dimension: nav.DimensionOverworld,
		Timestamp: time.Date(2026, 11, 26, 15, 10, 0, 0, time.UTC),
		Valid:     true,
	}
	if err := store.SetLastDeath(target, wantDeath); err != nil {
		t.Fatal(err)
	}

	// Simulate fresh proxy start with reloaded WaypointStore and no active session.
	reloaded, err := nav.NewWaypointStore(path)
	if err != nil {
		t.Fatal(err)
	}
	p := &Proxy{waypoints: reloaded, target: Target{ID: target}}

	gotTarget, snap, _ := p.WorldMapMeta()
	if gotTarget != target || !snap.LastDeath.Valid || snap.LastDeath.X != wantDeath.X || snap.LastDeath.Z != wantDeath.Z {
		t.Fatalf("WorldMapMeta after restart = (target=%q, lastDeath=%+v), want %+v", gotTarget, snap.LastDeath, wantDeath)
	}

	// Active session whose tracker hasn't died in the new session can still point HUD at persisted LastDeath.
	s := &session{target: Target{ID: target}, waypoints: reloaded, nav: nav.NewTracker(), privateAllowed: true}
	p.sessions = map[*session]struct{}{s: {}}
	if err := p.WorldSelectWaypoint(target, "", true); err != nil || s.selectedWP == nil || s.selectedWP.Name != "Last death" || s.selectedWP.X != wantDeath.X {
		t.Fatalf("WorldSelectWaypoint persisted death failed: err=%v wp=%+v", err, s.selectedWP)
	}
}
