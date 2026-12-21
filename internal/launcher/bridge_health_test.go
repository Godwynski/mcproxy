package launcher

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const bridgeTestPort = 19135
const bridgeTestRelay = "/data/local/tmp/mumu-relay -listen 127.0.0.1:19135 -to 10.0.2.2:19135"

func TestHealthRequestsShareBridgeSnapshotUntilExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var probes atomic.Int32
		started, release := make(chan struct{}), make(chan struct{})
		m := &MuMu{Serial: "device", run: func(_ context.Context, args ...string) ([]byte, error) {
			switch strings.Join(args[2:], " ") {
			case "get-state":
				if probes.Add(1) == 1 {
					close(started)
					<-release
				}
				return []byte("device"), nil
			case "reverse --list":
				return []byte("host-1 tcp:19135 tcp:19135\n"), nil
			default:
				return []byte(bridgeTestRelay), nil
			}
		}}
		h, err := New("127.0.0.1:8787", bridgeTestPort, &fixtureRealms{id: 1}, m, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		read := func(path string) string {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787"+path, nil))
			return w.Body.String()
		}
		response := make(chan string, 2)
		go func() { response <- read("/api/health") }()
		<-started
		go func() { response <- read("/api/status") }()
		synctest.Wait()
		close(release)
		for range 2 {
			if body := <-response; !strings.Contains(body, "\"status\":\"healthy\"") || !strings.Contains(body, "\"checked_at\"") {
				t.Errorf("missing healthy, timestamped bridge status: %s", body)
			}
		}
		time.Sleep(4 * time.Second)
		read("/api/health")
		if n := probes.Load(); n != 1 {
			t.Errorf("three reads within cache window performed %d probes; want 1", n)
		}
		time.Sleep(time.Second)
		read("/api/health")
		if n := probes.Load(); n != 2 {
			t.Errorf("probe count after exact expiry = %d; want 2", n)
		}
		if got := m.Health(t.Context(), 19136); got.Status != "degraded" || got.TCPReverse || got.UDPRelay {
			t.Errorf("different port reused a cached health snapshot: %+v", got)
		}
	})
}

func TestBridgeRecoverySharesWorkAcrossWatchdogAndLauncher(t *testing.T) {
	relayFile := filepath.Join(t.TempDir(), "relay")
	if err := os.WriteFile(relayFile, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		var pushes, writes atomic.Int32
		var reverse, relay atomic.Bool
		started, release := make(chan struct{}), make(chan struct{})
		m := &MuMu{Serial: "device", RelayPath: relayFile, run: func(_ context.Context, args ...string) ([]byte, error) {
			switch cmd := strings.Join(args[2:], " "); {
			case cmd == "get-state":
				return []byte("device"), nil
			case cmd == "shell getprop ro.product.cpu.abi":
				return []byte("x86_64\n"), nil
			case cmd == "reverse --list":
				if reverse.Load() {
					return []byte("host-1 tcp:19135 tcp:19135\n"), nil
				}
			case cmd == "reverse tcp:19135 tcp:19135":
				writes.Add(1)
				reverse.Store(true)
			case strings.HasPrefix(cmd, "push "):
				if pushes.Add(1) == 1 {
					close(started)
				}
				<-release
			case strings.Contains(cmd, "setsid nohup"):
				relay.Store(true)
			case strings.Contains(cmd, "pidof"):
				if relay.Load() {
					return []byte(bridgeTestRelay), nil
				}
			case strings.HasPrefix(cmd, "shell -T am force-stop"), strings.Contains(cmd, "am start"):
				return []byte("Status: ok"), nil
			default:
				return nil, fmt.Errorf("unexpected ADB command %q", cmd)
			}
			return nil, nil
		}}
		h, err := New("127.0.0.1:8787", bridgeTestPort, &fixtureRealms{id: 1}, m, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		wd := &BridgeWatchdog{Device: m, Port: bridgeTestPort, Interval: time.Second}
		watchdog := make(chan error, 1)
		go func() {
			snap, err := wd.CheckOnce(t.Context())
			if err == nil && snap.Status != "healthy" {
				err = fmt.Errorf("watchdog kept stale bridge state: %+v", snap)
			}
			watchdog <- err
		}()
		<-started
		responses := make(chan *httptest.ResponseRecorder, 2)
		post := func(path, body string) *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787"+path, strings.NewReader(body))
			r.Header.Set("Origin", "http://127.0.0.1:8787")
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			return w
		}
		go func() { responses <- post("/api/bridge/recover", "{}") }()
		go func() { responses <- post("/api/realm/play", "{\"id\":2}") }()
		synctest.Wait()
		close(release)
		if err := <-watchdog; err != nil {
			t.Error(err)
		}
		for range 2 {
			if w := <-responses; w.Code != http.StatusOK {
				t.Errorf("launcher request failed: %d %s", w.Code, w.Body.String())
			}
		}
		if n := pushes.Load(); n != 1 {
			t.Errorf("overlapping requests installed the relay %d times; want 1", n)
		}
		if n := writes.Load(); n != 1 {
			t.Errorf("overlapping requests wrote %d ADB reverses; want 1", n)
		}
	})
}

func TestCanceledBridgeCallerDoesNotCancelSharedRepair(t *testing.T) {
	relayFile := filepath.Join(t.TempDir(), "mumu-relay")
	if err := os.WriteFile(relayFile, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		var writes atomic.Int32
		var relay atomic.Bool
		m := &MuMu{Serial: "device", RelayPath: relayFile, run: func(ctx context.Context, args ...string) ([]byte, error) {
			switch cmd := strings.Join(args[2:], " "); {
			case cmd == "get-state":
				return []byte("device"), nil
			case cmd == "shell getprop ro.product.cpu.abi":
				return []byte("x86_64\n"), nil
			case cmd == "reverse tcp:19135 tcp:19135":
				if writes.Add(1) == 1 {
					close(started)
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-release:
				}
			case strings.Contains(cmd, "setsid nohup"):
				relay.Store(true)
			case strings.Contains(cmd, "pidof"):
				if relay.Load() {
					return []byte(bridgeTestRelay), nil
				}
			}
			return nil, nil
		}}
		caller, cancel := context.WithCancel(t.Context())
		defer cancel()
		first, second := make(chan error, 1), make(chan error, 1)
		go func() { first <- m.PrepareRealm(caller, bridgeTestPort) }()
		<-started
		go func() { second <- m.PrepareRealm(t.Context(), bridgeTestPort) }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		close(release)
		if err := <-first; !errors.Is(err, context.Canceled) {
			t.Errorf("canceled caller returned %v; want context.Canceled", err)
		}
		if err := <-second; err != nil {
			t.Errorf("remaining caller failed: %v", err)
		}
		if n := writes.Load(); n != 1 {
			t.Errorf("canceling one caller started %d repairs; want 1", n)
		}
	})
}

func TestBridgeRepairRefreshesHealthAndFailedRepairCanRetry(t *testing.T) {
	relayFile := filepath.Join(t.TempDir(), "mumu-relay")
	if err := os.WriteFile(relayFile, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	reverse, relay, allow := false, false, false
	m := &MuMu{Serial: "device", RelayPath: relayFile, run: func(_ context.Context, args ...string) ([]byte, error) {
		switch cmd := strings.Join(args[2:], " "); {
		case cmd == "get-state":
			return []byte("device"), nil
		case cmd == "shell getprop ro.product.cpu.abi":
			return []byte("x86_64\n"), nil
		case cmd == "reverse --list":
			if reverse {
				return []byte("host-1 tcp:19135 tcp:19135\n"), nil
			}
			return []byte("host-1 tcp:19135 tcp:19136\n"), nil
		case cmd == "reverse tcp:19135 tcp:19135":
			reverse = true
		case strings.HasPrefix(cmd, "push ") && !allow:
			return nil, errors.New("write refused")
		case strings.Contains(cmd, "setsid nohup"):
			relay = true
		case strings.Contains(cmd, "pidof") && relay:
			return []byte(bridgeTestRelay), nil
		}
		return nil, nil
	}}
	if h := m.Health(t.Context(), bridgeTestPort); h.TCPReverse {
		t.Errorf("reverse to the wrong host port reported as ready: %+v", h)
	}
	if err := m.PrepareRealm(t.Context(), bridgeTestPort); err == nil {
		t.Error("failed relay install reported as success")
	}
	if h := m.Health(t.Context(), bridgeTestPort); !h.TCPReverse || h.UDPRelay {
		t.Errorf("failed repair left a stale snapshot: %+v", h)
	}
	allow = true
	if err := m.PrepareRealm(t.Context(), bridgeTestPort); err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	if h := m.Health(t.Context(), bridgeTestPort); h.Status != "healthy" {
		t.Errorf("successful repair left a stale snapshot: %+v", h)
	}
}

func TestUnconfiguredMuMuDoesNotCallADB(t *testing.T) {
	var calls atomic.Int32
	m := &MuMu{Serial: " ", run: func(context.Context, ...string) ([]byte, error) {
		calls.Add(1)
		return nil, errors.New("unexpected ADB command")
	}}
	if got := m.Health(t.Context(), bridgeTestPort); got.Status != "disabled" {
		t.Errorf("unconfigured bridge status = %q, want disabled", got.Status)
	}
	if err := m.PrepareRealm(t.Context(), bridgeTestPort); err == nil {
		t.Error("unconfigured bridge accepted a repair")
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("unconfigured bridge issued %d ADB calls", n)
	}
}

type bridgeTestRuntime struct {
	fixtureRuntime
	active atomic.Int32
}

func (r *bridgeTestRuntime) ActiveSessions() int { return int(r.active.Load()) }

func TestRecoveryRechecksForActiveGameAfterWaitingForProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		var probes, writes atomic.Int32
		m := &MuMu{Serial: "device", run: func(_ context.Context, args ...string) ([]byte, error) {
			switch cmd := strings.Join(args[2:], " "); {
			case cmd == "get-state":
				if probes.Add(1) == 1 {
					close(started)
					<-release
				}
				return []byte("device"), nil
			case strings.HasPrefix(cmd, "reverse tcp:"):
				writes.Add(1)
			}
			return nil, nil
		}}
		rt := &bridgeTestRuntime{}
		h, err := New("127.0.0.1:8787", bridgeTestPort, &fixtureRealms{id: 1}, m, rt, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		go m.Health(t.Context(), bridgeTestPort)
		<-started
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/bridge/recover", strings.NewReader("{}"))
		r.Header.Set("Origin", "http://127.0.0.1:8787")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		go h.ServeHTTP(w, r)
		synctest.Wait()
		rt.active.Store(1)
		close(release)
		synctest.Wait()
		if w.Code != http.StatusConflict || writes.Load() != 0 {
			t.Errorf("queued recovery reached an active game: HTTP %d, reverse writes %d", w.Code, writes.Load())
		}
	})
}
