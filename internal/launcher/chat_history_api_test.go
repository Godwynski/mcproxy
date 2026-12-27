package launcher

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcproxy/internal/social"
)

type historyRuntime struct {
	fixtureRuntime
	dir string
}

func (r *historyRuntime) ChatDays() ([]social.ChatDay, error) { return social.ChatDays(r.dir) }

func (r *historyRuntime) SearchChat(q social.HistoryQuery) (social.HistoryPage, error) {
	return social.SearchChat(r.dir, q)
}

func TestChatHistoryAPI(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs", "chat")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	body := "2026-01-02T10:00:00Z [chat] <Ana> first diamonds\n2026-01-02T10:01:00Z [chat] <Bo> more diamonds\n"
	if err := os.WriteFile(filepath.Join(logs, "2026-01-02.log"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{}, &fixtureDevice{}, &historyRuntime{dir: dir}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res := getReq(h, "/api/chat/days"); res.Code != 200 || !strings.Contains(res.Body.String(), `"date":"2026-01-02"`) {
		t.Fatalf("days: %d %s", res.Code, res.Body)
	}
	res := getReq(h, "/api/chat/history?q=diamonds&day=2026-01-02&limit=1")
	var page social.HistoryPage
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &page) != nil || len(page.Lines) != 1 || page.Lines[0].Sender != "Bo" || page.Older == "" {
		t.Fatalf("history: %d %s", res.Code, res.Body)
	}
	for _, query := range []string{"day=..%2F..%2Fconfig", "before=junk", "limit=0", "limit=x", "q=" + strings.Repeat("a", maxChatSearchRunes+1)} {
		if res := getReq(h, "/api/chat/history?"+query); res.Code != 400 {
			t.Errorf("%.40s: %d %s", query, res.Code, res.Body)
		}
	}
	if res := getReq(h, "/api/chat/history?q="+strings.Repeat("a", maxChatSearchRunes)); res.Code != 200 {
		t.Errorf("longest search: %d %s", res.Code, res.Body)
	}
}

func TestChatHistoryAPINeedsTheRunningProxy(t *testing.T) {
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{}, &fixtureDevice{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/chat/days", "/api/chat/history"} {
		if res := getReq(h, path); res.Code != 503 {
			t.Errorf("%s: %d %s", path, res.Code, res.Body)
		}
	}
}
