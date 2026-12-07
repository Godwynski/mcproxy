# DiamondMiner: any kit, any state (2026-11-26)

Goal: keep the miner working with a plain kit (one unenchanted pick, some food anywhere in the inventory) and
under hunger, effects and a filling inventory. The brief (`miner-flexibility-brief.md`) went to Codex and Gemini
Neon first. Their ranked audit: food/vitals deadlock, picks/food outside the hotbar, puppet speed vs effects,
full inventory, then mobs/gravel/darkness/armor.

Code: `internal/hack/mod_diamondminer_supplies.go` (+ hooks in `mod_diamondminer.go`), tests in
`mod_diamondminer_supplies_test.go`.

## Behaviour

| Situation | What the miner does |
|---|---|
| Hunger <= 14 (or < 18 while health < 16) | Stops, waits until the server-side player is still, eats the food that fills the most without waste (hotbar first), resumes. Never eats rotten flesh, spider eye, poisonous potato, raw chicken, pufferfish, suspicious stew or chorus fruit. |
| Health < minHealth | Eats a golden apple if there is one (golden apples are kept for this), otherwise waits for regeneration. If health does not rise for 20 s it goes home (or halts) instead of waiting forever. A mob nearby takes priority (retreat). |
| Hunger < minHunger and no food | Goes home if a home is set, otherwise halts "out of food". |
| Food or picks only outside the hotbar | Moves them into the hotbar (empty slot, else junk, never tools/food/torches/totems). |
| One free slot left | Drops the biggest junk stack (cobbled deepslate, cobblestone, tuff, gravel, flint, granite, diorite, andesite, dirt, calcite, smooth basalt, netherrack), keeping one filler stack. Thrown back along the tunnel about 10° up, at most once per 10 s. |
| On the way home | Picks may be used down to 2 uses left (reserve while mining stays 10). |
| AutoEat module eating | The miner stands still (the server slows a player using an item). |
| Speed / Slowness | The puppet walks at the server's `minecraft:movement` attribute (each replayed tick uses its own speed). |
| Durability module | No longer swaps the tool away while a tool job (miner, vein miner, tree chop) runs; it still warns. |

## Live findings (local BDS 1.26.66)

- Pickups reach the client as server InventoryTransaction legacy actions, not InventorySlot. World now applies
  them, so `/api/live` and the miner see real counts.
- Moves out of the main inventory are rejected (`FailedToValidateSrcSlot`, status 49) unless the inventory screen is
  open on the server. What the real client does: `Interact(OpenInventory)` -> `ContainerOpen{window N (2, 3, ...),
  type 255}`; close is `ContainerClose{window N, type 247}`, echoed by BDS. The miner does the same and hides both
  answers from the client, so no screen pops up. Slots are absolute (hotbar container 28 = 0-8, inventory 29 = 9-35).
- The puppet was walking at 55% of vanilla speed (steer capped displacement at the post-friction velocity). Fixed to
  the vanilla cruise (accel/(1-friction) ≈ 0.22 blocks/tick); still 0 corrections, also with Speed III.
- Movement attribute observed: 0.1 normal, 0.16 Speed III, 0.07 Slowness II.

Runs: plain diamond pick in inventory slot 14 + bread in slot 19, Hunger XXI on normal: pick and bread moved into
the hotbar, ate at 14 (to 19), 4/4 reachable diamonds. Full inventory of cobbled deepslate: dropped a stack every
10 s, never stopped for "inventory full". Normal and Speed III: 4 diamonds in 25 s, 0 corrections.

## Still open

- Dropped junk lying in the tunnel is picked up again when the miner walks back through it (seen in the small test
  box); the 10 s limit keeps the cost to one short pause.
- Exploring past loaded/known terrain fails 5 times and halts (seen at the edge of the test box).
- Not done: mob fighting/escape tuning, falling gravel/sand on the head, torches/darkness, armor durability,
  water/lava falls. Not tested live: starvation damage on hard, golden-apple emergency, return home on low health.
