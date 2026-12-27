package proxy

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"github.com/sandertv/gophertunnel/minecraft/resource"

	"mcproxy/internal/clientpack"
	"mcproxy/internal/hack"
)

// wholeLook is what the default settings ask for.
var wholeLook = clientpack.Options{HUDPanel: true, PanelSpot: "left", PanelSize: "normal", LowFire: true, ClearWater: true,
	ClearGlass: true, NoPumpkinBlur: true, NoVignette: true}

// lookProxy starts a proxy in front of a server that takes any number of joins, with Game Look on or off.
func lookProxy(t *testing.T, on bool) (*Proxy, <-chan *minecraft.Conn) {
	t.Helper()
	return lookProxyTo(t, on, minecraft.GameData{EntityRuntimeID: 7})
}

// lookProxyTo is lookProxy for a server with a world of its own.
func lookProxyTo(t *testing.T, on bool, world minecraft.GameData) (*Proxy, <-chan *minecraft.Conn) {
	t.Helper()
	l, err := minecraft.ListenConfig{AuthenticationDisabled: true, ErrorLog: slog.New(slog.DiscardHandler)}.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	joined := make(chan *minecraft.Conn, 8)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				if conn := c.(*minecraft.Conn); conn.StartGame(world) == nil {
					joined <- conn
				}
			}()
		}
	}()
	p := startProxy(t, l.Addr().String())
	path := filepath.Join(t.TempDir(), "hacks.json")
	if err := hack.SetEnabledFile(path, hack.GameLookID, on); err != nil {
		t.Fatal(err)
	}
	p.SetHacksPath(path)
	return p, joined
}

// enter joins the world and returns the game's side once the session is running.
func enter(t *testing.T, p *Proxy) *minecraft.Conn {
	t.Helper()
	c := dial(t, p.Addr().String())
	if err := c.DoSpawn(); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the session to start", func() bool { return p.ActiveSessions() == 1 })
	return c
}

func leave(t *testing.T, p *Proxy, c *minecraft.Conn) {
	t.Helper()
	c.Close()
	waitUntil(t, "the session to end", func() bool { return p.ActiveSessions() == 0 })
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(timeout); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// given is the one pack the game downloaded through the proxy.
func given(t *testing.T, c *minecraft.Conn) (clientpack.Options, string) {
	t.Helper()
	packs := c.ResourcePacks()
	if len(packs) != 1 || packs[0].UUID().String() != clientpack.UUID {
		t.Fatalf("the game got %d packs: %v", len(packs), packs)
	}
	return clientpack.OptionsOf(packs), packs[0].Version()
}

func TestGameLookOffGivesOnlyTheFogs(t *testing.T) {
	p, _ := lookProxy(t, false)
	if got, version := given(t, enter(t, p)); got != (clientpack.Options{}) || version != "1.0.0" {
		t.Fatalf("the game got %+v, version %s", got, version)
	}
}

func TestGameLookIsDownloadedAndFollowsTheSettings(t *testing.T) {
	p, _ := lookProxy(t, true)
	c := enter(t, p)
	got, first := given(t, c)
	if got != wholeLook || first == "1.0.0" {
		t.Fatalf("the game got %+v, version %s", got, first)
	}
	leave(t, p, c)

	for setting, value := range map[string]string{"low_fire": "false", "panel_spot": "right", "quiet_sounds": "true"} {
		if err := p.HackSet(hack.GameLookID, setting, value); err != nil {
			t.Fatal(err)
		}
	}
	c = enter(t, p)
	want := wholeLook
	want.LowFire, want.PanelSpot, want.QuietSounds = false, "right", true
	got, second := given(t, c)
	if got != want || second == first {
		t.Fatalf("after changing settings the game got %+v, version %s (was %s)", got, second, first)
	}
	leave(t, p, c)

	if err := p.HackSetEnabled(hack.GameLookID, false); err != nil {
		t.Fatal(err)
	}
	if got, version := given(t, enter(t, p)); got != (clientpack.Options{}) || version != "1.0.0" {
		t.Fatalf("after turning it off the game got %+v, version %s", got, version)
	}
}

func lookEntry(t *testing.T, p *Proxy) ModuleInfo {
	t.Helper()
	m, ok := findModule(p.ActiveModuleCatalog(), "hack_"+hack.GameLookID)
	if !ok || !m.Available {
		t.Fatalf("Game Look is missing or cannot be switched: %+v", m)
	}
	return m
}

// quitAt joins and quits the moment the packet with the given ID arrives. The game answers nothing after that.
func quitAt(t *testing.T, p *Proxy, id uint32) {
	t.Helper()
	ctx, quit := context.WithCancel(t.Context())
	left := make(chan struct{})
	defer close(left)
	c, err := minecraft.Dialer{
		IdentityData: login.IdentityData{DisplayName: "Tester"},
		ErrorLog:     slog.New(slog.DiscardHandler),
		PacketFunc: func(h packet.Header, _ []byte, _, _ net.Addr) {
			if h.PacketID == id {
				quit()
				<-left
			}
		},
	}.DialContext(ctx, "raknet", p.Addr().String())
	if err == nil {
		c.Close()
		t.Fatal("the game joined although it quit")
	}
}

func TestJoinThatFailsWithGameLookFallsBackToTheFogs(t *testing.T) {
	for name, id := range map[string]uint32{"taking the packs": packet.IDResourcePackStack, "loading the world": packet.IDStartGame} {
		t.Run(name, func(t *testing.T) {
			p, _ := lookProxy(t, true)
			if m := lookEntry(t, p); m.Reason != "" {
				t.Fatalf("before any join: %q", m.Reason)
			}
			quitAt(t, p, id)
			waitUntil(t, "the failed join to be noticed", func() bool { return lookEntry(t, p).Reason != "" })
			if m := lookEntry(t, p); m.Reason != lookLeftOut || m.State != "On" {
				t.Fatalf("the page shows %+v", m)
			}

			c := enter(t, p)
			if got, version := given(t, c); got != (clientpack.Options{}) || version != "1.0.0" {
				t.Fatalf("the join after a failed one got %+v, version %s", got, version)
			}
			for next[*packet.Text](t, c).Message != chatLine(lookLeftOut).Message { // said in the game too
			}

			// Off and on again in the game: the next join tries it once more.
			for _, on := range []bool{false, true} {
				if err := p.HackSetEnabled(hack.GameLookID, on); err != nil {
					t.Fatal(err)
				}
			}
			if m := lookEntry(t, p); m.Reason != "" {
				t.Fatalf("still shown after off and on: %+v", m)
			}
			leave(t, p, c)
			if got, _ := given(t, enter(t, p)); got != wholeLook {
				t.Fatalf("the retry got %+v", got)
			}
		})
	}
}

func TestFailedGameLookCanBeRetriedFromThePageAlone(t *testing.T) {
	p, _ := lookProxy(t, true)
	p.look.failed.Store(true)
	for _, on := range []bool{false, true} {
		if err := p.HackSetEnabled(hack.GameLookID, on); err != nil {
			t.Fatal(err)
		}
	}
	if m := lookEntry(t, p); m.Reason != "" {
		t.Fatalf("still shown: %q", m.Reason)
	}
	if got, _ := given(t, enter(t, p)); got != wholeLook {
		t.Fatalf("the retry got %+v", got)
	}
}

// A server that cannot be reached says nothing about the pack.
func TestServerFailureIsNotBlamedOnGameLook(t *testing.T) {
	tried := make(chan struct{})
	p := startProxyTarget(t, Target{ID: "server:down", Name: "down", Resolve: func(context.Context) (minecraft.Network, string, error) {
		close(tried)
		return nil, "", errors.New("down")
	}})
	path := filepath.Join(t.TempDir(), "hacks.json")
	if err := hack.SetEnabledFile(path, hack.GameLookID, true); err != nil {
		t.Fatal(err)
	}
	p.SetHacksPath(path)
	// The proxy only tries the server once the game has taken the pack.
	_, err := minecraft.Dialer{ErrorLog: slog.New(slog.DiscardHandler)}.DialTimeout("raknet", p.Addr().String(), timeout)
	if err == nil || !strings.Contains(err.Error(), "could not join down") {
		t.Fatalf("the game was told %v", err)
	}
	within(t, tried, "the proxy to try the server")
	waitUntil(t, "the error to be recorded", func() bool { return p.HealthSnapshot().UpstreamState == "error" })
	if p.look.failed.Load() {
		t.Fatal("Game Look was blamed for a server that is down")
	}
}

func TestStoppingTheProxyIsNotBlamedOnGameLook(t *testing.T) {
	p, _ := lookProxy(t, true)
	offered, hold := make(chan struct{}, 4), make(chan struct{})
	ctx, quit := context.WithCancel(t.Context())
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		_, _ = minecraft.Dialer{
			IdentityData: login.IdentityData{DisplayName: "Tester"},
			ErrorLog:     slog.New(slog.DiscardHandler),
			PacketFunc: func(h packet.Header, _ []byte, _, _ net.Addr) {
				if h.PacketID == packet.IDResourcePackStack {
					offered <- struct{}{}
					<-hold
				}
			},
		}.DialContext(ctx, "raknet", p.Addr().String())
	}()
	within(t, offered, "the offer")
	p.Close()
	waitUntil(t, "the offer to end", func() bool {
		left := 0
		p.look.offers.Range(func(any, any) bool { left++; return true })
		return left == 0
	})
	if p.look.failed.Load() {
		t.Fatal("Game Look was blamed for the proxy stopping")
	}
	close(hold)
	quit()
	within(t, gone, "the game to give up")
}

func TestHUDLineGoesToThePanel(t *testing.T) {
	p, joined := lookProxy(t, true)
	c := enter(t, p)
	srv := within(t, joined, "the server side")
	act(t, c, ".hud on")

	title := next[*packet.SetTitle](t, c)
	if title.ActionType != packet.TitleActionSetTitle || !strings.HasPrefix(title.Text, clientpack.PanelKey+"XYZ:") {
		t.Fatalf("the HUD line went out as %+v", title)
	}
	if lines := strings.Split(title.Text, "\n"); len(lines) < 2 || strings.Contains(title.Text, " | ") {
		t.Fatalf("the panel should have one fact per line: %q", title.Text)
	}

	// A title of the server has the screen to itself until it is over.
	if err := srv.WritePacket(&packet.SetTitle{ActionType: packet.TitleActionSetTitle, Text: "Welcome", FadeInDuration: 5, RemainDuration: 35, FadeOutDuration: 5}); err != nil {
		t.Fatal(err)
	}
	for next[*packet.SetTitle](t, c).Text != "Welcome" {
	}
	start := time.Now()
	if title = next[*packet.SetTitle](t, c); !strings.HasPrefix(title.Text, clientpack.PanelKey) {
		t.Fatalf("after the server's title came %+v", title)
	}
	if waited := time.Since(start); waited < 2*time.Second {
		t.Fatalf("the panel wrote over the server's title after %s", waited)
	}

	act(t, c, ".panic")
	for title.Text != clientpack.PanelKey { // the bare key empties the panel
		title = next[*packet.SetTitle](t, c)
		if title.ActionType != packet.TitleActionSetTitle {
			t.Fatalf("with a panel nothing belongs on the action bar: %+v", title)
		}
	}
}

func TestHUDLineMovesToTheActionBarWhenGameLookGoesOff(t *testing.T) {
	p, _ := lookProxy(t, true)
	c := enter(t, p)
	act(t, c, ".hud on")
	if title := next[*packet.SetTitle](t, c); title.ActionType != packet.TitleActionSetTitle {
		t.Fatalf("the HUD line went out as %+v", title)
	}
	if err := p.HackSetEnabled(hack.GameLookID, false); err != nil {
		t.Fatal(err)
	}
	title := next[*packet.SetTitle](t, c)
	for title.Text != clientpack.PanelKey {
		title = next[*packet.SetTitle](t, c)
	}
	if title = next[*packet.SetTitle](t, c); title.ActionType != packet.TitleActionSetActionBar || !strings.HasPrefix(title.Text, "XYZ:") {
		t.Fatalf("after the panel was emptied came %+v", title)
	}
}

func TestHUDLineStaysOnTheActionBarWithoutThePanel(t *testing.T) {
	p, _ := lookProxy(t, false)
	c := enter(t, p)
	act(t, c, ".hud on")
	if title := next[*packet.SetTitle](t, c); title.ActionType != packet.TitleActionSetActionBar || strings.Contains(title.Text, clientpack.PanelKey) {
		t.Fatalf("the HUD line went out as %+v", title)
	}
}

func TestPanelTextFollowsItsPlace(t *testing.T) {
	const hud = "XYZ: -12345, 64, 23456 | NW | OW | 5.6 b/s | 45ms | Home: 1200m NE (ahead) | §aX-ray§r"
	jobs := []string{"Area Mine 75%", "§cLow food: 6 of 20§r"}
	side := "XYZ: -12345, 64, 23456\nNW\nOW\n5.6 b/s\n45ms\nHome: 1200m NE (ahead)\n§aX-ray§r\nArea Mine 75%\n§cLow food: 6 of 20§r"
	if got := panelText(hud, hack.PanelView{Lines: jobs}); got != side {
		t.Errorf("at the side: %q", got)
	}
	top := "XYZ: -12345, 64, 23456 | NW | OW | 5.6 b/s\n45ms | Home: 1200m NE (ahead) | §aX-ray§r\nArea Mine 75%\n§cLow food: 6 of 20§r"
	if got := panelText(hud, hack.PanelView{Top: true, Lines: jobs}); got != top {
		t.Errorf("at the top: %q", got)
	}
	long := "XYZ: 1, 2, 3 | " + strings.Repeat("n", 80)
	if got := panelText(long, hack.PanelView{Top: true}); got != strings.Replace(long, " | ", "\n", 1) {
		t.Errorf("a fact longer than a row: %q", got)
	}
	if got := panelText("XYZ: --", hack.PanelView{Top: true}); got != "XYZ: --" {
		t.Errorf("one fact: %q", got)
	}
}

func TestGameLookFileWorksWhileTheModuleIsOff(t *testing.T) {
	p := &Proxy{}
	path := filepath.Join(t.TempDir(), "hacks.json")
	p.SetHacksPath(path)
	raw, err := p.GameLookFile()
	if err != nil {
		t.Fatal(err)
	}
	pack, err := resource.ReadBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	if pack.UUID().String() == clientpack.UUID || !pack.HasResourceFile("textures/blocks/glass.png") {
		t.Fatalf("the file is pack %s", pack.UUID())
	}
	for _, id := range []string{"low_fire", "clear_water", "clear_glass", "no_pumpkin_blur", "no_vignette"} {
		if err := hack.SetSettingFile(path, hack.GameLookID, id, "false"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.GameLookFile(); !errors.Is(err, clientpack.ErrNothingChosen) {
		t.Fatalf("with only the panel chosen: %v", err)
	}
}

func TestPanelWaitsForServerTitles(t *testing.T) {
	now := time.Unix(1000, 0)
	set := func(action int32, in, stay, out int32) *packet.SetTitle {
		return &packet.SetTitle{ActionType: action, FadeInDuration: in, RemainDuration: stay, FadeOutDuration: out}
	}
	title := set(packet.TitleActionSetTitle, 0, 0, 0)
	for _, c := range []struct {
		name string
		pks  []packet.Packet
		want time.Duration
	}{
		{"nothing", nil, 0},
		{"action bar", []packet.Packet{set(packet.TitleActionSetActionBar, 0, 60, 0)}, 0},
		{"title without times", []packet.Packet{title}, 5 * time.Second},
		{"title with times", []packet.Packet{set(packet.TitleActionSetTitle, 0, 20, 0)}, time.Second},
		{"subtitle", []packet.Packet{set(packet.TitleActionSetSubtitle, -1, -1, -1)}, 5 * time.Second},
		{"times first", []packet.Packet{set(packet.TitleActionSetDurations, 0, 200, 0), title}, 10 * time.Second},
		{"times reset", []packet.Packet{set(packet.TitleActionSetDurations, 0, 200, 0), set(packet.TitleActionReset, 0, 0, 0), title}, 5 * time.Second},
		{"cleared", []packet.Packet{title, set(packet.TitleActionClear, 0, 0, 0)}, 0},
		{"json title", []packet.Packet{set(packet.TitleActionTitleTextObject, 0, 0, 0)}, 5 * time.Second},
	} {
		var h hudPanel
		for _, pk := range c.pks {
			h.observe(pk, now)
		}
		if got := max(0, h.waitUntil.Sub(now)); got != c.want {
			t.Errorf("%s: waits %s, want %s", c.name, got, c.want)
		}
	}
}
