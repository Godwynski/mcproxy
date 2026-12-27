package hack

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// A walk belongs to the place it started in: a portal or a respawn ends it.
func TestWalkEndsWhenTheGameMovesThePlayer(t *testing.T) {
	to := mgl32.Vec3{500, 80, 500}
	for name, pk := range map[string]packet.Packet{
		"portal":  &packet.ChangeDimension{Dimension: 1, Position: to},
		"respawn": &packet.Respawn{Position: to, State: packet.RespawnStateReadyToSpawn},
	} {
		t.Run(name, func(t *testing.T) {
			e := newPacketMoveEnv(t, blockSet{}.floor(-1, -10, 10, -10, 10), mgl32.Vec3{0.5, 0, 0.5})
			e.cmd(".nudge north 8")
			for range 5 {
				e.step()
			}
			if !e.mod.busy() || !e.mod.pup.engaged {
				t.Fatal("the walk never started")
			}
			e.ctx.toClient = nil
			e.mgr.HandleServer(pk)
			if e.mod.busy() || e.mod.pup.engaged || !e.said("the game moved you") {
				t.Fatalf("busy=%v engaged=%v said=%v", e.mod.busy(), e.mod.pup.engaged, e.ctx.said)
			}
			if e.w.Self.Pos != to || len(sentTo[*packet.MovePlayer](e.ctx.toClient)) != 0 {
				t.Fatalf("pulled back: pos=%v sent=%v", e.w.Self.Pos, e.ctx.toClient)
			}
			e.eye = to
			if p := e.step(); p.Position != to || p.MoveVector != (mgl32.Vec2{}) {
				t.Fatalf("still steering: pos=%v move=%v", p.Position, p.MoveVector)
			}
			// The same packet with no walk going says nothing.
			e.ctx.said = nil
			e.mgr.HandleServer(pk)
			if len(e.ctx.said) != 0 {
				t.Fatalf("said %v with no walk", e.ctx.said)
			}
		})
	}
}
