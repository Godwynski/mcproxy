package hack

import (
	"math"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// What stands in the world where the plan has a block.

func (m *AutoBuilder) blockInfoAt(w *World, pos mcstructure.Pos) (ok bool, hash uint32, name string) {
	if w == nil || w.Self.Dimension != m.originDim {
		return false, 0, ""
	}
	if w.BlockIDAt != nil {
		rid, got := w.BlockIDAt(pos.X, pos.Y, pos.Z)
		if !got {
			return false, 0, ""
		}
		return true, rid, m.blockName(rid)
	}
	if w.BlockAt != nil || w.BlockStateAt != nil {
		n, states, got := w.BlockState(pos.X, pos.Y, pos.Z)
		if got {
			return true, mcstructure.HashBlockState(n, states), n
		}
	}
	return false, 0, ""
}

func (m *AutoBuilder) blockName(rid uint32) string {
	if n, known := xray.BlockName(rid); known {
		return n
	}
	if m.blueprint != nil {
		if n, known := m.blueprint.PaletteHashToName[rid]; known {
			return n
		}
	}
	n, _, _ := mcstructure.VanillaState(rid)
	return n
}

func (m *AutoBuilder) supportAt(w *World, pos mcstructure.Pos) (bool, string) {
	ok, rid, name := m.blockInfoAt(w, pos)
	if !ok {
		return false, ""
	}
	if rid != 0 && replaceableBlockHashes[rid] {
		return false, name
	}
	if name != "" {
		if mcstructure.IsReplaceableBlock(name) || mcstructure.IsNonSolidBlock(name) {
			return false, name
		}
		return true, name
	}
	return false, ""
}

func (m *AutoBuilder) classifyWorldCell(w *World, b mcstructure.PlacedBlock) (builderCellState, uint32, string) {
	ok, rid, name := m.blockInfoAt(w, b.Pos)
	if !ok {
		return cellUnloaded, 0, ""
	}
	return classifyBuilderBlock(b, rid, name, m.strictStates.Value), rid, name
}

func classifyBuilderBlock(b mcstructure.PlacedBlock, rid uint32, name string, strict bool) builderCellState {
	if rid == b.ExactHash {
		return cellDone
	}
	if fluid := mcstructure.Fluid(b.Name); fluid != "" && mcstructure.Fluid(name) != "" {
		if mcstructure.FluidSource(rid) == fluid {
			return cellDone
		}
		return cellEmpty
	}
	if name != "" && name == b.Name && len(b.States) == 0 {
		return cellDone
	}
	if mcstructure.SameWhenPlaced(rid, b.Name, b.States) {
		return cellDone
	}
	if b.ItemsLeft(rid) > 0 {
		return cellNeedsMore
	}
	if !strict && name != "" && mcstructure.CanonicalBlockName(name) == mcstructure.CanonicalBlockName(b.Name) {
		return cellDone
	}
	if replaceableBlockHashes[rid] || (name != "" && mcstructure.IsReplaceableBlock(name)) {
		return cellEmpty
	}
	return cellWrong
}

// itemsLeft is how many items b's cell still takes.
func (m *AutoBuilder) itemsLeft(w *World, b mcstructure.PlacedBlock) int {
	_, rid, _ := m.blockInfoAt(w, b.Pos)
	if left := b.ItemsLeft(rid); left > 0 {
		return left
	}
	if m.tunableBlock(b, rid) {
		return 0 // it stands there and only needs a click
	}
	return b.Items()
}

func (m *AutoBuilder) computeStats(w *World, eye mgl32.Vec3) builderStats {
	if m.blueprint == nil {
		return builderStats{}
	}
	reach := math.Min(m.reach.Value, builderMaxReach)
	var st builderStats
	evaluate := func(b mcstructure.PlacedBlock, linked bool) {
		if !m.scoped(b) {
			return
		}
		st.total++
		if m.skipCells[b.Pos] {
			return
		}
		cs, _, _ := m.classifyWorldCell(w, b)
		switch cs {
		case cellDone:
			st.done++
		case cellWrong:
			st.wrong++
			st.remaining++
		case cellUnloaded:
			st.unloaded++
			st.remaining++
		case cellEmpty, cellNeedsMore:
			st.remaining++
			if !linked && blockCenterDist(eye, protocol.BlockPos{b.Pos.X, b.Pos.Y, b.Pos.Z}) <= reach &&
				findHotbarItemForBlock(w, b) >= 0 {
				st.readyInReach++
			}
		}
	}
	for _, b := range m.blueprint.Blocks {
		evaluate(b, false)
	}
	for _, b := range m.blueprint.Linked {
		evaluate(b, true)
	}
	return st
}
