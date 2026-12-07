# Brief: what else can mcproxy do that actually works? (2026-12-08)

You are brainstorming new features for mcproxy, a Go man-in-the-middle proxy for Minecraft Bedrock 1.26.66 (protocol 2225, gophertunnel-style). READ-ONLY: do not edit files.

## Facts you must respect
- The user plays on a **Realm they do not own** (no cheats, no addons, no operator). The client is Bedrock on MuMu (Android emulator) and connects through the proxy over nethernet/UDP relay. No client mods are possible: everything must be done with packets (reading server->client, injecting/rewriting either direction) plus the local web UI (World Launcher, http://127.0.0.1:8787).
- Realm movement is server-authoritative (player-position-acceptance-threshold 0.5, rewind). Measured: position spoofing for flight/speed/climb gets corrected (see memory: elytra without rockets is infeasible). Inventory is server-authoritative (ItemStackRequest); proxy packet dupes are not viable.
- The Bedrock client does not repaint chunks it already has; client-side visual changes to blocks need a reconnect.
- Things that do work: sending legitimate inputs (PlayerAuthInput) the server simulates, block break/place requests within reach, item stack requests, reading every server packet (chunks, entities, chat, inventory), injecting client-only packets (text, waypoints/markers, fake entities, particles, titles, forms).

## What already exists (do not re-propose; you may propose big upgrades of them)
Read `README.md` (Features, Chat Commands) and the file names in `internal/hack/` (mod_*.go), `internal/proxy/`, `internal/xray`, `internal/nav`, `internal/worldmap`, `internal/macro`, `internal/social`, `internal/launcher`. Short list: x-ray outlines, ESP/tracers/nametags/radar, storage/item/block ESP, chest index, autobuild (survival schematic builder with crafting/furnace/storage), diamond miner, autotunnel (debris), veinminer, treechop, autofarm, autofish, killaura/triggerbot/autoweapon/autoarmor/autototem/autopotion/autoeat, nofall, velocity, packetmove, freecam, fullbright, breadcrumbs, world map, keybinds, macros, chat log, social/friends, danger alert, lava guard, projectile guard, auto-leave, anti-afk, `.cut` (disconnect timing).

## What I want from you
1. At least 25 concrete feature ideas that **work on a Realm under the facts above**. Include quality-of-life, automation, information/intel, launcher/web UI, reliability, and **performance** (proxy CPU/latency/memory, client FPS via packet trimming e.g. entity/particle culling, chunk radius tricks). Also consider whether a remake/re-architecture is worth it.
2. For each: one line what it is, one line how it works at the packet level (name the packets), feasibility (works / probably / unknown) and effort (S/M/L).
3. Pick your **top 10** with a reason each.
4. Flag anything you think is infeasible on a Realm and why.

Limit: 1200 words. Be concrete, no fluff.
