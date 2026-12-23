package hack

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"mcproxy/internal/social"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Social tracks Realm joins, leaves, render-range presence, and persisted last-seen times.
type Social struct {
	*Base
	alertJoins  *BoolSetting
	alertLeaves *BoolSetting
	alertRange  *BoolSetting
	sound       *BoolSetting

	tracker *social.PlayerTracker
	now     func() time.Time
}

func init() { Register(func() Module { return NewSocial() }) }

// NewSocial returns a disabled Social player-tracker module.
func NewSocial() *Social {
	return newSocialWithClock(time.Now)
}

func newSocialWithClock(now func() time.Time) *Social {
	if now == nil {
		now = time.Now
	}
	b := NewBase("social", "Social", CatOther, "Tells you when players join, leave or come near enough to see. .players lists who is online, .seen <player> when someone was last on.")
	return &Social{
		Base:        b,
		alertJoins:  b.Bool("alert_joins", "Alert joins", true),
		alertLeaves: b.Bool("alert_leaves", "Alert leaves", true),
		alertRange:  b.Bool("alert_range", "Alert when in sight", false),
		sound:       b.Bool("sound", "Sound", true),
		tracker:     social.NewPlayerTracker("", now),
		now:         now,
	}
}

func (m *Social) setConfigDir(dir string) {
	if dir == "" {
		return
	}
	m.tracker.SetPath(filepath.Join(dir, "social_seen.json"))
}

func (m *Social) BackgroundService() {}

func (m *Social) Commands() []string { return []string{".players", ".seen"} }

func (m *Social) OnDisable(Ctx, *World) error {
	return m.tracker.Flush()
}

// Flush persists any dirty last-seen player records to disk immediately.
func (m *Social) Flush() error {
	return m.tracker.Flush()
}

func (m *Social) sessionClose() {
	_ = m.tracker.Close()
}

// Snapshot returns online and persisted last-seen players, safe to call concurrently.
func (m *Social) Snapshot() []social.PlayerRecord {
	return m.tracker.Snapshot(IsFriend)
}

// observeServerPacket keeps the online and render-range player lists current even while
// the Social module is disabled, without emitting any chat or sound alerts.
func (m *Social) observeServerPacket(w *World, pk packet.Packet) {
	m.processServerPacket(nil, w, pk, false)
}

func (m *Social) OnServerPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	m.processServerPacket(ctx, w, pk, true)
	return pk, false
}

func (m *Social) processServerPacket(ctx Ctx, w *World, pk packet.Packet, alerts bool) {
	switch p := pk.(type) {
	case *packet.PlayerList:
		entries := make([]social.PlayerEntry, 0, len(p.Entries))
		for _, e := range p.Entries {
			entries = append(entries, social.PlayerEntry{
				ActionType: e.ActionType,
				UUID:       e.UUID.String(),
				UniqueID:   e.EntityUniqueID,
				Name:       e.Username,
				XUID:       e.XUID,
			})
		}
		joined, left := m.tracker.ApplyPlayerList(entries, w.Self.Name)
		if !alerts || ctx == nil {
			return
		}
		alerted := false
		if m.alertJoins.Value {
			for _, rec := range joined {
				m.sayAlert(ctx, rec.Name, "joined", true)
				alerted = true
			}
		}
		if m.alertLeaves.Value {
			for _, rec := range left {
				m.sayAlert(ctx, rec.Name, "left", false)
				alerted = true
			}
		}
		if alerted && m.sound.Value {
			m.playSound(ctx, w)
		}

	case *packet.AddPlayer:
		if m.tracker.EnterRange(p.AbilityData.EntityUniqueID, p.Username, w.Self.Name) && alerts && ctx != nil && m.alertRange.Value {
			m.sayAlert(ctx, p.Username, "is near enough to see", true)
			if m.sound.Value {
				m.playSound(ctx, w)
			}
		}

	case *packet.RemoveActor:
		if name, ok := m.tracker.LeaveRange(p.EntityUniqueID); ok && alerts && ctx != nil && m.alertRange.Value {
			m.sayAlert(ctx, name, "is out of sight", false)
			if m.sound.Value {
				m.playSound(ctx, w)
			}
		}

	case *packet.ChangeDimension:
		m.tracker.ClearRange()
	}
}

func (m *Social) sayAlert(ctx Ctx, name, action string, positive bool) {
	if IsFriend(name) {
		_ = ctx.Say(fmt.Sprintf("§b★ [Friend] %s§r %s", name, action))
		return
	}
	prefix := "§c-"
	if positive {
		prefix = "§a+"
	}
	_ = ctx.Say(fmt.Sprintf("%s %s§r %s", prefix, name, action))
}

func (m *Social) playSound(ctx Ctx, w *World) {
	// "note.pling" matches DangerAlert; audibility on Bedrock 1.26.66 Android is unverified live.
	_ = ctx.SendToClient(&packet.PlaySound{
		SoundName:                "note.pling",
		Position:                 w.Self.Pos,
		Volume:                   1.0,
		Pitch:                    1.2,
		LoopCount:                -1,
		BypassListenerRangeCheck: true,
	})
}

func (m *Social) HandleCommand(ctx Ctx, _ *World, cmd string, args []string) error {
	switch cmd {
	case ".players":
		online := m.tracker.Online(IsFriend)
		if len(online) == 0 {
			return ctx.Say("No other players online.")
		}
		names := make([]string, 0, len(online))
		for _, p := range online {
			label := p.Name
			if p.Friend {
				label = "§b★" + label + "§r"
			}
			if p.InRange {
				label += "§a*§r"
			}
			names = append(names, label)
		}
		return ctx.Say(fmt.Sprintf("Online (%d): %s", len(online), strings.Join(names, ", ")))

	case ".seen":
		if len(args) == 0 {
			return ctx.Say("Usage: .seen <player>")
		}
		query := strings.Join(args, " ")
		rec, ok := m.tracker.Seen(query, IsFriend)
		if !ok {
			return ctx.Say(fmt.Sprintf("%q has not been seen.", query))
		}
		tag := ""
		if rec.Friend {
			tag = " §b[Friend]§r"
		}
		if rec.Online {
			since := rec.JoinedAt
			if since.IsZero() {
				since = rec.LastSeen
			}
			return ctx.Say(fmt.Sprintf("%s%s is §aonline§r (since %s).", rec.Name, tag, since.Local().Format("15:04")))
		}
		age := m.now().UTC().Sub(rec.LastSeen.UTC()).Truncate(time.Second)
		if age < 0 {
			age = 0
		}
		return ctx.Say(fmt.Sprintf("%s%s was last seen %s ago (%s).", rec.Name, tag, age, rec.LastSeen.Local().Format("Jan 2, 15:04")))
	}
	return nil
}
