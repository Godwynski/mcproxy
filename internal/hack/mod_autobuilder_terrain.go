package hack

import (
	"slices"

	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type builderTerrainReport struct {
	extras   int
	unloaded int
	issues   []BuilderIssue
}

func (b *AutoBuilder) localAt(world mcstructure.Pos) mcstructure.Pos {
	return mcstructure.Pos{X: world.X - b.origin.X, Y: world.Y - b.origin.Y, Z: world.Z - b.origin.Z}
}

func (b *AutoBuilder) selectedLocal(local mcstructure.Pos) bool {
	return b.job != nil && (b.job.Config.Layer == nil || local.Y == *b.job.Config.Layer) &&
		(b.job.Config.Region == nil || b.job.Config.Region.Contains(local))
}

func (b *AutoBuilder) plannedAir(world mcstructure.Pos) bool {
	local := b.localAt(world)
	return b.structure != nil && b.selectedLocal(local) && b.structure.ExplicitAir(local, b.rotation, b.mirror)
}

func (b *AutoBuilder) checkTerrain(w *World) builderTerrainReport {
	var report builderTerrainReport
	if b.structure == nil || b.job == nil {
		return report
	}
	air := mcstructure.HashBlockState("minecraft:air", nil)
	sections := make(map[mcstructure.Pos]*[4096]uint32)
	b.structure.ForEachAir(func(pos mcstructure.Pos) bool {
		local := b.structure.TransformLocal(pos, b.rotation, b.mirror)
		if !b.selectedLocal(local) {
			return true
		}
		position := mcstructure.Pos{X: b.origin.X + local.X, Y: b.origin.Y + local.Y, Z: b.origin.Z + local.Z}
		if b.skipCells[position] || b.isScaffoldPosition(position) || b.airLayerSkipped(local.Y) {
			return true
		}
		var loaded bool
		var id uint32
		var name string
		if w.Self.Dimension == b.originDim {
			if w.BlockIDsSub != nil {
				key := mcstructure.Pos{X: position.X >> 4, Y: position.Y >> 4, Z: position.Z >> 4}
				ids, found := sections[key]
				if !found {
					ids, _ = w.BlockIDsSub(b.originDim, key.X, key.Y, key.Z)
					sections[key] = ids
				}
				if ids != nil {
					loaded = true
					id = ids[((position.X&15)<<8)|((position.Z&15)<<4)|(position.Y&15)]
					if id == air {
						return true
					}
					name = b.blockName(id)
				}
			} else {
				loaded, id, name = b.blockInfoAt(w, position)
			}
		}
		if !loaded {
			report.unloaded++
			return true
		}
		if id == air || mcstructure.IsReplaceableBlock(name) { // prepareTerrain leaves grass, snow and water
			return true
		}
		report.extras++
		if len(report.issues) < 100 {
			report.issues = append(report.issues, BuilderIssue{Pos: position, Block: "minecraft:air", Found: name, Kind: "misplaced"})
		}
		return true
	})
	return report
}

func (b *AutoBuilder) isScaffoldPosition(pos mcstructure.Pos) bool {
	for _, owned := range b.job.Scaffolds {
		if owned.Pos == pos {
			return true
		}
	}
	return false
}

func (b *AutoBuilder) airLayerSkipped(layer int32) bool {
	for _, skipped := range b.job.TerrainSkippedLayers {
		if skipped == layer {
			return true
		}
	}
	return false
}

func (b *AutoBuilder) prepareTerrain(ctx Ctx, w *World, p *packet.PlayerAuthInput) bool {
	if b.job == nil || !b.job.Config.Terrain {
		return false
	}
	return b.eachNearby(p.Position, func(pos mcstructure.Pos) bool {
		if !b.plannedAir(pos) || b.skipCells[pos] || b.isScaffoldPosition(pos) || b.airLayerSkipped(pos.Y-b.origin.Y) {
			return false
		}
		loaded, _, name := b.blockInfoAt(w, pos)
		if !loaded || name == "" || mcstructure.IsReplaceableBlock(name) || builderHazard(name) {
			return false
		}
		return b.startExcavation(ctx, w, p, pos, "terrain")
	})
}

// clearsOnly reports a job that only takes blocks away: it has nothing to place and is done all the same.
func (b *AutoBuilder) clearsOnly() bool {
	return b.job != nil && b.job.Config.Terrain && b.blueprint != nil && len(b.blueprint.Blocks) == 0
}

// walkToDig goes to blocks out of reach that the job has to break.
func (b *AutoBuilder) walkToDig(w *World, p *packet.PlayerAuthInput) bool {
	if b.job == nil || !b.job.Config.automatic() || !b.job.Config.Terrain && !b.job.Config.Replace || 
		w.Self.Tick < b.navigator.nextPlan[walkTouch] || w.Self.Tick < b.digLook {
		return false
	}
	b.digLook = w.Self.Tick + builderPlanWait
	var targets []mcstructure.Pos
	if b.job.Config.Terrain {
		for _, issue := range b.checkTerrain(w).issues {
			targets = append(targets, issue.Pos)
		}
	}
	if b.job.Config.Replace {
		for _, block := range b.blueprint.Blocks {
			if !b.scoped(block) || b.skipCells[block.Pos] {
				continue
			}
			if state, rid, _ := b.classifyWorldCell(w, block); state == cellWrong && !b.tunableBlock(block, rid) {
				targets = append(targets, block.Pos)
			}
		}
	}
	targets = slices.DeleteFunc(targets, func(pos mcstructure.Pos) bool {
		return b.excavation.tries[pos] >= b.maxAttempts.Value || b.attempts[pos] >= b.maxAttempts.Value
	})
	return len(targets) > 0 && b.planMovement(w, p.Position, targets, walkTouch)
}
