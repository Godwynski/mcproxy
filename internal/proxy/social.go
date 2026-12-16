package proxy

import (
	"errors"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"mcproxy/internal/hack"
	"mcproxy/internal/social"

	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// MaxChatLength is the maximum allowed length (in Unicode characters) for launcher-sent chat.
const MaxChatLength = 256

// ChatSendCooldown is the minimum interval enforced between SendChat calls.
var ChatSendCooldown = 2 * time.Second

// ErrInvalidChat is returned when a chat message contains disallowed control characters.
var ErrInvalidChat = errors.New("message cannot contain control characters")

// ErrChatRateLimited is returned when SendChat is called before ChatSendCooldown elapses.
var ErrChatRateLimited = errors.New("please wait 2 seconds between chat messages")

// HasControlChars reports whether s contains any Unicode control character (including \r, \n, \x00).
func HasControlChars(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// SocialPlayers returns online and last-seen players from the active session, or persisted
// last-seen records when no session is running.
func (p *Proxy) SocialPlayers() ([]social.PlayerRecord, bool) {
	if m, err := p.activeHacks(); err == nil {
		if mod, ok := m.Module("social"); ok {
			if sm, ok := mod.(*hack.Social); ok {
				return sm.Snapshot(), true
			}
		}
	}
	if dir := p.resolvedDataDir(); dir != "" {
		_ = hack.LoadFriends(filepath.Join(dir, "friends.json"))
		seenPath := filepath.Join(dir, "social_seen.json")
		return social.LoadPersistedPlayers(seenPath, hack.IsFriend), false
	}
	return []social.PlayerRecord{}, false
}

// SocialFriendsAndMutes returns the current friend list and client-side muted players.
func (p *Proxy) SocialFriendsAndMutes() (friends []string, muted []string) {
	if dir := p.resolvedDataDir(); dir != "" {
		_ = hack.LoadFriends(filepath.Join(dir, "friends.json"))
	}
	friends = hack.ListFriends()
	if m, err := p.activeHacks(); err == nil {
		if mod, ok := m.Module("chatlog"); ok {
			if cm, ok := mod.(*hack.ChatLog); ok {
				muted = cm.MutedPlayers()
			}
		}
	} else if dir := p.resolvedDataDir(); dir != "" {
		ms := social.NewMuteStore(filepath.Join(dir, "social_mutes.json"))
		muted = ms.Players()
	}
	return friends, muted
}

// SocialChat returns recent buffered chat entries after sequence number since.
func (p *Proxy) SocialChat(since uint64) ([]social.ChatEntry, uint64, bool) {
	if m, err := p.activeHacks(); err == nil {
		if mod, ok := m.Module("chatlog"); ok {
			if cm, ok := mod.(*hack.ChatLog); ok {
				entries, next := cm.Recent(since)
				return entries, next, true
			}
		}
	}
	return []social.ChatEntry{}, since, false
}

// SendChat sends a chat message as the player through the active session's server connection.
func (p *Proxy) SendChat(message string) error {
	trimmed := strings.TrimSpace(message)
	if trimmed == "" {
		return errors.New("message cannot be empty")
	}
	if HasControlChars(message) {
		return ErrInvalidChat
	}
	if utf8.RuneCountInString(message) > MaxChatLength {
		return errors.New("message exceeds 256 characters")
	}
	p.mu.Lock()
	var active *session
	for s := range p.sessions {
		active = s
		break
	}
	if active == nil {
		p.mu.Unlock()
		return ErrNotInGame
	}
	now := time.Now()
	if !p.lastChatSend.IsZero() && now.Sub(p.lastChatSend) < ChatSendCooldown {
		p.mu.Unlock()
		return ErrChatRateLimited
	}
	p.lastChatSend = now
	p.mu.Unlock()
	var sourceName, xuid string
	if active.client != nil {
		id := active.client.IdentityData()
		sourceName = id.DisplayName
		xuid = id.XUID
	}
	if xuid == "" && active.server != nil {
		xuid = active.server.IdentityData().XUID
	}
	if strings.HasPrefix(trimmed, "/") {
		active.mu.Lock()
		version := active.cmdVersion
		active.mu.Unlock()
		return active.server.WritePacket(slashCommand(trimmed, version))
	}
	// Client->server chat uses TextTypeChat with the player's DisplayName and XUID;
	// live Realm acceptance of proxy-injected chat is unverified.
	return active.server.WritePacket(&packet.Text{
		TextType:   packet.TextTypeChat,
		SourceName: sourceName,
		XUID:       xuid,
		Message:    message,
	})
}

// slashCommand builds the CommandRequest the client itself sends for a typed "/command".
// Live BDS 1.26.66 kicks a CommandRequest with an empty Version; the client sends "latest".
func slashCommand(line, version string) *packet.CommandRequest {
	if version == "" {
		version = "latest"
	}
	return &packet.CommandRequest{
		CommandLine:   line,
		CommandOrigin: protocol.CommandOrigin{Origin: protocol.CommandOriginPlayer, UUID: uuid.New()},
		Version:       version,
	}
}
