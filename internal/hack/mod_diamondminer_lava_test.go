package hack

import (
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/miner"
)

// newLavaOreEnv is a packet-mode miner with an ore 6 blocks south and a block stack in hotbar slot 3.
func newLavaOreEnv(t *testing.T) (*minerTestEnv, miner.Pos) {
	t.Helper()
	env, ore := newSupplyEnv(t)
	env.w.Inventory[3] = item(tCobbledDsl, 20)
	return env, ore
}

// faceDir is the unit offset from a clicked block to where a block placed on that face lands.
func faceDir(face int32) miner.Pos {
	return [6]miner.Pos{{Y: -1}, {Y: 1}, {Z: -1}, {Z: 1}, {X: -1}, {X: 1}}[face]
}

// runPlugging steps the miner until the ore breaks (or n ticks). When place is true the fake server puts
// the block where each ClickBlock lands. It fails if a block is broken while lava touches it.
func runPlugging(t *testing.T, env *minerTestEnv, ore miner.Pos, n int, place bool) (clicks []protocol.UseItemTransactionData) {
	t.Helper()
	for i := 0; i < n && env.block(ore) != "minecraft:air"; i++ {
		lavaBefore := map[miner.Pos]bool{}
		env.mu.RLock()
		for p, b := range env.blocks {
			if isLava(b) {
				lavaBefore[p] = true
			}
		}
		env.mu.RUnlock()
		broken := len(env.broken)
		env.step()
		for _, bp := range env.broken[broken:] {
			for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
				if lavaBefore[miner.Pos{X: bp.X + d.X, Y: bp.Y + d.Y, Z: bp.Z + d.Z}] {
					t.Fatalf("broke %v while lava touched it", bp)
				}
			}
		}
		if d, ok := env.lastInput.ItemInteractionData.Value(); ok && d.ActionType == protocol.UseItemActionClickBlock {
			clicks = append(clicks, d)
			if place {
				f := faceDir(d.BlockFace)
				env.setBlock(miner.Pos{X: d.BlockPosition.X() + f.X, Y: d.BlockPosition.Y() + f.Y, Z: d.BlockPosition.Z() + f.Z}, "minecraft:cobbled_deepslate")
			}
		}
	}
	return clicks
}

func TestMinerPlugsLavaBesideAnOreThenMinesIt(t *testing.T) {
	env, ore := newLavaOreEnv(t)
	lava := miner.Pos{X: ore.X + 1, Y: ore.Y, Z: ore.Z}
	env.setBlock(lava, "minecraft:lava")

	startMiner(t, env)
	clicks := runPlugging(t, env, ore, 800, true)
	if env.block(ore) != "minecraft:air" {
		t.Fatalf("ore beside plug-able lava was not mined; feet=%v state=%s reason=%q", env.feet, env.mod.state, env.mod.pauseReason)
	}
	if len(clicks) != 1 {
		t.Fatalf("placed %d blocks, want exactly one plug", len(clicks))
	}
	if got := env.block(lava); got != "minecraft:cobbled_deepslate" {
		t.Fatalf("lava cell is %q, want the plug block", got)
	}
	if name := env.w.ItemName(clicks[0].HeldItem); name != "minecraft:cobbled_deepslate" {
		t.Fatalf("plugged with %q, want a filler block", name)
	}
}

func TestMinerSkipsOresItCannotSafelyPlug(t *testing.T) {
	cases := []struct {
		name  string
		setup func(env *minerTestEnv, ore miner.Pos)
	}{
		{"lava above", func(env *minerTestEnv, ore miner.Pos) {
			env.setBlock(miner.Pos{X: ore.X + 1, Y: ore.Y + 2, Z: ore.Z}, "minecraft:lava")
			env.setBlock(miner.Pos{X: ore.X + 1, Y: ore.Y, Z: ore.Z}, "minecraft:lava")
		}},
		{"lava under", func(env *minerTestEnv, ore miner.Pos) {
			env.setBlock(miner.Pos{X: ore.X, Y: ore.Y - 1, Z: ore.Z}, "minecraft:lava")
		}},
		{"flowing lava", func(env *minerTestEnv, ore miner.Pos) {
			env.setBlock(miner.Pos{X: ore.X + 1, Y: ore.Y, Z: ore.Z}, "minecraft:flowing_lava")
		}},
		{"too much lava", func(env *minerTestEnv, ore miner.Pos) {
			for x := int32(1); x <= 2; x++ {
				for y := int32(0); y <= 1; y++ {
					env.setBlock(miner.Pos{X: ore.X + x, Y: ore.Y + y, Z: ore.Z}, "minecraft:lava")
				}
			}
		}},
		{"no blocks", func(env *minerTestEnv, ore miner.Pos) {
			env.w.Inventory[3] = protocol.ItemInstance{}
			env.setBlock(miner.Pos{X: ore.X + 1, Y: ore.Y, Z: ore.Z}, "minecraft:lava")
		}},
		{"setting off", func(env *minerTestEnv, ore miner.Pos) {
			env.mod.plugLava.Value = false
			env.setBlock(miner.Pos{X: ore.X + 1, Y: ore.Y, Z: ore.Z}, "minecraft:lava")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, ore := newLavaOreEnv(t)
			tc.setup(env, ore)
			startMiner(t, env)
			clicks := runPlugging(t, env, ore, 300, true)
			if env.block(ore) == "minecraft:air" {
				t.Fatalf("mined an ore it could not safely plug")
			}
			if len(clicks) != 0 {
				t.Fatalf("placed %d blocks, want none", len(clicks))
			}
		})
	}
}

func TestMinerGivesUpAnOreWhenThePlugIsNotPlaced(t *testing.T) {
	env, ore := newLavaOreEnv(t)
	lava := miner.Pos{X: ore.X + 1, Y: ore.Y, Z: ore.Z}
	env.setBlock(lava, "minecraft:lava")

	startMiner(t, env)
	clicks := runPlugging(t, env, ore, 600, false) // the server never places the block
	if len(clicks) == 0 {
		t.Fatalf("never tried to plug the lava")
	}
	if env.block(ore) == "minecraft:air" {
		t.Fatalf("mined the ore with its lava still open")
	}
	if !env.mod.noPlug[ore] {
		t.Fatalf("ore not marked as un-pluggable after the plug failed")
	}
	if saidCount(env, "skipping diamond ore") == 0 {
		t.Fatalf("did not tell the player why the ore was skipped")
	}
	if len(clicks) > 2 {
		t.Fatalf("kept clicking (%d) after the plug failed", len(clicks))
	}
}

func TestMinerPullsAPlugBlockIntoTheHotbar(t *testing.T) {
	env, ore := newSupplyEnv(t)
	env.w.Inventory[20] = item(tCobbledDsl, 20) // main inventory only
	env.setBlock(miner.Pos{X: ore.X + 1, Y: ore.Y, Z: ore.Z}, "minecraft:lava")
	startMiner(t, env)
	for i := 0; i < 400 && minerSealSlot(env.w) < 0; i++ {
		stepCollect(env)
	}
	if minerSealSlot(env.w) < 0 {
		t.Fatalf("never moved the block stack into the hotbar; state=%s reason=%q", env.mod.state, env.mod.pauseReason)
	}
}

func TestMinerThrowsFullStoneStacksEarly(t *testing.T) {
	env, _ := newSupplyEnv(t)
	env.w.ItemNames[68] = "minecraft:tuff"
	env.w.Inventory[12] = item(68, 64)            // full junk stack: thrown although the inventory is mostly empty
	env.w.Inventory[13] = item(tCobbledDsl, 64)   // the only filler stack: kept for plugging lava
	env.w.Inventory[14] = item(tCobbledDsl-1, 64) // not a stone block (iron pick id): kept
	startMiner(t, env)
	var dropped []uint32
	for i := 0; i < 400; i++ {
		for _, r := range stackRequests(stepCollect(env)) {
			if d, ok := r.Actions[0].(*protocol.DropStackRequestAction); ok {
				dropped = append(dropped, uint32(d.Source.Slot))
				respond(env, &packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: protocol.ItemStackResponseStatusOK, RequestID: r.RequestID}}})
			}
		}
	}
	if len(dropped) != 1 || dropped[0] != 12 {
		t.Fatalf("dropped slots %v, want only the full tuff stack (slot 12)", dropped)
	}
	if got := env.mod.statusLine(env.w); strings.Contains(got, "junk") {
		t.Fatalf("done dropping, but the status says %q", got)
	}
}

func TestMinerFullStoneSlotRules(t *testing.T) {
	w := testWorld()
	registerSupplyItems(w)
	w.ItemNames[68] = "minecraft:tuff"
	w.Inventory[2] = item(68, 63)
	if _, ok := minerFullStoneSlot(w); ok {
		t.Fatalf("threw a stack that is not full")
	}
	w.Inventory[2] = item(68, 64)
	w.Self.HeldSlot = 2
	if _, ok := minerFullStoneSlot(w); ok {
		t.Fatalf("threw the held stack")
	}
	w.Inventory[20] = item(68, 64)
	if s, ok := minerFullStoneSlot(w); !ok || s != 20 {
		t.Fatalf("slot %d ok=%v, want main-inventory slot 20", s, ok)
	}
}
