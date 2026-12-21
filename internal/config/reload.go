package config

import (
	"context"
	"maps"
	"os"
	"slices"
	"time"
)

// ReloadEvent describes the result of a config hot-reload poll.
type ReloadEvent struct {
	Config       Config
	Applied      []string
	NeedsRestart []string
	Err          error
}

// Diff compares two configs and returns which hot-reloadable fields changed (applied)
// and which restart-only fields changed (needsRestart).
func Diff(prev, next Config) (applied, needsRestart []string) {
	if !maps.Equal(prev.Aliases, next.Aliases) {
		applied = append(applied, "aliases")
	}
	if !maps.Equal(prev.AutoPresets, next.AutoPresets) {
		applied = append(applied, "auto_presets")
	}
	if prev.ListenAddr != next.ListenAddr {
		needsRestart = append(needsRestart, "listen_addr")
	}
	if prev.ListenTransport != next.ListenTransport {
		needsRestart = append(needsRestart, "listen_transport")
	}
	if prev.RemoteAddr != next.RemoteAddr {
		needsRestart = append(needsRestart, "remote_addr")
	}
	if prev.RemoteTransport != next.RemoteTransport {
		needsRestart = append(needsRestart, "remote_transport")
	}
	if prev.Realm != next.Realm {
		needsRestart = append(needsRestart, "realm")
	}
	if prev.TokenCache != next.TokenCache {
		needsRestart = append(needsRestart, "token_cache")
	}
	if !slices.Equal(prev.Targets, next.Targets) {
		needsRestart = append(needsRestart, "targets")
	}
	if prev.HotReload != next.HotReload {
		needsRestart = append(needsRestart, "hot_reload")
	}
	return applied, needsRestart
}

// Watch polls path by mtime and size until ctx is cancelled, calling onReload whenever
// the file changes and produces a diff or load error.
func Watch(ctx context.Context, path string, interval time.Duration, initial Config, onReload func(ReloadEvent)) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	// No initial stat: the first poll always reloads and diffs against initial,
	// so an edit made between Load and Watch starting is not missed.
	var lastMod time.Time
	lastSize := int64(-1)
	current := initial
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			info, err := os.Stat(path)
			if err != nil {
				continue
			}
			if info.ModTime().Equal(lastMod) && info.Size() == lastSize {
				continue
			}
			lastMod = info.ModTime()
			lastSize = info.Size()
			next, err := Load(path)
			if err != nil {
				if onReload != nil {
					onReload(ReloadEvent{Err: err})
				}
				continue
			}
			applied, needsRestart := Diff(current, next)
			current = next
			if (len(applied) > 0 || len(needsRestart) > 0) && onReload != nil {
				onReload(ReloadEvent{
					Config:       next,
					Applied:      applied,
					NeedsRestart: needsRestart,
				})
			}
		}
	}
}
