package proxy

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"mcproxy/internal/config"
	"mcproxy/internal/hack"
	"mcproxy/internal/macro"
	"mcproxy/internal/nav"
	"mcproxy/internal/social"
)

func TestExampleConfigAndMacrosLoad(t *testing.T) {
	cfgPath := filepath.Join("..", "..", "config.example.json")
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load(config.example.json): %v", err)
	}
	if _, active, err := cfg.SelectTarget(""); err != nil || active == "" {
		t.Fatalf("SelectTarget default: active=%q err=%v", active, err)
	}
	if _, active, err := cfg.SelectTarget("realm"); err != nil || active != "realm" {
		t.Fatalf("SelectTarget realm: active=%q err=%v", active, err)
	}

	macrosPath := filepath.Join("..", "..", "macros.example.json")
	mf, err := macro.LoadFile(macrosPath)
	if err != nil {
		t.Fatalf("macro.LoadFile(macros.example.json): %v", err)
	}
	if len(mf.Macros) == 0 {
		t.Fatalf("macros.example.json loaded 0 macros")
	}
}

func TestOneDataDirAndPersistedFriendFlag(t *testing.T) {
	appDir := t.TempDir()
	p := &Proxy{target: Target{ID: "realm:42", Name: "TestRealm", IsRealm: true}}
	p.SetDataDir(appDir)
	p.SetHacksPath(filepath.Join(appDir, "hacks.json"))

	if got, want := p.MacrosFilePath(), filepath.Join(appDir, "macros.json"); got != want {
		t.Fatalf("MacrosFilePath() = %q, want %q", got, want)
	}
	if got, want := hack.PresetsPath(filepath.Join(appDir, "hacks.json")), filepath.Join(appDir, "presets.json"); got != want {
		t.Fatalf("PresetsPath = %q, want %q", got, want)
	}

	// Waypoints store resolves in appDir.
	wpStore, err := nav.NewWaypointStore(filepath.Join(appDir, "waypoints.json"))
	if err != nil {
		t.Fatal(err)
	}
	if wpStore.Dir() != appDir {
		t.Fatalf("WaypointStore.Dir() = %q, want %q", wpStore.Dir(), appDir)
	}

	// Persist friends.json and social_seen.json in appDir, clear in-memory Friends, and verify
	// SocialPlayers() loads friends.json from appDir even with no active session.
	friendsPath := filepath.Join(appDir, "friends.json")
	if err := os.WriteFile(friendsPath, []byte(`{"friends":["alice"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tracker := social.NewPlayerTracker(filepath.Join(appDir, "social_seen.json"), func() time.Time {
		return time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	})
	tracker.ApplyPlayerList([]social.PlayerEntry{
		{ActionType: social.ActionAdd, UUID: "u1", Name: "Alice"},
		{ActionType: social.ActionAdd, UUID: "u2", Name: "Bob"},
	}, "Self")

	// Reset global in-memory Friends to ensure SocialPlayers reloads from appDir/friends.json.
	orig := hack.ListFriends()
	t.Cleanup(func() {
		for _, n := range hack.ListFriends() {
			hack.RemoveFriend(n)
		}
		for _, n := range orig {
			hack.AddFriend(n)
		}
	})
	for _, n := range orig {
		hack.RemoveFriend(n)
	}

	players, active := p.SocialPlayers()
	if active {
		t.Fatalf("expected active=false with no session")
	}
	flags := map[string]bool{}
	for _, rec := range players {
		flags[rec.Name] = rec.Friend
	}
	if !flags["Alice"] || flags["Bob"] {
		t.Fatalf("expected Alice friend=true and Bob friend=false from persisted appDir, got %+v", flags)
	}
}
