# R&D: Social & Realm Tools (`social`)

## Current state
- `internal/hack/manager.go` dispatches server->client packets to every enabled module via `OnServerPacket(ctx, w, pk) (out, drop)` after updating `World.ObserveServer(pk)`. Returning `drop=true` swallows the packet before it reaches the client.
- `internal/hack/mod_killaura.go` already defines a package-level `Friends` map (`map[string]bool`, lowercase keys) and `IsFriend(name string) bool`.
- `Manager.NewManager` passes the data directory to modules implementing `setConfigDir(string)` (pattern used by `ChestIndex` in `mod_chestindex.go`).
- `DangerAlert` (`mod_dangeralert.go`) sends client-side alert sounds with `packet.PlaySound{SoundName: "note.pling", BypassListenerRangeCheck: true, LoopCount: -1}`.
- In this vendored gophertunnel (Bedrock 1.26.66 / protocol 2225):
  - `packet.PlayerList` carries `Entries []protocol.PlayerListEntry`, where each entry has `ActionType byte` (`protocol.PlayerListActionAdd` = 0, `protocol.PlayerListActionRemove` = 1), `UUID`, `EntityUniqueID`, `Username`, and `XUID`.
  - `packet.AddPlayer` (`Username`, `AbilityData.EntityUniqueID`) and `packet.RemoveActor` (`EntityUniqueID`) mark players entering and leaving render range.
  - `packet.Text` carries `TextType` (`TextTypeRaw`, `TextTypeChat`, `TextTypeTranslation`, `TextTypeSystem`, `TextTypeWhisper`, `TextTypeAnnouncement`, `TextTypeObject*`, plus ephemeral HUD types `TextTypePopup`, `TextTypeJukeboxPopup`, `TextTypeTip`), `SourceName`, `Message`, `Parameters`, `XUID`.
- `internal/launcher/server.go` exposes `/api/command` via a `hackController` interface implemented by `*proxy.Proxy` in `internal/proxy/relay.go`, with strict loopback `Host` and `Origin` checks and a `default-src 'self'` CSP.

## Gaps found
- No tracking of Realm-wide online players (`PlayerList`) or persisted last-seen history across sessions.
- No join/leave/render-range alerts or `.players` / `.seen <name>` commands.
- No chat/system log file writer with daily rotation and size cap, no client-side player/word mute, and no recent-chat ring buffer.
- No launcher endpoints or web UI for viewing online/last-seen players, reading live chat, or sending chat as the player.

## Design
- **`internal/social`**: shared, thread-safe core (standard library only, injectable `now func() time.Time` clock):
  - `PlayerTracker`: diffs `PlayerList` add/remove by UUID (suppressing duplicate adds, unknown removes, and self), tracks render-range presence by `EntityUniqueID`, persists `social_seen.json` atomically (`tmp` + rename).
  - `DailyLogger`: writes single-line timestamped records to `<dataDir>/logs/chat/YYYY-MM-DD.log`, rotating at midnight using the injected clock and enforcing a per-day byte cap (default 10 MiB) so disk usage stays bounded.
  - `RingBuffer`: bounded 300-entry chat ring buffer with monotonic sequence numbers for `since=N` polling.
  - `MuteStore`: case-insensitive player mute set persisted atomically to `social_mutes.json`, plus case-insensitive `muted_words` matching with Bedrock `§` formatting stripped.
- **`internal/hack/mod_social.go`** (`social`): registers via `init()`, hooks `PlayerList`/`AddPlayer`/`RemoveActor`/`ChangeDimension`, highlights `IsFriend(name)` alerts, optional `PlaySound`, settings `alert_joins`, `alert_leaves`, `alert_range`, `sound`, and commands `.players` and `.seen <name>`.
- **`internal/hack/mod_chatlog.go`** (`chatlog`): registers via `init()`, logs chat/system `packet.Text` (skipping ephemeral Popup/Tip HUD ticks), drops muted messages before reaching the client while still logging them with `[muted]`, adds `muted_words` string setting and `.mute` / `.unmute` commands.
- **`internal/proxy/social.go`**: adds `SocialPlayers`, `SocialChat`, and `SendChat` on `*Proxy` (matching `RunCommand` session lookup, no edits to `relay.go` or `session.go`).
- **`internal/launcher/social_api.go` + `server.go` + `web/social.html` + `web/social.js`**: adds `GET /api/players`, `GET /api/chat?since=N`, and `POST /api/chat/send` (rejecting empty or >256-char messages), plus a self-contained CSP-compliant social page.

## Unverified live
- Whether Realms always populate `SourceName` on `TextTypeChat` vs embedding player names inside `TextTypeTranslation` or `TextTypeRaw`.
- Live acceptance of proxy-injected `packet.Text{TextType: TextTypeChat}` by Bedrock Realms 1.26.66 (fields `SourceName`, `XUID`, `Message`).
- Audibility of `PlaySound` `"note.pling"` on Bedrock 1.26.66 Android client.
