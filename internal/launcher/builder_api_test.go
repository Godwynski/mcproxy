package launcher

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcproxy/internal/hack"
	"mcproxy/internal/proxy"
)

type builderRuntime struct {
	fixtureRuntime
	statusErr, controlErr error
	sent                  []hack.BuildToolCommand
}

func (b *builderRuntime) BuildToolStatus() (hack.BuildToolStatus, error) {
	return hack.BuildToolStatus{Tool: "wall", Message: "Done."}, b.statusErr
}

func (b *builderRuntime) BuildToolControl(cmd hack.BuildToolCommand) error {
	b.sent = append(b.sent, cmd)
	return b.controlErr
}

type builderReply struct {
	InGame bool `json:"in_game"`
	Reason string
	Status hack.BuildToolStatus
}

const builderOrigin = "http://127.0.0.1:8787"

func builderHandler(t *testing.T, rt RuntimeProvider) http.Handler {
	t.Helper()
	h, err := New("127.0.0.1:8787", 19135, NoRealms{}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestBuilderAPIShowsTheStatusOrWhyThereIsNone(t *testing.T) {
	rt := &builderRuntime{fixtureRuntime: fixtureRuntime{sessions: 1}}
	h := builderHandler(t, rt)
	var got builderReply
	if code := getJSON(t, h, "/api/builder", &got); code != http.StatusOK || !got.InGame || got.Status.Tool != "wall" {
		t.Fatalf("code %d, reply %+v", code, got)
	}
	rt.statusErr, got = proxy.ErrNotInGame, builderReply{}
	if getJSON(t, h, "/api/builder", &got); got.InGame || got.Reason != proxy.ErrNotInGame.Error() {
		t.Fatalf("offline reply %+v", got)
	}
}

func TestBuilderAPIPassesTheCommandOnAndReportsARefusal(t *testing.T) {
	rt := &builderRuntime{fixtureRuntime: fixtureRuntime{sessions: 1}}
	h := builderHandler(t, rt)
	w := postJSON(h, "/api/builder/action", builderOrigin, `{"action":"options","options":{"hollow":true,"thickness":2,"repeat_step":{"x":3,"y":0,"z":0}}}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"message":"Done."`) {
		t.Fatalf("code %d: %s", w.Code, w.Body)
	}
	if len(rt.sent) != 1 || rt.sent[0].Options == nil || !rt.sent[0].Options.Hollow || rt.sent[0].Options.RepeatStep.X != 3 {
		t.Fatalf("sent %+v", rt.sent)
	}
	rt.controlErr = errors.New("set a point first")
	if w := postJSON(h, "/api/builder/action", builderOrigin, `{"action":"build"}`); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "set a point first") {
		t.Fatalf("refusal gave %d: %s", w.Code, w.Body)
	}
}

func TestBuilderAPIRefusesBadRequests(t *testing.T) {
	rt := &builderRuntime{fixtureRuntime: fixtureRuntime{sessions: 1}}
	h := builderHandler(t, rt)
	for name, test := range map[string]struct {
		origin, body string
		code         int
	}{
		"another site":  {"http://example.com", `{"action":"build"}`, http.StatusForbidden},
		"no origin":     {"", `{"action":"build"}`, http.StatusForbidden},
		"unknown field": {builderOrigin, `{"action":"build","line":".panic"}`, http.StatusBadRequest},
		"two documents": {builderOrigin, `{"action":"build"}{}`, http.StatusBadRequest},
		"not JSON":      {builderOrigin, `build`, http.StatusBadRequest},
		"too long":      {builderOrigin, `{"action":"save","name":"` + strings.Repeat("a", 17<<10) + `"}`, http.StatusBadRequest},
	} {
		if w := postJSON(h, "/api/builder/action", test.origin, test.body); w.Code != test.code {
			t.Errorf("%s gave %d, want %d", name, w.Code, test.code)
		}
	}
	form := httptest.NewRequest(http.MethodPost, builderOrigin+"/api/builder/action", strings.NewReader(`{"action":"build"}`))
	form.Header.Set("Origin", builderOrigin)
	form.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, form)
	if w.Code != http.StatusUnsupportedMediaType || len(rt.sent) != 0 {
		t.Fatalf("text body gave %d, sent %+v", w.Code, rt.sent)
	}
}

func TestBuilderAPINeedsTheRunningProxyAndAPlayer(t *testing.T) {
	if code := getJSON(t, builderHandler(t, &fixtureRuntime{}), "/api/builder", nil); code != http.StatusServiceUnavailable {
		t.Fatalf("without the proxy: %d", code)
	}
	h := builderHandler(t, autoBuildTestProxy(t, t.TempDir(), proxy.Target{ID: autoBuildTestTarget}))
	var got builderReply
	if code := getJSON(t, h, "/api/builder", &got); code != http.StatusOK || got.InGame || got.Reason == "" {
		t.Fatalf("nobody in game: %d %+v", code, got)
	}
	if w := postJSON(h, "/api/builder/action", builderOrigin, `{"action":"build"}`); w.Code != http.StatusConflict {
		t.Fatalf("action without a player: %d %s", w.Code, w.Body)
	}
}
