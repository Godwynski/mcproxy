# Elytra flight without altered packets — 2026-12-23

How `.efly` flies, measured on the local BDS 1.26.70. Code: `internal/hack/glide.go`, `mod_elytra_pilot.go`, `mod_elytra_land.go`, `mod_elytra.go`.

## Why the old autopilot stuttered

It overwrote pitch and yaw in the player's own input. The game had already moved along its own look, so the
server simulated another path and sent a correction about 1.4 times a second. More rockets or a faster timer
made it worse.

Now the proxy owns the flight (the puppet, see [packet-movement.md](packet-movement.md)): it simulates the same
glide as the server, sends the input that belongs to it, and shows the game the result every tick with the
player's own camera angle.

## The glide, exact to 4 decimals

Per tick, with pitch p (down is positive), look vector `l`, velocity `v`, `g` = 0.08:

1. `v.y += g * (0.75 cos²p - 1)`
2. Sinking (`v.y < 0`): `d = v.y * -0.1 * cos²p`; `v.y += d`, and `d` along the horizontal look.
3. Nose up: `d = |horizontal v| * sin(up) * 0.04`; `v.y += 3.2 d`, minus `d` along the horizontal look.
4. The horizontal velocity turns 10% toward the look.
5. A burning rocket: `v = v/2 + 0.85 l`, for 20-31 ticks (its metadata names its owner, actor event 25 ends it).
6. `v *= (0.99, 0.98, 0.99)`; `position += v`.

- Slow Falling makes `g` 0.01, also while rising: flying takes 8 times as long, so `.efly` refuses to start.
- The elytra opens 2 or more ticks after the jump (the pilot waits 3). A second `StartGliding` closes it again.
- The tests replay two recorded flights: `internal/hack/testdata/elytra_flight.txt` and `elytra_slow_falling.txt`.

## Flying without rockets

Diving trades height for speed and pulling up trades it back with a small gain, so a "wave" of dives and climbs
flies until the elytra is worn out. Cruising is about 26 blocks/s.

- Lowest start without a rocket: 30 blocks of height in simulation when it already glides, 38 from a standing jump.
- From flat ground without a rocket the pilot builds a tower first (`mod_elytra_tower.go`): 48 blocks above the
  highest land in the next 160 blocks, 8° to either side included. In simulation 46 or more never failed on flat or
  hilly land; measured from the feet instead, 45 failed half the time among hills.
- Rough land, simulated 2026-12-23: 2,000 flights of 1,500 blocks from random places over hills, steep mountains
  (68 blocks from valley to peak), peaks (92) and cliffs (40), half with rockets and half without: all arrived
  unhurt, 4 to 8 blocks off on average, 28 at most. Before that about 1 in 13 went wrong. What it took:
  - A pull-up below 0.9 blocks per tick only sinks: near the land the dive goes on until the speed is there.
  - The floor of a dive is the land that the pull-up itself passes (72 blocks), not the peak behind it.
  - The climb on rockets looks for a heading without a wall, and turns on the ground before it jumps.
  - Braking to land starts 20 ticks ahead. The spot has no wall or cliff within 12 blocks, and the circle comes
    down slowly until it is over the spot.
  - Waiting for a destination to load in tight circles costs all speed: it flies past and comes back.
- Choosing a place to land can take 14,000 columns. Read block by block that held the input up for 0.2 s; the sky is
  skipped by sub-chunk now (`mod_elytra_land.go`), 8 ms.
- Turning around costs about 10 blocks per 180°, so the pilot turns at the top of a wave.
- Wear is one use per 20 ticks: 7 minutes for a new elytra, 28 with Unbreaking III. The server reports it with
  `PlayerArmourDamage` (total damage, slot 1), not with an inventory packet.

## Live results (local BDS, a client that predicts its own movement)

| Flight | Rockets | Corrections in the air |
|---|---|---|
| 1,360 blocks over flat land | 1 | 1 (0.009 blocks) |
| 6,094 blocks over hills, 4 minutes | 1 | 0 |
| 2,160 blocks, started 45-50 blocks up | 0 | 1, in the first second |
| 2,094 blocks over the End's void, landed on the main island | 0 | 0 |
| 2,000 blocks from flat ground, off a tower of 59 blocks built in 27 s | 0 | 0 |

Landings were 4 to 12 blocks from the target. Each rocket can cost one tiny correction (0.01-0.7 blocks), because
the server's rocket end is only known a round trip later. Touchdown can cost one more.

## Dead ends

- Position nudges without gliding: about 1 block/s, with corrections.
- Spoofed positions and extra inputs per tick: rejected, or they stutter
  ([packet-experiments-2026-12-18.md](packet-experiments-2026-12-18.md)).
- Taking off from flat ground by hopping: it never gains the height. Hence the tower.

## Not verified

- The real game (only the test client, which predicts like it), a Realm, and strict server movement.
