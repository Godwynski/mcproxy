package hack

import (
	"maps"
	"strings"

	"mcproxy/internal/mcstructure"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func builderInteractionProperty(name string) string {
	base := strings.TrimPrefix(name, "minecraft:")
	switch {
	case base == "lever",
		strings.HasSuffix(base, "_door") && base != "iron_door",
		strings.HasSuffix(base, "trapdoor") && base != "iron_trapdoor":
		return "open_bit"
	case base == "powered_repeater", base == "unpowered_repeater":
		return "repeater_delay"
	case base == "powered_comparator", base == "unpowered_comparator":
		return "output_subtract_bit"
	}
	return ""
}

func (b *AutoBuilder) tunableBlock(target mcstructure.PlacedBlock, rid uint32) bool {
	key := builderInteractionProperty(target.Name)
	if key == "" || target.States[key] == nil {
		return false
	}
	actual, properties, known := mcstructure.VanillaState(rid)
	if !known || actual != target.Name || properties[key] == nil {
		return false
	}
	candidate := maps.Clone(properties)
	candidate[key] = target.States[key]
	return rid != target.ExactHash && mcstructure.HashBlockState(actual, candidate) == target.ExactHash
}

func (b *AutoBuilder) tryTuneState(w *World, p *packet.PlayerAuthInput) bool {
	if b.job == nil {
		return false
	}
	slot := w.Self.HeldSlot
	if slot < 0 || slot >= min(9, len(w.Inventory)) || p.InputData.Len() <= packet.InputFlagSneaking ||
		p.InputData.Load(packet.InputFlagSneaking) {
		return false
	}
	return b.eachNearby(p.Position, func(pos mcstructure.Pos) bool {
		i, exists := b.blueprint.ByPos[pos]
		if !exists || b.skipCells[pos] || b.attempts[pos] >= b.maxAttempts.Value ||
			b.places.skipped(pos, p.Tick) || (!b.job.Config.Replace && !b.tuneOwned[pos]) {
			return false
		}
		block := b.blueprint.Blocks[i]
		if !b.scoped(block) {
			return false
		}
		loaded, rid, _ := b.blockInfoAt(w, pos)
		if !loaded || !b.tunableBlock(block, rid) {
			return false
		}
		plan, ok := b.interactionFace(w, p.Position, pos)
		if !ok || !injectClickBlockFace(w, p, protocol.BlockPos{pos.X, pos.Y, pos.Z}, plan.Face,
			mgl32.Vec3(plan.Clicked), slot, w.Inventory[slot]) {
			return false
		}
		b.places.send(pos, p.Tick, slot, builderPlaceMeta{block: block, adjusting: true})
		b.attempts[pos]++
		b.activity = "Adjusting the state of " + block.Name
		return true
	})
}
