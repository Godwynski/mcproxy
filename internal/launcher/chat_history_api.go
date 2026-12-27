package launcher

import (
	"errors"
	"net/http"
	"strconv"
	"unicode/utf8"

	"mcproxy/internal/social"
)

const maxChatSearchRunes = 200

// chatHistory is implemented by the proxy to read the daily chat logs.
type chatHistory interface {
	ChatDays() ([]social.ChatDay, error)
	SearchChat(social.HistoryQuery) (social.HistoryPage, error)
}

func (h *handler) chatHistory(w http.ResponseWriter, r *http.Request) {
	c, ok := h.runtime.(chatHistory)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "Past chat needs the running proxy.")
		return
	}
	v := r.URL.Query()
	q := social.HistoryQuery{Text: v.Get("q"), Day: v.Get("day"), Before: v.Get("before")}
	if utf8.RuneCountInString(q.Text) > maxChatSearchRunes {
		fail(w, http.StatusBadRequest, "Search for 200 characters or fewer.")
		return
	}
	if raw := v.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			fail(w, http.StatusBadRequest, "Invalid limit.")
			return
		}
		q.Limit = n
	}
	page, err := c.SearchChat(q)
	switch {
	case errors.Is(err, social.ErrBadHistoryQuery):
		fail(w, http.StatusBadRequest, "Invalid day or position.")
	case err != nil:
		fail(w, http.StatusInternalServerError, "The chat log could not be read.")
	default:
		writeJSON(w, http.StatusOK, page)
	}
}

func (h *handler) chatDays(w http.ResponseWriter, _ *http.Request) {
	c, ok := h.runtime.(chatHistory)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "Past chat needs the running proxy.")
		return
	}
	days, err := c.ChatDays()
	if err != nil {
		fail(w, http.StatusInternalServerError, "The chat log could not be read.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"days": days})
}
