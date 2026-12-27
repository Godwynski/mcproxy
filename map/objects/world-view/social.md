---
type: object
cluster: world-view
universe: live
status: verified
verified_date: 2026-12-25
entity: internal/social/players.go
description: Player join/leave/last-seen tracker, daily chat logger with ring buffer, and mute store
---

# Social (`internal/social`)

`internal/social` tracks online/in-range/friend/last-seen player records (`PlayerTracker`), buffers and writes daily chat logs (`RingBuffer`, `DailyLogger`), and manages muted players (`MuteStore`), wired into sessions via `internal/proxy/social.go` and exposed on `/more` via `internal/launcher/social_api.go`.

## Why this shape

Disk I/O is kept completely off the packet path: `PlayerTracker` and `DailyLogger` debounce writes in the background, and `activeTrackers` (`internal/social/players.go:47-50`) lets offline readers (`LoadPersistedPlayers`) flush a live debounced tracker for the same path before reading disk so the World Launcher never sees stale rosters.

## Shape

- `PlayerTracker`: observes `PlayerEntry` (`ActionAdd` / `ActionRemove`), tracks `Online`, `InRange`, `Friend`, `FirstSeen`, `LastSeen`, `JoinedAt`, and persists atomically (`atomic.go` / `fsutil`).
- `RingBuffer` & `DailyLogger` (`chatlog.go`): keeps recent chat in memory for the web UI and appends daily rotated log files with size caps.
- Past chat (`history.go`): `ChatDays` lists the daily logs and `SearchChat` reads them back newest first with word search and a cursor, bounded per request; served through `internal/proxy/chat_history.go` and `/api/chat/days` + `/api/chat/history`.
- `MuteStore` (`mute.go`): persists muted player names/XUIDs for client-side chat filtering.

Citations: `internal/social/players.go:15-80`, `internal/social/chatlog.go:45`, `internal/social/chatlog.go:123-127`, `internal/social/mute.go:23`, `internal/social/history.go:64-155`, `internal/proxy/chat_history.go:11-27`.

## Connected to

- **owns:** seen-players JSON, daily chat logs, mute list file
- **owned-by:** [../relay/session.md](../relay/session.md) (via `internal/proxy/social.go`) and [../modules/hack-manager.md](../modules/hack-manager.md) (`mod_social.go`, `mod_chatlog.go`)
- **joins:** [../surfaces/world-launcher.md](../surfaces/world-launcher.md) (`social_api.go`, `/more` tab)
- **looks-like-but-is-not:** `internal/hack/friends.go` (combat friend-list filter used by `KillAura` / targeting, though friend state bridges into `PlayerRecord.Friend`)

## If you change this

- **Hits:** `internal/proxy/social.go`, `internal/launcher/social_api.go`, `internal/launcher/chat_history_api.go`, `internal/proxy/chat_history.go`, `internal/hack/mod_social.go`, `internal/hack/mod_chatlog.go`, `internal/launcher/web/system.js` (System → Chat) & `home.js` (Activity chat)
- **Does not hit:** `internal/xray/`, `internal/miner/`, `internal/mcstructure/`

## Surfaces

| Surface | Role |
|---|---|
| `internal/proxy/social.go` | feeds `PlayerList` and `Text` packets from `session` |
| World Launcher (`/more` Chat & Players, `/api/social/*`) | reads players/chat; edits mutes |
| `%APPDATA%/mcproxy/` social data files | debounced atomic persistence |

## See

- Source: `internal/social/history.go`, `internal/social/players.go`, `internal/social/chatlog.go`, `internal/social/mute.go`, `internal/proxy/social.go`, `internal/launcher/social_api.go`
