package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// attackEntity sends a server-bound attack transaction and optional arm swing for target e.
func attackEntity(ctx Ctx, w *World, e *Entity, swing bool) error {
	slot, held, _ := prepareWeapon(ctx, w) // AutoWeapon, when on, swaps to the best weapon first
	err := ctx.SendToServer(&packet.InventoryTransaction{
		TransactionData: &protocol.UseItemOnEntityTransactionData{
			TargetEntityRuntimeID: e.RuntimeID,
			ActionType:            protocol.UseItemOnEntityActionAttack,
			HotBarSlot:            int32(slot),
			HeldItem:              held,
			Position:              w.Self.Pos,
		},
	})
	if err != nil {
		return err
	}
	if swing {
		return ctx.SendToServer(&packet.Animate{
			ActionType:      packet.AnimateActionSwingArm,
			EntityRuntimeID: w.Self.RuntimeID,
		})
	}
	return nil
}

// KillAura automatically attacks nearby living entities within range.
type KillAura struct {
	*Base
	rng   *FloatSetting
	cps   *IntSetting
	who   targetFilter
	multi *BoolSetting
	swing *BoolSetting
	los   *BoolSetting

	acc  int
	dead map[uint64]bool
}

func init() { Register(func() Module { return NewKillAura() }) }

// NewKillAura returns a disabled KillAura module.
func NewKillAura() *KillAura {
	b := NewBase("killaura", "KillAura", CatCombat, "Automatically attacks nearby living entities.")
	who := b.richTargetSettings(targetOpts{
		players: false, hostile: true, passive: false,
		rangeDef: 3.6, rangeMin: 1, rangeMax: 6, rangeStep: 0.1,
		ignoreFriends: true,
	})
	return &KillAura{
		Base:  b,
		rng:   who.rng,
		cps:   b.Int("cps", "CPS", 10, 1, 20),
		who:   who,
		multi: b.Bool("multi", "Multi", false),
		swing: b.Bool("swing", "Swing", true),
		los:   b.Bool("line_of_sight", "Line of sight", true),
	}
}

func (m *KillAura) OnDisable(Ctx, *World) error {
	m.acc = 0
	m.dead = nil
	return nil
}

func (m *KillAura) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.UpdateAttributes:
		for _, a := range p.Attributes {
			if a.Name == "minecraft:health" {
				if a.Value <= 0 {
					if m.dead == nil {
						m.dead = map[uint64]bool{}
					}
					m.dead[p.EntityRuntimeID] = true
				} else {
					delete(m.dead, p.EntityRuntimeID)
				}
			}
		}
	case *packet.AddActor:
		delete(m.dead, p.EntityRuntimeID)
	case *packet.AddPlayer:
		delete(m.dead, p.EntityRuntimeID)
	case *packet.ChangeDimension:
		m.dead = nil
	}
	return pk, false
}

func (m *KillAura) OnTick(ctx Ctx, w *World) error {
	pruneDead(m.dead, w)
	if w.Self.Dead || w.Self.Tick == 0 {
		return nil
	}
	m.acc += m.cps.Value
	if m.acc < 20 {
		return nil
	}

	candidates := m.who.selectTargets(w, m.killauraKeep)
	if m.los != nil && m.los.Value && (w.BlockAt != nil || w.BlockStateAt != nil) && len(candidates) > 0 {
		eye := w.Self.Pos
		filtered := candidates[:0]
		for _, e := range candidates {
			if w.DistanceToBox(e) <= 1.2 || minerSees(w, eye, minerMobEye(e)) {
				filtered = append(filtered, e)
			}
		}
		candidates = filtered
	}
	if len(candidates) == 0 {
		m.acc = 20
		return nil
	}
	m.acc -= 20

	limit := 1
	if m.multi.Value {
		limit = min(3, len(candidates))
	}
	for _, target := range candidates[:limit] {
		if err := attackEntity(ctx, w, target, m.swing.Value); err != nil {
			return err
		}
	}
	return nil
}

func (m *KillAura) killauraKeep(e *Entity) bool {
	if !e.IsLiving() || e.Health < 0 || m.dead[e.RuntimeID] {
		return false
	}
	return m.who.match(e)
}
