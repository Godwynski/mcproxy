// Package proxy relays a local Minecraft client to an upstream Bedrock server.
package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mcproxy/internal/keybind"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mcproxy/internal/clientpack"
	"mcproxy/internal/config"
	"mcproxy/internal/hack"
	"mcproxy/internal/nav"
	"mcproxy/internal/supervise"
	"mcproxy/internal/worldmap"
	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"github.com/sandertv/gophertunnel/minecraft/resource"
	"golang.org/x/oauth2"
)

// dialTimeout bounds the upstream join, including Xbox/PlayFab sign-in, waking a Realm
// and WebRTC setup. A var so tests can shorten it.
var dialTimeout = 60 * time.Second

// HealthStats summarizes proxy liveness, upstream state, and reconnect counters.
type HealthStats struct {
	UptimeSeconds  int64  `json:"uptime_seconds"`
	ActiveSessions int    `json:"active_sessions"`
	UpstreamState  string `json:"upstream_state"`
	LastError      string `json:"last_error"`
	ReconnectCount int64  `json:"reconnect_count"`
	SignInFailed   bool   `json:"sign_in_failed,omitempty"`
}

type Proxy struct {
	target            Target
	src               oauth2.TokenSource
	log               *slog.Logger
	listener          *minecraft.Listener
	addr              net.Addr
	ice               io.Closer
	profiles          *config.ProfileStore
	waypoints         *nav.WaypointStore
	hacksPath         string // hack module settings file; "" = don't persist
	binds             *keybind.Store
	walker            hack.Walker
	emergencyShutdown func()     // optional callback to gracefully shut down the proxy (e.g. AutoTotem pop-quit)
	dataDir           string     // base data directory for map tiles and exports
	backupMu          sync.Mutex // one backup or restore at a time
	feed              feed       // proxy chat messages for the web UI

	mu              sync.RWMutex
	sessions        map[*session]struct{}
	autoBuildOwners map[string]*session
	carry           map[string]xrayCarry // X-ray state handed to the next session after a reconnect

	autoReconnect    bool                   // transfer the player back through the proxy when the upstream drops
	reconnects       map[string][]time.Time // recent auto-reconnects per XUID
	cfgState         proxyConfigState
	maxReconnects    int
	reconnectBackoff supervise.Backoff
	onClientPacket   func(packet.Packet) // optional test hook

	startedAt      time.Time
	upstreamState  string
	lastError      string
	signInFailed   bool
	reconnectCount atomic.Int64
	lastChatSend   time.Time

	look         gameLook
	shuttingDown atomic.Bool
	shutdownCh   chan struct{}
	lifeCtx      context.Context
	lifeCancel   context.CancelFunc
	shutdownOnce sync.Once
	wg           sync.WaitGroup
}

// Auto-reconnect loop guard: at most maxAutoReconnects per player within autoReconnectWindow.
const maxAutoReconnects = 3

var autoReconnectWindow = 2 * time.Minute

// SetAutoReconnect turns the upstream-drop auto-reconnect on or off (default on).
func (p *Proxy) SetAutoReconnect(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.autoReconnect = on
}

// SetReconnectPolicy overrides the max auto-reconnect attempts per window and backoff schedule.
func (p *Proxy) SetReconnectPolicy(maxAttempts int, backoff supervise.Backoff) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if maxAttempts > 0 {
		p.maxReconnects = maxAttempts
	}
	p.reconnectBackoff = backoff
}

func (p *Proxy) reconnectLimit() int {
	p.mu.RLock()
	limit := p.maxReconnects
	p.mu.RUnlock()
	if limit <= 0 {
		return maxAutoReconnects
	}
	return limit
}

// nextAutoReconnect records an attempt and returns the 1-based attempt number and whether it is allowed.
func (p *Proxy) nextAutoReconnect(xuid string) (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.autoReconnect || p.shuttingDown.Load() {
		return 0, false
	}
	limit := p.maxReconnects
	if limit <= 0 {
		limit = maxAutoReconnects
	}
	now := time.Now()
	p.pruneReconnectsLocked(now)
	recent := p.reconnects[xuid]
	if len(recent) >= limit {
		return len(recent), false
	}
	if p.reconnects == nil {
		p.reconnects = map[string][]time.Time{}
	}
	recent = append(recent, now)
	p.reconnects[xuid] = recent
	return len(recent), true
}

func (p *Proxy) pruneReconnectsLocked(now time.Time) {
	for id, times := range p.reconnects {
		kept := times[:0]
		for _, t := range times {
			if now.Sub(t) < autoReconnectWindow {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			delete(p.reconnects, id)
		} else {
			p.reconnects[id] = kept
		}
	}
}

// isReconnectableError distinguishes transport failures (reconnect) from deliberate kicks,
// client write errors, and session panics (no reconnect).
func isReconnectableError(err error) bool {
	if err == nil {
		return false
	}
	var kick minecraft.DisconnectError
	if errors.As(err, &kick) {
		return false
	}
	var pe *supervise.PanicError
	if errors.As(err, &pe) {
		return false
	}
	var ce clientError
	return !errors.As(err, &ce)
}

func (p *Proxy) setUpstreamState(state string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.upstreamState = state
	p.signInFailed = false
	if err != nil {
		p.lastError = err.Error()
		var rejection *oauth2.RetrieveError
		if errors.As(err, &rejection) {
			switch rejection.ErrorCode {
			case "invalid_grant", "invalid_token", "interaction_required":
				p.signInFailed = true
			}
		}
	} else if state == "connected" {
		p.lastError = ""
	}
}

// HealthSnapshot returns a point-in-time snapshot of proxy reliability metrics.
func (p *Proxy) HealthSnapshot() HealthStats {
	p.mu.RLock()
	sessions := len(p.sessions)
	state := p.upstreamState
	lastErr := p.lastError
	signInFailed := p.signInFailed
	started := p.startedAt
	p.mu.RUnlock()
	if state == "" {
		state = "idle"
	}
	var uptime int64
	if !started.IsZero() {
		uptime = int64(time.Since(started).Seconds())
	}
	return HealthStats{
		UptimeSeconds:  uptime,
		ActiveSessions: sessions,
		UpstreamState:  state,
		LastError:      lastErr,
		ReconnectCount: p.reconnectCount.Load(),
		SignInFailed:   signInFailed,
	}
}

// xrayCarry is X-ray state waiting for the player's reconnect.
type xrayCarry struct {
	on    bool
	style string
	cfg   xray.Config
	until time.Time
}

func carryKey(xuid, targetID string) string { return xuid + "|" + targetID }

func (p *Proxy) putXrayCarry(xuid, targetID string, c xrayCarry) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	p.pruneCarryLocked(now)
	if p.carry == nil {
		p.carry = map[string]xrayCarry{}
	}
	c.until = now.Add(2 * time.Minute)
	p.carry[carryKey(xuid, targetID)] = c
}

func (p *Proxy) takeXrayCarry(xuid, targetID string) (xrayCarry, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	c, found := p.carry[carryKey(xuid, targetID)]
	delete(p.carry, carryKey(xuid, targetID))
	p.pruneCarryLocked(now)
	if !found || now.After(c.until) {
		return xrayCarry{}, false
	}
	return c, true
}

func (p *Proxy) pruneCarryLocked(now time.Time) {
	for k, v := range p.carry {
		if now.After(v.until) {
			delete(p.carry, k)
		}
	}
}

// port returns the listening port (19132 if unknown).
func (p *Proxy) port() int {
	if p.addr != nil {
		if _, port, err := net.SplitHostPort(p.addr.String()); err == nil {
			var n int
			if _, err := fmt.Sscan(port, &n); err == nil && n > 0 {
				return n
			}
		}
	}
	return 19132
}

// Listen opens the local RakNet listener that relays players to target.
// A nil src runs fully offline (no Xbox auth on either side), for tests and offline servers.
func Listen(listenAddr string, target Target, src oauth2.TokenSource, log *slog.Logger) (*Proxy, error) {
	p, err := listen(minecraft.RakNet{Logger: log}, listenAddr, target, src, log)
	if err != nil {
		closeStatus(target)
	}
	return p, err
}

func listen(network minecraft.Network, listenAddr string, target Target, src oauth2.TokenSource, log *slog.Logger) (*Proxy, error) {
	cfg := minecraft.ListenConfig{
		StatusProvider:         target.Status,
		ErrorLog:               log,
		AuthenticationDisabled: src == nil,
		// The built-in pack list gophertunnel appends to the stack includes 44244b83-…/0.0.1 since
		// 1.26.70. The 1.26.70 Android client cannot resolve it once a server pack (our fog pack) is in
		// the stack and quits with "Resource pack failed to load". The client applies its built-in
		// packs on its own, so leaving them all out is safe.
		DisableEducationPacks: true,
	}
	if pack, perr := clientpack.Build(clientpack.Options{}); perr == nil {
		cfg.ResourcePacks = []*resource.Pack{pack}
		cfg.TexturePacksRequired = true
	} else if log != nil {
		log.Warn("clear fog pack unavailable", "err", perr)
	}
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	p := &Proxy{
		target:        target,
		src:           src,
		log:           log,
		sessions:      make(map[*session]struct{}),
		autoReconnect: true,
		maxReconnects: maxAutoReconnects,
		reconnectBackoff: supervise.Backoff{
			Initial: 500 * time.Millisecond,
			Max:     15 * time.Second,
			Factor:  2,
			Jitter:  0.25,
		},
		startedAt:     time.Now(),
		upstreamState: "idle",
		shutdownCh:    make(chan struct{}),
		lifeCtx:       lifeCtx,
		lifeCancel:    lifeCancel,
	}
	cfg.FetchResourcePacks = p.choosePack
	cfg.PrepareResourcePackOffer = p.watchOffer
	l, err := cfg.ListenNetwork(network, listenAddr)
	if err != nil {
		lifeCancel()
		return nil, err
	}
	p.listener, p.addr = l, l.Addr()
	return p, nil
}

// SetHacksPath sets where hack module settings are saved.
func (p *Proxy) SetHacksPath(path string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hacksPath = path
}

// SetStores attaches persistent per-world profile and waypoint stores to the proxy.
func (p *Proxy) SetStores(profiles *config.ProfileStore, waypoints *nav.WaypointStore) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.profiles = profiles
	p.waypoints = waypoints
}

// ActiveSessions returns the number of currently connected gameplay sessions.
func (p *Proxy) ActiveSessions() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return len(p.sessions)
}

// ActiveModuleCatalog returns live module states from the active session if connected,
// or evaluates saved hack states from hacks.json (or defaults if unconfigured) for the
// currently selected target and saved profile.
func (p *Proxy) ActiveModuleCatalog() []ModuleInfo {
	p.mu.RLock()
	var active *session
	for s := range p.sessions {
		active = s
		break
	}
	profiles := p.profiles
	hacksPath := p.hacksPath
	target := p.target.snapshot()
	p.mu.RUnlock()

	if active != nil {
		return p.look.describe(active.moduleCatalog())
	}
	prof := config.DefaultProfile()
	if profiles != nil && target.ID != "" {
		prof = profiles.Get(target.ID)
	}
	if hacksPath != "" {
		return p.look.describe(moduleCatalogWithHacks(target, prof, hackModuleInfos(hack.SavedInfos(hacksPath), true)))
	}
	return DefaultModuleCatalog(target, prof)
}

// ErrNotInGame is returned by controls that require an active session.
var ErrNotInGame = errors.New("join the game through the proxy first")

func (p *Proxy) activeHacks() (*hack.Manager, error) {
	if live := p.liveHacks(); len(live) > 0 {
		return live[0], nil
	}
	return nil, ErrNotInGame
}

// liveSessions is every session, also an old one that has not gone yet after a reconnect.
func (p *Proxy) liveSessions() []*session {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return slices.Collect(maps.Keys(p.sessions))
}

// liveHacks is the modules of every session that has not ended. Each saves all of them when it ends.
func (p *Proxy) liveHacks() []*hack.Manager {
	var live []*hack.Manager
	for _, s := range p.liveSessions() {
		if s.hacks != nil && !s.hacks.Stopped() {
			live = append(live, s.hacks)
		}
	}
	return live
}

func (p *Proxy) hacksConfigPath() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.hacksPath
}

// HackSetEnabled turns a hack module on or off in the live session, or updates hacks.json
// when offline so the toggle takes effect automatically on next join.
func (p *Proxy) HackSetEnabled(id string, on bool) error {
	if isWorldModuleID(id) {
		if s := p.activeSession(); s != nil {
			return s.setWorldModuleEnabled(id, on)
		}
		return p.updateSavedTools(func(prof *config.WorldProfile) error { return setProfileTool(prof, id, on) })
	}
	if m, err := p.activeHacks(); err == nil {
		return m.SetEnabled(id, on)
	}
	if path := p.hacksConfigPath(); path != "" {
		if strings.EqualFold(id, hack.GameLookID) {
			p.look.retry()
		}
		return hack.SetEnabledFile(path, id, on)
	}
	return ErrNotInGame
}

// HackSet changes one hack module setting in the live session, or updates hacks.json
// when offline so the setting takes effect automatically on next join.
func (p *Proxy) HackSet(id, setting, value string) error {
	if isWorldModuleID(id) {
		if s := p.activeSession(); s != nil {
			return s.setWorldModuleSetting(id, setting, value)
		}
		return p.updateSavedTools(func(prof *config.WorldProfile) error { return setProfileToolSetting(prof, id, setting, value) })
	}
	if m, err := p.activeHacks(); err == nil {
		return m.Set(id, setting, value)
	}
	if path := p.hacksConfigPath(); path != "" {
		return hack.SetSettingFile(path, id, setting, value)
	}
	return ErrNotInGame
}

// RunCommand runs one action line (".xray outline", ".panic", ...) in the live session for a button, a key
// or a macro. Replies appear in the game chat.
// When offline with a configured hacks.json, ".panic" disables all saved hacks for the next join.
func (p *Proxy) RunCommand(line string) error {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, ".") {
		return errors.New("unknown action")
	}
	p.mu.RLock()
	var active *session
	for s := range p.sessions {
		active = s
		break
	}
	hacksPath := p.hacksPath
	p.mu.RUnlock()
	if active == nil {
		if strings.EqualFold(line, ".panic") && hacksPath != "" {
			if err := hack.PanicFile(hacksPath); err != nil {
				return err
			}
			if err := p.updateSavedTools(clearProfileTools); !errors.Is(err, ErrNotInGame) { // no world chosen yet: no tools to turn off
				return err
			}
			return nil
		}
		return ErrNotInGame
	}
	if err := active.command(line); !errors.Is(err, errDeliberateCut) { // a cut that was asked for did what it should
		return err
	}
	return nil
}

// Feed returns the proxy chat messages newer than after (command replies, module notices).
func (p *Proxy) Feed(after uint64) []FeedLine { return p.feed.since(after) }

// FeedSeq returns the newest proxy feed sequence number.
func (p *Proxy) FeedSeq() uint64 { return p.feed.latest() }

// ChatSeq returns the newest buffered chat sequence number (0 when not in game).
func (p *Proxy) ChatSeq() uint64 {
	if m, err := p.activeHacks(); err == nil {
		if mod, ok := m.Module("chatlog"); ok {
			if cm, ok := mod.(*hack.ChatLog); ok {
				return cm.LatestSeq()
			}
		}
	}
	return 0
}

// LiveState returns the player's live state from the active session.
func (p *Proxy) LiveState() (hack.LiveState, error) {
	m, err := p.activeHacks()
	if err != nil {
		return hack.LiveState{}, err
	}
	st := m.LiveState()
	if s := p.activeSession(); s != nil {
		s.mu.Lock()
		if s.cutArmed {
			st.Cut = fmt.Sprintf("armed (+%dms)", s.cutDelay.Milliseconds())
			st.Jobs = append(st.Jobs, "cut")
		} else if s.cutIdle > 0 {
			st.Cut = fmt.Sprintf("idle (%ds)", int(s.cutIdle/time.Second))
			st.Jobs = append(st.Jobs, "cut")
		}
		s.mu.Unlock()
	}
	return st, nil
}

// AutoMine describes the Auto Mine module of the active session.
func (p *Proxy) AutoMine(layerUp int32) (hack.AutoMineView, error) {
	m, err := p.activeHacks()
	if err != nil {
		return hack.AutoMineView{}, err
	}
	return m.AutoMine(layerUp)
}

func (p *Proxy) Addr() net.Addr { return p.addr }

func (p *Proxy) lifecycleContext() context.Context {
	if p.lifeCtx != nil {
		return p.lifeCtx
	}
	return context.Background()
}

func (p *Proxy) markShuttingDown() {
	p.shuttingDown.Store(true)
	p.shutdownOnce.Do(func() {
		if p.lifeCancel != nil {
			p.lifeCancel()
		}
		if p.shutdownCh != nil {
			close(p.shutdownCh)
		}
	})
}

func (p *Proxy) Close() error {
	p.markShuttingDown()
	p.setUpstreamState("stopping", nil)
	closeStatus(p.target)
	err := p.listener.Close()
	if p.ice != nil {
		err = errors.Join(err, p.ice.Close())
	}
	return err
}

const shutdownDisconnectGrace = 250 * time.Millisecond

var transferCloseGrace = 50 * time.Millisecond

// sendShutdownDisconnect writes and flushes a Disconnect packet so the client receives
// the reason before the transport or listener socket is torn down.
func sendShutdownDisconnect(conn *minecraft.Conn) {
	if conn == nil || conn.Context().Err() != nil {
		return
	}
	_ = conn.WritePacket(&packet.Disconnect{Message: "Proxy is shutting down."})
	_ = conn.Flush()
}

// Shutdown stops accepting new sessions, sends connected clients a disconnect message,
// waits for active sessions to finish until ctx expires, and closes underlying resources.
func (p *Proxy) Shutdown(ctx context.Context) error {
	p.mu.Lock()
	p.markShuttingDown()
	p.upstreamState = "stopping"
	active := make([]*session, 0, len(p.sessions))
	for s := range p.sessions {
		active = append(active, s)
	}
	p.mu.Unlock()

	for _, s := range active {
		sendShutdownDisconnect(s.client)
	}

	// Wait briefly for clients to process the Disconnect packet and close their side
	// before closing connections and the shared RakNet listener socket.
	if len(active) > 0 {
		grace, cancel := context.WithTimeout(ctx, shutdownDisconnectGrace)
		for _, s := range active {
			if s.client == nil {
				continue
			}
			select {
			case <-s.client.Context().Done():
			case <-grace.Done():
			}
		}
		cancel()
	}

	for _, s := range active {
		if s.client != nil {
			_ = s.client.Close()
		}
		if s.server != nil {
			_ = s.server.Close()
		}
	}

	err := p.listener.Close()

	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		err = errors.Join(err, ctx.Err())
	}

	closeStatus(p.target)
	if p.ice != nil {
		err = errors.Join(err, p.ice.Close())
	}
	return err
}

func closeStatus(t Target) {
	if c, ok := t.Status.(io.Closer); ok {
		c.Close()
	}
}

// Serve accepts clients until Close or Shutdown is called.
func (p *Proxy) Serve() error {
	for {
		c, err := p.listener.Accept()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			return err
		}
		conn := c.(*minecraft.Conn)
		p.mu.Lock()
		if p.shuttingDown.Load() {
			p.mu.Unlock()
			_ = p.listener.Disconnect(conn, "Proxy is shutting down.")
			continue
		}
		p.wg.Add(1)
		p.mu.Unlock()
		go func(mc *minecraft.Conn) {
			defer p.wg.Done()
			_ = supervise.Run(p.log, "session.handle", func() error {
				p.handle(mc)
				return nil
			})
		}(conn)
	}
}

// staleSessionWaits are the pauses between joins while the server still counts a connection that was cut
// off (the proxy or PC died) as playing. Few, because every join signs in again.
var staleSessionWaits = []time.Duration{7 * time.Second, 7 * time.Second, 7 * time.Second}

func isStaleSession(err error) bool {
	var d *minecraft.DisconnectPacketError
	return errors.As(err, &d) && (d.Reason == packet.DisconnectReasonServerIdConflict || strings.Contains(d.Message, "serverIdConflict"))
}

func (p *Proxy) dial(ctx context.Context, conn *minecraft.Conn, target Target) (*minecraft.Conn, error) {
	for _, wait := range staleSessionWaits {
		server, err := p.dialOnce(ctx, conn, target)
		if !isStaleSession(err) {
			return server, err
		}
		p.log.Info("the server still has the last connection of this player, trying again", "in", wait)
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(wait):
		}
	}
	return p.dialOnce(ctx, conn, target)
}

func (p *Proxy) dialOnce(ctx context.Context, conn *minecraft.Conn, target Target) (*minecraft.Conn, error) {
	network, addr, err := target.Resolve(ctx)
	if err != nil {
		return nil, err
	}
	return minecraft.Dialer{
		TokenSource:  p.src,
		ClientData:   conn.ClientData(),
		IdentityData: conn.IdentityData(), // only used offline; online the upstream identity comes from src
	}.DialContextNetwork(ctx, network, addr)
}

func (p *Proxy) handle(conn *minecraft.Conn) {
	p.look.accepted(conn)
	target := p.target.snapshot()
	log := p.log.With("player", conn.IdentityData().DisplayName)
	log.Info("connected", "version", conn.ClientData().GameVersion, "protocol", conn.Proto().ID())

	// Without a deadline a dead upstream leaves the player on "Connecting..." indefinitely.
	// Derive from both the client conn and the proxy lifecycle context so Shutdown unblocks
	// sessions still in dial or spawn immediately.
	p.setUpstreamState("connecting", nil)
	sessionCtx, sessionCancel := context.WithCancel(conn.Context())
	defer sessionCancel()
	stopWatch := context.AfterFunc(p.lifecycleContext(), sessionCancel)
	defer stopWatch()

	ctx, cancel := context.WithTimeout(sessionCtx, dialTimeout)
	defer cancel()
	server, err := p.dial(ctx, conn, target)
	if err != nil {
		if p.shuttingDown.Load() {
			_ = p.listener.Disconnect(conn, "Proxy is shutting down.")
			return
		}
		p.setUpstreamState("error", err)
		log.Error("upstream dial failed", "target", target.Name, "err", err)
		_ = p.listener.Disconnect(conn, "Proxy could not join "+target.Name+":\n"+err.Error())
		return
	}

	spawnCtx, spawnCancel := context.WithTimeout(sessionCtx, dialTimeout)
	defer spawnCancel()
	spawned := make(chan error, 2)
	var serverReady atomic.Bool
	go func() {
		spawned <- supervise.Run(log, "session.start_game", func() error {
			return conn.StartGameContext(spawnCtx, clientGameData(log, conn, server.GameData()))
		})
	}()
	go func() {
		err := supervise.Run(log, "session.do_spawn", func() error {
			return server.DoSpawnContext(spawnCtx)
		})
		serverReady.Store(err == nil)
		spawned <- err
	}()
	var spawnErr error
	for range 2 {
		if err := <-spawned; err != nil && spawnErr == nil {
			spawnErr = err
			if conn.Context().Err() != nil || serverReady.Load() { // the game's side failed, not the server's
				p.lostGame(conn)
			}
			spawnCancel()
			_ = server.Close()
			if p.shuttingDown.Load() {
				_ = p.listener.Disconnect(conn, "Proxy is shutting down.")
			} else {
				_ = p.listener.Disconnect(conn, "Proxy spawn failed: "+err.Error())
			}
		}
	}
	if spawnErr != nil {
		if !p.shuttingDown.Load() {
			p.setUpstreamState("error", spawnErr)
			log.Error("spawn failed", "err", spawnErr)
		}
		return
	}
	p.setUpstreamState("connected", nil)
	log.Info("spawned", "target", target.Name)

	p.mu.RLock()
	profiles := p.profiles
	waypoints := p.waypoints
	dataDir := p.dataDir
	onClientPacket := p.onClientPacket
	p.mu.RUnlock()

	allowed, reason := evaluatePrivateAccess(p.src != nil, conn.IdentityData(), server.IdentityData(), target)
	gd := server.GameData()
	log.Info("server settings", serverSettingsAttrs(gd, server.ResourcePacks())...)

	wm := worldmap.New(worldmap.Config{DataDir: dataDir, TargetID: target.ID})
	defer wm.Close()

	s := &session{
		feed:           &p.feed,
		client:         conn,
		server:         server,
		log:            log,
		target:         target,
		hashed:         gd.UseBlockNetworkIDHashes,
		entityID:       gd.EntityRuntimeID,
		seed:           gd.WorldSeed,
		privateAllowed: allowed,
		privateReason:  reason,
		chunks:         xray.NewChunkCache(xray.DefaultMaxColumns),
		worldMap:       wm,
		xrayStyle:      xray.StyleOutline,
		xrayFilter:     defaultSessionXrayFilter(),
		outlines:       xray.NewOutlineTracker(),
		visuals:        xray.NewVisuals(),
		nav:            nav.NewTracker(),
		entities:       nav.NewEntityIndex(nav.DefaultMaxEntities),
		profiles:       profiles,
		waypoints:      waypoints,
		beacons:        newBeaconTracker(),
		beaconsEnabled: true,
		hudStop:        make(chan struct{}),
		sneakAction:    p.sneakAction,
		onClientPacket: onClientPacket,
		startedAt:      time.Now(),
	}
	s.mods.worldCoordinates = protocol.GameRule{Name: "showcoordinates", Value: false}
	s.mods.trackCoordinates(gd.GameRules)
	sg := &packet.StartGame{
		EntityRuntimeID: gd.EntityRuntimeID,
		Dimension:       gd.Dimension,
		PlayerPosition:  gd.PlayerPosition,
		Pitch:           gd.Pitch,
		Yaw:             gd.Yaw,
		Time:            gd.Time,
		GameRules:       gd.GameRules,
	}
	s.chunks.Observe(sg)
	s.worldMap.Observe(sg)
	s.visuals.ObserveStartGame(sg)
	s.nav.ObserveServerPacket(sg, time.Now())
	if waypoints != nil && target.ID != "" {
		if d := waypoints.LastDeath(target.ID); d.Valid {
			s.nav.SetLastDeath(d)
			s.lastPersistedDeath = d.Timestamp
		}
	}

	// The saved ore filter and favorites of this target; restoreTools turns the tools themselves on.
	if s.privateAllowed && s.profiles != nil && s.target.ID != "" {
		saved := s.profiles.Get(s.target.ID)
		if f, err := xray.NewFilter(xray.Config{
			Preset:       saved.XrayPreset,
			SelectedOres: saved.XrayOres,
		}); err == nil {
			s.xrayFilter = f
		}
		s.xrayStyle = saved.XrayStyleOrDefault()
		s.favorites = append([]string(nil), saved.Favorites...)
	}

	if c, ok := p.takeXrayCarry(conn.IdentityData().XUID, target.ID); ok && s.privateAllowed && s.hashed {
		// Carried X-ray state across auto-reconnect after an upstream drop.
		s.xray = c.on
		if norm, ok := xray.NormalizeStyle(c.style); ok {
			s.xrayStyle = norm
		}
		if f, err := xray.NewFilter(c.cfg); err == nil && c.style != "" {
			s.xrayFilter = f
		}
	}
	var hudDone chan struct{}
	var sessionRegistered bool
	var teardownOnce sync.Once
	teardown := func() {
		teardownOnce.Do(func() {
			s.mu.Lock()
			s.disarmIdleCutLocked()
			s.mu.Unlock()
			close(s.hudStop)
			if hudDone != nil {
				<-hudDone
			}
			if s.hacks != nil {
				s.hacks.Stop()
			}
			p.releaseAutoBuild(s)
			if sessionRegistered {
				p.mu.Lock()
				delete(p.sessions, s)
				if len(p.sessions) == 0 && p.upstreamState == "connected" && !p.shuttingDown.Load() {
					p.upstreamState = "idle"
				}
				p.mu.Unlock()
			}
		})
	}
	defer teardown()
	if s.privateAllowed {
		p.mu.RLock()
		hacksPath := p.hacksPath
		p.mu.RUnlock()
		w := hack.NewWorld(gd)
		if s.hashed && s.chunks != nil {
			// Capture s.chunks directly so BlockAt never touches s.mu (lock order stays s.mu -> m.mu -> chunks.mu).
			chunks := s.chunks
			w.BlockAt = func(x, y, z int32) (string, bool) {
				id, ok := chunks.BlockAt(x, y, z)
				if !ok {
					return "", false
				}
				return xray.BlockName(id)
			}
			w.BlockStateAt = func(x, y, z int32) (string, map[string]any, bool) {
				id, ok := chunks.BlockAt(x, y, z)
				if !ok {
					return "", nil, false
				}
				return xray.BlockState(id)
			}
			w.BlockIDAt = chunks.BlockAt
			w.WaterloggedAt = chunks.WaterloggedAt
			w.BlockIDsSub = chunks.SubChunkIDs
			w.ChunkRevision = chunks.Revision
			w.ScanBlocksNear = func(dim int32, px, py, pz, radius float32, match func(uint32) bool) []hack.BlockHit {
				matches := chunks.BlocksMatchingWithIDNear(dim, px, py, pz, radius, match)
				if len(matches) == 0 {
					return nil
				}
				hits := make([]hack.BlockHit, len(matches))
				for i, m := range matches {
					hits[i] = hack.BlockHit{X: m.X, Y: m.Y, Z: m.Z, ID: m.ID}
				}
				return hits
			}
		}
		s.hacks = hack.NewManager(hackCtx{s}, w, hacksPath, hack.All())
		s.hacks.SetWorldTools(s.worldPresetState, s.applyWorldPresetState)
		if mod, ok := s.hacks.Module("autobuilder"); ok {
			ab := mod.(*hack.AutoBuilder)
			ab.SetWalker(p.walkerOrNil())
			ab.SetRealmTarget(target.IsRealm)
		}
		if mod, ok := s.hacks.Module("autowalk"); ok {
			if aw, ok := mod.(*hack.AutoWalk); ok && p.walkerOrNil() != nil {
				aw.SetWalker(p.walkerOrNil(), func(err error) { log.Warn("autowalk device", "err", err) })
			}
		}
		if mod, ok := s.hacks.Module("diamondminer"); ok {
			if dm, ok := mod.(*hack.DiamondMiner); ok && p.walkerOrNil() != nil {
				dm.SetWalker(p.walkerOrNil(), func(err error) { log.Warn("diamondminer device", "err", err) })
			}
		}
		if mod, ok := s.hacks.Module("autototem"); ok {
			if at, ok := mod.(*hack.AutoTotem); ok {
				at.SetShutdown(p.emergencyShutdownFunc())
			}
		}
		if mod, ok := s.hacks.Module("chestindex"); ok {
			if ci, ok := mod.(*hack.ChestIndex); ok && target.ID != "" {
				ci.SetTarget(target.ID)
			}
		}
		if mod, ok := s.hacks.Module("autotunnel"); ok {
			if at, ok := mod.(*hack.AutoTunnel); ok {
				at.SetTarget(target.ID)
			}
		}
		if mod, ok := s.hacks.Module("diamondminer"); ok {
			if dm, ok := mod.(*hack.DiamondMiner); ok {
				dm.SetTarget(target.ID)
			}
		}
		if mod, ok := s.hacks.Module("automine"); ok {
			if am, ok := mod.(*hack.AutoMine); ok {
				am.SetTarget(target.ID)
			}
		}
		if mod, ok := s.hacks.Module("organizer"); ok {
			if om, ok := mod.(*hack.Organizer); ok {
				om.SetTarget(target.ID)
			}
		}
		if mod, ok := s.hacks.Module("macro"); ok {
			if mm, ok := mod.(*hack.MacroMod); ok {
				mm.SetWaypointStore(waypoints, target.ID)
				mm.SetCommandRunner(s.macroCommand)
			}
		}
		p.bindGameLook(s)
		s.restoreTools() // before Start: an on_join macro may change and save a tool at once
		s.hacks.Start()
		if err := p.bindAutoBuild(s, conn.IdentityData()); err != nil && log != nil {
			log.Warn("AutoBuild job recovery", "err", err)
		}
		p.applyAutoPreset(s)
	}

	p.mu.Lock()
	if p.shuttingDown.Load() {
		p.mu.Unlock()
		sendShutdownDisconnect(conn)
		select {
		case <-conn.Context().Done():
		case <-time.After(shutdownDisconnectGrace):
		}
		_ = conn.Close()
		_ = server.Close()
		return
	}
	p.sessions[s] = struct{}{}
	sessionRegistered = true
	p.mu.Unlock()

	var firstUpstream bool
	var drain func()
	err, firstUpstream, drain, hudDone = runSessionLoops(log, s.runHUDLoop, s.clientToServer, s.serverToClient)

	s.mu.Lock()
	wasCut := s.cutTriggered
	cutMsg := s.cutMessage
	if conn.Context().Err() == nil && !p.shuttingDown.Load() {
		_ = s.clearBeaconsLocked()
	}
	s.mu.Unlock()
	if wasCut {
		_ = p.listener.Disconnect(conn, cutMsg)
		_ = server.Abort()
		drain()
		log.Info("disconnected", "reason", "deliberate cut", "msg", cutMsg)
		return
	}

	if p.shuttingDown.Load() {
		sendShutdownDisconnect(conn)
		select {
		case <-conn.Context().Done():
		case <-time.After(shutdownDisconnectGrace):
		}
		_ = conn.Close()
		_ = server.Close()
		drain()
		log.Info("disconnected", "reason", "shutdown")
		return
	}

	var panicErr *supervise.PanicError
	if errors.As(err, &panicErr) {
		p.setUpstreamState("error", err)
		_ = p.listener.Disconnect(conn, "Proxy session closed due to an internal error.")
		_ = server.Close()
		drain()
		log.Error("session terminated after panic", "reason", err)
		return
	}

	msg := "Connection lost"
	var kick minecraft.DisconnectError
	isKick := errors.As(err, &kick)
	if isKick {
		msg = kick.Error() // show the server's kick reason to the player
	}

	isUpstream := firstUpstream || errors.As(err, &upstreamError{})
	// A dead upstream transport (not a server kick) with a healthy client: back off with jitter
	// and send the player back through the proxy so it dials the Realm fresh.
	if isUpstream && isReconnectableError(err) && conn.Context().Err() == nil {
		p.mu.RLock()
		autoOn := p.autoReconnect
		backoff := p.reconnectBackoff
		p.mu.RUnlock()
		if attempt, allowed := p.nextAutoReconnect(conn.IdentityData().XUID); allowed {
			limit := p.reconnectLimit()
			delay := backoff.Delay(attempt)
			p.reconnectCount.Add(1)
			p.setUpstreamState("reconnecting", err)
			log.Warn("upstream dropped; auto-reconnecting player",
				"attempt", attempt, "max_attempts", limit, "backoff", delay, "err", err)
			s.mu.Lock()
			p.putXrayCarry(conn.IdentityData().XUID, target.ID, xrayCarry{on: s.xray, style: s.xrayStyle, cfg: s.currentFilter().Config()})
			s.mu.Unlock()
			_ = conn.WritePacket(&packet.Text{
				TextType: packet.TextTypeRaw,
				Message:  fmt.Sprintf("§7[proxy]§r Realm connection dropped, reconnecting in %s (attempt %d/%d)…", delay.Round(100*time.Millisecond), attempt, limit),
			})
			_ = conn.Flush()
			teardown()

			if p.waitReconnectBackoff(conn.Context(), delay) {
				if e := conn.WritePacket(&packet.Transfer{Address: "127.0.0.1", Port: uint16(p.port())}); e == nil {
					_ = conn.Flush()
					// Give the client a brief moment to act on the Transfer before closing the socket,
					// then close conn before drain() so clientToServer unblocks from ReadPacket().
					select {
					case <-conn.Context().Done():
					case <-time.After(transferCloseGrace):
					}
					_ = conn.Close()
					_ = server.Close()
					drain()
					log.Info("disconnected", "reason", err, "autoReconnect", true, "attempt", attempt)
					return
				}
			} else {
				if p.shuttingDown.Load() {
					sendShutdownDisconnect(conn)
				}
				_ = conn.Close()
				_ = server.Close()
				drain()
				log.Info("disconnected", "reason", "reconnect cancelled during backoff")
				return
			}
		} else if autoOn {
			p.setUpstreamState("error", err)
			msg = "Realm connection dropped (reconnect limit reached)."
			log.Warn("upstream dropped; auto-reconnect limit reached", "max_attempts", p.reconnectLimit(), "err", err)
		}
	} else if isUpstream && err != nil {
		p.setUpstreamState("error", err)
	}

	_ = p.listener.Disconnect(conn, msg)
	_ = server.Close()
	drain()
	log.Info("disconnected", "reason", err)
}

func runSessionLoops(log *slog.Logger, hudFn func(), c2sFn, s2cFn func() error) (err error, upstream bool, drain func(), hudDone chan struct{}) {
	type result struct {
		err      error
		upstream bool
		hud      bool
	}
	done := make(chan result, 3)
	hudDone = make(chan struct{})
	go func() {
		defer close(hudDone)
		if err := supervise.Run(log, "session.hud", func() error {
			hudFn()
			return nil
		}); err != nil {
			done <- result{err: err, hud: true}
		}
	}()
	var ioWG sync.WaitGroup
	ioWG.Add(2)
	go func() {
		defer ioWG.Done()
		done <- result{err: supervise.Run(log, "session.client_to_server", c2sFn)}
	}()
	go func() {
		defer ioWG.Done()
		done <- result{err: supervise.Run(log, "session.server_to_client", s2cFn), upstream: true}
	}()
	first := <-done
	return first.err, first.upstream, ioWG.Wait, hudDone
}

func (p *Proxy) waitReconnectBackoff(clientCtx context.Context, d time.Duration) bool {
	if d <= 0 {
		return clientCtx.Err() == nil && !p.shuttingDown.Load()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return clientCtx.Err() == nil && !p.shuttingDown.Load()
	case <-clientCtx.Done():
		return false
	case <-p.shutdownCh:
		return false
	}
}
