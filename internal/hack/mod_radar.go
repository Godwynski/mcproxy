package hack

import (
	"fmt"
	"math"
	"strings"
)

// Radar periodically prints nearby players and hostile mobs in local chat.
type Radar struct {
	*Base
	interval *IntSetting
	who      targetFilter

	ticks    int
	lastText string
}

func init() { Register(func() Module { return NewRadar() }) }

// NewRadar returns a disabled Radar module.
func NewRadar() *Radar {
	b := NewBase("radar", "Radar", CatOther, "Prints nearby players and hostile mobs in chat.")
	return &Radar{
		Base:     b,
		interval: b.Int("interval", "Interval (s)", 5, 1, 60),
		who: b.richTargetSettings(targetOpts{
			players: true, hostile: true, passive: false,
			rangeDef: 64, rangeMin: 8, rangeMax: 128, rangeStep: 4,
			ignoreFriends: true,
		}),
	}
}

func (m *Radar) OnEnable(Ctx, *World) error {
	m.ticks = 0
	m.lastText = ""
	return nil
}

func (m *Radar) OnDisable(Ctx, *World) error {
	m.ticks = 0
	m.lastText = ""
	return nil
}

var radarCompassDirs = [8]string{"N", "NE", "E", "SE", "S", "SW", "W", "NW"}

// radarDirection returns the 8-way compass direction from (sx, sz) to (tx, tz)
// using Minecraft axes (-Z north, +X east).
func radarDirection(sx, sz, tx, tz float32) string {
	dx := float64(tx - sx)
	dz := float64(tz - sz)
	deg := math.Atan2(dx, -dz) * 180 / math.Pi
	if deg < 0 {
		deg += 360
	}
	return radarCompassDirs[int(math.Round(deg/45))%8]
}

func (m *Radar) radarFormat(w *World) string {
	nearby := m.who.selectTargets(w, nil)
	if len(nearby) == 0 {
		return ""
	}
	if len(nearby) > 8 {
		nearby = nearby[:8]
	}
	parts := make([]string, 0, len(nearby))
	for _, e := range nearby {
		label := e.Name
		if label == "" {
			label = strings.TrimPrefix(e.Type, "minecraft:")
		}
		dist := w.DistanceToBox(e)
		dir := radarDirection(w.Self.Pos.X(), w.Self.Pos.Z(), e.Pos.X(), e.Pos.Z())
		parts = append(parts, fmt.Sprintf("%s %.0fm %s", label, dist, dir))
	}
	return fmt.Sprintf("§bRadar (%d):§r %s", len(nearby), strings.Join(parts, ", "))
}

func (m *Radar) OnTick(ctx Ctx, w *World) error {
	m.ticks++
	if m.ticks < m.interval.Value*20 {
		return nil
	}
	m.ticks = 0

	text := m.radarFormat(w)
	if text == "" {
		if m.lastText != "" && m.lastText != "§bRadar:§r clear" {
			m.lastText = "§bRadar:§r clear"
			return ctx.Say(m.lastText)
		}
		return nil
	}
	if text == m.lastText {
		return nil
	}
	m.lastText = text
	return ctx.Say(text)
}
