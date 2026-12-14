package launcher

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/proxy"
	"mcproxy/internal/social"
)

type socialTestRuntime struct {
	fixtureRuntime
	active  bool
	players []social.PlayerRecord
	chat    []social.ChatEntry
	sent    []string
	sendErr error
}

func (r *socialTestRuntime) SocialPlayers() ([]social.PlayerRecord, bool) {
	return r.players, r.active
}

func (r *socialTestRuntime) SocialChat(since uint64) ([]social.ChatEntry, uint64, bool) {
	var out []social.ChatEntry
	latest := since
	for _, e := range r.chat {
		if e.Seq > latest {
			latest = e.Seq
		}
		if e.Seq > since {
			out = append(out, e)
		}
	}
	return out, latest, r.active
}

func (r *socialTestRuntime) SendChat(message string) error {
	if r.sendErr != nil {
		return r.sendErr
	}
	r.sent = append(r.sent, message)
	return nil
}

func getReq(h http.Handler, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787"+path, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestSocialAPIEndpointsAndValidation(t *testing.T) {
	const local = "http://127.0.0.1:8787"
	ts := time.Date(2026, 11, 23, 18, 0, 0, 0, time.UTC)
	rt := &socialTestRuntime{
		fixtureRuntime: fixtureRuntime{sessions: 1},
		active:         true,
		players: []social.PlayerRecord{
			{Name: "Alice", Online: true, Friend: true, LastSeen: ts, JoinedAt: ts},
			{Name: "Bob", Online: false, LastSeen: ts.Add(-time.Hour)},
		},
		chat: []social.ChatEntry{
			{Seq: 1, Time: ts, Type: "chat", Sender: "Alice", Message: "hi"},
			{Seq: 2, Time: ts.Add(time.Second), Type: "chat", Sender: "Bob", Message: "muted msg", Muted: true},
		},
	}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// GET /api/players
	w := getReq(h, "/api/players")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/players: %d %s", w.Code, w.Body.String())
	}
	var playersResp struct {
		Active  bool                  `json:"active"`
		Online  []social.PlayerRecord `json:"online"`
		Players []social.PlayerRecord `json:"players"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &playersResp); err != nil {
		t.Fatal(err)
	}
	if !playersResp.Active || len(playersResp.Online) != 1 || playersResp.Online[0].Name != "Alice" || len(playersResp.Players) != 2 {
		t.Fatalf("unexpected /api/players payload: %+v", playersResp)
	}

	// GET /api/chat?since=1
	w = getReq(h, "/api/chat?since=1")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/chat: %d %s", w.Code, w.Body.String())
	}
	var chatResp struct {
		Active  bool               `json:"active"`
		Entries []social.ChatEntry `json:"entries"`
		Next    uint64             `json:"next"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &chatResp); err != nil {
		t.Fatal(err)
	}
	if len(chatResp.Entries) != 1 || chatResp.Entries[0].Seq != 2 || !chatResp.Entries[0].Muted || chatResp.Next != 2 {
		t.Fatalf("unexpected /api/chat payload: %+v", chatResp)
	}

	// Invalid since
	if w := getReq(h, "/api/chat?since=-5"); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid since: got %d, want 400", w.Code)
	}

	// POST /api/chat/send happy path + exact 256-char boundary
	if w := postJSON(h, "/api/chat/send", local, `{"message":"hello realm"}`); w.Code != http.StatusOK {
		t.Fatalf("send chat: %d %s", w.Code, w.Body.String())
	}
	exact256 := strings.Repeat("a", 256)
	if w := postJSON(h, "/api/chat/send", local, `{"message":"`+exact256+`"}`); w.Code != http.StatusOK {
		t.Fatalf("send 256 chars: %d %s", w.Code, w.Body.String())
	}
	if len(rt.sent) != 2 || rt.sent[0] != "hello realm" || rt.sent[1] != exact256 {
		t.Fatalf("sent = %v", rt.sent)
	}

	// Validation & security errors
	over256 := strings.Repeat("a", 257)
	for _, tt := range []struct {
		name, origin, body string
		code               int
	}{
		{"foreign origin", "https://evil.example", `{"message":"hi"}`, http.StatusForbidden},
		{"empty message", local, `{"message":""}`, http.StatusBadRequest},
		{"whitespace message", local, `{"message":"   \t "}`, http.StatusBadRequest},
		{"newline control char", local, `{"message":"hi\nbye"}`, http.StatusBadRequest},
		{"carriage return control char", local, `{"message":"hi\rbye"}`, http.StatusBadRequest},
		{"null byte control char", local, `{"message":"hi\u0000bye"}`, http.StatusBadRequest},
		{"over 256 chars", local, `{"message":"` + over256 + `"}`, http.StatusBadRequest},
		{"unknown field", local, `{"message":"hi","extra":1}`, http.StatusBadRequest},
	} {
		before := len(rt.sent)
		if w := postJSON(h, "/api/chat/send", tt.origin, tt.body); w.Code != tt.code {
			t.Fatalf("%s: got %d (%s), want %d", tt.name, w.Code, w.Body.String(), tt.code)
		}
		if len(rt.sent) != before {
			t.Fatalf("%s: rejected message still reached proxy", tt.name)
		}
	}

	// Rate limit error -> 429 Too Many Requests
	rt.sendErr = proxy.ErrChatRateLimited
	if w := postJSON(h, "/api/chat/send", local, `{"message":"hi"}`); w.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limit: got %d, want 429", w.Code)
	}

	// Proxy send error (e.g. not in game) -> 409 Conflict
	rt.sendErr = errors.New("join the game through the proxy first")
	if w := postJSON(h, "/api/chat/send", local, `{"message":"hi"}`); w.Code != http.StatusConflict {
		t.Fatalf("sendErr: got %d, want 409", w.Code)
	}

	// Static social page + js served
	for path, want := range map[string]string{
		"/social.html": `id="chat-form"`,
		"/more.js":     "/api/chat/send",
	} {
		w := getReq(h, path)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s: %d, missing %q", path, w.Code, want)
		}
	}

	// Launcher without runtime -> 503
	plain, _ := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, nil, nil)
	if w := getReq(plain, "/api/players"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no proxy /api/players: %d", w.Code)
	}
	if w := getReq(plain, "/api/chat"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no proxy /api/chat: %d", w.Code)
	}
	if w := postJSON(plain, "/api/chat/send", local, `{"message":"hi"}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no proxy /api/chat/send: %d", w.Code)
	}
}
