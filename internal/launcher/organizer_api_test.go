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

type organizerRuntime struct {
	fixtureRuntime
	offline bool
	refuse  error
	got     []hack.OrganizerCommand
}

func (o *organizerRuntime) OrganizerStatus() (hack.OrganizerStatus, error) {
	if o.offline {
		return hack.OrganizerStatus{}, proxy.ErrNotInGame
	}
	return hack.OrganizerStatus{State: "planned", Junk: []string{"minecraft:dirt"}}, nil
}

func (o *organizerRuntime) OrganizerControl(c hack.OrganizerCommand) error {
	if o.refuse != nil {
		return o.refuse
	}
	o.got = append(o.got, c)
	return nil
}

func organizerPost(h http.Handler, origin, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/organizer/action", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", origin)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestOrganizerAPI(t *testing.T) {
	const origin = "http://127.0.0.1:8787"
	rt := &organizerRuntime{}
	h, err := New("127.0.0.1:8787", 19135, NoRealms{}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		InGame bool `json:"in_game"`
		Reason string
		Status hack.OrganizerStatus
	}
	if code := getJSON(t, h, "/api/organizer", &got); code != http.StatusOK || !got.InGame || got.Status.State != "planned" || len(got.Status.Junk) != 1 {
		t.Fatalf("code %d, reply %+v", code, got)
	}

	body := `{"action":"set_area","area":{"dimension":1,"min":[1,2,3],"max":[4,5,6]}}`
	if w := organizerPost(h, origin, body); w.Code != http.StatusOK || len(rt.got) != 1 || rt.got[0].Area.Max != [3]int32{4, 5, 6} {
		t.Fatalf("code %d, commands %+v", w.Code, rt.got)
	}
	for name, bad := range map[string]string{
		"no action": `{}`, "unknown field": `{"action":"stop","x":1}`, "two values": `{"action":"stop"}{}`,
		"too large": `{"action":"set_junk","items":["` + strings.Repeat("a", maxJSONBodyBytes) + `"]}`,
	} {
		if w := organizerPost(h, origin, bad); w.Code != http.StatusBadRequest {
			t.Errorf("%s gave %d, want 400", name, w.Code)
		}
	}
	if w := organizerPost(h, "http://evil.example", `{"action":"start"}`); w.Code != http.StatusForbidden {
		t.Errorf("foreign origin gave %d, want 403", w.Code)
	}
	if len(rt.got) != 1 {
		t.Fatalf("a refused request reached the Organizer: %+v", rt.got)
	}

	rt.refuse = errors.New("open a chest first")
	if w := organizerPost(h, origin, `{"action":"sort_open"}`); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Open a chest first.") {
		t.Fatalf("refusal = %d %s", w.Code, w.Body)
	}

	rt.offline = true
	got.InGame, got.Reason = true, ""
	if getJSON(t, h, "/api/organizer", &got); got.InGame || got.Reason == "" {
		t.Fatalf("offline reply = %+v", got)
	}
}

func TestOrganizerAPINeedsTheRunningProxy(t *testing.T) {
	h, err := New("127.0.0.1:8787", 19135, NoRealms{}, &fixtureDevice{}, &fixtureRuntime{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if code := getJSON(t, h, "/api/organizer", nil); code != http.StatusServiceUnavailable {
		t.Fatalf("status gave %d, want 503", code)
	}
	if w := organizerPost(h, "http://127.0.0.1:8787", `{"action":"stop"}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("action gave %d, want 503", w.Code)
	}
}
