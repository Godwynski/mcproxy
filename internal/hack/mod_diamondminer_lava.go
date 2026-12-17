package hack

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/miner"
)

// Lava plugging: diamonds sit in the deepslate lava band, so an ore with a little still lava beside it is
// not skipped. The lava is filled with a block (clicking the still-solid block between it and the player)
// before the block next to it is broken, the same rule the Ancient Debris tunnel uses (lavaPlugsAround).

// minerPlug is one block being placed into approved lava.
type minerPlug struct {
	active  bool
	lava    miner.Pos // lava cell to fill
	through miner.Pos // solid block clicked (the block about to be dug)
	face    int32
	clicked mgl32.Vec3
	aimed   int // inputs spent looking at the click point
	wait    int // inputs waiting for the server to confirm the block
}

// plugEnabled reports whether lava near ores may be plugged: packet movement only (the puppet must aim the
// click), never in unsafe mode (it ignores lava anyway) or area mining (its own dig rules).
func (m *DiamondMiner) plugEnabled() bool {
	return m.plugLava != nil && m.plugLava.Value && m.packetMode() && !m.isUnsafe() && !m.area.active
}

// minerPlugBlockSlot returns the biggest stack (0..35) of a block the miner may place, or -1.
func minerPlugBlockSlot(w *World) int {
	best, bestN := -1, 0
	for i := 0; i < min(36, len(w.Inventory)); i++ {
		it := w.Inventory[i]
		if it.Stack.Count > 0 && minerSealBlocks[strings.TrimPrefix(w.ItemName(it), "minecraft:")] && int(it.Stack.Count) > bestN {
			best, bestN = i, int(it.Stack.Count)
		}
	}
	return best
}

// approvePlugs approves the lava beside each candidate ore that may be plugged. The planner then reads it
// as a wall it never digs, and the miner fills it before breaking the block next to it.
func (m *DiamondMiner) approvePlugs(w *World, ores []miner.Pos) {
	if !m.plug.active {
		clear(m.plugOK)
	}
	if !m.plugEnabled() || minerPlugBlockSlot(w) < 0 {
		return
	}
	for _, ore := range ores {
		if m.noPlug[ore] {
			continue
		}
		plugs, why := lavaPlugsAround(w, ore)
		if why != "" {
			continue
		}
		for _, l := range plugs {
			m.plugOK[l] = ore
		}
	}
}

// plugNextTo returns approved lava next to the block about to be dug, which must be plugged first.
func (m *DiamondMiner) plugNextTo(w *World, dig miner.Pos) (miner.Pos, bool) {
	for _, d := range [6]miner.Pos{{X: 1}, {X: -1}, {Z: 1}, {Z: -1}, {Y: 1}, {Y: -1}} {
		nb := miner.Pos{X: dig.X + d.X, Y: dig.Y + d.Y, Z: dig.Z + d.Z}
		if _, ok := m.plugOK[nb]; !ok {
			continue
		}
		if name, ok := w.Block(nb.X, nb.Y, nb.Z); ok && isLava(name) {
			return nb, true
		}
		delete(m.plugOK, nb) // already filled
	}
	return miner.Pos{}, false
}

// beginPlug starts filling lava through the solid block next to it.
func (m *DiamondMiner) beginPlug(ctx Ctx, w *World, through, lava miner.Pos) {
	face, clicked := blockFaceForStep(lava.X-through.X, lava.Z-through.Z)
	switch lava.Y - through.Y {
	case 1:
		face, clicked = 1, mgl32.Vec3{0.5, 1, 0.5}
	case -1:
		face, clicked = 0, mgl32.Vec3{0.5, 0, 0.5}
	}
	m.plug = minerPlug{active: true, lava: lava, through: through, face: face, clicked: clicked}
	m.setForward(ctx, w, false)
	m.lastProgressTick = m.tickCount
	slog.Debug("miner plug lava", "lava", lava, "through", through, "ore", m.plugOK[lava])
}

// plugLook is where the puppet looks while plugging: the face it is about to click.
func (m *DiamondMiner) plugLook() (mgl32.Vec3, bool) {
	if !m.plug.active {
		return mgl32.Vec3{}, false
	}
	t := m.plug.through
	return mgl32.Vec3{float32(t.X) + m.plug.clicked.X(), float32(t.Y) + m.plug.clicked.Y(), float32(t.Z) + m.plug.clicked.Z()}, true
}

// plugInput places the plug block on this PlayerAuthInput, waiting for the server to confirm it.
func (m *DiamondMiner) plugInput(ctx Ctx, w *World, p *packet.PlayerAuthInput) {
	pl := &m.plug
	name, ok := w.Block(pl.lava.X, pl.lava.Y, pl.lava.Z)
	if !ok || !isLava(name) {
		// Filled (or the lava is gone): the dig goes on and re-checks safety live.
		delete(m.plugOK, pl.lava)
		m.plug = minerPlug{}
		m.lastProgressTick = m.tickCount
		return
	}
	if pl.wait > 0 {
		if pl.wait++; pl.wait > minerSealConfirmTicks {
			m.plugFailed(ctx, w, "the server did not place the block over its lava")
		}
		return
	}
	if !m.stillForItemUse() {
		return
	}
	slot := minerSealSlot(w)
	if slot < 0 {
		src := minerPlugBlockSlot(w)
		if src < 9 || m.sup.invBusy() || !m.stageToHotbar(ctx, w, src) {
			m.plugFailed(ctx, w, "no block to put over its lava")
		}
		return
	}
	if w.Self.HeldSlot != slot {
		equipHotbarSlot(ctx, w, slot)
		pl.aimed = 0
		return
	}
	if pl.aimed++; pl.aimed < 2 { // the server sees the new rotation one input before the click
		return
	}
	t := pl.through
	if injectClickBlockFace(w, p, protocol.BlockPos{t.X, t.Y, t.Z}, pl.face, pl.clicked, slot, w.Inventory[slot]) {
		pl.wait = 1
		m.lastProgressTick = m.tickCount
	}
}

// plugFailed gives up plugging for the ore the lava guarded: the planner sees the lava again and goes
// elsewhere.
func (m *DiamondMiner) plugFailed(ctx Ctx, w *World, why string) {
	ore, ok := m.plugOK[m.plug.lava]
	m.plug = minerPlug{}
	if ok {
		m.noPlug[ore] = true
		for l, owner := range m.plugOK {
			if owner == ore {
				delete(m.plugOK, l)
			}
		}
		slog.Info("miner: skipping diamond ore", "ore", ore, "why", why)
		if ctx != nil {
			_ = ctx.Say(fmt.Sprintf("DiamondMiner: skipping diamond ore at (%d, %d, %d): %s", ore.X, ore.Y, ore.Z, why))
		}
	}
	m.stopPlan(ctx, w)
}
