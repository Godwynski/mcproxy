package hack

import (
	"testing"

	"mcproxy/internal/miner"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestKeysForWorldYaw(t *testing.T) {
	// Live mapping at camera yaw 0: W=+Z(0), A=+X(-90), S=-Z(180), D=-X(90).
	for _, tc := range []struct {
		cam, want float32
		keys      string
	}{
		{0, 0, "W"}, {0, -90, "A"}, {0, 180, "S"}, {0, 90, "D"},
		{90, 90, "W"}, {90, 0, "A"}, {90, 180, "D"}, {90, -90, "S"},
		{-90, 0, "D"}, {180, 0, "S"},
		{0, -45, "AW"}, {0, 45, "DW"}, {2.5, 90, "D"}, // small camera drift still picks the cardinal key
	} {
		if got := keysForWorldYaw(tc.cam, tc.want); got != tc.keys {
			t.Errorf("keysForWorldYaw(cam=%v, want=%v) = %q, want %q", tc.cam, tc.want, got, tc.keys)
		}
	}
}

func TestKeyLateralOffsetSign(t *testing.T) {
	east := miner.Step{Feet: miner.Pos{X: 201, Y: -58, Z: 205}, Dir: miner.Pos{X: 1}}
	// Facing +X the right hand is +Z: z=205.7 is 0.2 right of the centre line.
	if got := keyLateralOffset(200.5, 205.7, east); got < 0.19 || got > 0.21 {
		t.Fatalf("offset = %v, want +0.2", got)
	}
	south := miner.Step{Feet: miner.Pos{X: 200, Y: -58, Z: 206}, Dir: miner.Pos{Z: 1}}
	// Facing +Z the right hand is -X: x=200.3 is 0.2 right.
	if got := keyLateralOffset(200.3, 205.5, south); got < 0.19 || got > 0.21 {
		t.Fatalf("offset = %v, want +0.2", got)
	}
}

func TestMoveKeysCentresOnTurnsAndJumpsOnStepUps(t *testing.T) {
	m := NewDiamondMiner()
	m.inputYaw = 0
	// Live stuck case: arrived going -Z, now turning east (+X) from z=205.7 (0.2 right of centre).
	m.lastDir = miner.Pos{Z: -1}
	m.moveStep, m.hasMoveStep = miner.Step{Feet: miner.Pos{X: 201, Y: -58, Z: 205}, Dir: miner.Pos{X: 1}}, true
	m.inputFeet[0], m.inputFeet[2] = 200.5, 205.7
	// East is A at camera 0; steering left (toward -Z) means 45° between A and S... left of east = -Z.
	if got := m.moveKeys(); got != "AS" {
		t.Fatalf("turn off-centre keys = %q, want AS (east + toward the centre)", got)
	}
	m.inputFeet[2] = 205.52
	if got := m.moveKeys(); got != "A" {
		t.Fatalf("near centre keys = %q, want A", got)
	}
	// Same direction as the last step: walls keep us centred, no diagonal even when off-centre.
	m.lastDir = miner.Pos{X: 1}
	m.inputFeet[2] = 205.75
	if got := m.moveKeys(); got != "A" {
		t.Fatalf("straight corridor keys = %q, want A", got)
	}
	m.moveStep.Kind = miner.Up
	if got := m.moveKeys(); got != "AJ" {
		t.Fatalf("step-up keys = %q, want AJ", got)
	}
}

// In key mode the miner walks a path with a turn without ever rotating the camera.
func TestDiamondMinerKeyModeWalksWithoutTurning(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	if got := NewDiamondMiner().moveMode.Value; got != "packet" {
		t.Fatalf("default move mode = %q, want packet", got)
	}
	env.fillBox(-6, -60, -2, 6, -54, 10, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	ore := miner.Pos{X: 4, Y: -58, Z: 5}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	if handled, err := env.mgr.Command(".miner start"); !handled || err != nil {
		t.Fatalf(".miner start: handled=%v err=%v", handled, err)
	}
	usedKeys := map[string]bool{}
	for i := 0; i < 600 && env.block(ore) != "minecraft:air"; i++ {
		env.step()
		if k := env.walker.Keys(); k != "" {
			usedKeys[k] = true
		}
	}
	if env.block(ore) != "minecraft:air" {
		t.Fatalf("ore not mined in key mode (feet=%+v state=%s keys=%v)", env.feet, env.mod.state, usedKeys)
	}
	if n := len(sentTo[*packet.MovePlayer](env.ctx.toClient)); n != 0 {
		t.Fatalf("key mode sent %d camera packets, want 0 (camera already on a cardinal)", n)
	}
	// Ore is +Z then +X (or the reverse): at camera 0 that is W and A.
	if !usedKeys["W"] || !usedKeys["A"] {
		t.Fatalf("keys used = %v, want W and A", usedKeys)
	}
	if _, err := env.mgr.Command(".miner stop"); err != nil {
		t.Fatal(err)
	}
	if env.walker.Held() || env.walker.Keys() != "" {
		t.Fatalf(".miner stop left keys held: %q", env.walker.Keys())
	}
}

func TestDiamondMinerKeyModeFreeLookAllowsCameraRotation(t *testing.T) {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: -58, Z: 0}, true)
	env.fillBox(-6, -60, -2, 6, -54, 10, "minecraft:deepslate")
	env.setBlock(miner.Pos{X: 0, Y: -57, Z: 0}, "minecraft:air")
	env.setBlock(miner.Pos{X: 0, Y: -58, Z: 0}, "minecraft:air")
	ore := miner.Pos{X: 0, Y: -58, Z: 5}
	env.setBlock(ore, "minecraft:deepslate_diamond_ore")
	if handled, err := env.mgr.Command(".miner start"); !handled || err != nil {
		t.Fatalf(".miner start: handled=%v err=%v", handled, err)
	}
	usedKeys := map[string]bool{}
	for i := 0; i < 600 && env.block(ore) != "minecraft:air"; i++ {
		// Simulate the user freely looking around in all directions while digging.
		env.clientYaw = wrapYaw(float32(i * 7))
		env.step()
		if k := env.walker.Keys(); k != "" {
			usedKeys[k] = true
		}
	}
	if env.block(ore) != "minecraft:air" {
		t.Fatalf("ore not mined during key-mode free look (feet=%+v state=%s keys=%v)", env.feet, env.mod.state, usedKeys)
	}
	if n := len(sentTo[*packet.MovePlayer](env.ctx.toClient)); n != 0 {
		t.Fatalf("key-mode free look sent %d camera-locking MovePlayer packets, want 0", n)
	}
	if len(usedKeys) < 4 {
		t.Fatalf("expected WASD keys to remap across rotating camera yaw, got only %v", usedKeys)
	}
}
