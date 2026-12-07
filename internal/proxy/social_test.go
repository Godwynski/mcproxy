package proxy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestProxySendChatAndSocialSnapshots(t *testing.T) {
	addr, conns := fakeServer(t, minecraft.GameData{EntityRuntimeID: 42})
	p := startProxy(t, addr)

	// No session: SendChat returns ErrNotInGame; validation errors still fire first.
	if err := p.SendChat("   "); err == nil {
		t.Fatal("empty chat accepted")
	}
	if err := p.SendChat(strings.Repeat("x", 257)); err == nil {
		t.Fatal("overlong chat accepted")
	}
	if err := p.SendChat("hello"); !errors.Is(err, ErrNotInGame) {
		t.Fatalf("SendChat with no session: %v, want ErrNotInGame", err)
	}
	if _, active := p.SocialPlayers(); active {
		t.Fatal("SocialPlayers reported active with no session")
	}
	if _, _, active := p.SocialChat(0); active {
		t.Fatal("SocialChat reported active with no session")
	}

	client := dial(t, p.Addr().String())
	if err := client.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	upstream := within(t, conns, "upstream join")

	// Wait for session registration.
	deadline := time.Now().Add(timeout)
	for {
		if _, active := p.SocialPlayers(); active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("session never registered")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// SendChat delivers a TextTypeChat packet upstream to the server.
	if err := p.SendChat("hello from launcher"); err != nil {
		t.Fatalf("SendChat: %v", err)
	}
	got := next[*packet.Text](t, upstream)
	if got.TextType != packet.TextTypeChat || got.Message != "hello from launcher" {
		t.Fatalf("upstream got %+v, want TextTypeChat 'hello from launcher'", got)
	}
}

func TestProxySendChatControlCharsRateLimitAndXUID(t *testing.T) {
	if ChatSendCooldown != 2*time.Second {
		t.Fatalf("default ChatSendCooldown = %v, want 2s", ChatSendCooldown)
	}
	oldCooldown := ChatSendCooldown
	ChatSendCooldown = 80 * time.Millisecond
	t.Cleanup(func() { ChatSendCooldown = oldCooldown })

	addr, conns := fakeServer(t, minecraft.GameData{EntityRuntimeID: 42})
	p := startProxy(t, addr)

	client, err := minecraft.Dialer{
		IdentityData:        login.IdentityData{DisplayName: "Alice", XUID: "2535412345678901"},
		KeepXBLIdentityData: true,
	}.DialTimeout("raknet", p.Addr().String(), timeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	if err := client.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	upstream := within(t, conns, "upstream join")
	waitForSessions(t, p, 1)

	// Control characters are rejected without consuming cooldown.
	for _, bad := range []string{"hi\r\nbye", "hi\nbye", "hi\rbye", "hi\x00bye", "hi\tbye", "hi\x1b[31m", "hi\x7f"} {
		if err := p.SendChat(bad); !errors.Is(err, ErrInvalidChat) {
			t.Fatalf("SendChat(%q) = %v, want ErrInvalidChat", bad, err)
		}
	}

	// First valid chat succeeds with player DisplayName and XUID populated.
	if err := p.SendChat("hello realm"); err != nil {
		t.Fatalf("first SendChat: %v", err)
	}
	got := next[*packet.Text](t, upstream)
	if got.TextType != packet.TextTypeChat || got.SourceName != "Alice" || got.XUID != "2535412345678901" || got.Message != "hello realm" {
		t.Fatalf("upstream got %+v, want TextTypeChat SourceName=Alice XUID=2535412345678901", got)
	}

	// Immediate second send is rate-limited.
	if err := p.SendChat("too fast"); !errors.Is(err, ErrChatRateLimited) {
		t.Fatalf("rapid SendChat = %v, want ErrChatRateLimited", err)
	}

	// After cooldown elapses, sending works again.
	time.Sleep(ChatSendCooldown + 20*time.Millisecond)
	if err := p.SendChat("after cooldown"); err != nil {
		t.Fatalf("post-cooldown SendChat: %v", err)
	}
	got = next[*packet.Text](t, upstream)
	if got.Message != "after cooldown" || got.XUID != "2535412345678901" {
		t.Fatalf("second upstream got %+v", got)
	}
}

func TestProxyMacroControllerEndToEnd(t *testing.T) {
	dir := t.TempDir()
	macrosPath := filepath.Join(dir, "macros.json")
	if err := os.WriteFile(macrosPath, []byte(`{"macros":[{"name":"fish","steps":[{"type":"wait","ms":5000}]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	addr, conns := fakeServer(t, minecraft.GameData{EntityRuntimeID: 42})
	p := startProxy(t, addr)
	p.SetDataDir(dir)
	p.SetHacksPath(filepath.Join(dir, "hacks.json"))

	if p.MacrosFilePath() != macrosPath {
		t.Fatalf("MacrosFilePath = %q, want %q", p.MacrosFilePath(), macrosPath)
	}
	if err := p.MacroRun("fish"); !errors.Is(err, ErrNotInGame) {
		t.Fatalf("MacroRun while idle = %v, want ErrNotInGame", err)
	}

	client := dial(t, p.Addr().String())
	if err := client.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	_ = within(t, conns, "upstream join")
	waitForSessions(t, p, 1)

	if err := p.MacroReload(); err != nil {
		t.Fatalf("MacroReload: %v", err)
	}
	if err := p.MacroRun("missing"); err == nil {
		t.Fatal("MacroRun(missing) succeeded, want error")
	}
	if err := p.MacroRun("fish"); err != nil {
		t.Fatalf("MacroRun(fish): %v", err)
	}
	if err := p.MacroRun("fish"); err == nil {
		t.Fatal("duplicate MacroRun(fish) succeeded, want error")
	}
	st := p.MacroStatus()
	if len(st) != 1 || st[0].Name != "fish" || !st[0].Running {
		t.Fatalf("MacroStatus after run = %+v, want fish running=true", st)
	}
	if err := p.MacroStop("fish"); err != nil {
		t.Fatalf("MacroStop(fish): %v", err)
	}
	st = p.MacroStatus()
	if len(st) != 1 || st[0].Running {
		t.Fatalf("MacroStatus after stop = %+v, want running=false", st)
	}
}

func TestProxySendChatSlashCommandUsesClientCommandVersion(t *testing.T) {
	addr, conns := fakeServer(t, minecraft.GameData{EntityRuntimeID: 42})
	p := startProxy(t, addr)
	client := dial(t, p.Addr().String())
	if err := client.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	upstream := within(t, conns, "upstream join")
	waitForSessions(t, p, 1)

	// The client's own typed command passes through and teaches the proxy its command version.
	if err := client.WritePacket(&packet.CommandRequest{CommandLine: "/help", Version: "52"}); err != nil {
		t.Fatal(err)
	}
	if got := next[*packet.CommandRequest](t, upstream); got.CommandLine != "/help" {
		t.Fatalf("client command not forwarded: %+v", got)
	}
	if err := p.SendChat("/time set day"); err != nil {
		t.Fatalf("SendChat: %v", err)
	}
	got := next[*packet.CommandRequest](t, upstream)
	if got.CommandLine != "/time set day" || got.Version != "52" || got.CommandOrigin.Origin != protocol.CommandOriginPlayer {
		t.Fatalf("upstream got %+v, want a player CommandRequest with version 52", got)
	}
}

func TestSlashCommandDefaultsToLatestVersion(t *testing.T) {
	if got := slashCommand("/time set day", ""); got.Version != "latest" || got.CommandLine != "/time set day" {
		t.Fatalf("got %+v, want version latest (BDS kicks an empty one)", got)
	}
	if a, b := slashCommand("/a", "x"), slashCommand("/a", "x"); a.CommandOrigin.UUID == b.CommandOrigin.UUID {
		t.Fatalf("each command needs its own UUID")
	}
}
