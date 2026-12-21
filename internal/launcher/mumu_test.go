package launcher

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	dir := t.TempDir()
	relay := filepath.Join(dir, "relay")
	if err := os.WriteFile(relay, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	var commands []string
	m := &MuMu{Serial: "device", RelayPath: relay, run: func(_ context.Context, args ...string) ([]byte, error) {
		command := strings.Join(args[2:], " ")
		commands = append(commands, command)
		switch {
		case command == "get-state":
			return []byte("device\n"), nil
		case command == "shell getprop ro.product.cpu.abi":
			return []byte("x86_64\n"), nil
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
	for _, want := range []string{"reverse tcp:19135 tcp:19135", "push " + relay + " /data/local/tmp/mumu-relay", "-to 10.0.2.2:19135"} {
		if !strings.Contains(seen, want) {
			t.Errorf("missing %q in ADB operations: %s", want, seen)
		}
	}
}

func TestMuMuReplacesStaleRelay(t *testing.T) {
	dir := t.TempDir()
	relay := filepath.Join(dir, "mumu-relay")
	if err := os.WriteFile(relay, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Run("wrong port replaced", func(t *testing.T) {
		killed := false
		replaced := false
		var commands []string
		m := &MuMu{Serial: "device", RelayPath: relay, run: func(_ context.Context, args ...string) ([]byte, error) {
			cmd := strings.Join(args[2:], " ")
			commands = append(commands, cmd)
			switch {
			case cmd == "get-state":
				return []byte("device\n"), nil
			case cmd == "reverse --list":
				return []byte("host-1 tcp:19135 tcp:19135\n"), nil
			case strings.Contains(cmd, "kill ") && strings.Contains(cmd, "pidof mumu-relay"):
				killed = true
				return nil, nil
			case cmd == "shell getprop ro.product.cpu.abi":
				return []byte("x86_64\n"), nil
			case strings.Contains(cmd, "setsid nohup"):
				replaced = true
				return nil, nil
			case strings.Contains(cmd, "pidof"):
				if replaced {
					return []byte("/data/local/tmp/mumu-relay\n-listen\n127.0.0.1:19135\n-to\n10.0.2.2:19135\n"), nil
				}
				if killed {
					return []byte(""), nil
				}
				return []byte("/data/local/tmp/mumu-relay\n-listen\n127.0.0.1:19132\n-to\n10.0.2.2:19132\n"), nil
			}
			return nil, nil
		}}
		if err := m.PrepareRealm(t.Context(), 19135); err != nil {
			t.Fatalf("PrepareRealm failed with stale relay: %v", err)
		}
		if !killed || !replaced {
			t.Fatalf("expected stale relay to be killed and replaced: killed=%v replaced=%v cmds=%q", killed, replaced, commands)
		}
		seen := strings.Join(commands, "\n")
		if !strings.Contains(seen, "push "+relay+" /data/local/tmp/mumu-relay") {
			t.Fatalf("expected relay push after kill, got cmds=%q", commands)
		}
	})

	t.Run("kill failure returns error without push", func(t *testing.T) {
		var commands []string
		m := &MuMu{Serial: "device", RelayPath: relay, run: func(_ context.Context, args ...string) ([]byte, error) {
			cmd := strings.Join(args[2:], " ")
			commands = append(commands, cmd)
			switch {
			case cmd == "get-state":
				return []byte("device\n"), nil
			case cmd == "reverse --list":
				return []byte("host-1 tcp:19135 tcp:19135\n"), nil
			case strings.Contains(cmd, "kill ") && strings.Contains(cmd, "pidof mumu-relay"):
				return nil, errors.New("permission denied")
			case strings.Contains(cmd, "pidof"):
				// Two duplicate processes running.
				return []byte("/data/local/tmp/mumu-relay\n-listen\n127.0.0.1:19135\n-to\n10.0.2.2:19135\n/data/local/tmp/mumu-relay\n-listen\n127.0.0.1:19135\n-to\n10.0.2.2:19135\n"), nil
			}
			return nil, nil
		}}
		if err := m.PrepareRealm(t.Context(), 19135); err == nil {
			t.Fatal("expected error when killing stale relay fails")
		}
		for _, c := range commands {
			if strings.HasPrefix(c, "push ") {
				t.Fatalf("must not push when kill fails, got cmds=%q", commands)
			}
		}
	})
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

	dir := t.TempDir()
	relay := filepath.Join(dir, "mumu-relay")
	if err := os.WriteFile(relay, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := &MuMu{Serial: "127.0.0.1:16416", RelayPath: relay, run: func(_ context.Context, args ...string) ([]byte, error) {
		cmd := strings.Join(args[2:], " ")
		calls = append(calls, cmd)
		switch {
		case cmd == "get-state":
			return []byte("device\n"), nil
		case cmd == "shell getprop ro.product.cpu.abi":
			return []byte("x86_64\n"), nil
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
	offline := &MuMu{Serial: "127.0.0.1:16416", run: func(_ context.Context, args ...string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "reverse tcp:") {
			t.Error("offline device must not be recovered")
		}
		return nil, errors.New("offline")
	}}
	wd := &BridgeWatchdog{Device: offline, Port: 19135, Interval: 10 * time.Millisecond}
	h, err := wd.CheckOnce(t.Context())
	if err != nil || h.Status != "offline" {
		t.Fatalf("unexpected offline check: health=%+v err=%v", h, err)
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
	if err != nil || h.Status != "degraded" {
		t.Fatalf("unexpected blocked check: health=%+v err=%v", h, err)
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
			h, err := New(addr, 19135, &fixtureRealms{id: 1}, m, rt, nil, nil)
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
			h, err := New(addr, 19135, &fixtureRealms{id: 1}, m, rt, nil, nil)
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

func TestMuMuMissingADBGivesActionableError(t *testing.T) {
	m := &MuMu{
		Serial: "127.0.0.1:16416",
		lookPath: func(name string) (string, error) {
			return "", errors.New("executable file not found in %PATH%")
		},
		run: func(context.Context, ...string) ([]byte, error) {
			t.Fatal("adb runner must not be called when adb is missing from PATH")
			return nil, nil
		},
	}
	err := m.connect(t.Context())
	if err == nil || !strings.Contains(err.Error(), "Platform-Tools") || !strings.Contains(err.Error(), "PATH") {
		t.Fatalf("connect error = %v, want clear Android Platform-Tools/PATH message", err)
	}
	h := m.Health(t.Context(), 19135)
	if h.Status != "offline" || !strings.Contains(strings.ToLower(h.Detail), "adb not found") {
		t.Fatalf("health = %+v, want offline with adb not found detail", h)
	}
}

func TestResolveRelayBinaryAndRepairPicksArm64(t *testing.T) {
	exeDir := filepath.Join(t.TempDir(), "exebin")
	existing := map[string]bool{
		"mumu-relay":                             true,
		filepath.Join("dir", "mumu-relay-arm64"): true,
		filepath.Join(exeDir, "mumu-relay"):      true,
		filepath.Join(exeDir, "mumu-relay-arm64"): true,
	}
	exists := func(p string) bool { return existing[p] }

	got, err := resolveRelayBinary(filepath.Join("dir", "mumu-relay"), "arm64-v8a", "", exists)
	if err != nil || got != filepath.Join("dir", "mumu-relay-arm64") {
		t.Fatalf("arm64-v8a = (%q, %v)", got, err)
	}
	got, err = resolveRelayBinary(filepath.Join("dir", "mumu-relay"), "aarch64", "", exists)
	if err != nil || got != filepath.Join("dir", "mumu-relay-arm64") {
		t.Fatalf("aarch64 = (%q, %v)", got, err)
	}
	got, err = resolveRelayBinary("mumu-relay", "x86_64", "", exists)
	if err != nil || got != "mumu-relay" {
		t.Fatalf("x86_64 = (%q, %v)", got, err)
	}
	// Fallback to exeDir when relative path is absent in CWD.
	delete(existing, "mumu-relay")
	got, err = resolveRelayBinary("mumu-relay", "x86_64", exeDir, exists)
	if err != nil || got != filepath.Join(exeDir, "mumu-relay") {
		t.Fatalf("exeDir fallback = (%q, %v)", got, err)
	}
	// Missing arm64 binary returns clear error naming binary and detected ABI.
	_, err = resolveRelayBinary("mumu-relay", "arm64-v8a", "", exists)
	if err == nil || !strings.Contains(err.Error(), "mumu-relay-arm64") || !strings.Contains(err.Error(), "arm64-v8a") {
		t.Fatalf("missing arm64 error = %v, want binary name and ABI", err)
	}

	// End-to-end repairBridge pushes mumu-relay-arm64 on arm64-v8a device.
	dir := t.TempDir()
	arm64Path := filepath.Join(dir, "mumu-relay-arm64")
	if err := os.WriteFile(arm64Path, []byte("arm64"), 0o755); err != nil {
		t.Fatal(err)
	}
	var pushed string
	m := &MuMu{Serial: "dev", RelayPath: filepath.Join(dir, "mumu-relay"), run: func(_ context.Context, args ...string) ([]byte, error) {
		cmd := strings.Join(args[2:], " ")
		switch {
		case cmd == "get-state":
			return []byte("device\n"), nil
		case cmd == "shell getprop ro.product.cpu.abi":
			return []byte("arm64-v8a\n"), nil
		case strings.HasPrefix(cmd, "push "):
			pushed = args[3]
			return nil, nil
		case strings.Contains(cmd, "pidof"):
			if pushed != "" {
				return []byte("/data/local/tmp/mumu-relay\n-listen\n127.0.0.1:19135\n-to\n10.0.2.2:19135\n"), nil
			}
		}
		return nil, nil
	}}
	if err := m.PrepareRealm(t.Context(), 19135); err != nil {
		t.Fatalf("repairBridge arm64 failed: %v", err)
	}
	if pushed != arm64Path {
		t.Fatalf("pushed %q, want %q", pushed, arm64Path)
	}
}

func TestMuMuCloseTerminatesKeyShellAndWriteTimeout(t *testing.T) {
	// Nil receiver is safe.
	var nilMuMu *MuMu
	if err := nilMuMu.Close(); err != nil {
		t.Fatalf("nil Close error: %v", err)
	}

	// Start a long-lived child process inside keyShell and verify Close kills and clears it.
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("more")
	} else {
		cmd = exec.Command("cat")
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	m := &MuMu{keys: keyShell{serial: "dev", cmd: cmd, stdin: stdin}}
	if err := m.Close(); err != nil {
		t.Fatalf("Close error: %v", err)
	}
	if m.keys.cmd != nil || m.keys.stdin != nil || m.keys.serial != "" {
		t.Fatalf("keyShell state not cleared after Close: serial=%q cmd=%v stdin=%v", m.keys.serial, m.keys.cmd, m.keys.stdin)
	}
	if cmd.ProcessState == nil {
		t.Fatal("expected subprocess to be waited on and exited")
	}

	// writeWithTimeout fails when writer blocks past timeout and when ctx is cancelled.
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()
	if err := writeWithTimeout(t.Context(), pw, "blocked", 30*time.Millisecond); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := writeWithTimeout(ctx, pw, "cancelled", time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestIsInputEventNameAndRejectsMalformedDevice(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"event0", true},
		{"event12", true},
		{"event", false},
		{"event;id", false},
		{"event0a", false},
		{"event0/foo", false},
		{"event 0", false},
		{"input0", false},
		{"", false},
	} {
		if got := isInputEventName(tc.name); got != tc.want {
			t.Errorf("isInputEventName(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}

	// parseWalkProbe ignores malformed bare and stanza event names.
	if got := parseWalkProbe("event;id\n").pickKeyboard(); got != "" {
		t.Fatalf("parseWalkProbe accepted malformed bare device %q", got)
	}
	stanza := "---DEVICES---\nI: Bus=0003 Version=0007\nN: Name=\"Xiaomi Keyboard\"\nH: Handlers=kbd event;id\n"
	if got := parseWalkProbe(stanza).pickKeyboard(); got != "" {
		t.Fatalf("parseWalkProbe accepted malformed stanza device %q", got)
	}

	// HoldForwardWith / releaseWalkLocked / holdKeysLocked never pass malformed names to sendevent.
	var cmds []string
	m := &MuMu{Serial: "dev", run: func(_ context.Context, args ...string) ([]byte, error) {
		if len(args) >= 3 && args[2] == "get-state" {
			return []byte("device\n"), nil
		}
		if len(args) >= 4 && args[2] == "shell" {
			cmds = append(cmds, args[3])
			if strings.Contains(args[3], "/proc/bus/input/devices") {
				return []byte("event;id\n"), nil
			}
			return nil, nil
		}
		return nil, nil
	}}
	if err := m.HoldForward(true); err == nil {
		t.Fatal("HoldForward(true) accepted event;id")
	}
	if err := m.HoldForward(false); err == nil {
		t.Fatal("HoldForward(false) accepted event;id")
	}
	m.walkKind, m.walkDev = "keyboard", "event;id"
	if err := m.releaseWalkLocked(t.Context(), false); err != nil {
		t.Fatalf("releaseWalkLocked returned error on invalid stored dev: %v", err)
	}
	if err := m.holdKeysLocked(t.Context(), "W"); err == nil {
		t.Fatal("holdKeysLocked accepted event;id")
	}
	for _, c := range cmds {
		if strings.Contains(c, "sendevent") {
			t.Fatalf("sendevent unexpectedly invoked with malformed device: %q", c)
		}
	}
}
