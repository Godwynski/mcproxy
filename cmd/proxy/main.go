// Command proxy relays Minecraft Bedrock to a server or Realm.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/sandertv/gophertunnel/minecraft/realms"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"mcproxy/internal/auth"
	"mcproxy/internal/config"
	"mcproxy/internal/keybind"
	"mcproxy/internal/launcher"
	"mcproxy/internal/logging"
	"mcproxy/internal/nav"
	"mcproxy/internal/proxy"
	"mcproxy/internal/version"
)

func main() {
	path := flag.String("config", "config.json", "path to config file")
	targetName := flag.String("target", "", "named target from config targets list")
	debug := flag.Bool("debug", false, "log connection handshake details")
	showVersion := flag.Bool("version", false, "print version information and exit")
	doctor := flag.Bool("doctor", false, "run read-only preflight environment checks and exit")
	logFile := flag.String("log-file", logging.DefaultFile, "path to rotating log file (empty disables file logging)")
	logLevel := flag.String("log-level", "info", "log level: debug, info, warn, error")
	logJSON := flag.Bool("log-json", false, "emit logs as JSON")
	launcherAddr := flag.String("launcher", "", "enable the local World Launcher at 127.0.0.1:port")
	controlAddr := flag.String("control", "", "serve POST /api/command at 127.0.0.1:port (scripted tests on non-Realm targets)")
	mumuDevice := flag.String("mumu-device", "127.0.0.1:16416", "ADB serial for MuMu")
	mumuRelay := flag.String("mumu-relay", "mumu-relay", "path to the MuMu gameplay relay binary")
	mumuWatchdog := flag.Duration("mumu-watchdog", 15*time.Second, "MuMu bridge health-check interval (0 disables)")
	keybinds := flag.Bool("keybinds", true, "PC hotkeys for hacks while the MuMu window is focused (Windows)")
	autoReconnect := flag.Bool("autoreconnect", true, "send the player back through the proxy when the Realm link drops")
	flag.Parse()
	if *showVersion {
		fmt.Println(version.String())
		return
	}
	if *doctor {
		checks, ok := runDoctor(doctorOptions{
			ConfigPath: *path,
			TargetName: *targetName,
			MumuRelay:  *mumuRelay,
		})
		fmt.Print(formatDoctorReport(checks))
		if !ok {
			os.Exit(1)
		}
		return
	}
	levelName := *logLevel
	if *debug && levelName == "info" {
		levelName = "debug"
	}
	log, logCloser, err := logging.Setup(logging.Options{
		File:  *logFile,
		Level: levelName,
		JSON:  *logJSON,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "logging setup: %v\n", err)
		os.Exit(1)
	}
	defer logCloser.Close()
	var crashCloser io.Closer
	if strings.TrimSpace(*logFile) != "" {
		crashPath := filepath.Join(filepath.Dir(*logFile), logging.CrashFileName)
		if crashFile, err := logging.CaptureCrashes(crashPath); err != nil {
			log.Warn("crash log unavailable", "path", crashPath, "err", err)
		} else {
			crashCloser = crashFile
			defer crashFile.Close()
		}
	}
	logBuf := launcher.NewLogBuffer(launcher.DefaultLogCapacity)
	log = slog.New(logBuf.TeeHandler(log.Handler()))
	slog.SetDefault(log) // modules that log via slog (e.g. .miner probe) land in the proxy log too

	rawCfg, err := config.Load(*path)
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	cfg, activeTarget, err := rawCfg.SelectTarget(*targetName)
	if err != nil {
		log.Error("config target", "err", err)
		os.Exit(1)
	}
	if *launcherAddr != "" && cfg.ListenTransport != "nethernet" {
		log.Error("World Launcher requires a NetherNet listener")
		os.Exit(1)
	}
	if err := ensurePortsFree(cfg.ListenAddr, *launcherAddr); err != nil {
		log.Error(err.Error())
		os.Exit(1)
	}

	src, err := auth.TokenSource(cfg.TokenCache, os.Stdout)
	if err != nil {
		log.Error("token cache", "err", err)
		os.Exit(1)
	}
	// Sign in now (device code on first run) rather than when the client first connects.
	if _, err := src.Token(); err != nil {
		log.Error("Microsoft sign-in failed", "err", err)
		os.Exit(1)
	}

	var target proxy.Target
	var directory *proxy.RealmDirectory
	if cfg.Realm != "" {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		if *launcherAddr == "" {
			target, err = proxy.RealmTarget(ctx, cfg.Realm, src, log)
		} else {
			directory, err = proxy.OpenRealmDirectory(ctx, cfg.Realm, src, log)
			if err == nil {
				target = directory.Target()
			}
		}
		cancel()
	} else if strings.EqualFold(cfg.RemoteTransport, "nethernet") {
		target = proxy.NetherNetTarget(cfg.RemoteAddr, log)
	} else {
		target, err = proxy.RakNetTarget(cfg.RemoteAddr, log)
	}
	if err != nil {
		log.Error("target", "err", err)
		os.Exit(1)
	}

	dataDir, dirErr := os.UserConfigDir()
	if dirErr != nil {
		log.Error("user config directory", "err", dirErr)
		os.Exit(1)
	}
	appDir := filepath.Join(dataDir, "mcproxy")

	var p *proxy.Proxy
	if cfg.ListenTransport == "nethernet" {
		p, err = proxy.ListenNetherNet(cfg.ListenAddr, filepath.Join(appDir, "nethernet.pem"), target, src, log)
	} else {
		p, err = proxy.Listen(cfg.ListenAddr, target, src, log)
	}
	if err != nil {
		if isAddrInUse(err) {
			log.Error("another proxy instance is already running on " + cfg.ListenAddr)
		} else {
			log.Error("listen", "addr", cfg.ListenAddr, "transport", cfg.ListenTransport, "err", err)
		}
		os.Exit(1)
	}

	p.SetAutoReconnect(*autoReconnect)

	profiles, profErr := config.OpenProfileStore(filepath.Join(appDir, "profiles.json"))
	if profErr != nil {
		log.Warn("profile store unavailable; using in-memory defaults", "err", profErr)
		profiles, _ = config.OpenProfileStore("")
	}
	waypoints, wpErr := nav.NewWaypointStore(filepath.Join(appDir, "waypoints.json"))
	if wpErr != nil {
		log.Warn("waypoint store unavailable", "err", wpErr)
	}
	p.SetStores(profiles, waypoints)
	p.SetHacksPath(filepath.Join(appDir, "hacks.json"))
	p.SetConfigPath(*path)
	p.SetAliases(cfg.Aliases)
	p.SetAutoPresets(cfg.AutoPresets)
	p.SetConfiguredTargets(cfg.TargetList(), activeTarget)
	p.SetDataDir(appDir)
	binds, bindErr := keybind.Open(filepath.Join(appDir, "binds.json"))
	if bindErr != nil {
		log.Warn("keybinds file unreadable; using defaults and not saving bind changes this session", "err", bindErr)
	}
	p.SetBinds(binds)

	log.Info("proxy ready", "listen", p.Addr().String(), "transport", cfg.ListenTransport, "target", target.Name)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if cfg.HotReload {
		go config.Watch(ctx, *path, 2*time.Second, rawCfg, func(ev config.ReloadEvent) {
			if ev.Err != nil {
				log.Warn("config reload failed", "err", ev.Err)
				return
			}
			if len(ev.Applied) > 0 {
				p.SetAliases(ev.Config.Aliases)
				p.SetAutoPresets(ev.Config.AutoPresets)
				log.Info("config reloaded", "applied", ev.Applied)
			}
			if len(ev.NeedsRestart) > 0 {
				log.Warn("config changes require restart", "fields", ev.NeedsRestart)
			}
		})
	}
	if *keybinds && keybind.Supported() {
		m := &keybind.Matcher{Lookup: binds.Lookup, Bound: binds.Bound, IsTarget: keybind.MuMuInFront, Mods: keybind.CurrentMods}
		go func() {
			err := keybind.Run(ctx, m, func(action string) {
				if err := p.RunBind(action); err != nil {
					log.Info("keybind not run", "action", action, "err", err)
				}
			})
			if err != nil {
				log.Warn("keybinds disabled", "err", err)
			}
		}()
		log.Info("keybinds active", "file", filepath.Join(appDir, "binds.json"))
	}
	device := wireMuMuDevice(p, *mumuDevice, *mumuRelay)
	var launcherServer *http.Server
	if *launcherAddr != "" {
		var realmsDir interface {
			ActiveID() int
			List(context.Context) ([]realms.Realm, error)
			Select(context.Context, int) (realms.Realm, error)
		} = launcher.NoRealms{} // server targets: every control except the Realm picker
		if directory != nil {
			realmsDir = directory
		}
		if device == nil {
			device = &launcher.MuMu{Serial: *mumuDevice, RelayPath: *mumuRelay}
		}
		_, port, _ := net.SplitHostPort(p.Addr().String())
		gamePort, _ := strconv.Atoi(port)
		handler, err := launcher.New(*launcherAddr, gamePort, realmsDir, device, p, logBuf, stop)
		if err != nil {
			p.Close()
			log.Error("World Launcher", "err", err)
			os.Exit(1)
		}
		listener, err := net.Listen("tcp4", *launcherAddr)
		if err != nil {
			p.Close()
			if isAddrInUse(err) {
				log.Error("another proxy instance is already running on " + *launcherAddr)
			} else {
				log.Error("World Launcher", "err", err)
			}
			os.Exit(1)
		}
		launcherServer = &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute}
		go func() {
			if err := launcherServer.Serve(listener); err != nil && err != http.ErrServerClosed {
				log.Error("World Launcher", "err", err)
				stop()
			}
		}()
		if wd := (&launcher.BridgeWatchdog{
			Device:     device,
			Port:       gamePort,
			Interval:   *mumuWatchdog,
			Log:        log,
			CanRecover: func() bool { return p.ActiveSessions() == 0 },
		}); wd.Enabled() {
			go wd.Run(ctx)
		}
		log.Info("World Launcher ready", "url", "http://"+*launcherAddr+"/")
	}
	var ctl *http.Server
	if *controlAddr != "" {
		ctlListener, err := listenControl(*controlAddr)
		if err != nil {
			if launcherServer != nil {
				_ = launcherServer.Close()
			}
			if device != nil {
				_ = device.Close()
			}
			p.Close()
			log.Error("control endpoint", "err", err)
			os.Exit(1)
		}
		ctl = &http.Server{
			Addr:              *controlAddr,
			Handler:           controlHandler(p),
			ReadHeaderTimeout: 5 * time.Second,
			WriteTimeout:      15 * time.Second,
			IdleTimeout:       time.Minute,
		}
		go func() {
			if err := ctl.Serve(ctlListener); err != nil && err != http.ErrServerClosed {
				log.Error("control endpoint", "err", err)
			}
		}()
		log.Info("control endpoint ready", "addr", *controlAddr)
	}
	p.SetEmergencyShutdown(func() {
		log.Warn("emergency shutdown requested by safety module")
		time.AfterFunc(250*time.Millisecond, stop)
	})
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		log.Info("shutdown signal received")
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if ctl != nil {
			_ = ctl.Shutdown(shutCtx)
		}
		if launcherServer != nil {
			_ = launcherServer.Shutdown(shutCtx)
		}
		if device != nil {
			_ = device.Close()
		}
		if err := p.Shutdown(shutCtx); err != nil {
			log.Warn("shutdown incomplete", "err", err)
		}
	}()
	if err := p.Serve(); err != nil {
		log.Error("serve", "err", err)
		stop()
		<-shutdownDone
		_ = os.Stdout.Sync()
		_ = os.Stderr.Sync()
		if crashCloser != nil {
			_ = crashCloser.Close()
		}
		_ = logCloser.Close()
		os.Exit(1)
	}
	stop()
	<-shutdownDone
	log.Info("stopped")
	_ = os.Stdout.Sync()
	_ = os.Stderr.Sync()
}

func listenControl(addr string) (net.Listener, error) {
	if err := checkControlAddr(addr); err != nil {
		return nil, err
	}
	return net.Listen("tcp4", addr)
}

// wireMuMuDevice creates a MuMu device when serial is non-empty and wires it as p's
// AutoWalk walker even when the World Launcher is not enabled.
func wireMuMuDevice(p *proxy.Proxy, serial, relayPath string) *launcher.MuMu {
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return nil
	}
	device := &launcher.MuMu{Serial: serial, RelayPath: relayPath}
	if p != nil {
		p.SetWalker(device)
	}
	return device
}

// wsaeAddrInUse is Windows WSAEADDRINUSE (10048), checked alongside syscall.EADDRINUSE for cross-platform matching.
const wsaeAddrInUse syscall.Errno = 10048

func isAddrInUse(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && (errno == syscall.EADDRINUSE || errno == wsaeAddrInUse)
}

func ensurePortsFree(listenAddr, launcherAddr string) error {
	if c, err := net.ListenPacket("udp4", listenAddr); err != nil {
		if isAddrInUse(err) {
			return fmt.Errorf("another proxy instance is already running on %s", listenAddr)
		}
	} else {
		_ = c.Close()
	}
	if launcherAddr != "" {
		if l, err := net.Listen("tcp4", launcherAddr); err != nil {
			if isAddrInUse(err) {
				return fmt.Errorf("another proxy instance is already running on %s", launcherAddr)
			}
		} else {
			_ = l.Close()
		}
	}
	return nil
}
