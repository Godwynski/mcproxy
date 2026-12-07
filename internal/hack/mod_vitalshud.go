package hack

import (
	"fmt"
	"math"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	vitalshudRefreshTicks = 20 // refresh actionbar every 1s while warning persists
	vitalshudSoundTicks   = 60 // at most one warning sound every 3s
)

var vitalshudArmourSlots = [4]string{"helmet", "chestplate", "leggings", "boots"}

// VitalsHUD displays a persistent actionbar warning when health or worn armour durability is critically low.
type VitalsHUD struct {
	*Base
	health    *IntSetting
	armourPct *IntSetting
	sound     *BoolSetting

	active        bool
	lastText      string
	refreshTicks  int
	soundCooldown int
}

func init() { Register(func() Module { return NewVitalsHUD() }) }

// NewVitalsHUD returns a disabled VitalsHUD module.
func NewVitalsHUD() *VitalsHUD {
	b := NewBase("vitalshud", "VitalsHUD", CatPlayer, "Actionbar HUD warning when health or armour durability drops below threshold.")
	return &VitalsHUD{
		Base:      b,
		health:    b.Int("health", "Low HP", 8, 2, 18),
		armourPct: b.Int("armour_pct", "Armour Min %", 20, 5, 50),
		sound:     b.Bool("sound", "Sound", true),
	}
}

func (m *VitalsHUD) OnEnable(Ctx, *World) error {
	m.reset()
	return nil
}

func (m *VitalsHUD) OnDisable(ctx Ctx, _ *World) error {
	wasActive := m.active
	m.reset()
	if wasActive {
		return ctx.SendToClient(&packet.SetTitle{ActionType: packet.TitleActionClear})
	}
	return nil
}

func (m *VitalsHUD) reset() {
	m.active = false
	m.lastText = ""
	m.refreshTicks = 0
	m.soundCooldown = 0
}

func (m *VitalsHUD) buildWarning(w *World) string {
	var parts []string
	if w.Self.Health > 0 && w.Self.Health <= float32(m.health.Value) {
		hp := max(1, int(math.Ceil(float64(w.Self.Health))))
		parts = append(parts, fmt.Sprintf("§c§lLOW HP: %d❤§r", hp))
	}

	var lowArmour []string
	for i := 0; i < min(4, len(w.Armour)); i++ {
		it := w.Armour[i]
		name := w.ItemName(it)
		maxDur := itemMaxDurability(name)
		if maxDur <= 0 {
			continue
		}
		rem := max(0, maxDur-itemDamage(it))
		if rem*100 < m.armourPct.Value*maxDur {
			pct := rem * 100 / maxDur
			label := vitalshudArmourSlots[i]
			if strings.TrimPrefix(name, "minecraft:") == "elytra" {
				label = "elytra"
			}
			lowArmour = append(lowArmour, fmt.Sprintf("%s %d%%", label, pct))
		}
	}
	if len(lowArmour) > 0 {
		parts = append(parts, "§eARMOUR LOW: "+strings.Join(lowArmour, ", ")+"§r")
	}
	return strings.Join(parts, " §8|§r ")
}

func (m *VitalsHUD) OnTick(ctx Ctx, w *World) error {
	if m.soundCooldown > 0 {
		m.soundCooldown--
	}

	if w.Self.Dead {
		if m.active {
			m.reset()
			return ctx.SendToClient(&packet.SetTitle{ActionType: packet.TitleActionClear})
		}
		return nil
	}

	text := m.buildWarning(w)
	if text == "" {
		if m.active {
			m.reset()
			return ctx.SendToClient(&packet.SetTitle{ActionType: packet.TitleActionClear})
		}
		return nil
	}

	entering := !m.active
	changed := text != m.lastText
	m.refreshTicks++
	if !entering && !changed && m.refreshTicks < vitalshudRefreshTicks {
		return nil
	}

	m.active = true
	m.lastText = text
	m.refreshTicks = 0

	if err := ctx.SendToClient(&packet.SetTitle{
		ActionType:      packet.TitleActionSetActionBar,
		Text:            text,
		FadeInDuration:  0,
		RemainDuration:  30,
		FadeOutDuration: 5,
	}); err != nil {
		return err
	}

	if m.sound.Value && (entering || changed) && m.soundCooldown == 0 {
		m.soundCooldown = vitalshudSoundTicks
		return ctx.SendToClient(&packet.PlaySound{
			SoundName:                "note.bass",
			Position:                 w.Self.Pos,
			Volume:                   1.0,
			Pitch:                    0.8,
			LoopCount:                -1,
			BypassListenerRangeCheck: true,
		})
	}
	return nil
}
