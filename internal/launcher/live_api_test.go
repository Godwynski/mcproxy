package launcher

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"mcproxy/internal/hack"
	"mcproxy/internal/proxy"
)

type liveRuntime struct {
	fixtureRuntime
	lines   []proxy.FeedLine
	state   hack.LiveState
	offline bool
}

func (l *liveRuntime) Feed(after uint64) []proxy.FeedLine {
	out := []proxy.FeedLine{}
	for _, ln := range l.lines {
		if ln.Seq > after {
			out = append(out, ln)
		}
	}
	return out
}

func (l *liveRuntime) LiveState() (hack.LiveState, error) {
	if l.offline {
		return hack.LiveState{}, proxy.ErrNotInGame
	}
	return l.state, nil
}

func getJSON(t *testing.T, h http.Handler, path string, into any) int {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787"+path, nil))
	if into != nil && w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			t.Fatalf("%s: %v (%s)", path, err, w.Body.String())
		}
	}
	return w.Code
}

func TestFeedReturnsOnlyNewerLines(t *testing.T) {
	rt := &liveRuntime{fixtureRuntime: fixtureRuntime{sessions: 1},
		lines: []proxy.FeedLine{{Seq: 1, Text: "a"}, {Seq: 2, Text: "b"}, {Seq: 3, Text: "c"}}}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Lines []proxy.FeedLine }
	if code := getJSON(t, h, "/api/feed?after=1", &got); code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	if len(got.Lines) != 2 || got.Lines[0].Text != "b" || got.Lines[1].Text != "c" {
		t.Fatalf("lines = %+v, want b,c", got.Lines)
	}
}

func TestLiveReportsStateOrNotInGame(t *testing.T) {
	rt := &liveRuntime{fixtureRuntime: fixtureRuntime{sessions: 1},
		state: hack.LiveState{Name: "steve", X: 1, Y: -58, Z: 3, Items: []hack.LiveItem{{Slot: 0, Name: "minecraft:diamond_pickaxe", Count: 1}}}}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		InGame bool `json:"in_game"`
		State  hack.LiveState
		Reason string
	}
	getJSON(t, h, "/api/live", &got)
	if !got.InGame || got.State.Y != -58 || len(got.State.Items) != 1 {
		t.Fatalf("live = %+v", got)
	}
	rt.offline = true
	got = struct {
		InGame bool `json:"in_game"`
		State  hack.LiveState
		Reason string
	}{}
	getJSON(t, h, "/api/live", &got)
	if got.InGame || got.Reason == "" {
		t.Fatalf("offline live = %+v, want in_game=false with a reason", got)
	}
}

func TestLiveEndpointsNeedRunningProxy(t *testing.T) {
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, &fixtureRuntime{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/api/feed", "/api/live"} {
		if code := getJSON(t, h, p, nil); code != http.StatusServiceUnavailable {
			t.Fatalf("%s without proxy: %d, want 503", p, code)
		}
	}
}

func TestNoRealmsLauncherServesControlsForServerTargets(t *testing.T) {
	rt := &liveRuntime{fixtureRuntime: fixtureRuntime{sessions: 1}, state: hack.LiveState{Name: "steve"}}
	h, err := New("127.0.0.1:8787", 19135, NoRealms{}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if code := getJSON(t, h, "/api/realms", nil); code != http.StatusOK && code != http.StatusBadGateway {
		t.Fatalf("/api/realms = %d", code)
	}
	var live struct {
		InGame bool `json:"in_game"`
	}
	if getJSON(t, h, "/api/live", &live); !live.InGame {
		t.Fatalf("live controls unavailable without a Realm")
	}
	if _, err := (NoRealms{}).Select(context.Background(), 1); err == nil {
		t.Fatalf("selecting a Realm on a server target must fail")
	}
	if l, err := (NoRealms{}).List(context.Background()); err != nil || len(l) != 0 {
		t.Fatalf("List = %v, %v; want empty", l, err)
	}
}

type activityRuntime struct {
	liveRuntime
	feedSeq, chatSeq uint64
}

func (a *activityRuntime) FeedSeq() uint64 { return a.feedSeq }
func (a *activityRuntime) ChatSeq() uint64 { return a.chatSeq }

func TestHealthReportsRunningJobsAndUnreadCounters(t *testing.T) {
	rt := &activityRuntime{liveRuntime: liveRuntime{fixtureRuntime: fixtureRuntime{sessions: 1},
		state: hack.LiveState{Jobs: []string{"miner", "cut"}}}, feedSeq: 7, chatSeq: 42}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got HealthResponse
	if code := getJSON(t, h, "/api/health", &got); code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	if len(got.RunningJobs) != 2 || got.RunningJobs[0] != "miner" || got.RunningJobs[1] != "cut" || got.FeedSeq != 7 || got.ChatSeq != 42 {
		t.Fatalf("health = jobs %v feed %d chat %d", got.RunningJobs, got.FeedSeq, got.ChatSeq)
	}

	rt.offline = true
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/health", nil))
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if jobs, ok := raw["running_jobs"].([]any); !ok || len(jobs) != 0 {
		t.Fatalf("offline running_jobs = %#v, want []", raw["running_jobs"])
	}
}

// talkingRuntime answers a command in chat, like the proxy does.
type talkingRuntime struct{ liveRuntime }

func (r *talkingRuntime) HackSetEnabled(string, bool) error    { return nil }
func (r *talkingRuntime) HackSet(string, string, string) error { return nil }
func (r *talkingRuntime) RunCommand(line string) error {
	if line != ".quiet" {
		r.lines = append(r.lines, proxy.FeedLine{Seq: uint64(len(r.lines) + 1), Text: "reply to " + line})
	}
	return nil
}

func TestCommandReturnsItsOwnChatReplies(t *testing.T) {
	rt := &talkingRuntime{liveRuntime{lines: []proxy.FeedLine{{Seq: 1, Text: "older line"}}}}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for line, want := range map[string][]string{".miner start": {"reply to .miner start"}, ".quiet": {}} {
		w := postJSON(h, "/api/command", "http://127.0.0.1:8787", `{"line":"`+line+`"}`)
		var got struct {
			OK      bool
			Replies []string
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.OK || got.Replies == nil || !slices.Equal(got.Replies, want) {
			t.Errorf("%s: %d %s, want replies %v", line, w.Code, w.Body.String(), want)
		}
	}
}
