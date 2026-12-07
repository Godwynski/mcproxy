# K2: Hardening Hack / Macro / Social (`harden-hack`)

## Audit of Current State & Gaps

1. **Macro deadlock (confirmed critical).** `macro.Engine.Tick` holds `e.mu` while invoking `Env` side effects (`SendChat`, `RunCommand`, `ToggleModule`, `SetModule`). Any self-affecting step (`disable`/`toggle macro`, `.panic`, `.macro stop|run|reload`) re-enters `e.mu` and deadlocks. Separately, `hack.Manager.tickLoop` holds `m.mu` across `mod.OnTick`; any module calling `Manager.Command`/`SetEnabled`/`Toggle`/`Set`/`Panic` from `OnTick` deadlocks on `m.mu`.
2. **Synchronous file I/O on packet path (confirmed).**
   - `hack.ChestIndex.OnServerPacket` -> `record()` marshals JSON and fsyncs on every `InventoryContent`/`InventorySlot`.
   - `social.PlayerTracker.ApplyPlayerList` and `EnterRange` write `social_seen.json` synchronously on every join/leave/render-range packet.
   - `hack.ChatLog.OnServerPacket` -> `social.DailyLogger.Write` opens/appends chat log files synchronously on every `packet.Text`.
   - Checked `friends.go` and `presets.go`: both write only from user commands / API calls (not on the packet path).
3. **StorageESP scan & unbounded `seen` (confirmed).** `scanBlocks` runs a synchronous 33×33×25 (27,225-block) scan inside `OnTick`, and `seen` has no distance eviction or hard cap.
4. **Macro waypoint condition disk reads (confirmed).** `macroEnv.Waypoint` calls `os.ReadFile` + `json.Unmarshal` on `waypoints.json` every tick.
5. **Macro chat XUID & env rate limit (confirmed).** `macroEnv.SendChat` leaves `packet.Text.XUID` empty (and `World.Self` lacks an `XUID` field), and `macroEnv.SendChat` does not enforce the 2s minimum chat interval independently of `Engine`.
6. **Colliding `.tmp` atomic writes (confirmed).** `internal/social/atomic.go`, `internal/hack/friends.go`, and `internal/hack/manager.go` write to fixed `path + ".tmp"` without per-path serialization, risking rename collisions under concurrent writes. Other writers (`presets.go`, `mod_chestindex.go`, `macro/parse.go`, `nav/waypoints.go`) duplicate `os.CreateTemp` logic.
7. **Social tracker enabled mid-session (confirmed).** `Manager.HandleServer` skips disabled modules, so `Social` misses initial `PlayerList` and `AddPlayer` packets until enabled, leaving `/api/players` empty.
8. **Panic stops macros (already implemented in `Manager.Panic()`).** `proxy/session.go` `panicLocked()` calls `s.hacks.Panic()`, which disables all modules and calls `mm.engine.StopAll()` even when `MacroMod` is disabled. `Manager.Command` intentionally leaves `.panic` unhandled so `session.panicLocked()` also restores proxy time/X-ray overrides; macro `cmd` steps running `.panic` dispatch directly to `Manager.Panic()` (queued post-tick when inside `OnTick`).

## Chosen Design

- **Shared `internal/fsutil` package:**
  - `WriteFileAtomic(path, data, perm)` and `WriteJSONAtomic(path, v, perm)` serialize writes per cleaned path, write to `os.CreateTemp(dir, ...)`, `Sync`, `Close`, `Rename`, and remove the temp file on any error. Used across `social`, `hack` (`manager.go`, `friends.go`, `presets.go`, `mod_chestindex.go`), `macro`, and `nav`.
  - `Debouncer` coalesces rapid mutations into a background flush after a delay (default 2s) with at most one write in flight, plus synchronous `Flush()` and `Stop()`.
- **Deadlock-free macro engine & manager post-tick queue:**
  - `macro.Engine.Tick` selects at most one action step under `e.mu`, advances the frame index and timestamps, releases `e.mu`, runs the `Env` side effect, then re-acquires `e.mu` only to record any error.
  - `hack.Manager` executes ticks via `tickOnce`, tracking the tick goroutine ID (`tickGID`). Calls to `Command`, `SetEnabled`, `Toggle`, `Set`, or `Panic` from inside `OnTick` enqueue onto a post-tick slice and execute after `m.mu.Unlock()`. External goroutines continue to run synchronously.
  - All existing exported `MacroMod` and `macro.Engine` method names/signatures remain unchanged. Added optional `MacroMod.SetWaypointStore(store *nav.WaypointStore, targetID string)` and `ChestIndex.Flush() error`, `ChatLog.Flush() error`, `Social.Flush() error`, `social.PlayerTracker.Flush() error` / `Close() error`, `social.DailyLogger.Enqueue(ChatEntry)` / `Flush() error`.
- **No packet-path file I/O:** `ChestIndex`, `social.PlayerTracker`, and `social.DailyLogger` (via `Enqueue`) mark dirty / buffer in memory and flush via `fsutil.Debouncer` (2s) with final flush on `OnDisable` and `Manager.Stop()`. `social.LoadPersistedPlayers` flushes any active dirty tracker for the same path before reading disk so offline/test callers stay consistent.
- **Amortized StorageESP:** Expanding Chebyshev-shell block scan capped at 1500 reads per tick, resuming between ticks so nearby containers appear on tick 0 while full 33×33×25 scans never stall a tick. `seen` evicts entries > `2 * range` away and enforces a hard cap of 2000 entries.
- **Macro waypoint cache:** `MacroMod` supports an injected `*nav.WaypointStore` and falls back to an mtime+size-cached `waypoints.json` checked via `os.Stat` at most once per 2s.
- **Macro chat identity & rate limit:** `World.Self.XUID` is populated from `PlayerList` (`EntityUniqueID == Self.UniqueID`) and client `packet.Text` (`TextTypeChat`), alongside `Self.Name`. `macroEnv.SendChat` populates `SourceName` and `XUID` and enforces a >= 2s minimum interval at the env level.
- **Passive social tracking:** `Manager.HandleServer` notifies disabled modules implementing an internal `passiveServerObserver` hook. `Social` tracks `PlayerList`, `AddPlayer`, `RemoveActor`, and `ChangeDimension` regardless of enabled state; `Enabled()` gates only chat/sound alerts.

## Unverified Live

- Live Bedrock 1.26.66 Realm acceptance of proxy-injected macro chat with `XUID` populated from `PlayerList` / prior client chat (no live server connection run per rules).
- Real-world frame pacing under 1500-read amortized StorageESP scans on a populated Realm.
