# Brainstorm brief: make the diamond miner safe on a real Realm (read-only audit)

Go MITM proxy for Minecraft Bedrock 1.26.66 (gophertunnel), repo D:\Documents\Projects\minecraft. The user will now
run the autonomous diamond miner on their Realm ("Example Realm", survival, unknown difficulty, mobs on, other
players possible, phone on MuMu emulator, proxy on the PC; Realm ping likely 80-250 ms). Everything so far was
live-tested only on a local BDS with default server.properties (`server-authoritative-movement-strict=false`,
`player-position-acceptance-threshold=0.5`), mostly on peaceful, in a hand-built deepslate box.

Key code:
- `internal/hack/puppet.go` + `docs/rd/packet-movement.md`: packet movement. The proxy simulates vanilla walking and
  rewrites every PlayerAuthInput (position, delta, yaw, move vectors, flags); the client view is synced with
  CorrectPlayerMovePrediction. Server corrections are adopted by rewind+replay from a 64-tick history and swallowed;
  6 corrections in 40 ticks -> puppet "failed" -> miner switches to emulator keys (if a walker exists) or halts.
  Speed comes from the `minecraft:movement` attribute.
- `internal/hack/mod_diamondminer.go` (FSM: vitals/supplies -> threat -> resources -> return -> scan -> mine/explore),
  `mod_diamondminer_supplies.go` (eating, hotbar staging via server-side inventory open, junk drop),
  `internal/miner` (dig-aware A*, `grid.go` classifies falling blocks/fluids, safety rules).
- Threats today: `nearbyThreat` = any hostile within 5 blocks (creeper 6) by box distance -> retreat 4 cells back
  along breadcrumbs, pause `minerRetreatPauseTicks`, resume. No fighting, no line-of-sight check, skeletons shoot from
  ~15 blocks, cave spiders/zombies follow into tunnels.
- Other modules that exist: `mod_killaura.go`, `mod_autotorch.go` (AutoTorch runs before the puppet rewrite and sees
  the client's position), `mod_lavaguard.go`, `mod_autoarmor.go`, `mod_autoeat.go`, AutoLeave (disconnects on low HP).
- Known open issues: dropped junk is re-collected when the miner walks back through its tunnel; exploring into
  terrain whose chunks are not known fails and after 5 failures the miner halts; gravel/sand on the head; darkness;
  water/lava falls; armor wear (Durability warns only).

Questions (be concrete, deterministic rules, name files/functions):
1. Realm vs local BDS: what could make the puppet fail on a Realm (strict movement, latency + 64-tick history,
   chunk loading at the edge, other players, server tick lag/TPS drops, knockback, being hit while walking)? What to
   change or measure first? Is a safe first-run procedure on the Realm worth adding (e.g. a `.miner selftest`
   that walks 3 blocks and back and checks corrections before mining)?
2. Mobs underground on normal/hard: retreat vs fight (KillAura exists) vs block the tunnel behind (place a block)?
   Give an exact policy per mob: zombie/husk/drowned, skeleton/stray, creeper, spider/cave spider, enderman (never
   look at), slime, witch, silverfish. How should knockback and damage interact with the puppet?
3. Light: should the miner place torches itself (it already owns the PAI in packet mode) and at what spacing; how to
   do it so the server accepts it (item use on a block face from PAI)?
4. Gravel/sand falling, water/lava flowing in, falling into a cave/ravine: which checks are missing given the
   planner's safety rules? Rank by risk.
5. Anything in the current behaviour that would be dangerous for the user's real items (drops, inventory moves,
   eating golden apples) or that other players could notice/abuse.

Output: a concise ranked memo (<= 900 words): top fixes in order, each with the rule and where it goes, plus a
short live test plan (local BDS with hard difficulty/mobs/strict movement, then a careful first Realm run). No code
edits.
