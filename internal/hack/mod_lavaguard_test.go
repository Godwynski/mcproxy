package hack

import (
	"slices"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestLavaGuardFogPushPreserveAndRestore(t *testing.T) {
	w := testWorld()
	w.Self.Dimension = packet.DimensionNether
	ctx := &fakeCtx{}
	m := NewLavaGuard()

	// Enable in Nether -> pushes mcproxy:clear_nether.
	if err := m.OnEnable(ctx, w); err != nil {
		t.Fatalf("OnEnable: %v", err)
	}
	fogs := sentTo[*packet.PlayerFog](ctx.toClient)
	if len(fogs) != 1 || !slices.Equal(fogs[0].Stack, []string{lavaguardFogNether}) {
		t.Fatalf("Nether enable fogs = %+v, want [%s]", fogs, lavaguardFogNether)
	}

	// Upstream sends a biome fog -> LavaGuard preserves it beneath mcproxy:clear_nether.
	out, drop := m.OnServerPacket(ctx, w, &packet.PlayerFog{Stack: []string{"minecraft:fog_hell"}})
	if drop {
		t.Fatal("upstream PlayerFog must not be dropped")
	}
	pf := out.(*packet.PlayerFog)
	if !slices.Equal(pf.Stack, []string{"minecraft:fog_hell", lavaguardFogNether}) {
		t.Fatalf("rewritten fog stack = %v, want [minecraft:fog_hell %s]", pf.Stack, lavaguardFogNether)
	}

	// Switch dimension to Overworld -> next tick pushes mcproxy:clear_lava on top of upstream fog.
	ctx.toClient = nil
	cd := &packet.ChangeDimension{Dimension: packet.DimensionOverworld}
	w.ObserveServer(cd)
	m.OnServerPacket(ctx, w, cd)
	_ = m.OnTick(ctx, w)
	fogs = sentTo[*packet.PlayerFog](ctx.toClient)
	if len(fogs) != 1 || !slices.Equal(fogs[0].Stack, []string{"minecraft:fog_hell", lavaguardFogLava}) {
		t.Fatalf("Overworld fogs = %+v, want [minecraft:fog_hell %s]", fogs, lavaguardFogLava)
	}

	// OnDisable restores upstream fog stack cleanly.
	ctx.toClient = nil
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatalf("OnDisable: %v", err)
	}
	fogs = sentTo[*packet.PlayerFog](ctx.toClient)
	if len(fogs) != 1 || !slices.Equal(fogs[0].Stack, []string{"minecraft:fog_hell"}) {
		t.Fatalf("OnDisable restore fog = %+v, want [minecraft:fog_hell]", fogs)
	}
}

func TestLavaGuardMineProtectionSneakOverrideAndHighlightExpiry(t *testing.T) {
	w := testWorld()
	w.Self.Dimension = packet.DimensionNether
	w.Self.Pos = mgl32.Vec3{0.5, 15 + EyeHeight, 0.5}

	blocks := map[lavaguardSpot]string{
		{2, 16, 0}: "minecraft:netherrack", // block player is trying to mine
		{2, 17, 0}: "minecraft:lava",       // hidden lava directly above it
		{3, 16, 0}: "minecraft:netherrack", // safe block with no adjacent lava
	}
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if b, ok := blocks[lavaguardSpot{x, y, z}]; ok {
			return b, true
		}
		return "minecraft:netherrack", true
	}

	ctx := &fakeCtx{}
	m := NewLavaGuard()
	_ = m.proximity.Set("0")
	_ = m.OnEnable(ctx, w)
	ctx.toClient = nil

	// 1) Breaking a safe block passes through untouched.
	safeIn := authInput(w.Self.Pos, 1, packet.InputFlagPerformBlockActions)
	safeIn.BlockActions = protocol.Option([]protocol.PlayerBlockAction{
		{Action: protocol.PlayerActionStartBreak, BlockPos: protocol.BlockPos{3, 16, 0}, Face: 1},
	})
	outSafe, drop := m.OnClientPacket(ctx, w, safeIn)
	if drop {
		t.Fatal("safe break must not be dropped")
	}
	if acts, ok := outSafe.(*packet.PlayerAuthInput).BlockActions.Value(); !ok || len(acts) != 1 {
		t.Fatalf("safe break actions = %+v, want 1", acts)
	}

	// 2) Breaking block (2,16,0) adjacent to lava (2,17,0) without sneaking -> break stripped, alert + red highlight sent.
	dangerIn := authInput(w.Self.Pos, 2, packet.InputFlagPerformBlockActions)
	dangerIn.BlockActions = protocol.Option([]protocol.PlayerBlockAction{
		{Action: protocol.PlayerActionStartBreak, BlockPos: protocol.BlockPos{2, 16, 0}, Face: 1},
	})
	outDanger, drop := m.OnClientPacket(ctx, w, dangerIn)
	if drop {
		t.Fatal("PlayerAuthInput itself must stay forwarded (only BlockActions stripped)")
	}
	outAuth := outDanger.(*packet.PlayerAuthInput)
	if acts, ok := outAuth.BlockActions.Value(); ok && len(acts) > 0 {
		t.Fatalf("dangerous break was not stripped: %+v", acts)
	}
	if outAuth.InputData.Load(packet.InputFlagPerformBlockActions) {
		t.Fatal("InputFlagPerformBlockActions should be unset when all actions were stripped")
	}

	titles := sentTo[*packet.SetTitle](ctx.toClient)
	if len(titles) != 1 || !strings.Contains(titles[0].Text, "LAVA ABOVE") || !strings.Contains(titles[0].Text, "Sneak") {
		t.Fatalf("expected BLOCKED LAVA ABOVE actionbar, got %+v", titles)
	}
	sounds := sentTo[*packet.PlaySound](ctx.toClient)
	if len(sounds) != 1 {
		t.Fatalf("expected 1 warning PlaySound, got %d", len(sounds))
	}
	shapes := blockespCollectShapes(t, ctx.toClient)
	// Eye at (0.5, 16.62, 0.5), lava at (2, 17, 0): pz=0.5 in [0,1] -> 1 box + 2 front faces (-X, -Y) = 3 shapes.
	if len(shapes) != 3 {
		t.Fatalf("expected 3 highlight shapes (1 box + 2 front faces) on lava block, got %d", len(shapes))
	}

	// 3) Sneaking overrides block_break and allows the break action through.
	ctx.toClient = nil
	sneakIn := authInput(w.Self.Pos, 3, packet.InputFlagPerformBlockActions, packet.InputFlagSneaking)
	sneakIn.BlockActions = protocol.Option([]protocol.PlayerBlockAction{
		{Action: protocol.PlayerActionStartBreak, BlockPos: protocol.BlockPos{2, 16, 0}, Face: 1},
	})
	outSneak, drop := m.OnClientPacket(ctx, w, sneakIn)
	if drop {
		t.Fatal("sneak override must not drop packet")
	}
	if acts, ok := outSneak.(*packet.PlayerAuthInput).BlockActions.Value(); !ok || len(acts) != 1 {
		t.Fatalf("sneak override should preserve break action, got %+v", acts)
	}

	// 4) Advance past expiry -> highlight shapes are removed cleanly.
	ctx.toClient = nil
	for range lavaguardAlertDuration + 1 {
		_ = m.OnTick(ctx, w)
	}
	expired := blockespCollectShapes(t, ctx.toClient)
	if len(expired) != 3 {
		t.Fatalf("expected 3 removal shapes on expiry, got %d", len(expired))
	}
	for _, s := range expired {
		if _, ok := s.Type.Value(); ok {
			t.Fatalf("expected removal shape on expiry, got %+v", s)
		}
	}
}

func TestLavaGuardProximityAlertsCeilingLava(t *testing.T) {
	w := testWorld()
	w.Self.Pos = mgl32.Vec3{0.5, 15 + EyeHeight, 0.5}
	w.BlockAt = func(x, y, z int32) (string, bool) {
		if x == 0 && y == 18 && z == 0 {
			return "minecraft:flowing_lava", true
		}
		return "minecraft:netherrack", true
	}

	ctx := &fakeCtx{}
	m := NewLavaGuard()
	_ = m.clearLavaFog.Set("false")
	_ = m.clearNetherFog.Set("false")
	_ = m.proximity.Set("4")
	_ = m.OnEnable(ctx, w)
	ctx.toClient = nil

	for range lavaguardProxCadence {
		_ = m.OnTick(ctx, w)
	}
	titles := sentTo[*packet.SetTitle](ctx.toClient)
	if len(titles) != 1 || !strings.Contains(titles[0].Text, "ABOVE") {
		t.Fatalf("expected proximity ceiling lava alert, got %+v", titles)
	}
	// Eye at (0.5, 16.62, 0.5) directly under (0, 18, 0): only bottom -Y face + box = 2 shapes.
	if got := len(blockespCollectShapes(t, ctx.toClient)); got != 2 {
		t.Fatalf("expected 2 highlight shapes on ceiling lava, got %d", got)
	}
}
