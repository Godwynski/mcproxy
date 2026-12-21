package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"mcproxy/internal/proxy"
)

type fixtureHealthRuntime struct {
	fixtureRuntime
	snap        proxy.HealthStats
	sessionInfo *proxy.SessionInfo
}

func (f *fixtureHealthRuntime) HealthSnapshot() proxy.HealthStats { return f.snap }

type fixtureSessionHealthRuntime struct {
	fixtureHealthRuntime
}

func (f *fixtureSessionHealthRuntime) SessionInfo() proxy.SessionInfo {
	if f.sessionInfo != nil {
		return *f.sessionInfo
	}
	return proxy.SessionInfo{}
}

func TestConnectionDoctorReportsVerifiedAndUnknownStages(t *testing.T) {
	tests := []struct {
		name     string
		upstream string
		bridge   *BridgeHealth
		want     map[string]string
	}{
		{"connected", "connected", &BridgeHealth{Status: "healthy", ADBConnected: true, TCPReverse: true, UDPRelay: true}, map[string]string{"proxy": "ready", "adb": "ready", "tcp": "ready", "udp": "ready", "signin": "ready", "upstream": "ready"}},
		{"relay missing", "idle", &BridgeHealth{Status: "degraded", ADBConnected: true, TCPReverse: true}, map[string]string{"proxy": "ready", "adb": "ready", "tcp": "ready", "udp": "problem", "signin": "unknown", "upstream": "unknown"}},
		{"device offline", "error", &BridgeHealth{Status: "offline"}, map[string]string{"proxy": "ready", "adb": "problem", "tcp": "unknown", "udp": "unknown", "signin": "unknown", "upstream": "problem"}},
		{"temporary loss", "reconnecting", &BridgeHealth{Status: "unknown"}, map[string]string{"proxy": "ready", "adb": "unknown", "tcp": "unknown", "udp": "unknown", "signin": "unknown", "upstream": "checking"}},
		{"disabled device", "stopping", nil, map[string]string{"proxy": "problem", "adb": "disabled", "tcp": "disabled", "udp": "disabled", "signin": "unknown", "upstream": "unknown"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var device device
			if tc.bridge != nil {
				device = &fixtureDevice{health: tc.bridge}
			}
			rt := &fixtureHealthRuntime{snap: proxy.HealthStats{UpstreamState: tc.upstream}}
			h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, device, rt, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/health", nil))
			var got struct {
				Checks []struct{ ID, Label, State, Detail string }
			}
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
				t.Fatalf("bad health response: %d %s", w.Code, w.Body.String())
			}
			if len(got.Checks) != len(tc.want) {
				t.Fatalf("got %d stages, want %d: %s", len(got.Checks), len(tc.want), w.Body.String())
			}
			for _, check := range got.Checks {
				if check.State != tc.want[check.ID] || check.Label == "" || check.Detail == "" {
					t.Errorf("unexpected connection stage %+v; want state %q", check, tc.want[check.ID])
				}
				delete(tc.want, check.ID)
			}
		})
	}
}

func TestConnectionDoctorRejectsForeignHost(t *testing.T) {
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://example.invalid:8787/api/health", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("foreign host got %d: %s", w.Code, w.Body.String())
	}
}

func TestConnectionDoctorShowsConfirmedSignInFailure(t *testing.T) {
	rt := &fixtureHealthRuntime{snap: proxy.HealthStats{UpstreamState: "error", SignInFailed: true}}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/health", nil))
	var got struct{ Checks []struct{ ID, State string } }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("bad health response: %d %s", w.Code, w.Body.String())
	}
	states := map[string]string{}
	for _, check := range got.Checks {
		states[check.ID] = check.State
	}
	if states["signin"] != "problem" || states["upstream"] != "unknown" {
		t.Fatalf("sign-in failure did not identify the blocked stage: %+v", states)
	}
}

func TestLauncherHealthEndpoint(t *testing.T) {
	t.Run("healthy runtime and bridge", func(t *testing.T) {
		rt := &fixtureHealthRuntime{
			fixtureRuntime: fixtureRuntime{sessions: 1},
			snap: proxy.HealthStats{
				UptimeSeconds:  42,
				ActiveSessions: 1,
				UpstreamState:  "connected",
				LastError:      "",
				ReconnectCount: 2,
			},
		}
		h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/health", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		var got HealthResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got.Status != "ok" || got.UptimeSeconds != 42 || got.ActiveSessions != 1 ||
			got.UpstreamState != "connected" || got.ReconnectCount != 2 || got.Bridge.Status != "healthy" {
			t.Fatalf("unexpected health response: %+v", got)
		}
	})

	t.Run("degraded when upstream errored or bridge degraded", func(t *testing.T) {
		rt := &fixtureHealthRuntime{
			snap: proxy.HealthStats{
				UptimeSeconds:  10,
				ActiveSessions: 0,
				UpstreamState:  "error",
				LastError:      "nethernet: ICE failed",
				ReconnectCount: 3,
			},
		}
		d := &fixtureDevice{health: &BridgeHealth{ADBConnected: true, TCPReverse: true, UDPRelay: false, Status: "degraded", Detail: "relay down"}}
		h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, d, rt, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/health", nil))
		var got HealthResponse
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("bad response: %d %s", w.Code, w.Body.String())
		}
		if got.Status != "degraded" || got.LastError != "nethernet: ICE failed" || got.Bridge.Status != "degraded" || got.ReconnectCount != 3 {
			t.Fatalf("unexpected degraded health: %+v", got)
		}
	})

	t.Run("nil runtime and offline bridge", func(t *testing.T) {
		d := &fixtureDevice{err: errors.New("adb offline")}
		h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, d, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/health", nil))
		var got HealthResponse
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("bad response: %d %s", w.Code, w.Body.String())
		}
		if got.Status != "degraded" || got.UpstreamState != "idle" || got.Bridge.Status != "offline" {
			t.Fatalf("unexpected offline health: %+v", got)
		}
	})

	t.Run("session info fields populated when runtime supports SessionInfo", func(t *testing.T) {
		rt := &fixtureSessionHealthRuntime{
			fixtureHealthRuntime: fixtureHealthRuntime{
				fixtureRuntime: fixtureRuntime{sessions: 1},
				snap: proxy.HealthStats{
					UptimeSeconds:  60,
					ActiveSessions: 1,
					UpstreamState:  "connected",
				},
				sessionInfo: &proxy.SessionInfo{
					Player:                 "Steve",
					PingMs:                 42,
					SessionSeconds:         125,
					RecentReconnects:       1,
					ReconnectLimit:         3,
					ReconnectWindowSeconds: 120,
				},
			},
		}
		h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/health", nil))
		var got HealthResponse
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("bad response: %d %s", w.Code, w.Body.String())
		}
		if got.Player != "Steve" || got.PingMs == nil || *got.PingMs != 42 || got.SessionSeconds == nil || *got.SessionSeconds != 125 ||
			got.RecentReconnects != 1 || got.ReconnectLimit != 3 || got.ReconnectWindowSeconds != 120 {
			t.Fatalf("unexpected session info in health: %+v", got)
		}
	})
}

func TestHealthDistinguishesZeroSessionMetricsFromMissing(t *testing.T) {
	for _, tc := range []struct {
		name string
		info proxy.SessionInfo
		want bool
	}{
		{"first measurement", proxy.SessionInfo{HasPing: true, HasSessionTime: true}, true},
		{"no measurements", proxy.SessionInfo{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &fixtureSessionHealthRuntime{fixtureHealthRuntime{sessionInfo: &tc.info}}
			h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, rt, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/health", nil))
			var got HealthResponse
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
				t.Fatalf("bad health response: %d %s", w.Code, w.Body.String())
			}
			if (got.PingMs != nil) != tc.want || (got.SessionSeconds != nil) != tc.want {
				t.Fatalf("unexpected session metrics: %s", w.Body.String())
			}
			if tc.want && (*got.PingMs != 0 || *got.SessionSeconds != 0) {
				t.Fatalf("expected zero-valued observations: %s", w.Body.String())
			}
		})
	}
}

func TestConnectionDoctorSaysWhatBlocksBridgeChecksWhenDeviceIsOffline(t *testing.T) {
	checks := connectionChecks(BridgeHealth{Status: "offline"}, "idle", true, false)
	for _, c := range checks {
		if c.ID != "tcp" && c.ID != "udp" {
			continue
		}
		if c.State != "unknown" {
			t.Errorf("%s state = %q, want unknown while the device is offline", c.ID, c.State)
		}
		if c.Detail != "Checked once the MuMu device responds." {
			t.Errorf("%s detail = %q, want it to name the MuMu device as the blocker", c.ID, c.Detail)
		}
	}
	healthy := connectionChecks(BridgeHealth{Status: "healthy", ADBConnected: true, TCPReverse: true, UDPRelay: true}, "idle", true, false)
	for _, c := range healthy {
		if (c.ID == "tcp" || c.ID == "udp") && c.Detail == "Checked once the MuMu device responds." {
			t.Errorf("%s keeps the offline wording on a healthy bridge", c.ID)
		}
	}
}

// slowDevice answers a health check only when told to, like MuMu's ADB while the emulator is off.
type slowDevice struct {
	fixtureDevice
	answer chan BridgeHealth
}

func (d *slowDevice) Health(ctx context.Context, _ int) BridgeHealth {
	select {
	case got := <-d.answer:
		return got
	case <-ctx.Done():
		return BridgeHealth{Status: "unknown", Detail: "did not finish"}
	}
}

func TestHealthAnswersQuicklyWhileTheDeviceCheckIsSlow(t *testing.T) {
	dev := &slowDevice{answer: make(chan BridgeHealth, 1)}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, dev, &fixtureRuntime{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	get := func() HealthResponse {
		t.Helper()
		start := time.Now()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/health", nil))
		if took := time.Since(start); took > 2*time.Second {
			t.Fatalf("health took %s", took)
		}
		var got HealthResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	first := get()
	if first.Bridge.Status != "checking" || first.Checks[1].ID != "adb" || first.Checks[1].State != "checking" {
		t.Fatalf("before any check finished: bridge %q, adb check %+v", first.Bridge.Status, first.Checks[1])
	}
	dev.answer <- BridgeHealth{Status: "offline", Detail: "closed"}
	if got := get(); got.Bridge.Status != "offline" {
		t.Fatalf("finished check not used: %+v", got.Bridge)
	}
	if got := get(); got.Bridge.Status != "offline" {
		t.Fatalf("slow recheck dropped the last result: %+v", got.Bridge)
	}
	dev.answer <- BridgeHealth{Status: "healthy", ADBConnected: true, TCPReverse: true, UDPRelay: true}
	if got := get(); got.Bridge.Status != "healthy" || got.Status != "ok" {
		t.Fatalf("recovery not reported: %+v", got)
	}
}

func TestConnectionDoctorUsesLocalProxyLabelAndSurfacesMissingADB(t *testing.T) {
	missingMsg := errADBMissing.Error()
	checks := connectionChecks(BridgeHealth{Status: "offline", Detail: missingMsg}, "idle", true, false)
	byID := map[string]ConnectionCheck{}
	for _, c := range checks {
		byID[c.ID] = c
	}
	if byID["proxy"].Label != "Local proxy" {
		t.Errorf("proxy label = %q, want Local proxy", byID["proxy"].Label)
	}
	if byID["adb"].State != "problem" || byID["adb"].Detail != missingMsg {
		t.Errorf("adb check = %+v, want problem with missing-adb message", byID["adb"])
	}
	for _, id := range []string{"tcp", "udp"} {
		if byID[id].Detail != "Checked once adb is installed and the MuMu device responds." {
			t.Errorf("%s detail = %q, want adb-install blocker wording", id, byID[id].Detail)
		}
	}
}
