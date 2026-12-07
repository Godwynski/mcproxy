# Example Bedrock Capabilities Implementation Plan

**Goal.** Play Example Realm in Survival through the existing MuMu launcher, with a searchable in-game menu for private visuals, navigation, and optional owner-approved gameplay abilities. Ship the features in independently testable batches.

**Architecture.** Keep the Go proxy and MuMu bridge as the connection and client-display layer. Use a separate Bedrock behavior pack for gameplay that must be accepted by the Realm. Maintain one owner-reviewed integration point for shared menu and session changes.

**Target.** The workspace's tested client is Bedrock 26.66 on MuMu Android, protocol 2225. The current build uses Go 1.27.4 and the pinned gophertunnel fork in [go.mod](../../../go.mod). Use the user's own disposable world or Bedrock Dedicated Server for feature development, then verify the applicable live path separately.

**References for agents.** Read this document and [the existing connection runbook](../../../PLAN.md). Use the workspace's mandatory-testing rules. Execute only the assigned ticket, with a failing behavioral test before the production change. A handoff should include changed files, exact test counts, reproduction steps, and any result that still needs testing in Minecraft.

## What is already working

| Capability | Repository evidence | Verification status |
| --- | --- | --- |
| MuMu → Windows proxy → Example Realm | [Proxy startup](../../../cmd/proxy/main.go), [NetherNet](../../../internal/proxy/nethernet.go), [upstream target](../../../internal/proxy/target.go) | Actual Realm join and spawn verified in prior work. The downstream bridge carries both TCP signaling and UDP gameplay. |
| Realm list, select, and launch | [World Launcher](../../../internal/launcher/server.go), [directory](../../../internal/proxy/directory.go), [MuMu bridge](../../../internal/launcher/mumu.go) | Actual Example launched from the web UI. Realm selection takes effect on the next join. |
| Local world launch | [MuMu world discovery](../../../internal/launcher/mumu.go) | Shared saves can appear in the launcher. Minecraft's native Worlds screen is the entry point for app-private saves. A local world opened this way does not route through the Go proxy. |
| X-ray | [Chunk filter](../../../internal/xray/xray.go) and [session](../../../internal/proxy/session.go) | Live on and off verified. It shows ores by rendering selected filler as glass. It needs hashed block IDs and terrain already delivered to the client. |
| `.mods` and per-client coordinates | [World Mods](../../../internal/proxy/mods.go) and [integration tests](../../../internal/proxy/mods_test.go) | Staged as `proxy-next.exe` while the existing proxy had an active Realm session. Protocol-level tests cover form submission, cancellation, stale replies, upstream forms, and restoring the Realm's coordinate preference. Actual MuMu menu still needs a smoke test on the staged build. |
| Survival Fly, NoFall, and hostile-mob aura | Proposed Realm add-on | Feasibility varies by feature. See the capability map and tickets D–E. |

Last recorded full run for the staged build had **47 top-level Go tests and 31 subtests passing**, with zero failures or skipped tests. Build, vet, and module verification passed in that run. Rerun on the handoff copy. This directory had no Git metadata during inspection. Give agents a clean source copy or a deliberately initialized repository. Omit `token.json`, private configuration, logs, session captures, and device keys from handoffs.

## What the reference products teach us

- **Wurst** provides a useful UI model. Its module list shows what is active, categories organize controls, and Navigator provides one search across modules and commands. Use the feature names as research references and design an original Bedrock menu. [Wurst categories](https://wurst.wiki/categories) · [Navigator](https://wurst.wiki/navigator) · [HackList](https://wurst.wiki/hacklist)
- **Lunar Proxy for Bedrock** is the closest architectural comparison. It advertises Realm selection, in-game controls, chat shortcuts, per-module settings, and saved configurations. Its public catalog documents product claims. Example's compatibility needs separate evidence. [Lunar Proxy](https://lunarproxy.net/) · [Lunar module catalog](https://lunarproxy.net/modules)
- **Onix and Flarial** show the difference a native Bedrock client can make for camera, input, overlays, and rendering performance. The Go proxy sees traffic and can send compatible UI and visual messages. It has no access to the stock MuMu client's renderer, frame timing, or local keybinds. [Onix feature list](https://onixclient.com/FaQ/index) · [Flarial project](https://github.com/flarialmc/dll-oss)
- **Bedrock's authority matters.** The client predicts movement and the server validates it. Visible terrain data, movement input, and inventory updates can power displays. A visual change alone cannot grant valid flight, edit the Realm's inventory, or cancel server damage. [Mojang movement reference](https://mojang.github.io/bedrock-protocol-docs/guides/player-movement-overview/)

## Capability map

**Proxy** means it can use the existing network path with an unchanged Realm. **Add-on** means a behavior or resource pack in an authorized world. **Experiment** requires a small proof on the target version before implementation. **Client** means a client-side graphics or input feature best left to supported settings or an optional resource pack.

| Wurst or Bedrock feature family | Example version | Path and limit |
| --- | --- | --- |
| ClickGUI, Navigator, categories, favorites | Keep `.mods` for touch interaction. Add categories, favorites, and browser search over the same module metadata. | **Proxy.** Start with native Bedrock forms. An always-visible ClickGUI overlay is a separate experiment. |
| HackList, TabGUI, panic | Enabled module summary, small optional status line, and a quick disable action. | **Proxy.** `.panic` restores display overrides immediately. Realm abilities require their own server-side disable action until an authenticated integration exists. |
| Configs, keybinds, per-world setups | Profiles scoped to a world or stable Realm ID, manual preview/apply, fast chat shortcuts. | **Proxy.** Native global keys are a **Client** feature. Defaults should be predictable across reconnects. |
| X-ray, ore search, cave highlighting | Ore presets plus selected ores, with the current glass replacement as the baseline. | **Proxy.** Uses delivered chunks. Preserve unsupported palettes and keep ore filtering consistent with block updates. Collision and mining timing matter. |
| Fullbright, night vision, low-light visibility | Try a reversible client-only night-vision display. Keep genuine potion effects intact. | **Experiment.** Fullbright is a renderer feature. The effect-based result needs visual verification in MuMu, including the active graphics mode. |
| NoWeather, local time, AntiBlind | Per-client clear skies and daylight, with “Use world default.” Evaluate masking selected effects separately. | **Proxy / Experiment.** Preserve latest upstream visual state. The Realm's sky, mobs, effects, and damage remain authoritative. |
| NoFog, water clarity, shaders, lighting presets | Optional client resource pack or supported graphics settings. | **Client / Add-on.** Stable `@minecraft/server-graphics` controls environmental properties for Vibrant Visuals. It is a separate environment tool from marker rendering. |
| Coordinates, direction, speed, ping, dimension | Native coordinates plus optional actionbar for heading, speed, dimension, and proxy-to-upstream latency. | **Proxy.** Track `PlayerAuthInput`; distinguish predicted values from confirmed corrections. Label latency as measured. |
| Waypoints, death coordinates, portals | Save manual waypoints, show bearing and distance, and record last in-world death location. | **Proxy.** Start with text/actionbar, split by Realm and dimension. Rendered markers can follow the documented locator-bar API in an **Add-on** or a version-specific **Experiment**. |
| Minimap, chunk map, NewChunks | Browser map of visited data, chunk boundaries, and first-seen timestamps. | **Proxy.** “First seen by this proxy” carries a different meaning from freshly generated terrain. Bound memory and persist only when enabled. |
| MobESP, ItemESP, chest or portal clues | Local panel for nearby hostile mobs, dropped items, and recognized blocks. | **Proxy / Experiment.** Consume only received entities or chunk data, expire on removal or unload, and clear on dimension change. Locations and container contents have different data availability. |
| PlayerESP, tracers, 3D markers | Opt-in locator markers for players in the owner-approved world. | **Add-on / Experiment.** Respect visibility settings. In-game 3D lines and through-wall rendering need separate evidence. |
| Freelook, Freecam, camera distance | Try a bounded observer camera with the player's Survival body stationary. | **Experiment.** Official free camera supports camera positioning. Keep it within loaded terrain and prove camera/input restoration. It does not implement physical flight. |
| Zoom, crosshair, HUD layout, FPS | Use tested graphics options or a compatible optional resource pack for presentation. | **Client.** The proxy cannot measure actual FPS or move the stock HUD by reading gameplay packets. |
| AutoSprint, ToggleSneak, SafeWalk | Prefer stock toggle settings. Investigate an explicitly enabled safety aid after controls are understood. | **Client / Experiment.** Leave normal gameplay input intact in the first release. |
| Fly, Jetpack, glide, movement speed | Offer vanilla Elytra first. Explore owner-granted Survival hover and a bounded lift or glide ability. | **Add-on / Experiment.** Verify `mayfly` on a scratch copy. Education documents it, and ordinary Bedrock Realms support is unconfirmed here. |
| NoFall, SafeFall | Opt-in fall-only immunity, with Slow Falling as a distinct alternative. | **Add-on.** A stable before-hurt event can cancel a matching fall event. Keep mob, burn, lava, explosion, and void damage unchanged. |
| KillAura, AimAssist, TriggerBot | First ship opt-in hostile-mob aura in the owner's world. Aim assistance may use documented creator settings later. | **Add-on.** Start with one nearby visible hostile mob, fixed damage and cooldown, no player or pet targets. |
| AutoArmor, AutoTotem, AutoEat, restock, sorting | Begin with gear, hunger, and inventory alerts. Investigate explicit owner-enabled helpers afterward. | **Proxy** for displays. **Add-on** for authorized inventory changes, actual item consumption, and explicit consent. |
| Item, potion, armor, and shulker HUD | Durability, effect timers, warnings, and previews of items whose data the client already has. | **Proxy / Client.** Treat the received inventory as authoritative for display. Wait for confirmed updates and mark missing item data as unknown. |
| AutoTool, VeinMiner, TreeBot, crop helpers | Tool suggestion first. Offer bounded crop replanting or a vein-mining tool in a later add-on. | **Proxy** for suggestions. **Add-on** for changes with wear, item cost, drops, protection rules, and batch limits. |
| AutoFish, AutoFarm, AutoLibrarian | Start with bite alerts, crop readiness, and trade summaries where observable. Consider dedicated owner-approved farm tools separately. | **Proxy / Add-on.** Passive alerts require a reliable update in the observed data. Actual interactions need an authorized mechanism and an obvious off switch. |
| AutoBuild, templates, schematic overlay | Preview structure placement and material counts. Add confirmable placement in an owner-authorized build area. | **Add-on / Experiment.** Visual preview first, then separately test an actual placement transaction where authorized. |
| Pathfinding, Follow, autowalk | Start with waypoint bearings and a route preview for explored terrain. | **Proxy** for route hints. A navigation preview can be incomplete. Automated movement is a separate experiment and must yield immediately to user input. |
| NoHurtcam, overlay cleanup, scoreboard display | Readable displays and optional reduction of local visual clutter. | **Proxy / Client.** Prefer stock accessibility controls where suitable and preserve upstream display state. |
| Chat shortcuts, local timestamps, anti-spam | Local command help, history, and opt-in filtering, with unchanged normal chat when disabled. | **Proxy.** Preserve moderation, commands, and message ownership. |
| Event history, Replay, screenshots | Start with local bookmarks and a brief session timeline. Use client capture for video. | **Proxy / Client.** Make capture explicit, bound retention, and avoid recording public chat, player identifiers, or raw network traffic by default. A packet timeline is not full replay. |
| AutoReconnect, saved servers, world management | Manual reconnect first, saved targets, official world launch, and clear bridge diagnostics. | **Proxy / Launcher.** A reconnect should respect deliberate disconnects, Realm changes, and sign-in errors. |
| Custom packs, skins, capes | Organize user-supplied compatible packs and link to supported Minecraft appearance workflows. | **Launcher / Client.** Keep pack imports explicit and honor the world's required packs and Minecraft's entitlement checks. |
| Local saves, backups, imported add-ons | List only accessible save directories, open app-private worlds in Minecraft, guide official copy/import workflows. | **Launcher / Minecraft UI.** Treat world replacement, experiment flags, cheats, and backup restores as owner decisions. |
| Privilege, inventory, or economy abuse and anti-cheat evasion | Use documented owner permissions and normal Bedrock gameplay APIs for this project. | Exclude privilege escalation, crashes, duplication, unauthorized access, public-target testing, and bypass work from agent tickets. |

The stable creator APIs support a number of these ideas, while some catalog items depend on native rendering or behavior specific to a target. [Stable Script API release notes](https://learn.microsoft.com/en-us/minecraft/creator/documents/update1.26.10?view=minecraft-bedrock-stable) · [Graphics and UI module release notes](https://learn.microsoft.com/en-us/minecraft/creator/documents/update1.26.50?view=minecraft-bedrock-stable) · [Resource packs](https://learn.microsoft.com/minecraft/creator/documents/resourcepack) · [Camera rendering distance](https://learn.microsoft.com/en-us/minecraft/creator/documents/CameraSystem/CameraCommandIntroduction?view=minecraft-bedrock-stable)

## Agent tickets and dependencies

| Ticket | Owner | Can start after | Deliverable |
| --- | --- | --- | --- |
| **A. Connection baseline and module controls** | Main integrator | Now | Verified staged build, shared menu, profile rules, and rollback. |
| **B. Visibility** | Go visuals agent | Now for filter tests, A for menu integration | Ore presets first, then one verified lighting or weather control. |
| **C. Navigation and status** | Go state agent | Now for state tests, A for menu integration | Heading, latency, waypoints, last death, and a bounded entity index. |
| **D. Realm Survival add-on** | Bedrock Script API agent | Now, using a disposable world | Installable add-on with NoFall and hostile-mob aura. |
| **E. Survival flight and camera experiments** | Bedrock compatibility agent | Now for flight/camera proofs, D for any pack feature | Versioned result matrix, with a viable alternative when an option fails. |
| **F. World Launcher** | Launcher agent | Now for diagnostics and world flows, A for module search | Bridge health, target capabilities, profile search, and reliable world opening. |
| **G. Release validation** | Main integrator | A and any included feature tickets | Reproducible build, checked MuMu/Realm flow, and reversible rollout. |

For parallel work, assign B the `internal/xray/` tree, C a new `internal/nav/` package, D the add-on directory, E a short compatibility report, and F `internal/launcher/`. Let A own `internal/proxy/session.go`, `mods.go`, and the relay entry points. B and C hand their tested package API to A for wiring. Each worker uses a separate source copy or checkout and delivers a bounded diff. The production proxy, Xbox token, the live Realm, and the MuMu instance are shared resources. Assign live testing to one integrator at a time.

### A. Connection baseline and module controls

**Files.** `internal/proxy/mods.go`, `mods_test.go`, `session.go`, `relay.go`, and focused profile code in `internal/config/` only if persistence is ready.

- [ ] Record current `go test` counts, protocol, and reachable transport. Once there is no active player, swap the staged binary in using the documented launcher flags and keep the previous executable available for rollback. Verify actual join, Survival, `.mods`, both X-ray states, both coordinate states, and a clean rejoin. Capture menu evidence without logins, chat, or private player details.
- [ ] Add integration tests for category navigation, a stale form response, unsupported modules, profile separation, and `.panic` while an upstream form is pending. Ordinary slash commands and chat should still reach their existing destination. Check unauthenticated sessions, unrelated targets, and malformed profile input.
- [ ] Keep a small module list with stable identifier, category, current state, availability, and reason. Use it in the existing Bedrock form path. Keep session state separate from saved preferences and make copying a profile between worlds explicit.
- [ ] Bind private Realm features to a stable Realm ID. Confirm how the signed-in upstream identity relates to the authenticated local client before exposing Realm-specific state. A missing identity or target mismatch should disable private modules and preserve a plain join where available.
- [ ] Expose `.mods`, `.xray`, and `.panic` as documented local commands. Restore only local overrides on proxy panic. Keep an explicit, visible route to the pack's separate Reset Abilities action.

### B. Visibility

**Files.** `internal/xray/xray.go` and `xray_test.go`; submit proposed hooks and behavioral tests for A's proxy integration.

- [ ] Write tests for starter presets **All ores**, **Overworld**, and **Nether**. Include a selected ore, an unselected ore, custom blocks, a malformed palette, multiple storage layers, request-mode subchunks, and block updates while X-ray is active.
- [ ] Implement the same selection in chunk and block-update processing. Preserve cached raw data for restoration. Validate water, chests, doors, and supported ore variants. Show the glass mining timing limitation in the X-ray control.
- [ ] Test repeated toggles and dimension changes, then measure chunk redraw during exploration in the disposable world. Use a bounded cache and report its peak, along with any parse failures or visible stalls.
- [ ] Prototype local daylight and clear weather separately from X-ray. Record upstream visual updates while overridden, restore the newest state on disable, and leave unrelated effects intact. Prove that client-only night vision can coexist with a genuine Night Vision effect before enabling it by default.

### C. Navigation and status

**Files.** New `internal/nav/state.go`, `waypoints.go`, and adjacent tests. Send A the API for reading snapshots and display text.

- [ ] Test negative coordinates, a dimension transition, a teleport correction, death followed by respawn, an unavailable upstream latency value, and removed or unloaded entity IDs. Confirm state from one join does not appear in another.
- [ ] Track position, view direction, dimension, and last death. Show direction and distance to a selected waypoint only in the matching dimension. If including Nether conversion, use the vanilla Overworld/Nether mapping and keep End coordinates separate.
- [ ] Save only explicitly created waypoints, with a bounded count, labels, and storage scoped by stable world or Realm ID. Keep death coordinates and other session-derived data ephemeral by default.
- [ ] Measure a bounded entity index on a busy fixture. Prefer nearest-hostile counts and distances first. Give locator-bar markers and any map overlay their own proof and use “visited area” labels where terrain coverage is incomplete. [Bedrock locator-bar waypoint API](https://learn.microsoft.com/en-us/minecraft/creator/scriptapi/minecraft/server/waypoint?view=minecraft-bedrock-stable)

### D. Realm Survival add-on

**Files.** New `addons/example-survival/` with `manifest.json`, a script entry point, policy module, behavior tests, and an import/rollback README. Deliver a reproducible `.mcpack` build. A starting candidate is stable `@minecraft/server` 2.10.0 with stable `@minecraft/server-ui` 2.2.0 if a form is needed. Confirm availability on the actual target before pinning.

- [ ] Build a minimal pack that loads into a disposable Bedrock Survival world with an ordinary member and an operator. Verify which permission check works on Realm and dedicated-server settings. Make gameplay features opt-in and start disabled on join. Use a namespaced pack-owned menu entry, a stable player identity, and a reset action.
- [ ] Test NoFall with real fall damage applied to an opted-in Survival player, another player, and a nonplayer entity. Validate that mob, lava, fire, explosion, and void damage still happen. Use stable `world.beforeEvents.entityHurt` and cancel only matching fall events. A test must show that ordinary falling damage resumes after disable and after rejoin. [EntityHurtBeforeEvent](https://learn.microsoft.com/en-us/minecraft/creator/scriptapi/minecraft/server/entityhurtbeforeevent?view=minecraft-bedrock-stable) · [Stable release](https://learn.microsoft.com/en-us/minecraft/creator/documents/update1.26.10?view=minecraft-bedrock-stable)
- [ ] Build an opt-in hostile-mob aura. Proposed first fixture uses one closest visible approved mob within **3 blocks**, a **10-tick** cooldown, and **2 HP** fixed damage. Treat these numbers as balance starting points. Test exactly at the boundary, behind a wall, out of range, invalid/despawned entity, multiple eligible mobs, unauthorized users, players, villagers, and pets. Be explicit about kill attribution, armor and enchantment parity, and resulting drops before changing balance. [Entity damage API](https://learn.microsoft.com/en-us/minecraft/creator/scriptapi/minecraft/server/entity?view=minecraft-bedrock-stable) · [Entity query options](https://learn.microsoft.com/en-us/minecraft/creator/scriptapi/minecraft/server/entityqueryoptions?view=minecraft-bedrock-stable)
- [ ] Limit scanning to enabled participants. Revoke abilities on logout, permission loss, or reset, and verify cleanup after respawn and dimension changes. Keep gameplay switch handling inside the pack until the integration can authenticate the intended player and verify server acceptance.
- [ ] Install and exercise the package in a scratch world, then record the exact client version, required flags, runtime logs, and achievement warning shown in World Settings. Use Bedrock GameTest on a disposable copy if the test requires experiments. Keep the shipped module on stable APIs. [Script versioning](https://learn.microsoft.com/en-us/minecraft/creator/documents/scripting/versioning?view=minecraft-bedrock-stable) · [Pack manifest](https://learn.microsoft.com/en-us/minecraft/creator/reference/content/addonsreference/packmanifest?view=minecraft-bedrock-stable) · [Add-on activation](https://help.minecraft.net/hc/en-us/articles/24120525083533-How-to-activate-Minecraft-Add-On)

### E. Survival flight and camera experiments

**Files.** Write results to a short compatibility report alongside this plan. Extend D or A only after the integrator picks a proven option.

- [ ] Establish the baseline with Elytra in Survival. Confirm what `/help ability` exposes on a disposable retail world and whether an equivalent test Realm slot offers Education settings. If `mayfly` exists, test grant, revoke, double-jump, landing, reconnect, death, dimension change, and an ordinary player. Verify the server still reports Survival and the normal inventory remains intact. Classify an absent command as unsupported for that environment. [Vanilla Elytra](https://www.minecraft.net/en-us/article/taking-inventory--elytra) · [Education ability documentation](https://edusupport.minecraft.net/hc/en-us/articles/360047555451-Essential-Commands)
- [ ] If native hover is unavailable, test an approved add-on movement ability with a distinct name such as **Glide** or **Lift**, using stable mechanics on the disposable world. Require predictable landing, a defined altitude/range bound, and a clear cancel control. Publish observed behavior before proposing it for Example.
- [ ] Separately test free-camera behavior near the player's body. Verify rendering limits and camera restoration on menu close, damage, death, dimension change, disconnect, and panic. Do not use successful camera movement as evidence for Survival flight. [Bedrock Free Camera preset](https://learn.microsoft.com/en-us/minecraft/creator/documents/camerasystem/camerapresetfree?view=minecraft-bedrock-stable)

### F. World Launcher

**Files.** `internal/launcher/server.go`, `mumu.go`, associated tests, and `internal/launcher/web/`.

- [ ] Test Android bridge missing versus healthy, a stale Realm selection, expired or closed Realm, app-private local save, legitimate external save, invalid world ID, and cross-origin write rejection.
- [ ] Display the active target and evaluated features. Provide a searchable module catalog and a link to the current in-game menu command. Direct private saves to Minecraft's native Worlds tab. Keep profiles associated with target IDs and avoid listing sensitive account metadata.
- [ ] Keep the listener on loopback, retain exact Host and Origin checks, and validate all launcher actions. Use known Bedrock deep links with encoded identifiers. Test a recovery path after emulator restart without interrupting someone else's join. [Bedrock deep links](https://learn.microsoft.com/en-us/minecraft/creator/reference/content/deep-links?view=minecraft-bedrock-stable)

### G. Release validation and rollback

- [ ] Run `go test -json -count=1 ./...`, `go vet ./...`, `go build ./...`, and `go mod verify`. If shipping the add-on, also run its full behavioral suite and typecheck. Summarize exact passes, failures, and skips plus any untested platform path.
- [ ] Smoke-test the real MuMu path on a disposable server or test Realm slot. Cover a fresh join, normal chat, dimensions as relevant, feature toggle and reset, rejoin, and events that can desynchronize terrain, HUD, or gameplay state. Verify an ordinary second player experiences the expected vanilla behavior. Keep the existing proxy executable ready for rollback.
- [ ] If the owner chooses to deploy pack features, first verify a downloadable Realm backup and its corresponding world slot. Record pack versions and the achievement eligibility shown in the test copy. Use an empty slot for staging where available, then obtain the owner's choice before changing the live world, enabling cheats or experiments, or changing achievement eligibility.
- [ ] Document how to turn off the individual feature and deactivate the pack. A Realm backup restore reverts gameplay progress to the backup time, so reserve that option for the owner's decision. [Minecraft Realm management](https://help.minecraft.net/hc/en-us/articles/20686901046669-Manage-Your-Minecraft-Bedrock-Edition-Realm) · [Restore a Realm backup](https://help.minecraft.net/hc/en-us/articles/20687461045645-Restore-an-Automatic-Backup-of-Your-Minecraft-Bedrock-Edition-Realm-World)

## First handoff batch

Give **A** to the integrator first. Give **B** and **D** to separate agents in parallel for ore presets and the Survival add-on. Give **E** to a compatibility researcher if available, with one decision to return early on whether real Survival hover is available. Keep **C** and **F** next in queue unless another independent worker is available. Publish feature status as **code tested**, **MuMu verified**, or **Realm verified** so the next agent can see exactly what remains.
