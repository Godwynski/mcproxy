package launcher

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"mcproxy/internal/proxy"
	"mcproxy/internal/social"
)

const maxChatSendRunes = 256

// socialProvider is implemented by the proxy to expose player tracking, chat history, and chat send.
type socialProvider interface {
	SocialPlayers() ([]social.PlayerRecord, bool)
	SocialChat(since uint64) ([]social.ChatEntry, uint64, bool)
	SendChat(message string) error
}

type socialListsProvider interface {
	SocialFriendsAndMutes() (friends []string, muted []string)
}

func (h *handler) socialRuntime(w http.ResponseWriter) (socialProvider, bool) {
	p, ok := h.runtime.(socialProvider)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "Social features need the running proxy.")
	}
	return p, ok
}

func (h *handler) socialPlayers(w http.ResponseWriter, _ *http.Request) {
	p, ok := h.socialRuntime(w)
	if !ok {
		return
	}
	players, active := p.SocialPlayers()
	if players == nil {
		players = []social.PlayerRecord{}
	}
	online := make([]social.PlayerRecord, 0, len(players))
	for _, rec := range players {
		if rec.Online {
			online = append(online, rec)
		}
	}
	var friends, muted []string
	if lp, ok := p.(socialListsProvider); ok {
		friends, muted = lp.SocialFriendsAndMutes()
	}
	if friends == nil {
		friends = []string{}
	}
	if muted == nil {
		muted = []string{}
	}
	writeJSON(w, http.StatusOK, struct {
		Active  bool                  `json:"active"`
		Online  []social.PlayerRecord `json:"online"`
		Players []social.PlayerRecord `json:"players"`
		Friends []string              `json:"friends"`
		Muted   []string              `json:"muted"`
	}{
		Active:  active,
		Online:  online,
		Players: players,
		Friends: friends,
		Muted:   muted,
	})
}

func (h *handler) socialChat(w http.ResponseWriter, r *http.Request) {
	p, ok := h.socialRuntime(w)
	if !ok {
		return
	}
	var since uint64
	if raw := strings.TrimSpace(r.URL.Query().Get("since")); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			fail(w, http.StatusBadRequest, "Invalid since parameter.")
			return
		}
		since = v
	}
	entries, next, active := p.SocialChat(since)
	if entries == nil {
		entries = []social.ChatEntry{}
	}
	writeJSON(w, http.StatusOK, struct {
		Active  bool               `json:"active"`
		Entries []social.ChatEntry `json:"entries"`
		Next    uint64             `json:"next"`
	}{
		Active:  active,
		Entries: entries,
		Next:    next,
	})
}

func (h *handler) socialChatSend(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Message string `json:"message"`
	}
	if !decode(w, r, &input) {
		fail(w, http.StatusBadRequest, "Invalid chat message request.")
		return
	}
	if strings.TrimSpace(input.Message) == "" {
		fail(w, http.StatusBadRequest, "Message cannot be empty.")
		return
	}
	if proxy.HasControlChars(input.Message) {
		fail(w, http.StatusBadRequest, "Message cannot contain control characters.")
		return
	}
	if utf8.RuneCountInString(input.Message) > maxChatSendRunes {
		fail(w, http.StatusBadRequest, "Message must be 256 characters or fewer.")
		return
	}
	p, ok := h.socialRuntime(w)
	if !ok {
		return
	}
	if err := p.SendChat(input.Message); err != nil {
		switch {
		case errors.Is(err, proxy.ErrChatRateLimited):
			fail(w, http.StatusTooManyRequests, err.Error())
		case errors.Is(err, proxy.ErrInvalidChat):
			fail(w, http.StatusBadRequest, err.Error())
		default:
			fail(w, http.StatusConflict, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
