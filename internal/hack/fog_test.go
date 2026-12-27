package hack

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/clientpack"
)

func lastFog(t *testing.T, ctx *fakeCtx) []string {
	t.Helper()
	fogs := sentTo[*packet.PlayerFog](ctx.toClient)
	if len(fogs) == 0 {
		t.Fatal("the game was sent no fog")
	}
	return fogs[len(fogs)-1].Stack
}

// LavaGuard and Game Look both add fogs. Neither may wipe the other's or the server's.
func TestFogModulesShareOneList(t *testing.T) {
	const server = "minecraft:fog_plains"
	ctx := &fakeCtx{}
	lava, look := NewLavaGuard(), NewGameLook()
	look.SetPack(clientpack.Options{ClearWater: true}, "", nil)
	m := NewManager(ctx, testWorld(), filepath.Join(t.TempDir(), "hacks.json"), []Module{lava, look})

	// Set before any module is on: it goes through as it is, and is remembered.
	in := &packet.PlayerFog{Stack: []string{server}}
	if out, drop := m.HandleServer(in); out != packet.Packet(in) || drop {
		t.Fatalf("with no fog module on, the server's packet became %+v, drop %v", out, drop)
	}
	steps := []struct {
		id   string
		on   bool
		want []string
	}{
		{"gamelook", true, []string{server, clientpack.FogWater}},
		{"lavaguard", true, []string{server, clientpack.FogWater, clientpack.FogLava}},
		{"gamelook", false, []string{server, clientpack.FogLava}},
		{"gamelook", true, []string{server, clientpack.FogWater, clientpack.FogLava}},
		{"lavaguard", false, []string{server, clientpack.FogWater}},
		{"gamelook", false, []string{server}},
	}
	for _, s := range steps {
		if err := m.SetEnabled(s.id, s.on); err != nil {
			t.Fatal(err)
		}
		if got := lastFog(t, ctx); !slices.Equal(got, s.want) {
			t.Fatalf("%s on=%v: fogs %v, want %v", s.id, s.on, got, s.want)
		}
	}
}

func TestFogIsSentOnlyWhenItChanges(t *testing.T) {
	ctx, w := &fakeCtx{}, testWorld()
	for range 5 {
		if err := w.SetFog(ctx, "a", "x"); err != nil {
			t.Fatal(err)
		}
		if err := w.SetFog(ctx, "b"); err != nil { // never had one
			t.Fatal(err)
		}
	}
	if n := len(sentTo[*packet.PlayerFog](ctx.toClient)); n != 1 {
		t.Fatalf("sent %d fog packets, want 1", n)
	}
	// A new list from the server carries ours along, so nothing more needs sending.
	out := w.passFog(&packet.PlayerFog{Stack: []string{"s"}}).(*packet.PlayerFog)
	if !slices.Equal(out.Stack, []string{"s", "x"}) {
		t.Fatalf("server list became %v", out.Stack)
	}
	_ = w.SetFog(ctx, "a", "x")
	if n := len(sentTo[*packet.PlayerFog](ctx.toClient)); n != 1 {
		t.Fatalf("sent %d fog packets after the server's own, want 1", n)
	}
	// A dimension change clears the game's list: the same fog has to go out again.
	w.passFog(&packet.ChangeDimension{Dimension: packet.DimensionNether})
	_ = w.SetFog(ctx, "a", "x")
	if fogs := sentTo[*packet.PlayerFog](ctx.toClient); len(fogs) != 2 || !slices.Equal(fogs[1].Stack, []string{"s", "x"}) {
		t.Fatalf("after a dimension change the game got %+v", fogs)
	}
}

type brokenCtx struct{ fakeCtx }

func (*brokenCtx) SendToClient(packet.Packet) error { return errors.New("gone") }

func TestFogThatCouldNotBeSentIsTriedAgain(t *testing.T) {
	w := testWorld()
	if err := w.SetFog(&brokenCtx{}, "a", "x"); err == nil {
		t.Fatal("a failed send must be reported")
	}
	ctx := &fakeCtx{}
	if err := w.SetFog(ctx, "a", "x"); err != nil {
		t.Fatal(err)
	}
	if got := lastFog(t, ctx); !slices.Equal(got, []string{"x"}) {
		t.Fatalf("fogs = %v", got)
	}
}
