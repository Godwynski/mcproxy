package hack

import (
	"strings"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func mobAt(env *minerTestEnv, rt uint64, typ string, x, y, z float32) {
	spawnMob(env.w, rt, "minecraft:"+typ, mgl32.Vec3{x, y, z})
}

func TestMinerThreatNeedsLineOfSightExceptUpClose(t *testing.T) {
	env, _ := newSupplyEnv(t) // player in a 1x2 pocket at (0,-58,0) inside solid deepslate
	m := env.mod
	mobAt(env, 50, "zombie", 0.5, -58, 6.5) // 6 blocks away behind solid deepslate
	if _, _, ok := m.threatRule(env.w); ok {
		t.Fatalf("a zombie sealed in rock counts as a threat")
	}
	for z := int32(1); z <= 6; z++ { // dig the tunnel open between us
		env.setBlock(miner.Pos{X: 0, Y: -58, Z: z}, "minecraft:air")
		env.setBlock(miner.Pos{X: 0, Y: -57, Z: z}, "minecraft:air")
	}
	if e, r, ok := m.threatRule(env.w); !ok || e.RuntimeID != 50 || r.retreat != minerRetreatCells {
		t.Fatalf("visible zombie at 6: ok=%v rule=%+v", ok, r)
	}
	delete(env.w.Entities, 50)
	mobAt(env, 51, "skeleton", 0.5, -58, 14.5) // beyond the zombie range, inside skeleton range...
	if _, _, ok := m.threatRule(env.w); ok {
		t.Fatalf("skeleton behind rock at z=14 counts as a threat")
	}
	for z := int32(7); z <= 14; z++ {
		env.setBlock(miner.Pos{X: 0, Y: -58, Z: z}, "minecraft:air")
		env.setBlock(miner.Pos{X: 0, Y: -57, Z: z}, "minecraft:air")
	}
	if e, _, ok := m.threatRule(env.w); !ok || e.RuntimeID != 51 {
		t.Fatalf("skeleton with a clear shot at 14 blocks not a threat")
	}
	delete(env.w.Entities, 51)
	mobAt(env, 52, "cave_spider", 2.5, -58, 0.5) // 1.5 blocks away through the wall: close enough to matter
	if _, _, ok := m.threatRule(env.w); !ok {
		t.Fatalf("a mob right next to us behind one block is ignored")
	}
}

func TestMinerStopsEatingAndRetreatsWhenAMobAppears(t *testing.T) {
	env, _ := newSupplyEnv(t)
	env.w.Inventory[4] = item(tBread, 3)
	startMiner(t, env)
	for i := 0; i < 60 && env.feet.Z < 3; i++ {
		env.step()
	}
	env.w.Self.Hunger = 10
	for i := 0; i < 40 && !env.mod.sup.eatStarted; i++ {
		env.step()
	}
	if !env.mod.sup.eatStarted {
		t.Fatalf("never started eating")
	}
	n := len(env.ctx.toServer)
	f := env.feet
	mobAt(env, 60, "zombie", float32(f.X)+0.5, float32(f.Y), float32(f.Z)+2.5) // in the tunnel ahead
	env.setBlock(miner.Pos{X: f.X, Y: f.Y, Z: f.Z + 1}, "minecraft:air")
	env.setBlock(miner.Pos{X: f.X, Y: f.Y + 1, Z: f.Z + 1}, "minecraft:air")
	env.step()
	released := false
	for _, tx := range sentTo[*packet.InventoryTransaction](env.ctx.toServer[n:]) {
		if r, ok := tx.TransactionData.(*protocol.ReleaseItemTransactionData); ok && r.ActionType == protocol.ReleaseItemActionRelease {
			released = true
		}
	}
	if !released || env.mod.sup.eating || env.mod.state != minerStateRetreat {
		t.Fatalf("released=%v eating=%v state=%s, want the eat cancelled and a retreat", released, env.mod.sup.eating, env.mod.state)
	}
}

func TestMinerRetreatsOnDamageAndWaitsUntilQuiet(t *testing.T) {
	env, ore := newSupplyEnv(t)
	startMiner(t, env)
	for i := 0; i < 80 && env.feet.Z < 4; i++ {
		env.step()
	}
	env.w.Self.Health = 17 // hit by something we cannot see
	env.step()
	if env.mod.state != minerStateRetreat {
		t.Fatalf("state %s after taking damage, want retreat", env.mod.state)
	}
	hitAt := env.mod.tickCount
	for env.mod.tickCount-hitAt < minerDamageQuietTicks-5 {
		env.step()
		if env.mod.state == minerStateMining || env.mod.state == minerStateExplore {
			t.Fatalf("resumed %d ticks after damage, want %d quiet ticks", env.mod.tickCount-hitAt, minerDamageQuietTicks)
		}
	}
	for i := 0; i < 600 && env.block(ore) != "minecraft:air"; i++ {
		env.step()
	}
	if env.block(ore) != "minecraft:air" {
		t.Fatalf("never resumed after the quiet period; state=%s reason=%q", env.mod.state, env.mod.pauseReason)
	}
}

func TestMinerSealsTheTunnelBehindItAfterRetreating(t *testing.T) {
	env, _ := newSupplyEnv(t)
	env.w.Inventory[3] = item(tCobbledDsl, 20)
	ore := miner.Pos{X: 0, Y: -58, Z: 9}
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 6}, "minecraft:deepslate")
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	startMiner(t, env)
	for i := 0; i < 400 && env.feet.Z < 6; i++ {
		env.step()
	}
	if env.feet.Z < 6 {
		t.Fatalf("did not tunnel to z=6: %v", env.feet)
	}
	// A cave opens ahead with a zombie in it.
	for z := int32(7); z <= 8; z++ {
		env.setBlock(miner.Pos{X: 0, Y: -58, Z: z}, "minecraft:air")
		env.setBlock(miner.Pos{X: 0, Y: -57, Z: z}, "minecraft:air")
	}
	mobAt(env, 70, "zombie", 0.5, -58, 8.5)

	var placed []miner.Pos
	for i := 0; i < 200 && len(placed) < 2; i++ {
		env.step()
		if d, ok := env.lastInput.ItemInteractionData.Value(); ok && d.ActionType == protocol.UseItemActionClickBlock {
			if d.BlockFace != 1 || env.w.ItemName(d.HeldItem) != "minecraft:cobbled_deepslate" {
				t.Fatalf("click face %d with %s, want the top face with a filler block", d.BlockFace, env.w.ItemName(d.HeldItem))
			}
			p := miner.Pos{X: d.BlockPosition.X(), Y: d.BlockPosition.Y() + 1, Z: d.BlockPosition.Z()}
			env.setBlock(p, "minecraft:cobbled_deepslate") // the server places it
			placed = append(placed, p)
		}
	}
	if len(placed) != 2 || placed[1] != (miner.Pos{X: placed[0].X, Y: placed[0].Y + 1, Z: placed[0].Z}) {
		t.Fatalf("placed %v, want a 2-high wall (feet then head)", placed)
	}
	if placed[0].Z <= env.feet.Z || placed[0].Z >= 8 {
		t.Fatalf("wall at %v with feet %v, want it between us and the zombie", placed[0], env.feet)
	}
	// It does not dig straight back through the wall toward the zombie.
	for i := 0; i < 300; i++ {
		env.step()
		for _, p := range placed {
			if env.isAir(p) {
				t.Fatalf("dug through the seal at %v %d ticks later", p, i)
			}
		}
	}
}

func TestMinerNeverLooksAnEndermanInTheEyes(t *testing.T) {
	env, _ := newSupplyEnv(t)
	for z := int32(1); z <= 12; z++ {
		env.setBlock(miner.Pos{X: 0, Y: -58, Z: z}, "minecraft:air")
		env.setBlock(miner.Pos{X: 0, Y: -57, Z: z}, "minecraft:air")
		env.setBlock(miner.Pos{X: 0, Y: -56, Z: z}, "minecraft:air")
	}
	startMiner(t, env)
	env.step()
	mobAt(env, 80, "enderman", 0.5, -58, 12.5) // far away down a 3-high tunnel, straight ahead
	eye := func() mgl32.Vec3 { return env.lastInput.Position }
	for i := 0; i < 40; i++ {
		env.step()
		p := env.lastInput
		if endermanInGaze(env.w, eye(), lookVector(p.Yaw, p.Pitch)) {
			t.Fatalf("tick %d: looking at the enderman (yaw %.0f pitch %.0f)", i, p.Yaw, p.Pitch)
		}
	}
	if !endermanInGaze(env.w, eye(), mgl32.Vec3{0, 0.08, 1}) {
		t.Fatalf("test setup: a straight look down the tunnel should meet the enderman's eyes")
	}
}

func TestMinerBacksOffWhenLavaFlowsIn(t *testing.T) {
	env, _ := newSupplyEnv(t)
	startMiner(t, env)
	for i := 0; i < 80 && env.feet.Z < 3; i++ {
		env.step()
	}
	f := env.feet
	env.setBlock(miner.Pos{X: f.X, Y: f.Y + 1, Z: f.Z + 1}, "minecraft:flowing_lava") // seeping in ahead
	env.step()
	if env.mod.state != minerStateRetreat {
		t.Fatalf("state %s with lava touching the head cell, want retreat", env.mod.state)
	}
	if !saidContains(env, "lava") {
		t.Fatalf("no chat warning about the lava")
	}
	for i := 0; i < 40; i++ {
		env.step()
	}
	if env.feet.Z >= f.Z {
		t.Fatalf("still at z=%d after backing off from lava at z=%d", env.feet.Z, f.Z+1)
	}
}

func TestMinerBacksOffWhenWaterCoversItsHead(t *testing.T) {
	env, _ := newSupplyEnv(t)
	startMiner(t, env)
	for i := 0; i < 80 && env.feet.Z < 3; i++ {
		env.step()
	}
	f := env.feet
	env.setBlock(miner.Pos{X: f.X, Y: f.Y + 1, Z: f.Z + 1}, "minecraft:water") // beside the head: fine
	env.step()
	if env.mod.state == minerStateRetreat {
		t.Fatalf("retreated from water beside the head")
	}
	env.setBlock(miner.Pos{X: f.X, Y: f.Y + 1, Z: f.Z}, "minecraft:water")
	env.step()
	if env.mod.state != minerStateRetreat {
		t.Fatalf("state %s with water in the head cell, want retreat", env.mod.state)
	}
}

func TestMinerDigsOutGravelThatFallsOnItsHead(t *testing.T) {
	env, _ := newSupplyEnv(t)
	startMiner(t, env)
	for i := 0; i < 80 && env.feet.Z < 2; i++ {
		env.step()
	}
	f := env.feet
	head := miner.Pos{X: f.X, Y: f.Y + 1, Z: f.Z}
	env.setBlock(head, "minecraft:gravel")
	for i := 0; i < 60 && !env.isAir(head); i++ {
		env.step()
	}
	if !env.isAir(head) {
		t.Fatalf("gravel in the head cell never dug out; state=%s", env.mod.state)
	}
	for _, b := range env.broken {
		if b == head {
			return
		}
	}
	t.Fatalf("head cell cleared without the miner breaking it")
}

func TestMinerPausesWhileAnotherPlayerIsNearbyOnlyWhenEnabled(t *testing.T) {
	env, ore := newSupplyEnv(t)
	friend := &Entity{RuntimeID: 90, Type: "minecraft:player", Name: "Friend", IsPlayer: true,
		Pos: mgl32.Vec3{0.5, -58 + EyeHeight, -9.5}}
	env.w.Entities[90] = friend
	startMiner(t, env)
	for i := 0; i < 20; i++ { // off by default: keeps mining
		env.step()
	}
	if env.mod.state == minerStatePaused {
		t.Fatalf("paused for a player with the setting off")
	}
	env.mod.pauseNearPlayer.Value = 16
	env.step()
	if env.mod.state != minerStatePaused || env.mod.pauseReason != minerPausePlayer || !saidContains(env, "Friend is nearby") {
		t.Fatalf("state=%s reason=%q with Friend 10 blocks away", env.mod.state, env.mod.pauseReason)
	}
	at := env.lastInput.Position
	for i := 0; i < 100; i++ {
		env.step()
	}
	if env.lastInput.Position.Sub(at).Len() > 0.3 || env.block(ore) == "minecraft:air" {
		t.Fatalf("kept working while paused for a player")
	}
	if n := len(env.ctx.said); saidCount(env, "is nearby") != 1 {
		t.Fatalf("repeated the nearby message (%d lines said)", n)
	}
	friend.Pos = mgl32.Vec3{0.5, -58, -40} // walked away
	for i := 0; i < 600 && env.block(ore) != "minecraft:air"; i++ {
		env.step()
	}
	if env.block(ore) != "minecraft:air" {
		t.Fatalf("never resumed after the player left; state=%s reason=%q", env.mod.state, env.mod.pauseReason)
	}
}

func saidCount(env *minerTestEnv, s string) int {
	n := 0
	for _, l := range env.ctx.said {
		if strings.Contains(l, s) {
			n++
		}
	}
	return n
}
