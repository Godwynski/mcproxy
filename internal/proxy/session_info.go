package proxy

import "time"

// SessionInfo summarizes live player session metadata and recent auto-reconnect activity.
type SessionInfo struct {
	Player                 string `json:"player"`
	TargetName             string `json:"target_name,omitempty"`
	PingMs                 int64  `json:"ping_ms"`
	SessionSeconds         int64  `json:"session_seconds"`
	RecentReconnects       int    `json:"recent_reconnects"`
	ReconnectLimit         int    `json:"reconnect_limit"`
	ReconnectWindowSeconds int64  `json:"reconnect_window_seconds"`
	HasPing                bool   `json:"-"`
	HasSessionTime         bool   `json:"-"`
}

// SessionInfo returns a read-only snapshot of active session details and reconnect window counts.
func (p *Proxy) SessionInfo() SessionInfo {
	var info SessionInfo
	var activeXUID string
	if s := p.activeSession(); s != nil {
		if s.client != nil {
			identity := s.client.IdentityData()
			info.Player = identity.DisplayName
			activeXUID = identity.XUID
		}
		info.TargetName = s.target.Name
		if lat, ok := s.measuredLatency(); ok {
			info.PingMs = lat.Milliseconds()
			info.HasPing = true
		}
		if !s.startedAt.IsZero() {
			info.SessionSeconds = int64(time.Since(s.startedAt).Seconds())
			info.HasSessionTime = true
		}
	}

	p.mu.RLock()
	limit := p.maxReconnects
	if limit <= 0 {
		limit = maxAutoReconnects
	}
	now := time.Now()
	maxRecent := 0
	var newest time.Time
	for xuid, times := range p.reconnects {
		if activeXUID != "" && activeXUID != xuid {
			continue
		}
		recent := 0
		var latest time.Time
		for _, t := range times {
			if now.Sub(t) < autoReconnectWindow {
				recent++
				if t.After(latest) {
					latest = t
				}
			}
		}
		if latest.After(newest) {
			newest = latest
			maxRecent = recent
		}
	}
	p.mu.RUnlock()

	info.RecentReconnects = maxRecent
	info.ReconnectLimit = limit
	info.ReconnectWindowSeconds = int64(autoReconnectWindow.Seconds())
	return info
}
