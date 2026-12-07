package hack

import (
	"fmt"
	"slices"

	"mcproxy/internal/mcstructure"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (b *AutoBuilder) tryScaffold(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if b.job == nil || b.job.Config.Mode == "manual" || b.job.Config.MaxScaffold <= len(b.job.Scaffolds) ||
		b.job.Config.Scaffold == "" {
		return false
	}
	name := b.job.Config.Scaffold
	slot := -1
	for i := 0; i < min(9, len(w.Inventory)); i++ {
		if w.ItemName(w.Inventory[i]) == name {
			slot = i
			break
		}
	}
	if slot < 0 && b.autoPull.Value {
		for i := 9; i < min(36, len(w.Inventory)); i++ {
			if w.ItemName(w.Inventory[i]) == name && w.Inventory[i].Stack.Count > 0 {
				if b.stageToHotbar(ctx, w, i) {
					b.invCooldown = builderInvCooldownTicks
				}
				return true
			}
		}
	}
	if slot < 0 {
		return false
	}
	feet := p.Position.Sub(mgl32.Vec3{0, EyeHeight, 0})
	return b.eachNearby(p.Position, func(target mcstructure.Pos) bool {
		i, ok := b.blueprint.ByPos[target]
		if !ok {
			return false
		}
		want := b.blueprint.Blocks[i]
		if !b.scoped(want) || b.skipCells[target] || !b.matchesFilter(w, want) || !mcstructure.SupportCanBeRemoved(want) ||
			(findHotbarItemForBlock(w, want) < 0 && findMainInvItemForBlock(w, want) < 0) {
			return false
		}
		state, _, _ := b.classifyWorldCell(w, want)
		if state != cellEmpty {
			return false
		}
		if _, canPlace := mcstructure.PlanPlacement(want, func(pos mcstructure.Pos) (bool, string) {
			return b.supportAt(w, pos)
		}, false); canPlace {
			return false
		}
		candidates := make([]mcstructure.Pos, 0, 8)
		for depth := int32(1); depth <= 4; depth++ {
			candidates = append(candidates, mcstructure.Pos{X: target.X, Y: target.Y - depth, Z: target.Z})
		}
		for _, off := range [][2]int32{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
			candidates = append(candidates, mcstructure.Pos{X: target.X + off[0], Y: target.Y, Z: target.Z + off[1]})
		}
		for _, pos := range candidates {
			if !b.scaffoldSpace(w, feet, pos) {
				continue
			}
			rid := mcstructure.HashBlockState(name, nil)
			block := mcstructure.PlacedBlock{Pos: pos, Name: name, ItemName: name, ExactHash: rid, DefaultHash: rid}
			plan, canPlace := mcstructure.PlanPlacementWhere(block, func(p mcstructure.Pos) (bool, string) {
				return b.supportAt(w, p)
			}, false, func(plan mcstructure.PlacementPlan) bool {
				return b.canClick(w, p.Position, plan, b.reach.Value)
			})
			if !canPlace {
				continue
			}
			if w.Self.HeldSlot != slot {
				b.borrowBuilderSlot(ctx, w, slot)
				if b.realmSafe.Value {
					b.swapSettle = 1
					b.activity = "Selecting temporary support slot"
					return true
				}
			}
			next := *b.job
			next.Scaffolds = append(slices.Clone(next.Scaffolds), builderScaffold{Pos: pos, ID: rid})
			if err := b.persistJob(&next); err != nil {
				b.addJobEvent("Could not save scaffold ownership: " + err.Error())
				return false
			}
			b.job = &next
			click := protocol.BlockPos{plan.Support.X, plan.Support.Y, plan.Support.Z}
			if plan.NeedSneak && p.InputData.Len() > packet.InputFlagSneaking {
				p.InputData.Set(packet.InputFlagSneaking)
			}
			if !injectClickBlockFace(w, p, click, plan.Face, mgl32.Vec3(plan.Clicked), slot, w.Inventory[slot]) {
				b.removeScaffoldRecord(pos)
				return false
			}
			if b.realmSafe.Value && ctx != nil {
				_ = ctx.SendToServer(&packet.Animate{
					ActionType:      packet.AnimateActionSwingArm,
					EntityRuntimeID: w.Self.RuntimeID,
				})
			}
			b.inFlight[pos] = builderInFlight{sentTick: p.Tick, block: block, scaffold: true}
			b.activity = fmt.Sprintf("Placing temporary support at %d %d %d", pos.X, pos.Y, pos.Z)
			return true
		}
		return false
	})
}

func (b *AutoBuilder) scaffoldSpace(w *World, feet mgl32.Vec3, pos mcstructure.Pos) bool {
	if _, occupied := b.blueprint.ByPos[pos]; occupied || builderCellOccupied(w, feet, pos) {
		return false
	}
	for _, linked := range b.blueprint.Linked {
		if linked.Pos == pos {
			return false
		}
	}
	for _, scaffold := range b.job.Scaffolds {
		if scaffold.Pos == pos {
			return false
		}
	}
	loaded, _, name := b.blockInfoAt(w, pos)
	return loaded && (name == "minecraft:air" || name == "minecraft:cave_air" || name == "minecraft:void_air")
}

func (b *AutoBuilder) confirmScaffold(pos mcstructure.Pos, rid uint32) {
	if b.job == nil {
		return
	}
	for i := range b.job.Scaffolds {
		scaffold := &b.job.Scaffolds[i]
		if scaffold.Pos == pos {
			scaffold.ID = rid
			scaffold.Confirmed = true
			if err := b.checkpoint(); err != nil {
				b.addJobEvent("Could not save scaffold ownership: " + err.Error())
			}
			return
		}
	}
}

func (b *AutoBuilder) removeScaffoldRecord(pos mcstructure.Pos) {
	if b.job == nil {
		return
	}
	b.job.Scaffolds = slices.DeleteFunc(b.job.Scaffolds, func(scaffold builderScaffold) bool { return scaffold.Pos == pos })
	if err := b.checkpoint(); err != nil {
		b.addJobEvent("Could not save scaffold cleanup: " + err.Error())
	}
}

func (b *AutoBuilder) cleanScaffolding(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if b.job == nil || !b.cleaning {
		return false
	}
	for i := len(b.job.Scaffolds) - 1; i >= 0; i-- {
		scaffold := b.job.Scaffolds[i]
		loaded, rid, name := b.blockInfoAt(w, scaffold.Pos)
		if !loaded {
			continue
		}
		if scaffold.ID != rid {
			if mcstructure.IsReplaceableBlock(name) && !builderHazard(name) {
				b.removeScaffoldRecord(scaffold.Pos)
				b.activity = "Temporary support is already clear"
				return true
			}
			continue
		}
		if scaffold.Confirmed && b.startExcavation(ctx, w, p, scaffold.Pos, "scaffold") {
			return true
		}
	}
	b.cleaning = false
	if b.cleanupOnly {
		b.cleanupOnly = false
		b.job.State = "paused"
		b.setEnabled(false)
		_ = b.OnDisable(ctx, w)
	}
	if len(b.job.Scaffolds) != 0 {
		b.activity = "Some scaffolding needs a reachable position or ownership review"
	}
	return true
}
