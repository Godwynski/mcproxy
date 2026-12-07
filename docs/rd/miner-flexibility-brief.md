# Brainstorm brief: make the diamond miner robust to any player kit and state (read-only audit)

Go MITM proxy for Minecraft Bedrock 1.26.66 (gophertunnel), repo D:\Documents\Projects\minecraft. The
autonomous diamond miner (`internal/hack/mod_diamondminer*.go`, planner `internal/miner`) runs with no LLM.
Movement is now proxy-owned packets (`internal/hack/puppet.go`, docs/rd/packet-movement.md): the proxy
rewrites every PlayerAuthInput with its own simulated position/inputs; speed is fixed at 0.1 (walk), no
effects, no item-use slowdown. Related modules: `mod_autoeat.go`, `mod_autotool.go`, `mod_autoarmor.go`,
`mod_autotorch.go`, `mod_lavaguard.go`, `world.go` (inventory: `World.Inventory` 36 slots, hotbar 0-8,
`Effects`, `Self.Health/Hunger`), `world_actions.go` (block breaking via BlockActions, slot switching),
`mod_diamondminer_tools.go` (pick choice, hotbar only), `containers.go` (item stack requests?).

The user wants it to "work for any situation": e.g. only an unenchanted diamond pickaxe, hunger dropping
while mining, little or no food, and "such". Today, known behaviour:
- Pick choice: iron+ only for ore; best Fortune; fastest for stone; HOTBAR ONLY (slots 0-8).
- Vitals: if health < minHealth(10) or hunger < minHunger(8) the miner PAUSES and resumes when recovered.
  It does not eat by itself (AutoEat is a separate module the user must enable), so with no food, or AutoEat
  off, it pauses forever.
- Inventory full -> returns home (if set) or halts. Pick below reserve durability -> same.
- Mobs: retreat 4 cells along breadcrumbs then pause (never tested live; local tests are on peaceful).
- Break time: vanilla formula incl. efficiency, in-air x5, (haste/mining fatigue? water? check).

Tasks:
1. Read the code and list the concrete failure modes for these kits/states, ranked by how likely they are to
   stop or kill the player on a real survival Realm (normal/hard difficulty): plain diamond pick; plain iron
   pick; one pick that wears out; picks only outside the hotbar; food in or out of the hotbar, no food,
   hunger 0 (starvation damage), low health without regen, poisonous/odd foods (rotten flesh, spider eye,
   golden apple, suspicious stew), full inventory with junk (cobbled deepslate, tuff, gravel, flint), Speed /
   Slowness / Haste / Mining Fatigue effects, water/lava falls, gravel/sand falling on the head, darkness,
   mobs (creeper, skeleton, cave spider), death and respawn, armor durability.
2. For the top ones, propose the exact behaviour (deterministic rules) and where it belongs in the code,
   including what must change in puppet movement (e.g. eating slows movement on the server: the server
   simulates item-use slowdown, so walking while eating with full speed causes corrections; movement
   attribute changes from Speed/Slowness/hunger?).
3. Name anything that needs live verification on BDS, and a short test plan.

Output: a concise ranked memo (<= 900 words). No code edits.
