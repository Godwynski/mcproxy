package hack

import (
	"errors"
	"strings"
	"testing"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// walkBuild runs a full-auto job for one block at x=12, too far to place from the start. The client
// itself never moves (as with no MuMu, or a menu open); the server places what it is told to.
func walkBuild(t *testing.T, setup func(*World, *builderWorldGrid, *AutoBuilder), ticks int) (*AutoBuilder, *fakeCtx, []mgl32.Vec3) {
	t.Helper()
	w, grid := builderTestWorld()
	w.BlockAt = func(x, y, z int32) (string, bool) {
		id, _ := w.BlockIDAt(x, y, z)
		return xray.BlockName(id)
	}
	ctx := &fakeCtx{}
	config := DefaultBuilderConfig()
	config.Anchor, config.Mode = mcstructure.Pos{X: 12, Y: 64}, "automatic"
	b := fixtureManagedBuilder(w, config)
	m := NewManager(ctx, w, "", []Module{b})
	w.Inventory[0] = item(10, 3)
	for x := int32(-2); x <= 14; x++ {
		for z := int32(-2); z <= 2; z++ {
			grid.set(x, 63, z, "minecraft:stone", nil)
		}
	}
	setup(w, grid, b)
	client := w.Self.Pos
	var sent []mgl32.Vec3
	for tick := uint64(1); tick <= uint64(ticks) && b.job.State == "running"; tick++ {
		w.Self.Tick, w.Self.OnGround = tick, true
		ctx.toClient = nil
		_ = b.OnTick(ctx, w)
		out, _ := m.HandleClient(authInput(client, tick))
		b.sessionClose()
		p := out.(*packet.PlayerAuthInput)
		sent = append(sent, p.Position)
		for _, mv := range sentTo[*packet.MovePlayer](ctx.toClient) {
			client = mv.Position
		}
		if use, ok := p.ItemInteractionData.Value(); ok && use.ActionType == protocol.UseItemActionClickBlock {
			rid := grid.set(12, 64, 0, "minecraft:cobblestone", nil)
			m.HandleServer(&packet.UpdateBlock{Position: protocol.BlockPos{12, 64, 0}, NewBlockRuntimeID: rid})
		}
	}
	return b, ctx, sent
}

func builderJump(sent []mgl32.Vec3) (far float32) {
	for i := 1; i < len(sent); i++ {
		far = max(far, sent[i].Sub(sent[i-1]).Len())
	}
	return far
}

func TestAutoBuildWalksWhereKeysCannot(t *testing.T) {
	for name, setup := range map[string]func(*World, *builderWorldGrid, *AutoBuilder){
		"no MuMu": func(*World, *builderWorldGrid, *AutoBuilder) {},
		"MuMu takes no keys": func(_ *World, _ *builderWorldGrid, b *AutoBuilder) {
			b.SetWalker(&builderTestWalker{requests: make(chan WalkRequest, 1000), err: errors.New("Start MuMu, then try again.")})
		},
		"the keys do not move the player": func(_ *World, _ *builderWorldGrid, b *AutoBuilder) {
			b.SetWalker(&builderTestWalker{requests: make(chan WalkRequest, 1000)})
		},
	} {
		t.Run(name, func(t *testing.T) {
			b, ctx, sent := walkBuild(t, setup, 600)
			if b.placedCount != 1 {
				t.Fatalf("placed %d; %q; events %v; at %v", b.placedCount, b.activity, b.events, sent[len(sent)-1])
			}
			if far := builderJump(sent); far > 0.3 {
				t.Fatalf("the server saw a jump of %.2f blocks", far)
			}
			told := strings.Contains(strings.Join(ctx.said, "\n"), "Walking by packets instead")
			if told != (name != "no MuMu") {
				t.Fatalf("said %v", ctx.said)
			}
		})
	}
}

func TestAutoBuildPausesWhenItCannotGetThere(t *testing.T) {
	b, ctx, _ := walkBuild(t, func(w *World, _ *builderWorldGrid, _ *AutoBuilder) {
		w.Self.MoveSpeed = 0.0011 // held in place (Slowness)
	}, 2000)
	if b.job.State != "paused" || !strings.Contains(b.activity, "cannot walk to") {
		t.Fatalf("state %q activity %q", b.job.State, b.activity)
	}
	if !strings.Contains(strings.Join(ctx.said, "\n"), "AutoBuild stopped: cannot walk to") {
		t.Fatalf("said %v", ctx.said)
	}
}

// walkingBuilder stops walkBuild's job in the middle of its walk.
func walkingBuilder(t *testing.T) (*AutoBuilder, *World, *Manager) {
	t.Helper()
	var w *World
	b, _, _ := walkBuild(t, func(world *World, _ *builderWorldGrid, _ *AutoBuilder) { w = world }, 12)
	if !b.navigator.pup.engaged || !w.Self.MovingByOther(0) {
		t.Fatalf("not walking after 12 ticks: %q", b.activity)
	}
	return b, w, b.mgr
}

func TestAutoBuildHandsBackWhereItStopped(t *testing.T) {
	b, w, _ := walkingBuilder(t)
	at, ctx := b.navigator.pup.eye(), &fakeCtx{}
	if err := b.OnDisable(ctx, w); err != nil {
		t.Fatal(err)
	}
	moves := sentTo[*packet.MovePlayer](ctx.toClient)
	if len(moves) != 1 || moves[0].Position != at || b.navigator.pup.engaged || w.Self.Moving() {
		t.Fatalf("moves %+v, want the client at %v", moves, at)
	}
}

func TestAutoBuildStopsWalkingWhenTheServerMovesThePlayer(t *testing.T) {
	for name, pk := range map[string]packet.Packet{
		"teleport":         &packet.MovePlayer{EntityRuntimeID: 1, Position: mgl32.Vec3{40.5, 80, 40.5}, Mode: packet.MoveModeTeleport},
		"respawn":          &packet.Respawn{EntityRuntimeID: 1, State: packet.RespawnStateReadyToSpawn, Position: mgl32.Vec3{40.5, 80, 40.5}},
		"dimension change": &packet.ChangeDimension{Dimension: packet.DimensionNether, Position: mgl32.Vec3{40.5, 80, 40.5}},
	} {
		t.Run(name, func(t *testing.T) {
			b, w, m := walkingBuilder(t)
			m.HandleServer(pk)
			if len(b.navigator.route) != 0 {
				t.Fatal("still following the old route")
			}
			out, _ := m.HandleClient(authInput(mgl32.Vec3{40.5, 80, 40.5}, 13))
			if got := out.(*packet.PlayerAuthInput).Position; got.Sub(mgl32.Vec3{40.5, 80, 40.5}).Len() > 0.5 {
				t.Fatalf("sent %v after the server put the player at 40.5 80 40.5", got)
			}
			if w.Self.Moving() || b.navigator.pup.engaged {
				t.Fatal("still owns the player's movement")
			}
		})
	}
}
