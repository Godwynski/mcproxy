// Package launcher exposes the Realm picker, bridge health, module catalog, and MuMu's local saves on loopback.
package launcher

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mcproxy/internal/config"
	"mcproxy/internal/hack"
	"mcproxy/internal/proxy"

	"github.com/sandertv/gophertunnel/minecraft/realms"
)

//go:embed web
var assets embed.FS

type realmDirectory interface {
	ActiveID() int
	List(context.Context) ([]realms.Realm, error)
	Select(context.Context, int) (realms.Realm, error)
}

// NoRealms is the Realm directory for proxies that target a plain server: no Realms to pick.
type NoRealms struct{}

func (NoRealms) ActiveID() int                                { return 0 }
func (NoRealms) List(context.Context) ([]realms.Realm, error) { return []realms.Realm{}, nil }
func (NoRealms) Select(context.Context, int) (realms.Realm, error) {
	return realms.Realm{}, errors.New("this proxy targets a server, not a Realm")
}

type device interface {
	PrepareRealm(context.Context, int) error
	Open(context.Context, string) error
	Worlds(context.Context) ([]World, error)
}

type healthReporter interface {
	Health(context.Context, int) BridgeHealth
}

type coldOpener interface {
	OpenCold(context.Context, string) error
}

// RuntimeProvider exposes live session count and evaluated module catalog from the proxy.
type RuntimeProvider interface {
	ActiveSessions() int
	ActiveModuleCatalog() []proxy.ModuleInfo
}

// hackController is implemented by the proxy to toggle and tune hack modules live.
type hackController interface {
	HackSetEnabled(id string, on bool) error
	HackSet(id, setting, value string) error
	RunCommand(line string) error
}

func (h *handler) hacks(w http.ResponseWriter) (hackController, bool) {
	c, ok := h.runtime.(hackController)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "Hack controls need the running proxy.")
	}
	return c, ok
}

func (h *handler) toggleHack(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID string
		On bool
	}
	if !decode(w, r, &input) || input.ID == "" {
		fail(w, http.StatusBadRequest, "Choose a module.")
		return
	}
	c, ok := h.hacks(w)
	if !ok {
		return
	}
	if err := c.HackSetEnabled(input.ID, input.On); err != nil {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *handler) setHack(w http.ResponseWriter, r *http.Request) {
	var input struct{ ID, Setting, Value string }
	if !decode(w, r, &input) || input.ID == "" || input.Setting == "" {
		fail(w, http.StatusBadRequest, "Choose a module setting.")
		return
	}
	c, ok := h.hacks(w)
	if !ok {
		return
	}
	if err := c.HackSet(input.ID, input.Setting, input.Value); err != nil {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *handler) runCommand(w http.ResponseWriter, r *http.Request) {
	var input struct{ Line string }
	if !decode(w, r, &input) || strings.TrimSpace(input.Line) == "" {
		fail(w, http.StatusBadRequest, "No action given.")
		return
	}
	c, ok := h.hacks(w)
	if !ok {
		return
	}
	lp, _ := h.runtime.(liveProvider)
	var before uint64
	if lp != nil {
		if lines := lp.Feed(0); len(lines) > 0 {
			before = lines[len(lines)-1].Seq
		}
	}
	if err := c.RunCommand(input.Line); err != nil {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	// A command that could not do its job still ran: its chat reply is what says so.
	replies := []string{}
	if lp != nil {
		for _, l := range lp.Feed(before) {
			replies = append(replies, l.Text)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "replies": replies})
}

// liveProvider is implemented by the proxy: chat replies and the player's live state.
type liveProvider interface {
	Feed(after uint64) []proxy.FeedLine
	LiveState() (hack.LiveState, error)
}

// feed returns proxy chat messages (command replies) newer than ?after=N.
func (h *handler) feed(w http.ResponseWriter, r *http.Request) {
	lp, ok := h.runtime.(liveProvider)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "Live data needs the running proxy.")
		return
	}
	after, _ := strconv.ParseUint(r.URL.Query().Get("after"), 10, 64)
	writeJSON(w, http.StatusOK, map[string]any{"lines": lp.Feed(after)})
}

// live returns the player's position, health, inventory and miner status.
func (h *handler) live(w http.ResponseWriter, r *http.Request) {
	lp, ok := h.runtime.(liveProvider)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "Live data needs the running proxy.")
		return
	}
	st, err := lp.LiveState()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"in_game": false, "reason": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"in_game": true, "state": st})
}

type World struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type handler struct {
	addr         string
	port         int
	realms       realmDirectory
	device       device
	runtime      RuntimeProvider
	logs         *LogBuffer
	onShutdown   func()
	shutdownOnce sync.Once
	launch       sync.Mutex
	lastBridge   atomic.Pointer[BridgeHealth] // last finished device check, see bridgeHealthSoon
}

func New(addr string, gamePort int, directory realmDirectory, device device, runtime RuntimeProvider, logs *LogBuffer, onShutdown func()) (http.Handler, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" {
		return nil, fmt.Errorf("launcher address must be 127.0.0.1:port")
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 || gamePort < 1 || gamePort > 65535 {
		return nil, fmt.Errorf("launcher and game ports must be 1–65535")
	}
	h := &handler{addr: addr, port: gamePort, realms: directory, device: device, runtime: runtime, logs: logs, onShutdown: onShutdown}
	mux := http.NewServeMux()
	static, _ := fs.Sub(assets, "web")
	mux.Handle("GET /", staticWithCharset(http.FileServerFS(static)))
	shell := serveShell(static)
	mux.HandleFunc("GET /autobuild", shell)
	for _, route := range []string{"GET /hacks", "GET /hacks/{$}", "GET /control", "GET /control/{$}", "GET /settings", "GET /settings/{$}", "GET /map.html", "GET /map", "GET /social.html", "GET /social", "GET /macros.html", "GET /macros", "GET /mods", "GET /mods/{$}", "GET /more", "GET /more/{$}", "GET /play", "GET /play/{$}", "GET /home", "GET /home/{$}", "GET /modules", "GET /modules/{$}", "GET /jobs", "GET /jobs/{$}", "GET /system", "GET /system/{$}"} {
		mux.HandleFunc(route, shell)
	}
	mux.HandleFunc("GET /api/realms", h.listRealms)
	mux.HandleFunc("GET /api/worlds", h.listWorlds)
	mux.HandleFunc("GET /api/status", h.status)
	mux.HandleFunc("GET /api/health", h.health)
	mux.HandleFunc("GET /api/modules", h.listModules)
	mux.HandleFunc("GET /api/logs", h.listLogs)
	mux.HandleFunc("POST /api/realm/play", h.playRealm)
	mux.HandleFunc("POST /api/world/play", h.playWorld)
	mux.HandleFunc("POST /api/minecraft/open", h.openMinecraft)
	mux.HandleFunc("POST /api/bridge/recover", h.recoverBridge)
	mux.HandleFunc("POST /api/hack/toggle", h.toggleHack)
	mux.HandleFunc("POST /api/hack/set", h.setHack)
	mux.HandleFunc("POST /api/command", h.runCommand)
	mux.HandleFunc("GET /api/feed", h.feed)
	mux.HandleFunc("GET /api/live", h.live)
	mux.HandleFunc("GET /api/automine", h.autoMine)
	mux.HandleFunc("GET /api/organizer", h.organizer)
	mux.HandleFunc("POST /api/organizer/action", h.organizerAction)
	mux.HandleFunc("GET /api/gamelook/pack", h.gameLookPack)
	mux.HandleFunc("GET /api/presets", h.listPresets)
	mux.HandleFunc("POST /api/presets", h.managePreset)
	mux.HandleFunc("GET /api/world-profiles", h.listWorldProfiles)
	mux.HandleFunc("POST /api/world-profiles", h.manageWorldProfiles)
	mux.HandleFunc("GET /api/targets", h.listTargets)
	mux.HandleFunc("GET /api/config/targets", h.getFileTargets)
	mux.HandleFunc("POST /api/config/targets", h.postFileTargets)
	mux.HandleFunc("GET /api/config/settings", h.getConfigSettings)
	mux.HandleFunc("POST /api/config/settings", h.postConfigSettings)
	mux.HandleFunc("GET /api/backup", h.getBackup)
	mux.HandleFunc("POST /api/backup", h.postBackup)
	mux.HandleFunc("GET /api/players", h.socialPlayers)
	mux.HandleFunc("GET /api/chat", h.socialChat)
	mux.HandleFunc("GET /api/chat/days", h.chatDays)
	mux.HandleFunc("GET /api/chat/history", h.chatHistory)
	mux.HandleFunc("POST /api/chat/send", h.socialChatSend)
	mux.HandleFunc("GET /api/macros", h.getMacros)
	mux.HandleFunc("POST /api/macros", h.postMacros)
	mux.HandleFunc("PUT /api/macros/file", h.putMacrosFile)
	mux.HandleFunc("GET /api/binds", h.getBinds)
	mux.HandleFunc("POST /api/binds", h.postBinds)
	mux.HandleFunc("POST /api/shutdown", h.requestShutdown)
	h.registerWorldRoutes(mux)
	h.registerAutoBuildRoutes(mux)
	h.registerBuilderRoutes(mux)
	h.registerShareRoutes(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		isMutation := r.Method != http.MethodGet && r.Method != http.MethodHead
		if !isAllowedLocalHost(r.Host, port) || (isMutation && r.Header.Get("Origin") != "http://"+r.Host) {
			fail(w, http.StatusForbidden, "Open the launcher from its local address.")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
				fail(w, http.StatusForbidden, "Open the launcher from its local address.")
				return
			}
		}
		if isMutation {
			mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			expected := "application/json"
			if r.Method == http.MethodPost && r.URL.Path == builderUploadPath {
				expected = "application/octet-stream"
			}
			if mediaType != expected {
				fail(w, http.StatusUnsupportedMediaType, "Content-Type must be "+expected+".")
				return
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	}), nil
}

func isAllowedLocalHost(hostHeader, expectedPort string) bool {
	h, p, err := net.SplitHostPort(hostHeader)
	if err != nil || p != expectedPort {
		return false
	}
	return h == "127.0.0.1" || strings.EqualFold(h, "localhost")
}

func (h *handler) listLogs(w http.ResponseWriter, r *http.Request) {
	var since uint64
	if raw := strings.TrimSpace(r.URL.Query().Get("since")); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			fail(w, http.StatusBadRequest, "Invalid since parameter.")
			return
		}
		since = v
	}
	entries := []LogEntry{}
	var lastSeq uint64
	if h.logs != nil {
		entries, lastSeq = h.logs.Since(since)
	}
	writeJSON(w, http.StatusOK, struct {
		Entries []LogEntry `json:"entries"`
		LastSeq uint64     `json:"last_seq"`
	}{
		Entries: entries,
		LastSeq: lastSeq,
	})
}

func (h *handler) bridgeHealth(ctx context.Context) BridgeHealth {
	if h.device == nil {
		return disabledBridgeHealth()
	}
	if hr, ok := h.device.(healthReporter); ok {
		return hr.Health(ctx, h.port)
	}
	if _, err := h.device.Worlds(ctx); err != nil {
		return BridgeHealth{Status: "offline", Detail: err.Error()}
	}
	return BridgeHealth{
		ADBConnected: true,
		TCPReverse:   true,
		UDPRelay:     true,
		Status:       "healthy",
		Detail:       "MuMu bridge connected.",
	}
}

func (h *handler) status(w http.ResponseWriter, r *http.Request) {
	sessions := 0
	if h.runtime != nil {
		sessions = h.runtime.ActiveSessions()
	}
	activeID := h.realms.ActiveID()
	targetID := ""
	if activeID > 0 {
		targetID = fmt.Sprintf("realm:%d", activeID)
	}
	writeJSON(w, http.StatusOK, struct {
		Address        string       `json:"address"`
		ActiveTargetID string       `json:"active_target_id"`
		ActiveSessions int          `json:"active_sessions"`
		Bridge         BridgeHealth `json:"bridge"`
	}{
		Address:        net.JoinHostPort("127.0.0.1", strconv.Itoa(h.port)),
		ActiveTargetID: targetID,
		ActiveSessions: sessions,
		Bridge:         h.bridgeHealthSoon(r.Context()),
	})
}

func (h *handler) listModules(w http.ResponseWriter, r *http.Request) {
	var items []proxy.ModuleInfo
	if h.runtime != nil {
		items = h.runtime.ActiveModuleCatalog()
	} else {
		activeID := h.realms.ActiveID()
		tgt := proxy.Target{IsRealm: activeID > 0, RealmID: activeID}
		if activeID > 0 {
			tgt.ID = fmt.Sprintf("realm:%d", activeID)
		}
		items = proxy.DefaultModuleCatalog(tgt, config.DefaultProfile())
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	cat := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("category")))
	filtered := make([]proxy.ModuleInfo, 0, len(items))
	for _, m := range items {
		if cat != "" && strings.ToLower(m.Category) != cat {
			continue
		}
		if q != "" {
			haystack := strings.ToLower(m.ID + " " + m.Name + " " + m.Category + " " + m.Description + " " + m.Command)
			if !strings.Contains(haystack, q) {
				continue
			}
		}
		filtered = append(filtered, m)
	}
	activeID := h.realms.ActiveID()
	targetID := ""
	if activeID > 0 {
		targetID = fmt.Sprintf("realm:%d", activeID)
	}
	inGame := h.runtime != nil && h.runtime.ActiveSessions() > 0
	writeJSON(w, http.StatusOK, struct {
		TargetID string                       `json:"target_id"`
		InGame   bool                         `json:"in_game"`
		Items    []proxy.ModuleInfo           `json:"items"`
		Defaults map[string]map[string]string `json:"defaults"`
	}{
		TargetID: targetID,
		InGame:   inGame,
		Items:    filtered,
		Defaults: moduleDefaults(),
	})
}

var (
	moduleDefaultsOnce   sync.Once
	cachedModuleDefaults map[string]map[string]string
)

func moduleDefaults() map[string]map[string]string {
	moduleDefaultsOnce.Do(func() {
		infos := hack.DefaultInfos()
		out := make(map[string]map[string]string, len(infos))
		for _, info := range infos {
			if len(info.Controls) == 0 {
				continue
			}
			m := make(map[string]string, len(info.Controls))
			for _, c := range info.Controls {
				m[c.ID] = c.Value
			}
			out[info.ID] = m
		}
		cachedModuleDefaults = out
	})
	return cachedModuleDefaults
}

var utf8TextTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".mjs":  "text/javascript; charset=utf-8",
	".json": "application/json; charset=utf-8",
	".svg":  "image/svg+xml; charset=utf-8",
	".txt":  "text/plain; charset=utf-8",
}

func staticWithCharset(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		} else if ct, ok := utf8TextTypes[strings.ToLower(path.Ext(r.URL.Path))]; ok {
			w.Header().Set("Content-Type", ct)
		}
		next.ServeHTTP(w, r)
	})
}

func serveShell(static fs.FS) http.HandlerFunc {
	data, err := fs.ReadFile(static, "index.html")
	return func(w http.ResponseWriter, r *http.Request) {
		if err != nil {
			http.Error(w, "Launcher shell missing.", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
	}
}

func (h *handler) recoverBridge(w http.ResponseWriter, r *http.Request) {
	if !decode(w, r, &struct{}{}) {
		fail(w, http.StatusBadRequest, "Invalid bridge recovery request.")
		return
	}
	if h.device == nil {
		fail(w, http.StatusServiceUnavailable, "No MuMu device configured.")
		return
	}
	allowed := func() bool { return h.runtime == nil || h.runtime.ActiveSessions() == 0 }
	if !allowed() {
		fail(w, http.StatusConflict, errBridgeInUse.Error())
		return
	}
	var err error
	if m, ok := h.device.(*MuMu); ok {
		err = m.prepareRealmWhen(r.Context(), h.port, allowed)
	} else {
		err = h.device.PrepareRealm(r.Context(), h.port)
	}
	if errors.Is(err, errBridgeInUse) {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"message": "MuMu signaling and gameplay bridge restored.",
		"bridge":  h.bridgeHealth(r.Context()),
	})
}

func (h *handler) listRealms(w http.ResponseWriter, r *http.Request) {
	type entry struct {
		ID      int    `json:"id"`
		Name    string `json:"name"`
		State   string `json:"state"`
		Expired bool   `json:"expired"`
	}
	realms, err := h.realms.List(r.Context())
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "Could not load your Realms. Check your connection and try again.")
		return
	}
	items := make([]entry, 0, len(realms))
	for _, realm := range realms {
		items = append(items, entry{realm.ID, realm.Name, realm.State, realm.Expired})
	}
	writeJSON(w, http.StatusOK, struct {
		Items    []entry `json:"items"`
		ActiveID int     `json:"active_id"`
		Address  string  `json:"address"`
	}{items, h.realms.ActiveID(), net.JoinHostPort("127.0.0.1", strconv.Itoa(h.port))})
}

func (h *handler) listWorlds(w http.ResponseWriter, r *http.Request) {
	if h.device == nil {
		fail(w, http.StatusServiceUnavailable, "No MuMu device configured.")
		return
	}
	worlds, err := h.device.Worlds(r.Context())
	if err != nil {
		fail(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if worlds == nil {
		worlds = []World{}
	}
	writeJSON(w, http.StatusOK, worlds)
}

func (h *handler) playRealm(w http.ResponseWriter, r *http.Request) {
	var input struct{ ID int }
	if !decode(w, r, &input) || input.ID <= 0 {
		fail(w, http.StatusBadRequest, "Choose a Realm from the list.")
		return
	}
	if h.device == nil {
		fail(w, http.StatusServiceUnavailable, "No MuMu device configured.")
		return
	}
	h.launch.Lock()
	defer h.launch.Unlock()
	realm, err := h.realms.Select(r.Context(), input.ID)
	switch {
	case errors.Is(err, proxy.ErrRealmNotFound):
		fail(w, http.StatusNotFound, err.Error())
		return
	case errors.Is(err, proxy.ErrRealmClosed):
		fail(w, http.StatusConflict, err.Error())
		return
	case err != nil:
		fail(w, http.StatusServiceUnavailable, "Could not verify the Realm. Refresh and try again.")
		return
	}
	err = h.device.PrepareRealm(r.Context(), h.port)
	if err == nil {
		link := "minecraft://connect/?serverUrl=127.0.0.1&serverPort=" + strconv.Itoa(h.port)
		err = h.openLink(r.Context(), link)
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, realm.Name+" is selected. "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "Follow the prompts in Minecraft to join " + realm.Name + "."})
}

func (h *handler) playWorld(w http.ResponseWriter, r *http.Request) {
	var input struct{ ID string }
	if !decode(w, r, &input) || input.ID == "" || len(input.ID) > 255 {
		fail(w, http.StatusBadRequest, "Choose a local world from the list.")
		return
	}
	if h.device == nil {
		fail(w, http.StatusServiceUnavailable, "No MuMu device configured.")
		return
	}
	h.launch.Lock()
	defer h.launch.Unlock()
	worlds, err := h.device.Worlds(r.Context())
	if err != nil {
		fail(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	for _, world := range worlds {
		if world.ID == input.ID {
			h.open(w, r, "minecraft://connect?localLevelId="+url.QueryEscape(world.ID))
			return
		}
	}
	fail(w, http.StatusNotFound, "That save is no longer visible to the launcher.")
}

func (h *handler) openMinecraft(w http.ResponseWriter, r *http.Request) {
	if !decode(w, r, &struct{}{}) {
		fail(w, http.StatusBadRequest, "Invalid launch request.")
		return
	}
	h.launch.Lock()
	defer h.launch.Unlock()
	h.open(w, r, "")
}

func (h *handler) openLink(ctx context.Context, link string) error {
	if h.device == nil {
		return errors.New("No MuMu device configured.")
	}
	hasSession := h.runtime != nil && h.runtime.ActiveSessions() > 0
	if !hasSession && strings.HasPrefix(link, "minecraft://connect") {
		if co, ok := h.device.(coldOpener); ok {
			return co.OpenCold(ctx, link)
		}
	}
	return h.device.Open(ctx, link)
}

func (h *handler) open(w http.ResponseWriter, r *http.Request, link string) {
	if err := h.openLink(r.Context(), link); err != nil {
		fail(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "Check Minecraft in MuMu."})
}

func (h *handler) requestShutdown(w http.ResponseWriter, r *http.Request) {
	if !decode(w, r, &struct{}{}) {
		fail(w, http.StatusBadRequest, "Invalid shutdown request.")
		return
	}
	if h.onShutdown == nil {
		fail(w, http.StatusServiceUnavailable, "Graceful shutdown is not available.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Proxy shutting down."})
	go h.shutdownOnce.Do(h.onShutdown)
}

const maxJSONBodyBytes = 64 * 1024

func decode(w http.ResponseWriter, r *http.Request, input any) bool {
	content, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if content != "application/json" {
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBodyBytes))
	d.DisallowUnknownFields()
	return d.Decode(input) == nil && errors.Is(d.Decode(new(any)), io.EOF)
}

func fail(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
