package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// A module turned off in the middle of a block owes the server one abort, on the player's next input.
// Without it the block stays cracked there; in a PlayerAction packet of its own, BDS kicks the player.
func TestTurningADiggingModuleOffAbortsTheBlock(t *testing.T) {
	for _, mod := range []Module{NewAutoBuilder(), NewAutoTunnel(), NewDiamondMiner(), NewSurface(), NewTreeChop(), NewVeinMiner()} {
		t.Run(mod.ID(), func(t *testing.T) {
			ctx, w := &fakeCtx{}, NewWorld(minecraft.GameData{})
			m := NewManager(ctx, w, "", []Module{mod})
			d, ok := mod.(digger)
			if !ok {
				t.Fatal("does not say what it is digging")
			}
			mod.(interface{ setEnabled(bool) }).setEnabled(true)
			pos := protocol.BlockPos{3, 64, 5}
			d.digging().start(authInput(w.Self.Pos, 1), pos, 20, 4)
			if err := m.SetEnabled(mod.ID(), false); err != nil {
				t.Fatal(err)
			}
			if n := len(sentTo[*packet.PlayerAction](ctx.toServer)); n != 0 {
				t.Fatalf("sent %d PlayerAction packets: the server kicks for that", n)
			}
			if _, drop := m.HandleClient(&packet.Animate{}); drop {
				t.Fatal("swallowed an unrelated packet")
			}
			for tick, want := range []int{1, 0} {
				out, _ := m.HandleClient(authInput(w.Self.Pos, uint64(tick+2)))
				actions, _ := out.(*packet.PlayerAuthInput).BlockActions.Value()
				if len(actions) != want {
					t.Fatalf("input %d carries %+v, want %d actions", tick, actions, want)
				}
				if want == 1 && (actions[0].Action != protocol.PlayerActionAbortBreak || actions[0].BlockPos != pos || actions[0].Face != 4) {
					t.Fatalf("sent %+v, want the abort at %v", actions[0], pos)
				}
			}
		})
	}
}
