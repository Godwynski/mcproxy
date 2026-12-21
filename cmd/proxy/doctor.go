package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"mcproxy/internal/config"
	"mcproxy/internal/keybind"
	"mcproxy/internal/version"
)

type doctorStatus string

const (
	doctorPass doctorStatus = "PASS"
	doctorWarn doctorStatus = "WARN"
	doctorFail doctorStatus = "FAIL"
)

type doctorCheck struct {
	Name   string
	Status doctorStatus
	Detail string
}

type doctorOptions struct {
	ConfigPath string
	TargetName string
	MumuRelay  string
	GOOS       string
	GOARCH     string
	LookPath   func(string) (string, error)
	ExePath    func() (string, error)
	Stat       func(string) (os.FileInfo, error)
	LoadConfig func(string) (config.Config, error)
	ProbeUDP   func(string) error
	KeybindOK  func() bool
}

func runDoctor(opts doctorOptions) ([]doctorCheck, bool) {
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	exePath := opts.ExePath
	if exePath == nil {
		exePath = os.Executable
	}
	stat := opts.Stat
	if stat == nil {
		stat = os.Stat
	}
	loadCfg := opts.LoadConfig
	if loadCfg == nil {
		loadCfg = config.Load
	}
	probeUDP := opts.ProbeUDP
	if probeUDP == nil {
		probeUDP = func(addr string) error {
			c, err := net.ListenPacket("udp4", addr)
			if err != nil {
				return err
			}
			return c.Close()
		}
	}
	keybindOK := opts.KeybindOK
	if keybindOK == nil {
		keybindOK = keybind.Supported
	}

	var checks []doctorCheck
	add := func(name string, status doctorStatus, detail string) {
		checks = append(checks, doctorCheck{Name: name, Status: status, Detail: detail})
	}

	// 1. Binary version and platform.
	add("binary", doctorPass, fmt.Sprintf("%s (%s/%s)", version.String(), goos, goarch))

	// 2. Config load and validation.
	configPath := opts.ConfigPath
	if strings.TrimSpace(configPath) == "" {
		configPath = "config.json"
	}
	tokenCache := "token.json"
	cfgOK := false
	var cfg config.Config
	if rawCfg, err := loadCfg(configPath); err != nil {
		add("config", doctorFail, fmt.Sprintf("%s: %v", configPath, err))
	} else if sel, targetName, err := rawCfg.SelectTarget(opts.TargetName); err != nil {
		add("config", doctorFail, fmt.Sprintf("%s target %q: %v", configPath, opts.TargetName, err))
	} else {
		cfg = sel
		cfgOK = true
		if strings.TrimSpace(cfg.TokenCache) != "" {
			tokenCache = cfg.TokenCache
		}
		target := cfg.Realm
		if target == "" {
			target = cfg.RemoteAddr
		}
		add("config", doctorPass, fmt.Sprintf("%s valid (listen=%s, transport=%s, target=%s:%s)", configPath, cfg.ListenAddr, cfg.ListenTransport, targetName, target))
	}

	// 3. listen_addr port availability (non-destructive UDP bind + close).
	if !cfgOK {
		add("port", doctorWarn, "skipped (config invalid)")
	} else if err := probeUDP(cfg.ListenAddr); err != nil {
		if isAddrInUse(err) {
			add("port", doctorFail, fmt.Sprintf("%s is already in use", cfg.ListenAddr))
		} else {
			add("port", doctorWarn, fmt.Sprintf("could not probe %s: %v", cfg.ListenAddr, err))
		}
	} else {
		add("port", doctorPass, fmt.Sprintf("%s is available (udp4)", cfg.ListenAddr))
	}

	// 4. token.json presence and permissions.
	if info, err := stat(tokenCache); err != nil {
		if os.IsNotExist(err) {
			add("token", doctorWarn, fmt.Sprintf("%s not found; run proxy once without -doctor to sign in", tokenCache))
		} else {
			add("token", doctorWarn, fmt.Sprintf("%s unreadable: %v", tokenCache, err))
		}
	} else {
		perm := info.Mode().Perm()
		if goos != "windows" && perm&0o077 != 0 {
			add("token", doctorWarn, fmt.Sprintf("%s permissions are %04o; tighten with chmod 600 %s", tokenCache, perm, tokenCache))
		} else {
			add("token", doctorPass, fmt.Sprintf("%s present (mode %04o)", tokenCache, perm))
		}
	}

	// 5. adb in PATH.
	if p, err := lookPath("adb"); err != nil {
		add("adb", doctorWarn, "adb not found in PATH; install Android Platform-Tools and add it to PATH for MuMu integration")
	} else {
		add("adb", doctorPass, p)
	}

	// 6. mumu-relay / mumu-relay-arm64 presence (CWD or next to executable).
	exeDir := ""
	if exe, err := exePath(); err == nil && exe != "" {
		exeDir = filepath.Dir(exe)
	}
	relayBase := strings.TrimSpace(opts.MumuRelay)
	if relayBase == "" {
		relayBase = "mumu-relay"
	}
	relayArm64 := filepath.Join(filepath.Dir(relayBase), "mumu-relay-arm64")
	findFile := func(rel string) (string, bool) {
		if info, err := stat(rel); err == nil && !info.IsDir() {
			return rel, true
		}
		if !filepath.IsAbs(rel) && exeDir != "" {
			alt := filepath.Join(exeDir, rel)
			if info, err := stat(alt); err == nil && !info.IsDir() {
				return alt, true
			}
		}
		return "", false
	}
	amdPath, hasAmd := findFile(relayBase)
	armPath, hasArm := findFile(relayArm64)
	switch {
	case hasAmd && hasArm:
		add("relay", doctorPass, fmt.Sprintf("found %s and %s", amdPath, armPath))
	case hasAmd:
		add("relay", doctorWarn, fmt.Sprintf("found %s; missing %s (run .\\build.ps1 to build both ABIs)", amdPath, relayArm64))
	case hasArm:
		add("relay", doctorWarn, fmt.Sprintf("found %s; missing %s (run .\\build.ps1 to build both ABIs)", armPath, relayBase))
	default:
		add("relay", doctorWarn, fmt.Sprintf("neither %s nor %s found (run .\\build.ps1 to build them)", relayBase, relayArm64))
	}

	// 7. keybind.Supported() status.
	if keybindOK() {
		add("keybinds", doctorPass, fmt.Sprintf("global keybinds supported on %s", goos))
	} else {
		add("keybinds", doctorWarn, fmt.Sprintf("global keybinds not supported on %s; launcher and chat commands still work", goos))
	}

	ok := true
	for _, c := range checks {
		if c.Status == doctorFail {
			ok = false
			break
		}
	}
	return checks, ok
}

func formatDoctorReport(checks []doctorCheck) string {
	var b strings.Builder
	for _, c := range checks {
		fmt.Fprintf(&b, "[%s] %s: %s\n", c.Status, c.Name, c.Detail)
	}
	return b.String()
}
