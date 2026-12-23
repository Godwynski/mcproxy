package hack

import (
	"testing"

	"mcproxy/internal/mcstructure"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func fixtureManagedBuilder(w *World, config BuilderConfig) *AutoBuilder {
	b := NewAutoBuilder()
	bp := &mcstructure.Structure{Size: [3]int32{1, 1, 1}, Blocks: []mcstructure.Block{
		{Name: "minecraft:cobblestone", ItemName: "minecraft:cobblestone"},
	}}
	b.installJob(&builderJob{Config: config, State: "running"}, bp.Transform("test", config.Anchor, 0, "none"), bp)
	b.activateJob(w)
	return b
}

func TestAutoBuilderRestocksOnlyDesignatedStorageAndWaitsForAcknowledgment(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	config := DefaultBuilderConfig()
	config.Anchor = mcstructure.Pos{X: 2, Y: 64}
	config.Mode, config.Material = "automatic", "storage"
	config.Storage = []mcstructure.Pos{{X: 1, Y: 64, Z: 2}}
	b := fixtureManagedBuilder(w, config)
	manager := NewManager(ctx, w, "", []Module{b})
	grid.set(2, 63, 0, "minecraft:stone", nil)
	allowed := protocol.BlockPos{1, 64, 2}
	other := protocol.BlockPos{0, 64, 2}
	grid.set(1, 64, 2, "minecraft:chest", nil)
	grid.set(0, 64, 2, "minecraft:chest", nil)

	initial := authInput(w.Self.Pos, 1)
	manager.HandleClient(initial)
	tx, clicked := initial.ItemInteractionData.Value()
	if !clicked || tx.BlockPosition != allowed {
		t.Fatalf("clicked the wrong storage: %+v", tx)
	}

	stack := item(10, 32)
	stack.StackNetworkID = 100
	open := func(window byte, pos protocol.BlockPos) {
		manager.HandleServer(&packet.ContainerOpen{WindowID: window, ContainerPosition: pos, ContainerType: protocol.ContainerTypeContainer})
		manager.HandleServer(&packet.InventoryContent{WindowID: uint32(window), Container: protocol.FullContainerName{
			ContainerID: protocol.ContainerLevelEntity,
		}, Content: []protocol.ItemInstance{stack}})
	}
	open(3, other)
	manager.HandleClient(authInput(w.Self.Pos, 2))
	if len(sentTo[*packet.ItemStackRequest](ctx.toServer)) != 0 {
		t.Fatal("automated transfer from an unapproved container")
	}
	manager.HandleServer(&packet.ContainerClose{WindowID: 3})
	open(4, allowed)
	manager.HandleClient(authInput(w.Self.Pos, 3))
	requests := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(requests) != 1 || len(requests[0].Requests) != 1 {
		t.Fatalf("expected one transfer, got %+v", requests)
	}
	req := requests[0].Requests[0]
	move := req.Actions[0].(*protocol.PlaceStackRequestAction)
	if move.Count != 1 || move.Source.StackNetworkID != 100 || move.Destination.Slot != 9 {
		t.Fatalf("move disregarded the requested amount or slots: %+v", move)
	}
	if w.Inventory[9].Stack.Count != 0 || w.Container.Content[0].Stack.Count != 32 {
		t.Fatal("unacknowledged restock modified either inventory")
	}
	_, dropped := manager.HandleServer(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{
		{RequestID: req.RequestID, Status: protocol.ItemStackResponseStatusOK, ContainerInfo: []protocol.StackResponseContainerInfo{
			{Container: protocol.FullContainerName{ContainerID: protocol.ContainerLevelEntity}, SlotInfo: []protocol.StackResponseSlotInfo{
				{Slot: 0, Count: 31, StackNetworkID: 100},
			}},
			{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory}, SlotInfo: []protocol.StackResponseSlotInfo{
				{Slot: 9, Count: 1, StackNetworkID: 101},
			}},
		}},
	}})
	if !dropped || w.Inventory[9].StackNetworkID != 101 || w.Container.Content[0].Stack.Count != 31 {
		t.Fatalf("server counts were not reconciled: drops=%v slot=%+v chest=%+v", dropped, w.Inventory[9], w.Container)
	}
	manager.HandleClient(authInput(w.Self.Pos, 4))
	closes := sentTo[*packet.ContainerClose](ctx.toServer)
	if len(closes) != 1 || closes[0].WindowID != 4 || w.Container != nil {
		t.Fatalf("expected AutoBuild to close only its own window: %+v", closes)
	}
}

func TestAutoBuilderRepairCannotBreakUnapprovedOrChangedTerrain(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	config := DefaultBuilderConfig()
	config.Anchor = mcstructure.Pos{X: 2, Y: 64}
	b := fixtureManagedBuilder(w, config)
	b.repairing = true
	grid.set(2, 63, 0, "minecraft:stone", nil)
	grid.set(2, 64, 0, "minecraft:dirt", nil)
	grid.set(3, 64, 0, "minecraft:dirt", nil)
	w.Inventory[1] = item(10, 4)
	in := authInput(w.Self.Pos, 1)
	b.OnClientPacket(ctx, w, in)
	if in.InputData.Load(packet.InputFlagPerformBlockActions) {
		t.Fatal("broke terrain without permission")
	}
	b.job.Config.Replace = true
	in = authInput(w.Self.Pos, 2)
	b.OnClientPacket(ctx, w, in)
	actions, _ := in.BlockActions.Value()
	if len(actions) != 1 || actions[0].Action != protocol.PlayerActionStartBreak ||
		actions[0].BlockPos != (protocol.BlockPos{2, 64, 0}) {
		t.Fatalf("did not start a Survival break of only the configured conflict: %+v", actions)
	}
	grid.set(2, 64, 0, "minecraft:chest", nil)
	b.OnClientPacket(ctx, w, authInput(w.Self.Pos, 3))
	if b.excavation.active || w.Self.Breaking() {
		t.Fatal("continued breaking after the target changed into a container")
	}
}

func TestAutoBuilderScaffoldRecoilsAtUnownedBlocks(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	config := DefaultBuilderConfig()
	config.Anchor = mcstructure.Pos{X: 2, Y: 65}
	config.Mode, config.Scaffold, config.MaxScaffold = "automatic", "minecraft:cobblestone", 1
	classicConfig(&config)
	b := fixtureManagedBuilder(w, config)
	grid.set(2, 63, 0, "minecraft:stone", nil)
	w.Inventory[0] = item(10, 4)
	in := authInput(w.Self.Pos, 1)
	b.OnClientPacket(ctx, w, in)
	tx, clicked := in.ItemInteractionData.Value()
	if !clicked || tx.BlockPosition != (protocol.BlockPos{2, 63, 0}) || len(b.job.Scaffolds) != 1 || b.job.Scaffolds[0].Confirmed {
		t.Fatalf("scaffold placement did not reserve a verified empty temporary cell: %+v, %+v", tx, b.job.Scaffolds)
	}
	position := protocol.BlockPos{2, 64, 0}
	rid := grid.set(2, 64, 0, "minecraft:cobblestone", nil)
	b.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: position, NewBlockRuntimeID: rid})
	if !b.job.Scaffolds[0].Confirmed || b.placedCount != 0 {
		t.Fatal("temporary support was not confirmed independently of blueprint progress")
	}

	b.cleaning = true
	grid.set(2, 64, 0, "minecraft:dirt", nil)
	b.OnClientPacket(ctx, w, authInput(w.Self.Pos, 3))
	if b.excavation.active || len(b.job.Scaffolds) != 1 {
		t.Fatal("removed a replacement block with a different runtime ID")
	}
}

func TestAutoBuilderPlansLoadedWalkingWithNoPoseInjection(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	config := DefaultBuilderConfig()
	config.Anchor, config.Mode = mcstructure.Pos{X: 8, Y: 64}, "automatic"
	b := fixtureManagedBuilder(w, config)
	device := &builderTestWalker{requests: make(chan WalkRequest, 10)}
	b.SetWalker(device)
	w.Inventory[0] = item(10, 3)
	for x := int32(-1); x <= 9; x++ {
		grid.set(x, 63, 0, "minecraft:stone", nil)
	}
	in := authInput(w.Self.Pos, 1)
	b.OnClientPacket(ctx, w, in)
	if len(b.navigator.route) == 0 {
		t.Fatalf("expected a safe walking route, activity %q", b.activity)
	}
	w.Self.Tick = 2
	in = authInput(w.Self.Pos, 2)
	b.OnClientPacket(ctx, w, in)
	b.sessionClose()
	select {
	case req := <-device.requests:
		if !req.On || req.Mode != "keys" || req.Keys == "" {
			t.Fatalf("invalid walking request %+v", req)
		}
	default:
		t.Fatal("planned motion was not sent to the real device boundary")
	}
	if in.Position != (mgl32.Vec3{0.5, 64 + EyeHeight, 0.5}) {
		t.Fatal("device walking injected a synthetic player position")
	}
	_ = b.OnDisable(ctx, w)
	b.sessionClose()
	select {
	case req := <-device.requests:
		if req.On {
			t.Fatal("disabling did not release device keys")
		}
	default:
		t.Fatal("device never received a release")
	}
}

type builderTestWalker struct {
	requests chan WalkRequest
	err      error // what every request returns
}

func (d *builderTestWalker) HoldForward(on bool) error { return d.HoldForwardWith(WalkRequest{On: on}) }

func (d *builderTestWalker) HoldForwardWith(request WalkRequest) error {
	d.requests <- request
	return d.err
}

func TestAutoBuilderGatheringRequiresTheSelectedRegion(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	config := DefaultBuilderConfig()
	config.Anchor = mcstructure.Pos{X: 3, Y: 64}
	config.Mode, config.Material = "automatic", "gather"
	outside := mcstructure.Pos{X: 2, Y: 63}
	config.Gather = &BuilderRegion{Min: outside, Max: outside}
	b := fixtureManagedBuilder(w, config)
	grid.set(1, 63, 0, "minecraft:stone", nil)
	grid.set(0, 63, 0, "minecraft:stone", nil)
	w.Inventory[1] = item(16, 1)
	for first, tick := range []uint64{1, 2} {
		if first == 1 {
			pos := mcstructure.Pos{X: 1, Y: 63}
			b.job.Config.Gather = &BuilderRegion{Min: pos, Max: pos}
		}
		input := authInput(w.Self.Pos, tick)
		b.OnClientPacket(ctx, w, input)
		actions, _ := input.BlockActions.Value()
		if first == 0 && len(actions) > 0 {
			t.Fatal("AutoBuild gathered outside the approved area")
		}
		if first == 1 && (len(actions) == 0 || actions[0].BlockPos != (protocol.BlockPos{1, 63, 0})) {
			t.Fatalf("the permitted block was not harvested: %+v", actions)
		}
	}
}

func TestAutoBuilderEatsAllowedFoodAndWaitsToPlace(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	config := DefaultBuilderConfig()
	config.Anchor = mcstructure.Pos{X: 2, Y: 64}
	config.AutoEat, config.Foods = true, []string{"minecraft:cooked_beef"}
	b := fixtureManagedBuilder(w, config)
	grid.set(2, 63, 0, "minecraft:stone", nil)
	w.Inventory[0], w.Inventory[2] = item(10, 4), item(17, 1)
	w.Self.Hunger = 1
	if err := b.OnTick(ctx, w); err != nil {
		t.Fatal(err)
	}
	input := authInput(w.Self.Pos, 1)
	b.OnClientPacket(ctx, w, input)
	use, sent := input.ItemInteractionData.Value()
	if !sent || use.ActionType != protocol.UseItemActionClickAir || use.HotBarSlot != 2 || !w.Self.Eating {
		t.Fatalf("expected normal food use before construction: %+v", use)
	}
	if err := b.OnDisable(ctx, w); err != nil || w.Self.Eating {
		t.Fatalf("disabling did not finish the food interaction: %v", err)
	}
}

func TestAutoBuilderSubstitutionsApplyOncePerOriginalBlock(t *testing.T) {
	structure := &mcstructure.Structure{Size: [3]int32{2, 1, 1}, Blocks: []mcstructure.Block{
		{Name: "minecraft:stone", ItemName: "minecraft:stone"},
		{X: 1, Name: "minecraft:cobblestone", ItemName: "minecraft:cobblestone"},
	}}
	blueprint := structure.Transform("materials", mcstructure.Pos{}, 0, "none")
	if err := applyBuilderSubstitutions(blueprint, map[string]string{
		"minecraft:stone": "minecraft:cobblestone", "minecraft:cobblestone": "minecraft:dirt",
	}); err != nil {
		t.Fatal(err)
	}
	if blueprint.Blocks[0].Name != "minecraft:cobblestone" || blueprint.Blocks[1].Name != "minecraft:dirt" {
		t.Fatalf("substitution rules chained: %+v", blueprint.Blocks)
	}
	if err := applyBuilderSubstitutions(blueprint, map[string]string{"minecraft:cobblestone": "minecraft:bedrock"}); err == nil {
		t.Fatal("substituted an unobtainable block")
	}
}

func TestAutoBuilderTerrainClearsOnlyExplicitAirWithPermission(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	config := DefaultBuilderConfig()
	config.Anchor = mcstructure.Pos{X: 2, Y: 64}
	b := fixtureManagedBuilder(w, config)
	path := writeTestStructureFile(t, t.TempDir(), "clearing.mcstructure", 3, 1, 1,
		[]map[string]any{{"name": "minecraft:air"}, {"name": "minecraft:cobblestone"}},
		map[[3]int32]int32{{0, 0, 0}: 1, {1, 0, 0}: 0})
	structure, err := mcstructure.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b.structure = structure
	b.blueprint = b.structure.Transform("clearing", config.Anchor, 0, "none")
	grid.set(2, 64, 0, "minecraft:cobblestone", nil)
	grid.set(3, 64, 0, "minecraft:dirt", nil)
	grid.set(4, 64, 0, "minecraft:stone", nil)
	if report := b.checkTerrain(w); report.extras != 1 || report.issues[0].Pos.X != 3 {
		t.Fatalf("verification should identify the explicit air collision and preserve the void: %+v", report)
	}
	input := authInput(w.Self.Pos, 1)
	b.OnClientPacket(ctx, w, input)
	if actions, ok := input.BlockActions.Value(); ok && len(actions) != 0 {
		t.Fatal("terrain changed without clearing permission")
	}
	b.job.Config.Terrain = true
	input = authInput(w.Self.Pos, 2)
	b.OnClientPacket(ctx, w, input)
	actions, _ := input.BlockActions.Value()
	if len(actions) == 0 || actions[0].BlockPos != (protocol.BlockPos{3, 64, 0}) {
		t.Fatalf("wrong terrain targeted: %+v", actions)
	}
}

func TestAutoBuilderSurplusDepositPreservesTheBuildAndSupplies(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	config := DefaultBuilderConfig()
	config.Anchor = mcstructure.Pos{X: 2, Y: 64}
	config.Mode, config.Material = "automatic", "storage"
	config.Storage = []mcstructure.Pos{{X: 1, Y: 64, Z: 2}}
	config.Scaffold, config.MaxScaffold = "minecraft:cobblestone", 5
	config.Deposit = []string{"minecraft:cobblestone"}
	b := fixtureManagedBuilder(w, config)
	manager := NewManager(ctx, w, "", []Module{b})
	for i := range w.Inventory {
		w.Inventory[i] = item(16, 1)
		w.Inventory[i].StackNetworkID = int32(1 + i)
	}
	w.Inventory[1] = item(10, 64)
	w.Inventory[1].StackNetworkID = 100
	grid.set(1, 64, 2, "minecraft:chest", nil)
	grid.set(2, 64, 0, "minecraft:dirt", nil)
	choices := b.depositCandidates(w, false)
	if len(choices) != 1 || choices[0].index != 1 || choices[0].count != 58 {
		t.Fatalf("deposit must reserve one required block and five scaffolds: %+v", choices)
	}
	input := authInput(w.Self.Pos, 1)
	b.returning = true
	manager.HandleClient(input)
	if click, ok := input.ItemInteractionData.Value(); !ok || click.BlockPosition != (protocol.BlockPos{1, 64, 2}) {
		t.Fatalf("did not use the designated storage: %+v", click)
	}
	manager.HandleServer(&packet.ContainerOpen{WindowID: 1, ContainerPosition: protocol.BlockPos{1, 64, 2},
		ContainerType: protocol.ContainerTypeContainer})
	manager.HandleServer(&packet.InventoryContent{WindowID: 1, Content: []protocol.ItemInstance{{}}})
	manager.HandleClient(authInput(w.Self.Pos, 2))
	requests := sentTo[*packet.ItemStackRequest](ctx.toServer)
	if len(requests) != 1 {
		t.Fatalf("expected one authorized deposit, got %v", requests)
	}
	move := requests[0].Requests[0].Actions[0].(*protocol.PlaceStackRequestAction)
	if move.Count != 58 || move.Source.StackNetworkID != 100 || move.Destination.Container.ContainerID != protocol.ContainerLevelEntity ||
		w.Inventory[1].Stack.Count != 64 {
		t.Fatalf("deposit did not preserve source or await confirmation: %+v", move)
	}
}

func TestAutoBuilderDefenseIsOptInAndExcludesCreepersAndPlayers(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	config := DefaultBuilderConfig()
	config.Anchor = mcstructure.Pos{X: 2, Y: 64}
	config.Mode = "automatic"
	b := fixtureManagedBuilder(w, config)
	w.ItemNames[35] = "minecraft:iron_sword"
	w.Inventory[3] = item(35, 1)
	bad := &Entity{RuntimeID: 7, Type: "minecraft:zombie", Pos: mgl32.Vec3{1.5, 64, 0.5}}
	w.Entities[7] = bad
	grid.set(0, 63, 0, "minecraft:stone", nil)
	b.OnClientPacket(ctx, w, authInput(w.Self.Pos, 1))
	if len(sentTo[*packet.InventoryTransaction](ctx.toServer)) != 0 {
		t.Fatal("attacked without opting into defense")
	}
	b.job.Config.Defend = true
	bad.Type = "minecraft:creeper"
	b.OnClientPacket(ctx, w, authInput(w.Self.Pos, 2))
	bad.Type, bad.IsPlayer = "minecraft:zombie", true
	b.OnClientPacket(ctx, w, authInput(w.Self.Pos, 3))
	if len(sentTo[*packet.InventoryTransaction](ctx.toServer)) != 0 {
		t.Fatal("attacked a player or creeper")
	}
	bad.IsPlayer = false
	b.OnClientPacket(ctx, w, authInput(w.Self.Pos, 4))
	attacks := sentTo[*packet.InventoryTransaction](ctx.toServer)
	if len(attacks) != 1 {
		t.Fatalf("expected one ordinary defense attack, got %v", attacks)
	}
	use := attacks[0].TransactionData.(*protocol.UseItemOnEntityTransactionData)
	if use.TargetEntityRuntimeID != 7 || use.HotBarSlot != 3 {
		t.Fatalf("invalid defense target or held slot: %+v", use)
	}
}

func TestAutoBuilderTogglesKnownRedstoneStateAndConfirmsIt(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	config := DefaultBuilderConfig()
	config.Anchor = mcstructure.Pos{X: 2, Y: 64}
	config.Replace = true
	b := fixtureManagedBuilder(w, config)
	b.structure.Blocks[0] = mcstructure.Block{Name: "minecraft:lever", ItemName: "minecraft:lever",
		States: map[string]any{"lever_direction": "down_east_west", "open_bit": true}}
	b.blueprint = b.structure.Transform("lever", config.Anchor, 0, "none")
	grid.set(2, 63, 0, "minecraft:stone", nil)
	grid.set(2, 64, 0, "minecraft:lever", map[string]any{"lever_direction": "down_east_west", "open_bit": false})
	input := authInput(w.Self.Pos, 1)
	b.OnClientPacket(ctx, w, input)
	interaction, ok := input.ItemInteractionData.Value()
	if !ok || interaction.BlockPosition != (protocol.BlockPos{2, 64, 0}) || b.placedCount != 0 {
		t.Fatalf("wanted an ordinary toggle of the matching lever: %+v", interaction)
	}
	id := grid.set(2, 64, 0, "minecraft:lever", map[string]any{"lever_direction": "down_east_west", "open_bit": true})
	b.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: protocol.BlockPos{2, 64, 0}, NewBlockRuntimeID: id})
	if status := b.computeStats(w, w.Self.Pos); status.done != 1 || len(b.places.inFlight) != 0 || b.placedCount != 0 {
		t.Fatalf("verification missed the toggle or counted an existing lever as a new placement: %+v", status)
	}
}

// A repeater's delay takes one click a step. The answer to a click comes a round trip later: clicking on
// before it is here turns the repeater past the wanted delay.
func TestAutoBuilderSetsARepeaterOneAnsweredClickAtATime(t *testing.T) {
	for _, c := range []struct {
		lag  uint64
		want int32
	}{{0, 3}, {1, 1}, {4, 1}, {4, 2}, {4, 3}, {9, 2}, {9, 3}} {
		lag, want := c.lag, c.want
		w, grid := builderTestWorld()
		ctx := &fakeCtx{}
		config := DefaultBuilderConfig()
		config.Anchor = mcstructure.Pos{X: 2, Y: 64}
		config.Replace = true
		b := fixtureManagedBuilder(w, config)
		states := func(delay int32) map[string]any {
			return map[string]any{"minecraft:cardinal_direction": "west", "repeater_delay": delay}
		}
		b.structure.Blocks[0] = mcstructure.Block{Name: "minecraft:unpowered_repeater", ItemName: "minecraft:repeater", States: states(want)}
		b.blueprint = b.structure.Transform("repeater", config.Anchor, 0, "none")
		grid.set(2, 63, 0, "minecraft:stone", nil)
		at := protocol.BlockPos{2, 64, 0}
		delay := int32(0)
		grid.set(2, 64, 0, "minecraft:unpowered_repeater", states(delay))
		b.attempts[mcstructure.Pos{X: 2, Y: 64}] = 3 // placing it took three tries of the four
		clicks := 0
		var answers []uint64
		for tick := uint64(1); tick < 200; tick++ {
			w.Self.Tick = tick
			for len(answers) > 0 && answers[0] <= tick {
				answers = answers[1:]
				delay = (delay + 1) % 4
				id := grid.set(2, 64, 0, "minecraft:unpowered_repeater", states(delay))
				b.OnServerPacket(ctx, w, &packet.UpdateBlock{Position: at, NewBlockRuntimeID: id})
			}
			if err := b.OnTick(ctx, w); err != nil {
				t.Fatal(err)
			}
			input := authInput(w.Self.Pos, tick)
			b.OnClientPacket(ctx, w, input)
			if use, ok := input.ItemInteractionData.Value(); ok && use.BlockPosition == at {
				clicks++
				answers = append(answers, tick+1+lag)
			}
		}
		if clicks != int(want) || delay != want {
			t.Errorf("%d ticks of lag: %d clicks left the delay at %d, want %d", lag, clicks, delay, want)
		}
	}
}

func TestAutoBuilderLargeStructureQueriesStayLocal(t *testing.T) {
	w, grid := builderTestWorld()
	ctx := &fakeCtx{}
	config := DefaultBuilderConfig()
	config.Anchor = mcstructure.Pos{X: 2, Y: 64}
	classicConfig(&config)
	b := fixtureManagedBuilder(w, config)
	b.structure.Size = [3]int32{48, 12, 20}
	b.structure.Blocks = nil
	for x := int32(0); x < 48; x++ {
		for z := int32(0); z < 20; z++ {
			for y := int32(0); y < 12; y++ {
				b.structure.Blocks = append(b.structure.Blocks, mcstructure.Block{X: x, Y: y, Z: z, Name: "minecraft:cobblestone", ItemName: "minecraft:cobblestone"})
			}
			grid.set(x+2, 63, z, "minecraft:stone", nil)
		}
	}
	b.blueprint = b.structure.Transform("large", config.Anchor, 0, "none")
	w.Inventory[0] = item(10, 64)
	reads, read := 0, w.BlockIDAt
	w.BlockIDAt = func(x, y, z int32) (uint32, bool) { reads++; return read(x, y, z) }
	input := authInput(w.Self.Pos, 1)
	b.OnClientPacket(ctx, w, input)
	interaction, ok := input.ItemInteractionData.Value()
	if !ok || interaction.BlockPosition != (protocol.BlockPos{2, 63, 0}) {
		t.Fatalf("unexpected first placement among 11,520 occupied cells: %+v", interaction)
	}
	if reads >= 2000 {
		t.Fatalf("one placement tick made %d world queries", reads)
	}
}
