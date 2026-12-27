package hack

import (
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const maxBlockReach = 4.5

// Bedrock enchantment IDs.
const (
	enchantProtection   int16 = 0
	enchantAquaAffinity int16 = 8
	enchantSharpness    int16 = 9
	enchantEfficiency   int16 = 15
	enchantSilkTouch    int16 = 16
	enchantUnbreaking   int16 = 17
	enchantFortune      int16 = 18
	enchantMending      int16 = 26
	enchantBinding      int16 = 27
)

// itemEnchants extracts the Bedrock NBT "ench" list from it as map[enchantID]level.
// Returns nil if the item has no enchantments.
func itemEnchants(it protocol.ItemInstance) map[int16]int16 {
	if len(it.Stack.NBTData) == 0 {
		return nil
	}
	raw, ok := it.Stack.NBTData["ench"]
	if !ok || raw == nil {
		return nil
	}
	var out map[int16]int16
	addEntry := func(m map[string]any) {
		if len(m) == 0 {
			return
		}
		id, okID := nbtInt16(m["id"])
		lvl, okLvl := nbtInt16(m["lvl"])
		if !okID || !okLvl || lvl <= 0 {
			return
		}
		if out == nil {
			out = make(map[int16]int16)
		}
		if lvl > out[id] {
			out[id] = lvl
		}
	}
	switch list := raw.(type) {
	case []any:
		for _, elem := range list {
			switch m := elem.(type) {
			case map[string]any:
				addEntry(m)
			case nbt.Compound:
				addEntry(m)
			}
		}
	case []map[string]any:
		for _, m := range list {
			addEntry(m)
		}
	case []nbt.Compound:
		for _, m := range list {
			addEntry(m)
		}
	}
	return out
}

func nbtInt16(v any) (int16, bool) {
	switch n := v.(type) {
	case int16:
		return n, true
	case int8:
		return int16(n), true
	case int32:
		if n < math.MinInt16 || n > math.MaxInt16 {
			return 0, false
		}
		return int16(n), true
	case int64:
		if n < math.MinInt16 || n > math.MaxInt16 {
			return 0, false
		}
		return int16(n), true
	case int:
		if n < math.MinInt16 || n > math.MaxInt16 {
			return 0, false
		}
		return int16(n), true
	case uint8:
		return int16(n), true
	case uint16:
		if n > math.MaxInt16 {
			return 0, false
		}
		return int16(n), true
	case uint32:
		if n > math.MaxInt16 {
			return 0, false
		}
		return int16(n), true
	case uint64:
		if n > math.MaxInt16 {
			return 0, false
		}
		return int16(n), true
	default:
		return 0, false
	}
}

// faceToward returns the Bedrock block face (0=down, 1=up, 2=north/-Z, 3=south/+Z,
// 4=west/-X, 5=east/+X) facing eye from the center of pos, chosen by dominant axis of eye-center.
func faceToward(eye mgl32.Vec3, pos protocol.BlockPos) int32 {
	dx := float64(eye.X()) - (float64(pos.X()) + 0.5)
	dy := float64(eye.Y()) - (float64(pos.Y()) + 0.5)
	dz := float64(eye.Z()) - (float64(pos.Z()) + 0.5)
	ax, ay, az := math.Abs(dx), math.Abs(dy), math.Abs(dz)
	if ay >= ax && ay >= az {
		if dy >= 0 {
			return 1
		}
		return 0
	}
	if az >= ax {
		if dz >= 0 {
			return 3
		}
		return 2
	}
	if dx >= 0 {
		return 5
	}
	return 4
}

// blockCenterDist returns the Euclidean distance from eye to the center of block pos.
func blockCenterDist(eye mgl32.Vec3, pos protocol.BlockPos) float64 {
	dx := float64(pos.X()) + 0.5 - float64(eye.X())
	dy := float64(pos.Y()) + 0.5 - float64(eye.Y())
	dz := float64(pos.Z()) + 0.5 - float64(eye.Z())
	return math.Sqrt(dx*dx + dy*dy + dz*dz)
}

// underFeetPos returns the block coordinate directly beneath the player's feet.
func underFeetPos(w *World) protocol.BlockPos {
	feet := selfFeetPos(w)
	return protocol.BlockPos{feet.X, feet.Y - 1, feet.Z}
}

// injectBlockActions appends actions to a PlayerAuthInput's BlockActions and sets the flag.
// Bedrock 1.26 Realms use server-authoritative block breaking, where StartBreak, CrackBreak,
// PredictDestroyBlock, StopBreak and AbortBreak ride on the client's PlayerAuthInput.
func injectBlockActions(p *packet.PlayerAuthInput, actions ...protocol.PlayerBlockAction) bool {
	if len(actions) == 0 || !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagPerformBlockActions {
		return false
	}
	cur, _ := p.BlockActions.Value()
	cur = append(cur, actions...)
	p.BlockActions = protocol.Option(cur)
	p.InputData.Set(packet.InputFlagPerformBlockActions)
	return true
}

// blockBreaker drives server-authoritative single-block breaking across PlayerAuthInput ticks.
type blockBreaker struct {
	active         bool
	pos            protocol.BlockPos
	face           int32
	hasFace        bool
	ticksRemaining int
	pendingAbort   bool
	abortPos       protocol.BlockPos
	abortFace      int32
	hasAbortFace   bool
}

func (b *blockBreaker) effectiveFace() int32 {
	if !b.hasFace {
		return 1
	}
	return b.face
}

func (b *blockBreaker) effectiveAbortFace() int32 {
	if !b.hasAbortFace {
		return 1
	}
	return b.abortFace
}

func (b *blockBreaker) reset() {
	*b = blockBreaker{}
}

func (b *blockBreaker) abort() {
	if b.active {
		b.pendingAbort = true
		b.abortPos = b.pos
		b.abortFace = b.effectiveFace()
		b.hasAbortFace = true
	}
	b.active = false
	b.hasFace = false
	b.ticksRemaining = 0
}

func (b *blockBreaker) flushAbort(p *packet.PlayerAuthInput) bool {
	if !b.pendingAbort {
		return false
	}
	face := b.effectiveAbortFace()
	b.pendingAbort = false
	b.hasAbortFace = false
	injectBlockActions(p, protocol.PlayerBlockAction{
		Action:   protocol.PlayerActionAbortBreak,
		BlockPos: b.abortPos,
		Face:     face,
	})
	return true
}

// step advances an in-progress break by one tick, returning finished=true when the block broke or aborted.
func (b *blockBreaker) step(p *packet.PlayerAuthInput, invalid bool) (finished, destroyed bool) {
	if !b.active {
		return false, false
	}
	face := b.effectiveFace()
	if invalid {
		injectBlockActions(p, protocol.PlayerBlockAction{
			Action:   protocol.PlayerActionAbortBreak,
			BlockPos: b.pos,
			Face:     face,
		})
		b.active = false
		b.hasFace = false
		b.ticksRemaining = 0
		return true, false
	}
	if b.ticksRemaining > 1 {
		b.ticksRemaining--
		injectBlockActions(p, protocol.PlayerBlockAction{
			Action:   protocol.PlayerActionCrackBreak,
			BlockPos: b.pos,
			Face:     face,
		})
		return false, false
	}
	injectBlockActions(p,
		protocol.PlayerBlockAction{Action: protocol.PlayerActionPredictDestroyBlock, BlockPos: b.pos, Face: face},
		protocol.PlayerBlockAction{Action: protocol.PlayerActionStopBreak, BlockPos: b.pos, Face: face},
	)
	b.active = false
	b.hasFace = false
	b.ticksRemaining = 0
	return true, true
}

// start begins breaking pos for ticks duration; returns instant=true if it broke in a single tick.
// An optional block face (0..5) may be passed; when omitted, face defaults to 1 (top).
func (b *blockBreaker) start(p *packet.PlayerAuthInput, pos protocol.BlockPos, ticks int, face ...int32) (instant bool) {
	f := int32(1)
	if len(face) > 0 {
		f = face[0]
	}
	if ticks <= 1 {
		b.active = false
		b.hasFace = false
		b.ticksRemaining = 0
		injectBlockActions(p,
			protocol.PlayerBlockAction{Action: protocol.PlayerActionStartBreak, BlockPos: pos, Face: f},
			protocol.PlayerBlockAction{Action: protocol.PlayerActionPredictDestroyBlock, BlockPos: pos, Face: f},
			protocol.PlayerBlockAction{Action: protocol.PlayerActionStopBreak, BlockPos: pos, Face: f},
		)
		return true
	}
	b.active = true
	b.pos = pos
	b.face = f
	b.hasFace = true
	b.ticksRemaining = ticks - 1
	injectBlockActions(p, protocol.PlayerBlockAction{
		Action:   protocol.PlayerActionStartBreak,
		BlockPos: pos,
		Face:     f,
	})
	return false
}

// injectClickBlock attaches a UseItemActionClickBlock on the top face (face 1) to PlayerAuthInput.
// Returns false if the packet already carries an item interaction so user clicks are not clobbered.
func injectClickBlock(w *World, p *packet.PlayerAuthInput, pos protocol.BlockPos, slot int, held protocol.ItemInstance) bool {
	return injectClickBlockFace(w, p, pos, 1, mgl32.Vec3{0.5, 1, 0.5}, slot, held)
}

// injectClickBlockFace attaches a UseItemActionClickBlock on the given face and hit offset to PlayerAuthInput.
// Returns false if the packet already carries an item interaction so user clicks are not clobbered.
func injectClickBlockFace(w *World, p *packet.PlayerAuthInput, pos protocol.BlockPos, face int32, clicked mgl32.Vec3, slot int, held protocol.ItemInstance) bool {
	if !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagPerformItemInteraction {
		return false
	}
	if _, already := p.ItemInteractionData.Value(); already || p.InputData.Load(packet.InputFlagPerformItemInteraction) {
		return false
	}
	p.InputData.Set(packet.InputFlagPerformItemInteraction)
	p.ItemInteractionData = protocol.Option(clickBlockUse(w, pos, face, clicked, slot, held, p.Position))
	w.injected = p
	return true
}

// clickBlockUse builds the vanilla ClickBlock use of held on pos's face from the eye position.
func clickBlockUse(w *World, pos protocol.BlockPos, face int32, clicked mgl32.Vec3, slot int, held protocol.ItemInstance, eye mgl32.Vec3) protocol.UseItemTransactionData {
	var rid uint32 // the vanilla client names the clicked block; 0 only when it is not cached
	if w.BlockIDAt != nil {
		rid, _ = w.BlockIDAt(pos[0], pos[1], pos[2])
	}
	return protocol.UseItemTransactionData{
		ActionType:       protocol.UseItemActionClickBlock,
		TriggerType:      protocol.TriggerTypePlayerInput,
		BlockPosition:    pos,
		BlockFace:        face,
		HotBarSlot:       int32(slot),
		Hand:             protocol.HandSlotMainHand,
		HeldItem:         held,
		Position:         eye,
		ClickedPosition:  clicked,
		BlockRuntimeID:   rid,
		ClientPrediction: protocol.ClientPredictionSuccess,
	}
}

// blockFaceForStep returns the Bedrock block face and hit offset on a supporting block when
// placing against it in cardinal step direction (dx, dz).
func blockFaceForStep(dx, dz int32) (int32, mgl32.Vec3) {
	switch {
	case dx > 0:
		return 5, mgl32.Vec3{1, 0.5, 0.5}
	case dx < 0:
		return 4, mgl32.Vec3{0, 0.5, 0.5}
	case dz > 0:
		return 3, mgl32.Vec3{0.5, 0.5, 1}
	default:
		return 2, mgl32.Vec3{0.5, 0.5, 0}
	}
}

// equipHotbarSlot switches the active hotbar slot on both server and client.
func equipHotbarSlot(ctx Ctx, w *World, slot int) {
	if slot < 0 || slot >= 9 || slot >= len(w.Inventory) {
		return
	}
	it := w.Inventory[slot]
	for _, send := range []func(packet.Packet) error{ctx.SendToServer, ctx.SendToClient} {
		_ = send(&packet.MobEquipment{
			EntityRuntimeID: w.Self.RuntimeID,
			NewItem:         it,
			InventorySlot:   byte(slot),
			HotBarSlot:      byte(slot),
			WindowID:        protocol.WindowIDInventory,
		})
	}
	// The client only changes its own selected slot when told with PlayerHotBar.
	_ = ctx.SendToClient(&packet.PlayerHotBar{SelectedHotBarSlot: uint32(slot), WindowID: protocol.WindowIDInventory, SelectHotBarSlot: true})
	w.Self.HeldSlot = slot
	w.Self.expectEquipEcho(slot)
}

// bestPickaxe picks the best hotbar pickaxe slot (0..8), preferring highest material tier, then
// Fortune (when wantFortune) else Efficiency. When wantFortune is true, Silk Touch pickaxes are
// excluded. Pickaxes with fewer than 10 durability remaining are always skipped.
func bestPickaxe(w *World, wantFortune bool) (slot int, ok bool) {
	if w == nil {
		return -1, false
	}
	const minPickDurability = 10
	limit := min(9, len(w.Inventory))
	bestSlot := -1
	bestTier := 0
	bestPrimary := -1
	bestSecondary := -1
	for i := 0; i < limit; i++ {
		it := w.Inventory[i]
		tier := toolRank(w.ItemName(it), "pickaxe")
		if tier <= 0 {
			continue
		}
		if left, _, hasDur := itemDurabilityLeft(w, it); hasDur && left < minPickDurability {
			continue
		}
		ench := itemEnchants(it)
		if wantFortune && ench[enchantSilkTouch] > 0 {
			continue
		}
		var primary, secondary int
		if wantFortune {
			primary = int(ench[enchantFortune])
			secondary = int(ench[enchantEfficiency])
		} else {
			primary = int(ench[enchantEfficiency])
		}
		better := bestSlot < 0 ||
			tier > bestTier ||
			(tier == bestTier && primary > bestPrimary) ||
			(tier == bestTier && primary == bestPrimary && secondary > bestSecondary) ||
			(tier == bestTier && primary == bestPrimary && secondary == bestSecondary && i == w.Self.HeldSlot)
		if better {
			bestSlot = i
			bestTier = tier
			bestPrimary = primary
			bestSecondary = secondary
		}
	}
	if bestSlot < 0 {
		return -1, false
	}
	return bestSlot, true
}

// rotateClient sends a client-bound MovePlayer (MoveModeReset; live test 2026-11-26: the client ignores
// MoveModeRotation for itself) at the player's current position. It does NOT touch World.Self.Yaw:
// the client applies only part of the turn, so the real yaw comes from its next PlayerAuthInput
// (see yawServo).
func rotateClient(ctx Ctx, w *World, yaw, pitch float32) error {
	if ctx == nil || w == nil {
		return nil
	}
	err := ctx.SendToClient(&packet.MovePlayer{
		EntityRuntimeID: w.Self.RuntimeID,
		Position:        w.Self.Pos,
		Pitch:           pitch,
		Yaw:             yaw,
		HeadYaw:         yaw,
		Mode:            packet.MoveModeReset,
		OnGround:        true,
		Tick:            w.Self.Tick,
	})
	return err
}

// cardinalYaw returns the Bedrock yaw (degrees) for a cardinal step (dx, dz):
// 0 = +Z (south), 90 = -X (west), 180 = -Z (north), -90 = +X (east).
func cardinalYaw(dx, dz int32) float32 {
	adx, adz := dx, dz
	if adx < 0 {
		adx = -adx
	}
	if adz < 0 {
		adz = -adz
	}
	if adx > adz {
		if dx > 0 {
			return -90
		}
		return 90
	}
	if dz < 0 {
		return 180
	}
	return 0
}

func isAirBlock(name string) bool {
	switch strings.TrimPrefix(name, "minecraft:") {
	case "air", "cave_air", "void_air":
		return true
	default:
		return false
	}
}

func isSolidGround(name string) bool {
	b := strings.TrimPrefix(name, "minecraft:")
	if b == "" {
		return false
	}
	switch b {
	case "air", "cave_air", "void_air",
		"water", "flowing_water", "lava", "flowing_lava",
		"torch", "soul_torch", "redstone_torch", "unlit_redstone_torch",
		"wheat", "carrots", "potatoes", "beetroot", "nether_wart",
		"tallgrass", "short_grass", "fern", "snow_layer", "fire", "soul_fire",
		"web", "cobweb", "rail", "golden_rail", "detector_rail", "activator_rail":
		return false
	default:
		return true
	}
}
