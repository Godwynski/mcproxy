package hack

import (
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// AutoTorch places a hotbar torch on solid ground next to the player every N blocks walked.
type AutoTorch struct {
	*Base
	spacing *IntSetting

	hasLast      bool
	lastPos      mgl32.Vec3
	distWalked   float64
	restoreSlot  int
	borrowedSlot int
}

func init() { Register(func() Module { return NewAutoTorch() }) }

// NewAutoTorch returns a disabled AutoTorch module.
func NewAutoTorch() *AutoTorch {
	b := NewBase("autotorch", "AutoTorch", CatWorld, "Places a hotbar torch on solid ground every N blocks walked.")
	return &AutoTorch{
		Base:         b,
		spacing:      b.Int("spacing", "Spacing (blocks)", 8, 1, 32),
		restoreSlot:  -1,
		borrowedSlot: -1,
	}
}

func (m *AutoTorch) reset(w *World) {
	m.hasLast = false
	m.lastPos = mgl32.Vec3{}
	m.distWalked = 0
	m.restoreSlot = -1
	m.borrowedSlot = -1
	if w != nil {
		w.Self.setSlotBorrow(slotBorrowAutoTorch, false)
	}
}

func (m *AutoTorch) OnEnable(_ Ctx, w *World) error { m.reset(w); return nil }

func (m *AutoTorch) OnDisable(ctx Ctx, w *World) error {
	restore, borrowed := m.restoreSlot, m.borrowedSlot
	m.reset(w)
	if restore >= 0 && !w.Self.Dead && w.Self.HeldSlot == borrowed && !w.Self.SlotBorrowed() {
		equipHotbarSlot(ctx, w, restore)
	}
	return nil
}

func (m *AutoTorch) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.Respawn, *packet.ChangeDimension:
		m.reset(w)
	case *packet.MovePlayer:
		if p.EntityRuntimeID == w.Self.RuntimeID {
			m.hasLast = false
		}
	}
	return pk, false
}

func (m *AutoTorch) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if eq, ok := pk.(*packet.MobEquipment); ok {
		if eq.EntityRuntimeID == w.Self.RuntimeID && eq.WindowID == protocol.WindowIDInventory &&
			m.restoreSlot >= 0 && int(eq.HotBarSlot) != m.borrowedSlot {
			m.restoreSlot = -1
			m.borrowedSlot = -1
			w.Self.setSlotBorrow(slotBorrowAutoTorch, false)
		}
		return pk, false
	}
	p, ok := pk.(*packet.PlayerAuthInput)
	if !ok {
		return pk, false
	}
	if m.restoreSlot >= 0 {
		slot, borrowed := m.restoreSlot, m.borrowedSlot
		m.restoreSlot = -1
		m.borrowedSlot = -1
		w.Self.setSlotBorrow(slotBorrowAutoTorch, false)
		if !w.Self.Dead && w.Self.HeldSlot == borrowed && !w.Self.SlotBorrowed() {
			equipHotbarSlot(ctx, w, slot)
		}
	}
	if w.Self.Dead {
		m.hasLast = false
		return p, false
	}

	if m.hasLast {
		step := math.Hypot(float64(p.Position.X()-m.lastPos.X()), float64(p.Position.Z()-m.lastPos.Z()))
		if step < 10 { // ignore teleports
			m.distWalked += step
		}
	}
	m.lastPos = p.Position
	m.hasLast = true

	if m.distWalked < float64(m.spacing.Value) {
		return p, false
	}
	// Defer placement while another module borrows the hotbar or is mid-break so we don't
	// steal its slot or abort an in-progress break; distWalked stays ready for the next free tick.
	if w.Self.SlotBorrowed() || w.Self.Breaking() || w.Self.MinerActive() || w.Self.AutoTunnelActive() {
		return p, false
	}

	torchSlot := findHotbarTorch(w)
	if torchSlot < 0 {
		return p, false
	}

	under := underFeetPos(w)
	underName, underOk := w.Block(under.X(), under.Y(), under.Z())
	if !underOk || !isSolidGround(underName) {
		return p, false
	}

	ground, found := findTorchGround(w, p.Position, under)
	if !found {
		return p, false
	}
	if !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagPerformItemInteraction {
		return p, false
	}
	if _, already := p.ItemInteractionData.Value(); already || p.InputData.Load(packet.InputFlagPerformItemInteraction) {
		return p, false
	}

	orig := w.Self.HeldSlot
	if torchSlot != orig {
		equipHotbarSlot(ctx, w, torchSlot)
		m.restoreSlot = orig
		m.borrowedSlot = torchSlot
		w.Self.setSlotBorrow(slotBorrowAutoTorch, true)
	}
	if injectClickBlock(w, p, ground, torchSlot, w.Inventory[torchSlot]) {
		m.distWalked = 0
	}
	return p, false
}

func findHotbarTorch(w *World) int {
	limit := min(9, len(w.Inventory))
	for i := 0; i < limit; i++ {
		switch strings.TrimPrefix(w.ItemName(w.Inventory[i]), "minecraft:") {
		case "torch", "soul_torch":
			return i
		}
	}
	return -1
}

func findTorchGround(w *World, eye mgl32.Vec3, under protocol.BlockPos) (protocol.BlockPos, bool) {
	candidates := []protocol.BlockPos{
		{under.X() + 1, under.Y(), under.Z()},
		{under.X() - 1, under.Y(), under.Z()},
		{under.X(), under.Y(), under.Z() + 1},
		{under.X(), under.Y(), under.Z() - 1},
		under,
	}
	for _, g := range candidates {
		if blockCenterDist(eye, g) > maxBlockReach {
			continue
		}
		gName, gOk := w.Block(g.X(), g.Y(), g.Z())
		if !gOk || !isSolidGround(gName) {
			continue
		}
		aName, aOk := w.Block(g.X(), g.Y()+1, g.Z())
		if !aOk || !isAirBlock(aName) {
			continue
		}
		return g, true
	}
	return protocol.BlockPos{}, false
}
