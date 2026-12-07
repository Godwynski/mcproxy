package hack

import (
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var farmlandSeeds = []string{
	"minecraft:wheat_seeds",
	"minecraft:carrot",
	"minecraft:potato",
	"minecraft:beetroot_seeds",
}

// AutoFarm harvests mature crops within reach and optionally replants seeds on farmland.
type AutoFarm struct {
	*Base
	radius  *FloatSetting
	replant *BoolSetting
	delay   *IntSetting

	cooldown     int
	restoreSlot  int
	borrowedSlot int
	replantHint  map[protocol.BlockPos]string
}

func init() { Register(func() Module { return NewAutoFarm() }) }

// NewAutoFarm returns a disabled AutoFarm module.
func NewAutoFarm() *AutoFarm {
	b := NewBase("autofarm", "AutoFarm", CatWorld, "Harvests mature crops within reach and replants seeds on farmland.")
	return &AutoFarm{
		Base:         b,
		radius:       b.Float("radius", "Radius", 4, 1, maxBlockReach, 0.5),
		replant:      b.Bool("replant", "Replant", true),
		delay:        b.Int("delay", "Delay (ticks)", 4, 1, 40),
		restoreSlot:  -1,
		borrowedSlot: -1,
		replantHint:  map[protocol.BlockPos]string{},
	}
}

func (m *AutoFarm) reset(w *World) {
	m.cooldown = 0
	m.restoreSlot = -1
	m.borrowedSlot = -1
	clear(m.replantHint)
	if w != nil {
		w.Self.setSlotBorrow(slotBorrowAutoFarm, false)
	}
}

func (m *AutoFarm) OnEnable(_ Ctx, w *World) error { m.reset(w); return nil }

func (m *AutoFarm) OnDisable(ctx Ctx, w *World) error {
	restore, borrowed := m.restoreSlot, m.borrowedSlot
	m.reset(w)
	if restore >= 0 && !w.Self.Dead && w.Self.HeldSlot == borrowed && !w.Self.SlotBorrowed() {
		equipHotbarSlot(ctx, w, restore)
	}
	return nil
}

func (m *AutoFarm) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch pk.(type) {
	case *packet.Respawn, *packet.ChangeDimension:
		m.reset(w)
	}
	return pk, false
}

func (m *AutoFarm) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if eq, ok := pk.(*packet.MobEquipment); ok {
		if eq.EntityRuntimeID == w.Self.RuntimeID && eq.WindowID == protocol.WindowIDInventory &&
			m.restoreSlot >= 0 && int(eq.HotBarSlot) != m.borrowedSlot {
			m.restoreSlot = -1
			m.borrowedSlot = -1
			w.Self.setSlotBorrow(slotBorrowAutoFarm, false)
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
		w.Self.setSlotBorrow(slotBorrowAutoFarm, false)
		if !w.Self.Dead && w.Self.HeldSlot == borrowed && !w.Self.SlotBorrowed() {
			equipHotbarSlot(ctx, w, slot)
		}
	}
	if w.Self.Dead {
		return p, false
	}
	if m.cooldown > 0 {
		m.cooldown--
		return p, false
	}

	reach := math.Min(m.radius.Value, maxBlockReach)
	clientBreaking := false
	if actions, has := p.BlockActions.Value(); has && len(actions) > 0 {
		clientBreaking = true
	}
	if !w.Self.Breaking() && !w.Self.SlotBorrowed() && !clientBreaking {
		if cropPos, seed, found := m.findMatureCrop(w, p.Position, reach); found {
			// Crops have 0 hardness (instant break in vanilla): StartBreak + PredictDestroy + StopBreak.
			if injectBlockActions(p,
				protocol.PlayerBlockAction{Action: protocol.PlayerActionStartBreak, BlockPos: cropPos, Face: 1},
				protocol.PlayerBlockAction{Action: protocol.PlayerActionPredictDestroyBlock, BlockPos: cropPos, Face: 1},
				protocol.PlayerBlockAction{Action: protocol.PlayerActionStopBreak, BlockPos: cropPos, Face: 1},
			) {
				w.Self.markSyntheticBreak(p.Tick)
				soil := protocol.BlockPos{cropPos.X(), cropPos.Y() - 1, cropPos.Z()}
				m.replantHint[soil] = seed
				m.cooldown = max(0, m.delay.Value-1)
			}
			return p, false
		}
	}

	if !m.replant.Value || w.Self.SlotBorrowed() || w.Self.Breaking() {
		return p, false
	}
	if !p.InputData.Present() || p.InputData.Len() <= packet.InputFlagPerformItemInteraction {
		return p, false
	}
	if soilPos, seedSlot, found := m.findReplantTarget(w, p.Position, reach); found {
		if _, already := p.ItemInteractionData.Value(); !already && !p.InputData.Load(packet.InputFlagPerformItemInteraction) {
			orig := w.Self.HeldSlot
			if seedSlot != orig {
				equipHotbarSlot(ctx, w, seedSlot)
				m.restoreSlot = orig
				m.borrowedSlot = seedSlot
				w.Self.setSlotBorrow(slotBorrowAutoFarm, true)
			}
			if injectClickBlock(w, p, soilPos, seedSlot, w.Inventory[seedSlot]) {
				delete(m.replantHint, soilPos)
				m.cooldown = max(0, m.delay.Value-1)
			}
		}
	}
	return p, false
}

func (m *AutoFarm) findMatureCrop(w *World, eye mgl32.Vec3, reach float64) (protocol.BlockPos, string, bool) {
	r := int32(math.Ceil(reach))
	ex, ey, ez := int32(math.Floor(float64(eye.X()))), int32(math.Floor(float64(eye.Y()))), int32(math.Floor(float64(eye.Z())))

	var bestPos protocol.BlockPos
	var bestSeed string
	bestDist := math.MaxFloat64
	found := false

	for dx := -r; dx <= r; dx++ {
		for dy := -r; dy <= r; dy++ {
			for dz := -r; dz <= r; dz++ {
				pos := protocol.BlockPos{ex + dx, ey + dy, ez + dz}
				dist := blockCenterDist(eye, pos)
				if dist > reach || dist >= bestDist {
					continue
				}
				name, states, ok := w.BlockState(pos.X(), pos.Y(), pos.Z())
				if !ok {
					continue
				}
				if seed, mature := matureCropSeed(name, states); mature {
					bestPos, bestSeed, bestDist, found = pos, seed, dist, true
				}
			}
		}
	}
	return bestPos, bestSeed, found
}

func (m *AutoFarm) findReplantTarget(w *World, eye mgl32.Vec3, reach float64) (protocol.BlockPos, int, bool) {
	r := int32(math.Ceil(reach))
	ex, ey, ez := int32(math.Floor(float64(eye.X()))), int32(math.Floor(float64(eye.Y()))), int32(math.Floor(float64(eye.Z())))

	var bestPos protocol.BlockPos
	bestSlot := -1
	bestDist := math.MaxFloat64

	for dx := -r; dx <= r; dx++ {
		for dy := -r; dy <= r; dy++ {
			for dz := -r; dz <= r; dz++ {
				pos := protocol.BlockPos{ex + dx, ey + dy, ez + dz}
				dist := blockCenterDist(eye, pos)
				if dist > reach || dist >= bestDist {
					continue
				}
				name, _, ok := w.BlockState(pos.X(), pos.Y(), pos.Z())
				if !ok {
					continue
				}
				b := strings.TrimPrefix(name, "minecraft:")
				if b != "farmland" && !(b == "soul_sand" && m.replantHint[pos] == "minecraft:nether_wart") {
					continue
				}
				aboveName, _, aboveOk := w.BlockState(pos.X(), pos.Y()+1, pos.Z())
				if !aboveOk || !isAirBlock(aboveName) {
					continue
				}
				slot := m.pickSeedSlot(w, pos, b)
				if slot < 0 {
					continue
				}
				bestPos, bestSlot, bestDist = pos, slot, dist
			}
		}
	}
	return bestPos, bestSlot, bestSlot >= 0
}

func (m *AutoFarm) pickSeedSlot(w *World, soil protocol.BlockPos, soilName string) int {
	if hint := m.replantHint[soil]; hint != "" {
		if slot := findHotbarExact(w, hint); slot >= 0 {
			return slot
		}
	}
	if soilName != "farmland" {
		return -1
	}
	for _, seed := range farmlandSeeds {
		if slot := findHotbarExact(w, seed); slot >= 0 {
			return slot
		}
	}
	return -1
}

func findHotbarExact(w *World, want string) int {
	limit := min(9, len(w.Inventory))
	for i := 0; i < limit; i++ {
		if w.ItemName(w.Inventory[i]) == want {
			return i
		}
	}
	return -1
}

// matureCropSeed reports whether block name+states is a mature harvestable crop and returns
// the corresponding seed item name.
func matureCropSeed(name string, states map[string]any) (string, bool) {
	if len(states) == 0 {
		return "", false
	}
	switch strings.TrimPrefix(name, "minecraft:") {
	case "wheat":
		if v, ok := stateInt(states, "growth"); ok && v >= 7 {
			return "minecraft:wheat_seeds", true
		}
	case "carrots":
		if v, ok := stateInt(states, "growth"); ok && v >= 7 {
			return "minecraft:carrot", true
		}
	case "potatoes":
		if v, ok := stateInt(states, "growth"); ok && v >= 7 {
			return "minecraft:potato", true
		}
	case "beetroot":
		if v, ok := stateInt(states, "growth"); ok && v >= 3 {
			return "minecraft:beetroot_seeds", true
		}
	case "nether_wart":
		if v, ok := stateInt(states, "age"); ok && v >= 3 {
			return "minecraft:nether_wart", true
		}
	}
	return "", false
}

func stateInt(states map[string]any, key string) (int, bool) {
	raw, ok := states[key]
	if !ok {
		return 0, false
	}
	switch v := raw.(type) {
	case int:
		return v, true
	case int32:
		return int(v), true
	case int64:
		return int(v), true
	case uint8:
		return int(v), true
	case uint32:
		return int(v), true
	default:
		return 0, false
	}
}
