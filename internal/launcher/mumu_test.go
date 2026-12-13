package launcher

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMuMuReadsExternalWorlds(t *testing.T) {
	m := &MuMu{Serial: "device", run: func(_ context.Context, args ...string) ([]byte, error) {
		if slices.Equal(args, []string{"-s", "device", "get-state"}) {
			return []byte("device\n"), nil
		}
		if len(args) != 5 || args[2] != "shell" || args[3] != "-T" || !strings.Contains(args[4], "levelname.txt") {
			t.Fatalf("unexpected ADB operation %q", args)
		}
		return []byte("foo=\x00\xef\xbb\xbfA local world\n\x00foo=\x00Duplicate\x00bar=\x00\x00"), nil
	}}
	worlds, err := m.Worlds(t.Context())
	want := []World{{ID: "foo=", Name: "A local world"}, {ID: "bar=", Name: "bar="}}
	if err != nil || !slices.Equal(worlds, want) {
		t.Fatalf("worlds = %v, %v; want %v", worlds, err, want)
	}
}

func TestMuMuBridgeHealthStates(t *testing.T) {
	t.Run("healthy", func(t *testing.T) {
		m := &MuMu{Serial: "device", run: func(_ context.Context, args ...string) ([]byte, error) {
			cmd := strings.Join(args[2:], " ")
			switch {
			case cmd == "get-state":
				return []byte("device\n"), nil
			case cmd == "reverse --list":
				return []byte("host-1 tcp:19135 tcp:19135\n"), nil
			case strings.Contains(cmd, "pidof"):
				return []byte("/data/local/tmp/mumu-relay\n-listen\n127.0.0.1:19135\n-to\n10.0.2.2:19135\n"), nil
			}
			return nil, nil
		}}
		h := m.Health(t.Context(), 19135)
		if h.Status != "healthy" || !h.ADBConnected || !h.TCPReverse || !h.UDPRelay {
			t.Fatalf("unexpected health: %+v", h)
		}
	})

	t.Run("degraded missing relay", func(t *testing.T) {
		m := &MuMu{Serial: "device", run: func(_ context.Context, args ...string) ([]byte, error) {
			cmd := strings.Join(args[2:], " ")
			switch {
			case cmd == "get-state":
				return []byte("device\n"), nil
			case cmd == "reverse --list":
				return []byte("host-1 tcp:19135 tcp:19135\n"), nil
			case strings.Contains(cmd, "pidof"):
				return []byte(""), nil
			}
			return nil, nil
		}}
		h := m.Health(t.Context(), 19135)
		if h.Status != "degraded" || !h.ADBConnected || !h.TCPReverse || h.UDPRelay {
			t.Fatalf("unexpected degraded health: %+v", h)
		}
	})

	t.Run("offline", func(t *testing.T) {
		m := &MuMu{Serial: "127.0.0.1:16416", run: func(context.Context, ...string) ([]byte, error) {
			return nil, errors.New("adb offline")
		}}
		h := m.Health(t.Context(), 19135)
		if h.Status != "offline" || h.ADBConnected {
			t.Fatalf("unexpected offline health: %+v", h)
		}
	})
}

func TestMuMuRestoresMissingBridge(t *testing.T) {
	var commands []string
	m := &MuMu{Serial: "device", RelayPath: "relay", run: func(_ context.Context, args ...string) ([]byte, error) {
		command := strings.Join(args[2:], " ")
		commands = append(commands, command)
		switch {
		case command == "get-state":
			return []byte("device\n"), nil
		case strings.Contains(command, "pidof"):
			if len(commands) > 5 {
				return []byte("/data/local/tmp/mumu-relay\n-listen\n127.0.0.1:19135\n-to\n10.0.2.2:19135\n"), nil
			}
		}
		return nil, nil
	}}
	if err := m.PrepareRealm(t.Context(), 19135); err != nil {
		t.Fatal(err)
	}
	seen := strings.Join(commands, "\n")
	for _, want := range []string{"reverse tcp:19135 tcp:19135", "push relay /data/local/tmp/mumu-relay", "-to 10.0.2.2:19135"} {
		if !strings.Contains(seen, want) {
			t.Errorf("missing %q in ADB operations: %s", want, seen)
		}
	}
}

func TestMuMuOfflineAndIntentFailure(t *testing.T) {
	m := &MuMu{Serial: "127.0.0.1:16416", run: func(context.Context, ...string) ([]byte, error) {
		return []byte("offline"), errors.New("offline")
	}}
	if err := m.Open(t.Context(), ""); err == nil || !strings.Contains(err.Error(), "Start MuMu") {
		t.Fatalf("want user-facing offline error, got %v", err)
	}
	m.run = func(_ context.Context, args ...string) ([]byte, error) {
		if args[len(args)-1] == "get-state" {
			return []byte("device"), nil
		}
		if !strings.Contains(args[len(args)-1], "minecraft://connect?localLevelId=A%2B") {
			t.Fatalf("unexpected intent: %q", args)
		}
		return []byte("Error: Activity not found"), nil
	}
	if err := m.Open(t.Context(), "minecraft://connect?localLevelId=A%2B"); err == nil {
		t.Fatal("ADB intent failure was accepted")
	}
}

func TestBridgeWatchdogRecoversDegradedBridge(t *testing.T) {
	reverseActive := false
	relayActive := false
	var calls []string

	m := &MuMu{Serial: "127.0.0.1:16416", RelayPath: "mumu-relay", run: func(_ context.Context, args ...string) ([]byte, error) {
		cmd := strings.Join(args[2:], " ")
		calls = append(calls, cmd)
		switch {
		case cmd == "get-state":
			return []byte("device\n"), nil
		case cmd == "reverse --list":
			if reverseActive {
				return []byte("host-1 tcp:19135 tcp:19135\n"), nil
			}
			return []byte(""), nil
		case strings.HasPrefix(cmd, "reverse tcp:19135"):
			reverseActive = true
			return nil, nil
		case strings.HasPrefix(cmd, "push "):
			return nil, nil
		case strings.Contains(cmd, "setsid nohup"):
			relayActive = true
			return nil, nil
		case strings.Contains(cmd, "pidof"):
			if relayActive {
				return []byte("/data/local/tmp/mumu-relay\n-listen\n127.0.0.1:19135\n-to\n10.0.2.2:19135\n"), nil
			}
			return []byte(""), nil
		}
		return nil, nil
	}}

	wd := &BridgeWatchdog{Device: m, Port: 19135, Interval: 20 * time.Millisecond}
	h, err := wd.CheckOnce(t.Context())
	if err != nil || h.Status != "healthy" || !reverseActive || !relayActive {
		t.Fatalf("watchdog did not recover bridge: health=%+v err=%v rev=%v relay=%v", h, err, reverseActive, relayActive)
	}
	st := wd.Stats()
	if st.Checks != 1 || st.Recoveries != 1 {
		t.Fatalf("unexpected stats after recovery: %+v", st)
	}

	// Second check when already healthy should not re-run PrepareRealm.
	before := len(calls)
	h, err = wd.CheckOnce(t.Context())
	if err != nil || h.Status != "healthy" {
		t.Fatalf("healthy check failed: %+v %v", h, err)
	}
	for _, c := range calls[before:] {
		if strings.HasPrefix(c, "push ") || strings.HasPrefix(c, "reverse tcp:") {
			t.Fatalf("healthy bridge unexpectedly triggered recovery command: %q", c)
		}
	}
	if wd.Stats().Recoveries != 1 {
		t.Fatalf("recoveries should stay 1, got %+v", wd.Stats())
	}
}

func TestBridgeWatchdogDisabledAndOfflineAndPeriodic(t *testing.T) {
	// Disabled when no serial or non-positive interval.
	for _, wd := range []*BridgeWatchdog{
		nil,
		{Device: nil, Port: 19135, Interval: time.Second},
		{Device: &MuMu{Serial: ""}, Port: 19135, Interval: time.Second},
		{Device: &MuMu{Serial: "dev"}, Port: 19135, Interval: 0},
	} {
		if wd.Enabled() {
			t.Fatalf("expected watchdog disabled: %+v", wd)
		}
		// Run must return immediately when disabled.
		wd.Run(t.Context())
	}

	// Offline device is reported without attempting recovery.
	offline := &MuMu{Serial: "127.0.0.1:16416", run: func(context.Context, ...string) ([]byte, error) {
		return nil, errors.New("offline")
	}}
	wd := &BridgeWatchdog{Device: offline, Port: 19135, Interval: 10 * time.Millisecond}
	h, err := wd.CheckOnce(t.Context())
	if err != nil || h.Status != "offline" || wd.Stats().Recoveries != 0 {
		t.Fatalf("unexpected offline check: health=%+v err=%v stats=%+v", h, err, wd.Stats())
	}

	// CanRecover=false defers recovery while degraded.
	degraded := &MuMu{Serial: "dev", run: func(_ context.Context, args ...string) ([]byte, error) {
		cmd := strings.Join(args[2:], " ")
		if cmd == "get-state" {
			return []byte("device\n"), nil
		}
		if strings.HasPrefix(cmd, "reverse tcp:") {
			t.Fatal("PrepareRealm should not run when CanRecover returns false")
		}
		return []byte(""), nil
	}}
	blocked := &BridgeWatchdog{
		Device:     degraded,
		Port:       19135,
		Interval:   10 * time.Millisecond,
		CanRecover: func() bool { return false },
	}
	h, err = blocked.CheckOnce(t.Context())
	if err != nil || h.Status != "degraded" || blocked.Stats().Recoveries != 0 {
		t.Fatalf("unexpected blocked check: health=%+v err=%v stats=%+v", h, err, blocked.Stats())
	}

	// Periodic Run executes ticks and exits cleanly on cancel.
	ctx, cancel := context.WithCancel(t.Context())
	ticks := make(chan struct{}, 2)
	periodic := &BridgeWatchdog{
		Device:   offline,
		Port:     19135,
		Interval: 10 * time.Millisecond,
		OnStatus: func(BridgeHealth, error) {
			select {
			case ticks <- struct{}{}:
			default:
			}
		},
	}
	done := make(chan struct{})
	go func() {
		periodic.Run(ctx)
		close(done)
	}()
	select {
	case <-ticks:
	case <-time.After(time.Second):
		t.Fatal("periodic watchdog did not tick")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("periodic watchdog did not stop on cancel")
	}
}

func TestMuMuOpenColdAndLauncherPlayColdStart(t *testing.T) {
	const addr = "127.0.0.1:8787"
	const origin = "http://" + addr

	makeMuMu := func(cmds *[]string) *MuMu {
		return &MuMu{Serial: "device", RelayPath: "relay", run: func(_ context.Context, args ...string) ([]byte, error) {
			cmd := strings.Join(args[2:], " ")
			*cmds = append(*cmds, cmd)
			switch {
			case cmd == "get-state":
				return []byte("device\n"), nil
			case strings.Contains(cmd, "pidof"):
				return []byte("/data/local/tmp/mumu-relay\n-listen\n127.0.0.1:19135\n-to\n10.0.2.2:19135\n"), nil
			case strings.Contains(cmd, "levelname.txt"):
				return []byte("world1\x00My World\x00"), nil
			case strings.Contains(cmd, "am start"):
				return []byte("Status: ok\n"), nil
			default:
				return nil, nil
			}
		}}
	}

	// Idle proxy (0 active sessions): playRealm and playWorld force-stop before am start.
	for _, tc := range []struct {
		name, path, body string
		wantForceStop    bool
	}{
		{"realm idle cold start", "/api/realm/play", `{"id":2}`, true},
		{"world idle cold start", "/api/world/play", `{"id":"world1"}`, true},
		{"open minecraft no force-stop", "/api/minecraft/open", `{}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cmds []string
			m := makeMuMu(&cmds)
			rt := &fixtureRuntime{sessions: 0}
			h, err := NewWithRuntime(addr, 19135, &fixtureRealms{id: 1}, m, rt)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, origin+tc.path, strings.NewReader(tc.body))
			req.Header.Set("Origin", origin)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("%s: got %d (%s), want 200", tc.name, w.Code, w.Body.String())
			}
			forceIdx, startIdx := -1, -1
			for i, c := range cmds {
				if strings.Contains(c, "am force-stop com.mojang.minecraftpe") {
					forceIdx = i
				}
				if strings.Contains(c, "am start") {
					startIdx = i
				}
			}
			if tc.wantForceStop {
				if forceIdx < 0 || startIdx < 0 || forceIdx >= startIdx {
					t.Fatalf("expected force-stop before am start, got cmds=%q", cmds)
				}
			} else if forceIdx >= 0 {
				t.Fatalf("unexpected force-stop in cmds=%q", cmds)
			}
		})
	}

	// Active session (>0): playRealm and playWorld keep warm behaviour (no force-stop).
	for _, tc := range []struct{ name, path, body string }{
		{"realm active warm", "/api/realm/play", `{"id":2}`},
		{"world active warm", "/api/world/play", `{"id":"world1"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cmds []string
			m := makeMuMu(&cmds)
			rt := &fixtureRuntime{sessions: 1}
			h, err := NewWithRuntime(addr, 19135, &fixtureRealms{id: 1}, m, rt)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, origin+tc.path, strings.NewReader(tc.body))
			req.Header.Set("Origin", origin)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("%s: got %d (%s), want 200", tc.name, w.Code, w.Body.String())
			}
			for _, c := range cmds {
				if strings.Contains(c, "am force-stop") {
					t.Fatalf("active session should not force-stop, got cmds=%q", cmds)
				}
			}
		})
	}
}

func TestMuMuAutoDiscoversOnlineDevice(t *testing.T) {
	t.Run("from adb devices", func(t *testing.T) {
		var seenSerials []string
		m := &MuMu{Serial: "127.0.0.1:16416", run: func(_ context.Context, args ...string) ([]byte, error) {
			if slices.Equal(args, []string{"devices"}) {
				return []byte("List of devices attached\nemulator-5554\tdevice\n127.0.0.1:16384\tdevice\n"), nil
			}
			if len(args) >= 3 && args[0] == "-s" {
				serial, cmd := args[1], strings.Join(args[2:], " ")
				if serial == "127.0.0.1:16384" {
					seenSerials = append(seenSerials, serial+":"+cmd)
					switch {
					case cmd == "get-state":
						return []byte("device\n"), nil
					case cmd == "reverse --list":
						return []byte("host-1 tcp:19135 tcp:19135\n"), nil
					case strings.Contains(cmd, "pidof"):
						return []byte("/data/local/tmp/mumu-relay\n-listen\n127.0.0.1:19135\n-to\n10.0.2.2:19135\n"), nil
					}
				}
				return nil, errors.New("device offline")
			}
			return nil, errors.New("connect failed")
		}}
		h := m.Health(t.Context(), 19135)
		if h.Status != "healthy" || !h.ADBConnected || !h.TCPReverse || !h.UDPRelay {
			t.Fatalf("unexpected health after discovery: %+v", h)
		}
		if got := m.serial(); got != "127.0.0.1:16384" {
			t.Fatalf("active serial = %q, want 127.0.0.1:16384", got)
		}
		if len(seenSerials) < 3 {
			t.Fatalf("expected bridge commands on discovered serial, got %v", seenSerials)
		}
	})

	t.Run("connect fallback port", func(t *testing.T) {
		connected := false
		m := &MuMu{Serial: "127.0.0.1:16416", run: func(_ context.Context, args ...string) ([]byte, error) {
			if slices.Equal(args, []string{"devices"}) {
				return []byte("List of devices attached\n"), nil
			}
			if slices.Equal(args, []string{"connect", "127.0.0.1:16384"}) {
				connected = true
				return []byte("connected to 127.0.0.1:16384\n"), nil
			}
			if slices.Equal(args, []string{"-s", "127.0.0.1:16384", "get-state"}) && connected {
				return []byte("device\n"), nil
			}
			return nil, errors.New("offline")
		}}
		if err := m.connect(t.Context()); err != nil {
			t.Fatalf("connect failed: %v", err)
		}
		if got := m.serial(); got != "127.0.0.1:16384" {
			t.Fatalf("active serial = %q, want 127.0.0.1:16384", got)
		}
	})
}
