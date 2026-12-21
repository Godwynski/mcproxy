package launcher

import (
	"context"
	"net/http"
	"strings"
	"time"

	"mcproxy/internal/proxy"
)

var launcherStartedAt = time.Now()

type healthProvider interface {
	HealthSnapshot() proxy.HealthStats
}

type sessionInfoProvider interface {
	SessionInfo() proxy.SessionInfo
}

type ConnectionCheck struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	State  string `json:"state"`
	Detail string `json:"detail"`
}

// HealthResponse is the JSON payload returned by GET /api/health.
type HealthResponse struct {
	Status                 string            `json:"status"`
	UptimeSeconds          int64             `json:"uptime_seconds"`
	ActiveSessions         int               `json:"active_sessions"`
	UpstreamState          string            `json:"upstream_state"`
	LastError              string            `json:"last_error"`
	Bridge                 BridgeHealth      `json:"bridge"`
	ReconnectCount         int64             `json:"reconnect_count"`
	Player                 string            `json:"player,omitempty"`
	TargetName             string            `json:"target_name,omitempty"`
	PingMs                 *int64            `json:"ping_ms,omitempty"`
	SessionSeconds         *int64            `json:"session_seconds,omitempty"`
	RecentReconnects       int               `json:"recent_reconnects,omitempty"`
	ReconnectLimit         int               `json:"reconnect_limit,omitempty"`
	ReconnectWindowSeconds int64             `json:"reconnect_window_seconds,omitempty"`
	Checks                 []ConnectionCheck `json:"checks"`
	RunningJobs            []string          `json:"running_jobs"`
	FeedSeq                uint64            `json:"feed_seq"`
	ChatSeq                uint64            `json:"chat_seq"`
}

// activityProvider exposes the counters the UI uses for unread badges.
type activityProvider interface {
	FeedSeq() uint64
	ChatSeq() uint64
}

func (h *handler) health(w http.ResponseWriter, r *http.Request) {
	resp := HealthResponse{
		UptimeSeconds: int64(time.Since(launcherStartedAt).Seconds()),
		UpstreamState: "idle",
	}
	var signInFailed bool
	if h.runtime != nil {
		resp.ActiveSessions = h.runtime.ActiveSessions()
		if hp, ok := h.runtime.(healthProvider); ok {
			snap := hp.HealthSnapshot()
			resp.UptimeSeconds = snap.UptimeSeconds
			resp.ActiveSessions = snap.ActiveSessions
			resp.UpstreamState = snap.UpstreamState
			resp.LastError = snap.LastError
			resp.ReconnectCount = snap.ReconnectCount
			signInFailed = snap.SignInFailed
		}
		if sp, ok := h.runtime.(sessionInfoProvider); ok {
			info := sp.SessionInfo()
			resp.Player = info.Player
			resp.TargetName = info.TargetName
			if info.HasPing || info.PingMs > 0 {
				resp.PingMs = &info.PingMs
			}
			if info.HasSessionTime || info.SessionSeconds > 0 {
				resp.SessionSeconds = &info.SessionSeconds
			}
			resp.RecentReconnects = info.RecentReconnects
			resp.ReconnectLimit = info.ReconnectLimit
			resp.ReconnectWindowSeconds = info.ReconnectWindowSeconds
		}
		if lp, ok := h.runtime.(liveProvider); ok {
			if st, err := lp.LiveState(); err == nil {
				resp.RunningJobs = st.Jobs
			}
		}
		if ap, ok := h.runtime.(activityProvider); ok {
			resp.FeedSeq, resp.ChatSeq = ap.FeedSeq(), ap.ChatSeq()
		}
	}
	if resp.RunningJobs == nil {
		resp.RunningJobs = []string{}
	}
	resp.Bridge = h.bridgeHealthSoon(r.Context())
	if resp.Bridge.Status == "healthy" && resp.UpstreamState != "error" && resp.UpstreamState != "stopping" {
		resp.Status = "ok"
	} else {
		resp.Status = "degraded"
	}
	_, bridgeInspected := h.device.(healthReporter)
	resp.Checks = connectionChecks(resp.Bridge, resp.UpstreamState, bridgeInspected, signInFailed)
	writeJSON(w, http.StatusOK, resp)
}

// How long /api/health waits for a fresh device check. The page polls it every 2 s and shows nothing
// until it answers, while a check takes about 8 s when MuMu is off.
const bridgeWait = 250 * time.Millisecond

// bridgeHealthSoon returns a fresh bridge check if one is quick, else the last finished one. The
// slow check carries on in the background, so a later poll picks up its result.
func (h *handler) bridgeHealthSoon(parent context.Context) BridgeHealth {
	ctx, cancel := context.WithTimeout(parent, bridgeWait)
	defer cancel()
	health := h.bridgeHealth(ctx)
	if ctx.Err() == nil {
		h.lastBridge.Store(&health)
		return health
	}
	if last := h.lastBridge.Load(); last != nil {
		return *last
	}
	return BridgeHealth{Status: "checking", Detail: "Looking for MuMu."}
}

func isADBMissingDetail(detail string) bool {
	return strings.Contains(strings.ToLower(detail), "adb not found")
}

func connectionChecks(bridge BridgeHealth, upstreamState string, bridgeInspected, signInFailed bool) []ConnectionCheck {
	running := ConnectionCheck{"proxy", "Local proxy", "ready", "The local launcher is responding."}
	if upstreamState == "stopping" {
		running.State, running.Detail = "problem", "The proxy is shutting down. Start it again when you are ready to play."
	}

	adb := ConnectionCheck{"adb", "MuMu device", "unknown", "Waiting for a MuMu device check."}
	tcp := ConnectionCheck{"tcp", "TCP signaling", "unknown", "Waiting for a MuMu check."}
	udp := ConnectionCheck{"udp", "UDP gameplay", "unknown", "Waiting for a MuMu check."}
	switch {
	case bridge.Status == "disabled":
		adb.State, adb.Detail = "disabled", "The launcher has no configured MuMu device."
		tcp.State, tcp.Detail = "disabled", "A MuMu device is needed to check TCP signaling."
		udp.State, udp.Detail = "disabled", "A MuMu device is needed to check the UDP relay."
	case bridge.Status == "checking":
		adb.State, adb.Detail = "checking", "Looking for MuMu. This takes a few seconds when it is closed."
		tcp.Detail = "Checked once the MuMu device responds."
		udp.Detail = "Checked once the MuMu device responds."
	case bridge.Status == "offline":
		adb.State, adb.Detail = "problem", "MuMu is closed, or ADB is off in its settings."
		tcp.Detail = "Checked once the MuMu device responds."
		udp.Detail = "Checked once the MuMu device responds."
		if isADBMissingDetail(bridge.Detail) {
			adb.Detail = bridge.Detail
			tcp.Detail = "Checked once adb is installed and the MuMu device responds."
			udp.Detail = "Checked once adb is installed and the MuMu device responds."
		}
	case bridge.ADBConnected:
		adb.State, adb.Detail = "ready", "The configured MuMu device is responding."
		if bridgeInspected {
			tcp.State, tcp.Detail = "problem", "The signaling port mapping is missing or could not be verified. Choose Reconnect MuMu."
			if bridge.TCPReverse {
				tcp.State, tcp.Detail = "ready", "The ADB reverse maps the expected signaling port."
			}
			udp.State, udp.Detail = "problem", "The gameplay relay is missing or could not be verified. Choose Reconnect MuMu."
			if bridge.UDPRelay {
				udp.State, udp.Detail = "ready", "The MuMu gameplay relay is running on the expected port."
			}
		}
	}

	signIn := ConnectionCheck{"signin", "Microsoft sign-in", "unknown", "A successful join verifies sign-in for that session."}
	upstream := ConnectionCheck{"upstream", "Realm connection", "unknown", "Join the Realm in Minecraft to check the connection."}
	switch upstreamState {
	case "connected":
		signIn.State, signIn.Detail = "ready", "Sign-in succeeded for the connected session."
		upstream.State, upstream.Detail = "ready", "The upstream gameplay connection is established."
	case "connecting", "reconnecting":
		upstream.State, upstream.Detail = "checking", "The proxy is attempting to connect to the Realm."
	case "error":
		upstream.State, upstream.Detail = "problem", "The connection attempt failed. Check the launcher logs, then try joining again."
		if signInFailed {
			signIn.State, signIn.Detail = "problem", "Microsoft rejected the saved sign-in. Sign in again from the proxy terminal."
			upstream.State, upstream.Detail = "unknown", "The connection needs a successful sign-in before it can be verified."
		}
	}
	return []ConnectionCheck{running, adb, tcp, udp, signIn, upstream}
}
