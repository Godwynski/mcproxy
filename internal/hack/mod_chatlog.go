package hack

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"mcproxy/internal/social"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// ChatLog logs chat/system messages to rotating daily files, keeps a 300-entry ring buffer,
// and applies client-side player and word mutes.
type ChatLog struct {
	*Base
	mutedWords *StringSetting

	logger *social.DailyLogger
	mutes  *social.MuteStore
	ring   *social.RingBuffer
	now    func() time.Time
}

func init() { Register(func() Module { return NewChatLog() }) }

// NewChatLog returns a disabled ChatLog module.
func NewChatLog() *ChatLog {
	return newChatLogWithClock(time.Now, social.DefaultMaxLogBytes)
}

func newChatLogWithClock(now func() time.Time, maxLogBytes int64) *ChatLog {
	if now == nil {
		now = time.Now
	}
	b := NewBase("chatlog", "ChatLog", CatOther, "Logs chat/system messages daily, buffers recent chat, and supports .mute/.unmute.")
	mw := &StringSetting{id: "muted_words", name: "Muted words"}
	b.add(mw)
	return &ChatLog{
		Base:       b,
		mutedWords: mw,
		logger:     social.NewDailyLogger("", maxLogBytes, now),
		mutes:      social.NewMuteStore(""),
		ring:       social.NewRingBuffer(social.DefaultChatBufferSize),
		now:        now,
	}
}

func (m *ChatLog) setConfigDir(dir string) {
	if dir == "" {
		return
	}
	m.logger.SetDataDir(dir)
	m.mutes.SetPath(filepath.Join(dir, "social_mutes.json"))
}

func (m *ChatLog) BackgroundService() {}

func (m *ChatLog) Commands() []string { return []string{".mute", ".unmute"} }

func (m *ChatLog) OnDisable(Ctx, *World) error {
	return m.logger.Close()
}

// Flush writes all queued chat log entries to disk immediately.
func (m *ChatLog) Flush() error {
	return m.logger.Flush()
}

func (m *ChatLog) sessionClose() {
	_ = m.logger.Close()
}

// Recent returns buffered chat entries with Seq > since and the latest sequence number.
func (m *ChatLog) Recent(since uint64) ([]social.ChatEntry, uint64) {
	return m.ring.Since(since)
}

// LatestSeq returns the newest chat sequence number, for unread badges.
func (m *ChatLog) LatestSeq() uint64 { return m.ring.Latest() }

// MutedPlayers returns the sorted list of client-side muted player names.
func (m *ChatLog) MutedPlayers() []string {
	if m == nil || m.mutes == nil {
		return nil
	}
	return m.mutes.Players()
}

func (m *ChatLog) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	p, ok := pk.(*packet.Text)
	if !ok {
		return pk, false
	}
	typeName, loggable := chatTextType(p.TextType)
	if !loggable {
		return pk, false
	}
	msg := formatTextPacket(p)
	muted := m.mutes.ShouldMute(p.SourceName, msg, m.mutedWords.Value)
	entry := social.ChatEntry{
		Time:    m.now().UTC(),
		Type:    typeName,
		Sender:  p.SourceName,
		Friend:  IsFriend(p.SourceName),
		Message: msg,
		Muted:   muted,
	}
	m.ring.Add(entry)
	m.logger.Enqueue(entry)
	if muted {
		return nil, true
	}
	return pk, false
}

func (m *ChatLog) HandleCommand(ctx Ctx, _ *World, cmd string, args []string) error {
	switch cmd {
	case ".mute":
		if len(args) == 0 {
			players := m.mutes.Players()
			words := strings.TrimSpace(m.mutedWords.Value)
			if len(players) == 0 && words == "" {
				return ctx.Say("No muted players or words. Usage: .mute <player>")
			}
			var parts []string
			if len(players) > 0 {
				parts = append(parts, "Players: "+strings.Join(players, ", "))
			}
			if words != "" {
				parts = append(parts, "Words: "+words)
			}
			return ctx.Say("Muted — " + strings.Join(parts, " | "))
		}
		target := strings.Join(args, " ")
		added, err := m.mutes.Mute(target)
		if err != nil {
			return fmt.Errorf("save mutes: %w", err)
		}
		if !added {
			return ctx.Say(fmt.Sprintf("%s is already muted.", target))
		}
		return ctx.Say(fmt.Sprintf("Muted %s.", target))

	case ".unmute":
		if len(args) == 0 {
			return ctx.Say("Usage: .unmute <player>")
		}
		target := strings.Join(args, " ")
		removed, err := m.mutes.Unmute(target)
		if err != nil {
			return fmt.Errorf("save mutes: %w", err)
		}
		if !removed {
			return ctx.Say(fmt.Sprintf("%s is not muted.", target))
		}
		return ctx.Say(fmt.Sprintf("Unmuted %s.", target))
	}
	return nil
}

func chatTextType(t byte) (string, bool) {
	switch t {
	case packet.TextTypeRaw:
		return "raw", true
	case packet.TextTypeChat:
		return "chat", true
	case packet.TextTypeTranslation:
		return "translation", true
	case packet.TextTypeSystem:
		return "system", true
	case packet.TextTypeWhisper:
		return "whisper", true
	case packet.TextTypeAnnouncement:
		return "announcement", true
	case packet.TextTypeObjectWhisper:
		return "object_whisper", true
	case packet.TextTypeObject:
		return "object", true
	case packet.TextTypeObjectAnnouncement:
		return "object_announcement", true
	case packet.TextTypePopup, packet.TextTypeJukeboxPopup, packet.TextTypeTip:
		return "", false
	default:
		return fmt.Sprintf("type_%d", t), true
	}
}

func formatTextPacket(p *packet.Text) string {
	msg := p.Message
	if p.TextType == packet.TextTypeTranslation && len(p.Parameters) > 0 {
		return msg + " [" + strings.Join(p.Parameters, ", ") + "]"
	}
	return msg
}
