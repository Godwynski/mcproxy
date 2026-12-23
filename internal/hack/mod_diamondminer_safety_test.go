package hack

import (
	"strings"
	"testing"

	"mcproxy/internal/miner"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func minerSafetyWorld() *World {
	w := testWorld()
	w.Self.Pos = mgl32.Vec3{0.5, 1.62, 0.5}
	w.Self.Health = 20
	w.Self.Hunger = 20
	w.ItemNames[100] = "minecraft:diamond_pickaxe"
	w.ItemNames[101] = "minecraft:cooked_beef"
	w.ItemNames[102] = "minecraft:diamond_chestplate"
	w.Inventory[0] = protocol.ItemInstance{StackNetworkID: 1, Stack: protocol.ItemStack{
		ItemType: protocol.ItemType{NetworkID: 100}, Count: 1,
		NBTData: map[string]any{"Damage": int32(10)},
	}}
	w.Inventory[1] = protocol.ItemInstance{StackNetworkID: 2, Stack: protocol.ItemStack{
		ItemType: protocol.ItemType{NetworkID: 101}, Count: 5,
	}}
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if x == 0 && z == 0 && (y == 0 || y == 1) {
			return "minecraft:air", true
		}
		return "minecraft:deepslate", true
	}
	return w
}

func TestDiamondMinerFoodReserveHaltsAndQuits(t *testing.T) {
	w := minerSafetyWorld()
	m := NewDiamondMiner()
	m.syncTest = true
	m.foodReserve.Value = 2
	m.quitOnStop.Value = true
	ctx := &fakeCtx{}
	m.setEnabled(true)
	if err := m.OnEnable(ctx, w); err != nil {
		t.Fatal(err)
	}

	// 3 food is above reserve=2: keeps running.
	w.Inventory[1].Stack.Count = 3
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if m.state == minerStateHalted || len(sentTo[*packet.Disconnect](ctx.toClient)) != 0 {
		t.Fatalf("halted early with 3 food: state=%s disconnects=%d", m.state, len(sentTo[*packet.Disconnect](ctx.toClient)))
	}

	// 2 food hits reserve=2: halts and disconnects.
	w.Inventory[1].Stack.Count = 2
	if err := m.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	if m.state != minerStateHalted {
		t.Fatalf("state = %s, want halted at food reserve", m.state)
	}
	d := sentTo[*packet.Disconnect](ctx.toClient)
	if len(d) != 1 || !strings.Contains(d[0].Message, "low food") {
		t.Fatalf("disconnects = %+v, want low food disconnect", d)
	}
}

func TestDiamondMinerTotemPopLeaves(t *testing.T) {
	w := minerSafetyWorld()
	m := NewDiamondMiner()
	m.syncTest = true
	m.leaveOnTotem.Value = true
	ctx := &fakeCtx{}
	m.setEnabled(true)
	_ = m.OnEnable(ctx, w)

	// Other entity's totem pop is ignored.
	m.OnServerPacket(ctx, w, &packet.ActorEvent{EntityRuntimeID: w.Self.RuntimeID + 99, EventType: packet.ActorEventTalismanActivate})
	if m.state == minerStateHalted || len(sentTo[*packet.Disconnect](ctx.toClient)) != 0 {
		t.Fatal("reacted to another entity's totem pop")
	}

	// Self totem pop halts and disconnects immediately.
	m.OnServerPacket(ctx, w, &packet.ActorEvent{EntityRuntimeID: w.Self.RuntimeID, EventType: packet.ActorEventTalismanActivate})
	if m.state != minerStateHalted {
		t.Fatalf("state = %s, want halted", m.state)
	}
	d := sentTo[*packet.Disconnect](ctx.toClient)
	if len(d) != 1 || !strings.Contains(d[0].Message, "totem popped") {
		t.Fatalf("disconnects = %+v, want totem popped", d)
	}
}

func TestDiamondMinerLowDurabilityLeaves(t *testing.T) {
	t.Run("pickaxe", func(t *testing.T) {
		w := minerSafetyWorld()
		// Diamond pickaxe max durability 1562; Damage 1555 -> 7 left <= pickReserve(20).
		w.Inventory[0].Stack.NBTData["Damage"] = int32(1555)
		m := NewDiamondMiner()
		m.syncTest = true
		m.pickReserve.Value = 20
		m.quitOnStop.Value = true
		ctx := &fakeCtx{}
		m.setEnabled(true)
		_ = m.OnEnable(ctx, w)

		if err := m.OnTick(ctx, w); err != nil {
			t.Fatal(err)
		}
		if m.state != minerStateHalted {
			t.Fatalf("state = %s, want halted", m.state)
		}
		d := sentTo[*packet.Disconnect](ctx.toClient)
		if len(d) != 1 || !strings.Contains(d[0].Message, "pickaxe") {
			t.Fatalf("disconnects = %+v, want pickaxe disconnect", d)
		}
	})

	t.Run("armour", func(t *testing.T) {
		w := minerSafetyWorld()
		// Diamond chestplate max durability 528; Damage 515 -> 13 left <= pickReserve(20).
		w.Armour = []protocol.ItemInstance{{
			StackNetworkID: 3,
			Stack: protocol.ItemStack{
				ItemType: protocol.ItemType{NetworkID: 102}, Count: 1,
				NBTData: map[string]any{"Damage": int32(515)},
			},
		}}
		m := NewDiamondMiner()
		m.syncTest = true
		m.pickReserve.Value = 20
		m.quitOnStop.Value = true
		ctx := &fakeCtx{}
		m.setEnabled(true)
		_ = m.OnEnable(ctx, w)

		if err := m.OnTick(ctx, w); err != nil {
			t.Fatal(err)
		}
		if m.state != minerStateHalted {
			t.Fatalf("state = %s, want halted", m.state)
		}
		d := sentTo[*packet.Disconnect](ctx.toClient)
		if len(d) != 1 || !strings.Contains(d[0].Message, "armour durability") {
			t.Fatalf("disconnects = %+v, want armour durability disconnect", d)
		}
	})
}

func TestDiamondMinerTunnelOnlyShellOreSkipsCaveWall(t *testing.T) {
	w := minerSafetyWorld()
	// Wall ore at (1,0,0) backed by cave air at (2,0,0); wall ore at (-1,0,0) backed by solid deepslate.
	w.BlockAt = func(x, y, z int32) (string, bool) {
		switch {
		case x == 0 && z == 0 && (y == 0 || y == 1):
			return "minecraft:air", true
		case x == 1 && y == 0 && z == 0:
			return "minecraft:deepslate_diamond_ore", true
		case x == 2 && y == 0 && z == 0:
			return "minecraft:air", true // cave behind the ore!
		case x == -1 && y == 0 && z == 0:
			return "minecraft:deepslate_diamond_ore", true
		default:
			return "minecraft:deepslate", true
		}
	}
	m := NewDiamondMiner()
	m.tunnelOnly.Value = true
	m.resetRun(w)
	m.enqueueShellOres(w, miner.Pos{X: 0, Y: 0, Z: 0}, w.Self.Pos)

	if len(m.shellQueue) != 1 || m.shellQueue[0] != (miner.Pos{X: -1, Y: 0, Z: 0}) {
		t.Fatalf("shellQueue = %+v, want only solid-backed ore at (-1,0,0)", m.shellQueue)
	}
}

func TestDiamondMinerOreConfirmRetriesAndWaitsForPickup(t *testing.T) {
	w := minerSafetyWorld()
	oreBroken := false
	orePos := miner.Pos{X: -1, Y: 0, Z: 0}
	w.BlockAt = func(x, y, z int32) (string, bool) {
		switch {
		case x == 0 && z == 0 && (y == 0 || y == 1):
			return "minecraft:air", true
		case x == orePos.X && y == orePos.Y && z == orePos.Z:
			if oreBroken {
				return "minecraft:air", true
			}
			return "minecraft:deepslate_diamond_ore", true
		default:
			return "minecraft:deepslate", true
		}
	}

	w.PickedUp = map[string]int{}
	m := NewDiamondMiner()
	m.syncTest = true
	m.confirmOre.Value = true
	m.moveMode.Value = "touch" // use onClientInput directly with PlayerAuthInput
	ctx := &fakeCtx{}
	m.setEnabled(true)
	_ = m.OnEnable(ctx, w)
	m.shellQueue = []miner.Pos{orePos}

	// Simulate breaker finishing while server has NOT broken the ore yet.
	m.breakingShell = true
	m.breakSlot = 0
	m.breakTool = "minecraft:diamond_pickaxe"
	inp := &packet.PlayerAuthInput{Position: w.Self.Pos}
	m.breaker.start(inp, protocol.BlockPos{orePos.X, orePos.Y, orePos.Z}, 5, 1)
	m.breaker.ticksRemaining = 1

	m.onClientInput(ctx, w, inp)

	if !m.oreConfirm.active || len(m.shellQueue) != 1 {
		t.Fatalf("expected oreConfirm active and ore kept in shellQueue, got active=%v queue=%+v", m.oreConfirm.active, m.shellQueue)
	}

	// Advance through confirm wait while server still reports ore -> should retry breaking.
	for i := 0; i < minerOreConfirmTicks; i++ {
		m.onClientInput(ctx, w, inp)
	}
	if !m.breaker.active || m.oreConfirm.retries != 1 {
		t.Fatalf("expected retry break after unconfirmed ore, breaker=%v retries=%d", m.breaker.active, m.oreConfirm.retries)
	}

	// Now finish the retry and have the server confirm the ore turned to air.
	m.breaker.ticksRemaining = 1
	m.onClientInput(ctx, w, inp)
	oreBroken = true
	m.onClientInput(ctx, w, inp)

	if m.oreConfirm.active || !m.orePickup.active || len(m.shellQueue) != 0 {
		t.Fatalf("expected confirmed break + pickup window, confirm=%v pickup=%v queue=%+v", m.oreConfirm.active, m.orePickup.active, m.shellQueue)
	}

	// Pickup completes immediately once diamond is picked up.
	w.PickedUp["minecraft:diamond"]++
	m.onClientInput(ctx, w, inp)
	if m.orePickup.active {
		t.Fatal("expected pickup window to close after diamond pickup")
	}
}

// The server breaks a block by its own clock, which can run a tick ahead of the miner's.
func TestDiamondMinerCountsAndCollectsWhatTheServerBreaksFirst(t *testing.T) {
	for _, tc := range []struct {
		block  string
		pickup bool
	}{{"minecraft:deepslate_diamond_ore", true}, {"minecraft:tuff", false}} {
		w := minerSafetyWorld()
		target, broken := miner.Pos{X: -1, Y: 0, Z: 0}, false
		w.BlockAt = func(x, y, z int32) (string, bool) {
			switch {
			case x == 0 && z == 0 && (y == 0 || y == 1), broken && target == miner.Pos{X: x, Y: y, Z: z}:
				return "minecraft:air", true
			case target == miner.Pos{X: x, Y: y, Z: z}:
				return tc.block, true
			}
			return "minecraft:deepslate", true
		}
		w.PickedUp = map[string]int{}
		m := NewDiamondMiner()
		m.syncTest = true
		m.confirmOre.Value = true
		m.moveMode.Value = "touch"
		ctx := &fakeCtx{}
		m.setEnabled(true)
		_ = m.OnEnable(ctx, w)
		inp := &packet.PlayerAuthInput{Position: w.Self.Pos}
		m.shellQueue, m.breakingShell = []miner.Pos{target}, true
		m.startBreakCell(ctx, w, inp, target, tc.block, miner.Classify(tc.block))
		if !m.breaker.active || m.breaker.ticksRemaining < 2 {
			t.Fatalf("%s: break did not start: %+v", tc.block, m.breaker)
		}
		broken = true
		m.onClientInput(ctx, w, inp)
		m.onClientInput(ctx, w, inp)
		if m.blocksBroken != 1 || m.orePickup.active != tc.pickup {
			t.Errorf("%s: counted %d, waits for the drop %v; want 1 and %v", tc.block, m.blocksBroken, m.orePickup.active, tc.pickup)
		}
	}
}

func TestDiamondMinerKeepRunningAutoRecovers(t *testing.T) {
	w := minerSafetyWorld()
	m := NewDiamondMiner()
	m.syncTest = true
	m.keepRunning.Value = true
	m.quitOnStop.Value = true
	m.foodReserve.Value = 2
	ctx := &fakeCtx{}
	m.setEnabled(true)
	_ = m.OnEnable(ctx, w)
	m.exploreDir = miner.Pos{X: 1, Z: 0}

	// Trigger watchdog past minerMaxConsecutiveFails: must auto-recover, NOT halt or quit.
	m.consecutiveFailures = minerMaxConsecutiveFails - 1
	m.tickCount = minerWatchdogTicks + 1
	m.lastProgressTick = 0
	m.checkWatchdog(ctx, w)

	if m.state == minerStateHalted || len(sentTo[*packet.Disconnect](ctx.toClient)) != 0 {
		t.Fatalf("keepRunning should auto-recover on watchdog, not halt/quit: state=%s disconnects=%d", m.state, len(sentTo[*packet.Disconnect](ctx.toClient)))
	}
	if m.consecutiveFailures != 0 || m.exploreDir == (miner.Pos{X: 1, Z: 0}) {
		t.Fatalf("expected reset failures and rotated exploreDir, got fails=%d dir=%+v", m.consecutiveFailures, m.exploreDir)
	}

	// Real stop reason (low food) MUST still halt and disconnect even with keepRunning=true.
	w.Inventory[1].Stack.Count = 2
	_ = m.OnTick(ctx, w)
	if m.state != minerStateHalted || len(sentTo[*packet.Disconnect](ctx.toClient)) != 1 {
		t.Fatalf("low food must still halt and disconnect with keepRunning=true: state=%s disconnects=%d", m.state, len(sentTo[*packet.Disconnect](ctx.toClient)))
	}
}

func TestDiamondMinerCoveredExploreBypassesCave(t *testing.T) {
	w := minerSafetyWorld()
	// Wide cave directly ahead at x=2..20, z=-1..1; solid rock to the sides (z <= -3 or z >= 3).
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if x == 0 && z == 0 && (y == 0 || y == 1) {
			return "minecraft:air", true
		}
		if x >= 2 && x <= 20 && z >= -1 && z <= 1 && (y == 0 || y == 1) {
			return "minecraft:air", true
		}
		return "minecraft:deepslate", true
	}
	opts := miner.DefaultOptions()
	opts.CoveredTunnel = true
	req := minerPlanRequest{
		gen:       1,
		kind:      minerPlanExplore,
		start:     miner.Pos{X: 0, Y: 0, Z: 0},
		startDir:  miner.Pos{X: 1, Z: 0},
		goal:      miner.Pos{X: 16, Y: 0, Z: 0},
		targetY:   0,
		opts:      opts,
		blockAt:   w.BlockAt,
		snapWorld: snapshotWorldForTiming(w, w.Inventory[0], w.Inventory[0]),
		effPick:   w.Inventory[0],
	}
	res := executePlanRequest(req)
	if !res.ok || len(res.plan.Steps) == 0 {
		t.Fatalf("expected covered explore to bypass cave laterally, got ok=%v failure=%v", res.ok, res.failure)
	}
	for _, s := range res.plan.Steps {
		if s.Feet.X >= 2 && s.Feet.X <= 20 && s.Feet.Z >= -2 && s.Feet.Z <= 2 {
			t.Fatalf("explore bypass entered or opened into cave at %v", s.Feet)
		}
	}
}

func TestDiamondMinerDropsSilkTouchDeepslateAndStone(t *testing.T) {
	w := minerSafetyWorld()
	w.ItemNames[103] = "minecraft:deepslate"
	w.ItemNames[104] = "minecraft:stone"
	w.Inventory[9] = protocol.ItemInstance{StackNetworkID: 10, Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 103}, Count: 64}}
	w.Inventory[10] = protocol.ItemInstance{StackNetworkID: 11, Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 103}, Count: 64}}
	w.Inventory[11] = protocol.ItemInstance{StackNetworkID: 12, Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: 104}, Count: 32}}

	slot, ok := minerJunkSlotWith(w, false)
	if !ok || (slot != 9 && slot != 10) {
		t.Fatalf("expected full Silk-Touch deepslate stack to be selected as junk, got slot=%d ok=%v", slot, ok)
	}
}

func TestDiamondMinerSilkTouchOnOreSelectsSilkPick(t *testing.T) {
	w := minerSafetyWorld()
	// Slot 0: Fortune III diamond pickaxe; Slot 5: Silk Touch diamond pickaxe.
	w.Inventory[0] = protocol.ItemInstance{StackNetworkID: 1, Stack: protocol.ItemStack{
		ItemType: protocol.ItemType{NetworkID: 100}, Count: 1,
		NBTData: map[string]any{"ench": []any{map[string]any{"id": int16(enchantFortune), "lvl": int16(3)}}},
	}}
	w.Inventory[5] = protocol.ItemInstance{StackNetworkID: 6, Stack: protocol.ItemStack{
		ItemType: protocol.ItemType{NetworkID: 100}, Count: 1,
		NBTData: map[string]any{"ench": []any{map[string]any{"id": int16(enchantSilkTouch), "lvl": int16(1)}}},
	}}

	m := NewDiamondMiner()
	m.silkTouchOnOre.Value = true
	slot, ok := m.pickSlot(w, true)
	if !ok || slot != 5 {
		t.Fatalf("pickSlot(forOre=true) with silkTouchOnOre = (%d, %v), want (5, true)", slot, ok)
	}
}

func TestQuitOnStopDoesNotDisconnectWhenAreaFinishes(t *testing.T) {
	for _, tc := range []struct {
		reason string
		quit   bool
	}{
		{"area cleared (42 blocks mined)", false},
		{"area done as far as loaded: 3 cells were not loaded; walk closer and run .miner area start again", false},
		{"area done: 2 blocks left that are unsafe or unreachable (next to lava/water, under gravel, or out of reach)", false},
		{"stopped", false},
		{"low health: 4 of 20, and Min Health is 6", true},
		{"inventory full", true},
	} {
		w := minerSafetyWorld()
		m := NewDiamondMiner()
		m.quitOnStop.Value = true
		ctx := &fakeCtx{}
		m.state = minerStateMining
		m.halt(ctx, w, tc.reason)
		if m.state != minerStateHalted {
			t.Fatalf("%q: state=%s, want halted", tc.reason, m.state)
		}
		if got := len(sentTo[*packet.Disconnect](ctx.toClient)) == 1; got != tc.quit {
			t.Fatalf("%q: disconnected=%v, want %v", tc.reason, got, tc.quit)
		}
	}
}
