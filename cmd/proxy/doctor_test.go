package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"mcproxy/internal/config"
)

type stubFileInfo struct {
	name string
	mode fs.FileMode
	dir  bool
}

func (s stubFileInfo) Name() string       { return s.name }
func (s stubFileInfo) Size() int64        { return 1 }
func (s stubFileInfo) Mode() fs.FileMode  { return s.mode }
func (s stubFileInfo) ModTime() time.Time { return time.Time{} }
func (s stubFileInfo) IsDir() bool        { return s.dir }
func (s stubFileInfo) Sys() any           { return nil }

func doctorStatusMap(checks []doctorCheck) map[string]doctorCheck {
	out := make(map[string]doctorCheck, len(checks))
	for _, c := range checks {
		out[c.Name] = c
	}
	return out
}

func TestRunDoctorAllPass(t *testing.T) {
	files := map[string]os.FileInfo{
		"token.json":       stubFileInfo{name: "token.json", mode: 0o600},
		"mumu-relay":       stubFileInfo{name: "mumu-relay", mode: 0o755},
		"mumu-relay-arm64": stubFileInfo{name: "mumu-relay-arm64", mode: 0o755},
	}
	checks, ok := runDoctor(doctorOptions{
		ConfigPath: "config.json",
		MumuRelay:  "mumu-relay",
		GOOS:       "linux",
		GOARCH:     "amd64",
		LoadConfig: func(string) (config.Config, error) {
			return config.Config{
				ListenAddr:      "127.0.0.1:19135",
				ListenTransport: "nethernet",
				Realm:           "Test Realm",
				TokenCache:      "token.json",
			}, nil
		},
		ProbeUDP:  func(string) error { return nil },
		LookPath:  func(string) (string, error) { return "/usr/bin/adb", nil },
		ExePath:   func() (string, error) { return "/opt/mcproxy/proxy", nil },
		Stat:      func(p string) (os.FileInfo, error) {
			if fi, found := files[p]; found {
				return fi, nil
			}
			return nil, os.ErrNotExist
		},
		KeybindOK: func() bool { return true },
	})
	if !ok {
		t.Fatalf("expected ok=true, got report:\n%s", formatDoctorReport(checks))
	}
	m := doctorStatusMap(checks)
	for _, name := range []string{"binary", "config", "port", "token", "adb", "relay", "keybinds"} {
		c, found := m[name]
		if !found {
			t.Fatalf("missing check %q", name)
		}
		if c.Status != doctorPass {
			t.Errorf("check %q = %s (%s), want PASS", name, c.Status, c.Detail)
		}
	}
	report := formatDoctorReport(checks)
	if !strings.Contains(report, "[PASS] binary:") || !strings.Contains(report, "linux/amd64") {
		t.Fatalf("unexpected report:\n%s", report)
	}
}

func TestRunDoctorFatalAndWarnings(t *testing.T) {
	t.Run("missing config fails and skips port", func(t *testing.T) {
		checks, ok := runDoctor(doctorOptions{
			ConfigPath: "missing.json",
			GOOS:       "linux",
			LoadConfig: func(string) (config.Config, error) { return config.Config{}, errors.New("not found") },
			LookPath:   func(string) (string, error) { return "", errors.New("missing") },
			ExePath:    func() (string, error) { return "/opt/mcproxy/proxy", nil },
			Stat:       func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
			KeybindOK:  func() bool { return false },
		})
		if ok {
			t.Fatalf("expected ok=false when config fails")
		}
		m := doctorStatusMap(checks)
		if m["config"].Status != doctorFail {
			t.Errorf("config = %+v, want FAIL", m["config"])
		}
		if m["port"].Status != doctorWarn || !strings.Contains(m["port"].Detail, "skipped") {
			t.Errorf("port = %+v, want WARN skipped", m["port"])
		}
		if m["token"].Status != doctorWarn {
			t.Errorf("token = %+v, want WARN", m["token"])
		}
		if m["adb"].Status != doctorWarn || !strings.Contains(m["adb"].Detail, "Platform-Tools") {
			t.Errorf("adb = %+v, want WARN mentioning Platform-Tools", m["adb"])
		}
		if m["relay"].Status != doctorWarn || !strings.Contains(m["relay"].Detail, "mumu-relay-arm64") {
			t.Errorf("relay = %+v, want WARN mentioning mumu-relay-arm64", m["relay"])
		}
		if m["keybinds"].Status != doctorWarn {
			t.Errorf("keybinds = %+v, want WARN", m["keybinds"])
		}
	})

	t.Run("port in use fails", func(t *testing.T) {
		checks, ok := runDoctor(doctorOptions{
			GOOS: "windows",
			LoadConfig: func(string) (config.Config, error) {
				return config.Config{ListenAddr: "127.0.0.1:19135", ListenTransport: "nethernet", Realm: "R", TokenCache: "token.json"}, nil
			},
			ProbeUDP:  func(string) error { return wsaeAddrInUse },
			LookPath:  func(string) (string, error) { return "", errors.New("missing") },
			ExePath:   func() (string, error) { return "", errors.New("no exe") },
			Stat:      func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
			KeybindOK: func() bool { return true },
		})
		if ok {
			t.Fatal("expected ok=false when port is in use")
		}
		m := doctorStatusMap(checks)
		if m["port"].Status != doctorFail || !strings.Contains(m["port"].Detail, "already in use") {
			t.Errorf("port = %+v, want FAIL already in use", m["port"])
		}
	})

	t.Run("loose unix token perms and exe-dir relay fallback", func(t *testing.T) {
		exeDir := filepath.Join(t.TempDir(), "bin")
		files := map[string]os.FileInfo{
			"token.json":                       stubFileInfo{name: "token.json", mode: 0o644},
			filepath.Join(exeDir, "mumu-relay"): stubFileInfo{name: "mumu-relay", mode: 0o755},
		}
		checks, ok := runDoctor(doctorOptions{
			GOOS: "linux",
			LoadConfig: func(string) (config.Config, error) {
				return config.Config{ListenAddr: "127.0.0.1:19135", ListenTransport: "nethernet", Realm: "R", TokenCache: "token.json"}, nil
			},
			ProbeUDP: func(string) error { return nil },
			LookPath: func(string) (string, error) { return "/usr/bin/adb", nil },
			ExePath:  func() (string, error) { return filepath.Join(exeDir, "proxy"), nil },
			Stat: func(p string) (os.FileInfo, error) {
				if fi, found := files[p]; found {
					return fi, nil
				}
				return nil, os.ErrNotExist
			},
			KeybindOK: func() bool { return false },
		})
		if !ok {
			t.Fatalf("warnings must not fail doctor:\n%s", formatDoctorReport(checks))
		}
		m := doctorStatusMap(checks)
		if m["token"].Status != doctorWarn || !strings.Contains(m["token"].Detail, "chmod 600") {
			t.Errorf("token = %+v, want chmod 600 warning", m["token"])
		}
		if m["relay"].Status != doctorWarn || !strings.Contains(m["relay"].Detail, filepath.Join(exeDir, "mumu-relay")) || !strings.Contains(m["relay"].Detail, "mumu-relay-arm64") {
			t.Errorf("relay = %+v, want exe-dir amd64 found and arm64 missing", m["relay"])
		}
	})
}

func TestIsAddrInUse(t *testing.T) {
	if !isAddrInUse(syscall.EADDRINUSE) {
		t.Error("expected syscall.EADDRINUSE to match")
	}
	if !isAddrInUse(wsaeAddrInUse) {
		t.Error("expected wsaeAddrInUse (10048) to match")
	}
	if isAddrInUse(errors.New("unrelated")) {
		t.Error("unrelated error must not match")
	}
}
