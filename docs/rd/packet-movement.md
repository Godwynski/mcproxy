# Packet movement ("puppet") — 2026-11-26

Designed with Codex (gpt-6.1-sol) and Gemini 4 Neon from `packet-movement-brief.md`; both ranked the
proxy-owned puppet first (B), camera-relative keys second (C), input-only injection and SetActorMotion last.

## How it works (`internal/hack/puppet.go`)
- While a bot walks, the proxy owns the server-side position. Each client PlayerAuthInput is rewritten with
  the puppet's eye position, end-of-tick velocity as Delta, a yaw toward the path (or the block being mined),
  an analogue MoveVector that asks for exactly the acceleration needed, and fresh movement flags (Up/Down/Left/
  Right, jump, vertical/horizontal collision). Block actions, item use and acks from the client are kept; the
  user's WASD/sneak/sprint/jump flags are dropped.
- Physics: vanilla walk (speed 0.1, slipperiness 0.6, ground accel speed*0.16277136/f³, air 0.02/0.91, gravity
  0.08, drag 0.98, jump 0.42), AABB 0.6x1.8 against full cubes, Y then X then Z. Step-ups: walk into the
  block, jump when blocked (the server simulates the same collision).
- Steering (`routeGoal`): first onto the corridor centre line, then along it; brake at turns and the end.
- Client view: a CorrectPlayerMovePrediction per tick with the puppet position and the client's own rotation,
  so the camera stays wherever the user points it. Release sends one MovePlayer Reset.
- Server corrections are adopted (rewind to the corrected tick, replay the commands since) and swallowed;
  6 in 40 ticks marks the puppet failed: the miner falls back to keys (or halts), PacketMove stops.

## Users
- DiamondMiner `move packet` (now the default; `keys`/`touch` remain). The miner sees the puppet position,
  ground state and flags, so break times use the puppet's (grounded) state.
- PacketMove module: `.goto x y z` (A* through open space only, never digs, `~` relative), `.nudge
  north|south|east|west|forward|back|left|right [n]`, `.goto stop`. Refuses while the miner or Freecam moves.
- Web UI Control page (`/control`): live player state, D-pad/compass nudges, goto, miner buttons and movement
  mode, console that shows proxy replies (`/api/feed`) and sends `/commands` and chat to the server.

## Live results (local BDS 1.26.66.1, `server-authoritative-movement-strict=false`, threshold 0.5)
| Test | Result |
|---|---|
| `scripts/packettest.sh`: 4 nudges + 2 gotos around a wall | server position = puppet within 0.03; **0 corrections** |
| Miner 60 s, packet mode | 15 diamonds, 0 corrections, 0 watchdog stalls |
| Miner 60 s while spamming camera swipes, W and jump on the emulator | 19 diamonds, 0 corrections, 0 stalls |
| Browser `/time set day` | first build kicked the player (empty CommandRequest.Version); the client sends `"latest"`, fixed |

## Not yet verified
- A Realm, and `server-authoritative-movement-strict=true`.
- Knockback while walking (SetActorMotion is adopted but untested live), ladders/water/slabs (treated as
  air or full cubes), soul sand/ice (fixed slipperiness 0.6), Speed/Slowness effects (fixed speed 0.1).
