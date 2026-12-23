package hack

import (
	"strings"
	"testing"

	"mcproxy/internal/miner"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// newClimbEnv is a flat stone field with an oak tree whose crown hangs 6 to 8 blocks above the ground.
func newClimbEnv(t *testing.T, cobble uint16) *minerTestEnv {
	env := newMinerTestEnv(t, miner.Pos{X: 0, Y: 1, Z: 0}, false)
	env.mod.moveMode.Value = "packet"
	env.packet = true
	env.w.Inventory[4] = item(13, cobble) // cobblestone
	env.fillBox(-8, -4, -8, 12, 0, 12, "minecraft:stone")
	env.fillBox(-8, 1, -8, 12, 20, 12, "minecraft:air")
	env.fillBox(4, 1, 4, 4, 7, 4, "minecraft:oak_log")
	env.fillBox(2, 7, 2, 6, 8, 6, "minecraft:oak_leaves")
	env.fillBox(3, 9, 3, 5, 9, 5, "minecraft:oak_leaves")
	_, _ = env.mgr.Command(".miner area pos1 1 1 1")
	_, _ = env.mgr.Command(".miner area pos2 7 10 7")
	return env
}

// place plays the server's part in a click that places cobblestone, and reports the cell it filled.
func (e *minerTestEnv) place(use *protocol.UseItemTransactionData) (at miner.Pos, placed bool) {
	if use.ActionType != protocol.UseItemActionClickBlock {
		return at, false
	}
	at = miner.Pos{X: use.BlockPosition[0], Y: use.BlockPosition[1], Z: use.BlockPosition[2]}
	switch use.BlockFace {
	case 0:
		at.Y--
	case 1:
		at.Y++
	case 2:
		at.Z--
	case 3:
		at.Z++
	case 4:
		at.X--
	case 5:
		at.X++
	}
	if !e.isAir(at) {
		return at, false
	}
	e.setBlock(at, "minecraft:cobblestone")
	return at, true
}

// runClimb plays the server's part in placing blocks (it refuses them when told to) and returns the
// greatest height the player stood at.
func runClimb(t *testing.T, env *minerTestEnv, refuse bool) (highest int32) {
	t.Helper()
	_, _ = env.mgr.Command(".miner area start")
	for i := 0; i < 30000 && env.mod.state != minerStateHalted; i++ {
		env.step()
		if p, stuck := env.boxInSolid(env.lastEye); stuck {
			t.Fatalf("player inside %+v at step %d", p, i)
		}
		highest = max(highest, env.feet.Y)
		if use, ok := env.lastInput.ItemInteractionData.Value(); ok && !refuse {
			env.place(&use)
		}
	}
	if env.mod.state != minerStateHalted {
		t.Fatalf("never finished: feet=%+v left=%d climb=%+v", env.feet, env.mod.ores.Len(), env.mod.area.climb)
	}
	return highest
}

func TestAreaMineClimbsForTreeTopsAndComesBackDown(t *testing.T) {
	env := newClimbEnv(t, 64)
	highest := runClimb(t, env, false)
	if got := env.lastSaid(); !strings.Contains(got, "area cleared") {
		t.Fatalf("finish message = %q", got)
	}
	if highest < 4 {
		t.Fatalf("highest standing cell y=%d: it never climbed", highest)
	}
	if env.feet.Y > 1 {
		t.Fatalf("left the player up on the pillar at y=%d", env.feet.Y)
	}
	for x := int32(1); x <= 7; x++ {
		for y := int32(1); y <= 10; y++ {
			for z := int32(1); z <= 7; z++ {
				if p := (miner.Pos{X: x, Y: y, Z: z}); !env.isAir(p) {
					t.Errorf("%s left at %v", env.block(p), p)
				}
			}
		}
	}
}

func TestAreaMineNeverClimbsWithoutBlocksOrPermission(t *testing.T) {
	for name, setup := range map[string]func(*minerTestEnv){
		"no filler":      func(e *minerTestEnv) { e.w.Inventory[4] = protocol.ItemInstance{} },
		"fill floor off": func(e *minerTestEnv) { e.mod.areaFillFloor.Value = false },
	} {
		t.Run(name, func(t *testing.T) {
			env := newClimbEnv(t, 64)
			setup(env)
			if highest := runClimb(t, env, false); highest > 2 {
				t.Fatalf("climbed to y=%d", highest)
			}
			if got := env.lastSaid(); !strings.Contains(got, "blocks left (") {
				t.Fatalf("finish message = %q", got)
			}
		})
	}
}

func TestAreaMineGivesUpWhenTheServerRefusesThePillar(t *testing.T) {
	env := newClimbEnv(t, 64)
	runClimb(t, env, true)
	if got := env.lastSaid(); !strings.Contains(got, "blocks left (") {
		t.Fatalf("finish message = %q", got)
	}
	if env.feet.Y != 1 {
		t.Fatalf("stands at y=%d", env.feet.Y)
	}
}

func TestAreaMineStopsClimbingForBlocksItMayNotDig(t *testing.T) {
	env := newClimbEnv(t, 64)
	env.mod.areaPlugFluids.Value = false
	env.fillBox(2, 1, 2, 6, 9, 6, "minecraft:air")
	env.setBlock(miner.Pos{X: 4, Y: 7, Z: 4}, "minecraft:stone")
	env.setBlock(miner.Pos{X: 4, Y: 8, Z: 4}, "minecraft:lava")
	runClimb(t, env, false)
	if n := env.mod.area.climb.tries; n > areaClimbTries+1 {
		t.Fatalf("%d tries for one block under lava", n)
	}
	if got := env.lastSaid(); !strings.Contains(got, "1 block left (stone at 4 7 4)") {
		t.Fatalf("finish message = %q", got)
	}
	if env.block(miner.Pos{X: 4, Y: 7, Z: 4}) != "minecraft:stone" || env.feet.Y != 1 {
		t.Fatalf("dug under lava or stayed up: feet=%+v", env.feet)
	}
}

// Floor laid in a cell the route goes through, or around the feet while hopping up a step, was dug out and laid
// again without end.
func TestAreaMineNeverFillsItsOwnWay(t *testing.T) {
	for _, mode := range []string{"top", "side", "nearest", "bottom", "perimeter"} {
		t.Run(mode, func(t *testing.T) {
			env := newMinerTestEnv(t, miner.Pos{X: 4, Y: 0, Z: 4}, false)
			env.mod.moveMode.Value = "packet"
			env.packet = true
			env.w.Inventory[4] = item(13, 64) // cobblestone
			env.fillBox(-6, -4, -6, 17, 12, 17, "minecraft:deepslate")
			env.fillBox(4, 0, 4, 4, 1, 4, "minecraft:air")
			_, _ = env.mgr.Command(".miner area pos1 0 0 0")
			_, _ = env.mgr.Command(".miner area pos2 11 6 11")
			_, _ = env.mgr.Command(".miner area start " + mode)
			laid, most, sent := 0, 0, 0
			filled := map[miner.Pos]int{}
			place := func(use *protocol.UseItemTransactionData) {
				if at, placed := env.place(use); placed {
					laid++
					filled[at]++
					most = max(most, filled[at])
				}
			}
			for i := 0; i < 20000 && env.mod.state != minerStateHalted; i++ {
				env.step()
				if use, ok := env.lastInput.ItemInteractionData.Value(); ok {
					place(&use)
				}
				for ; sent < len(env.ctx.toServer); sent++ {
					if tx, ok := env.ctx.toServer[sent].(*packet.InventoryTransaction); ok {
						if use, ok := tx.TransactionData.(*protocol.UseItemTransactionData); ok {
							place(use)
						}
					}
				}
			}
			if got := env.lastSaid(); !strings.Contains(got, "area cleared (") {
				t.Fatalf("finish message = %q, %d left, %d laid", got, env.mod.ores.Len(), laid)
			}
			t.Logf("%d blocks dug, %d of them laid by the miner, one cell filled %d times at most", len(env.broken), laid, most)
			if most > 2 || laid > 50 {
				t.Fatalf("laid %d blocks and filled one cell %d times", laid, most)
			}
		})
	}
}

// The player stands on the last of a floating platform, ten blocks above the ground.
func TestAreaMineClimbsDownFromAFloatingLeftover(t *testing.T) {
	for name, tc := range map[string]struct {
		cobble  uint16
		height  int32
		refuse  bool
		cleared bool
	}{
		"hangs blocks under itself":  {cobble: 16, height: 10, cleared: true},
		"drops three without blocks": {height: 3, cleared: true},
		"stays up without blocks":    {height: 10},
		"stays up when refused":      {cobble: 16, height: 10, refuse: true},
		"one more than a safe drop":  {height: 4},
		"four, with a single block":  {cobble: 1, height: 4, cleared: true},
	} {
		t.Run(name, func(t *testing.T) {
			env := newMinerTestEnv(t, miner.Pos{X: 0, Y: tc.height, Z: 0}, false)
			env.mod.moveMode.Value = "packet"
			env.packet = true
			if tc.cobble > 0 {
				env.w.Inventory[4] = item(13, tc.cobble)
			}
			env.fillBox(-6, -4, -6, 6, -1, 6, "minecraft:stone")
			env.fillBox(-6, 0, -6, 6, 16, 6, "minecraft:air")
			env.setBlock(miner.Pos{Y: tc.height - 1}, "minecraft:stone")
			_, _ = env.mgr.Command(".miner area pos1 -2 0 -2")
			_, _ = env.mgr.Command(".miner area pos2 2 12 2")
			_, _ = env.mgr.Command(".miner area start")
			stood, drop := tc.height, int32(0)
			for i := 0; i < 20000 && env.mod.state != minerStateHalted; i++ {
				env.step()
				if use, ok := env.lastInput.ItemInteractionData.Value(); ok && !tc.refuse {
					env.place(&use)
				}
				if env.mod.pup != nil && env.mod.pup.body.onGround {
					drop, stood = max(drop, stood-env.feet.Y), env.feet.Y
				}
			}
			if drop > areaSafeDrop {
				t.Fatalf("fell %d blocks", drop)
			}
			if got := env.lastSaid(); strings.Contains(got, "area cleared (") != tc.cleared || env.mod.state != minerStateHalted {
				t.Fatalf("ended with %q, standing at y=%d", got, env.feet.Y)
			}
			if want := map[bool]int32{true: 0, false: tc.height}[tc.cleared]; env.feet.Y != want {
				t.Fatalf("stands at y=%d, want %d", env.feet.Y, want)
			}
		})
	}
}
