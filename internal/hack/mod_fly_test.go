package hack

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestFly_DefaultAndServerRewriteAndRestore(t *testing.T) {
	ctx := &fakeCtx{}
	w := testWorld()
	mod := NewFly()
	m := NewManager(ctx, w, "", []Module{mod})
	_ = m.Set("fly", "speed", "0.2")

	// Enabling before seeing a server UpdateAbilities synthesizes one from w.Self.
	if err := m.SetEnabled("fly", true); err != nil {
		t.Fatal(err)
	}
	sent := sentTo[*packet.UpdateAbilities](ctx.toClient)
	if len(sent) != 1 {
		t.Fatalf("expected 1 UpdateAbilities on enable, got %d", len(sent))
	}
	ab := sent[0].AbilityData
	if ab.EntityUniqueID != w.Self.UniqueID || len(ab.Layers) == 0 {
		t.Fatalf("unexpected synthesized AbilityData: %+v", ab)
	}
	wantBits := uint32(protocol.AbilityMayFly | protocol.AbilityFlying)
	if ab.Layers[0].Abilities&wantBits != wantBits || ab.Layers[0].Values&wantBits != wantBits {
		t.Fatalf("expected fly bits set in mask and values: %+v", ab.Layers[0])
	}
	if ab.Layers[0].FlySpeed != 0.2 {
		t.Fatalf("expected FlySpeed 0.2, got %v", ab.Layers[0].FlySpeed)
	}

	// Server sends UpdateAbilities for another entity: untouched.
	other := &packet.UpdateAbilities{
		AbilityData: protocol.AbilityData{
			EntityUniqueID: 999,
			Layers: []protocol.AbilityLayer{{
				Type:      protocol.AbilityLayerTypeBase,
				Abilities: protocol.AbilityBuild,
				Values:    protocol.AbilityBuild,
				FlySpeed:  0.05,
			}},
		},
	}
	outOther, drop := m.HandleServer(other)
	if drop || outOther.(*packet.UpdateAbilities).AbilityData.Layers[0].Abilities&wantBits != 0 {
		t.Fatalf("other player's UpdateAbilities should not be modified")
	}

	// Server sends UpdateAbilities for us: rewritten on wire, original cached.
	srv := &packet.UpdateAbilities{
		AbilityData: protocol.AbilityData{
			EntityUniqueID:    w.Self.UniqueID,
			PlayerPermissions: 1,
			Layers: []protocol.AbilityLayer{{
				Type:      protocol.AbilityLayerTypeBase,
				Abilities: protocol.AbilityBuild | protocol.AbilityMine,
				Values:    protocol.AbilityBuild,
				FlySpeed:  0.05,
				WalkSpeed: 0.1,
			}},
		},
	}
	outSrv, drop := m.HandleServer(srv)
	if drop {
		t.Fatal("UpdateAbilities should not be dropped")
	}
	rewritten := outSrv.(*packet.UpdateAbilities).AbilityData.Layers[0]
	if rewritten.Abilities&wantBits != wantBits || rewritten.Values&wantBits != wantBits || rewritten.FlySpeed != 0.2 {
		t.Fatalf("expected rewritten server abilities with fly bits and speed 0.2, got %+v", rewritten)
	}

	// On disable, resends the original server abilities unchanged.
	_ = m.SetEnabled("fly", false)
	sent = sentTo[*packet.UpdateAbilities](ctx.toClient)
	if len(sent) != 2 {
		t.Fatalf("expected 2 client UpdateAbilities packets (enable + disable), got %d", len(sent))
	}
	restored := sent[1].AbilityData
	if restored.PlayerPermissions != 1 || restored.Layers[0].Abilities != (protocol.AbilityBuild|protocol.AbilityMine) || restored.Layers[0].Values != protocol.AbilityBuild || restored.Layers[0].FlySpeed != 0.05 {
		t.Fatalf("expected original server abilities restored, got %+v", restored)
	}
}
