# All-in-one Builder: a client mod backed by the proxy

Status (2026-12-26): phases 1, 3 and 4 work and ran on a local server; the client part of phase 2 is built but not yet seen in the real game. Phases 5 and 6 are partly done.

| Phase | State |
|---|---|
| 0 Tests | 4 passed live (replace, 15 of 15). 1 to 3, 5 and 6 are open: 1, 2, 3 and 6 need a look in the real game |
| 1 Shapes, preview, undo | Done. Wall, undo and redo ran on a local server: 15 of 15 blocks each. Auto Place stays until the Builder has been used in the real game |
| 2 Client mod | See-through ghosts are built (Game Look, off by default, rejoin needed), untested in the real game. The tool strip on screen waits for test 2; keys and the page do its job |
| 3 Edit | Done: turn, mirror, four sides, repeat, extend, replace, mix, gradient. Blocks placed by hand are not mirrored |
| 4 Copy and level | Done, tested in simulation only |
| 5 Supplies | AutoBuild's chests and shulkers work for every plan. Packing shulkers moved to the Organizer. Fetching from a chest left open far away is not built |
| 6 More sources | Stairs, simple gable roofs and Java files (`.litematic`, `.schem`, `.nbt`) are done. Arches, roads and spawn-proof lighting are not |

Live tests: `cmd/probebench -proxy -only builder:` and `-only organizer:` on a local server; wait 25 seconds between two runs.

**Goal.** Build much faster in survival with one tool, seen and used inside the game: shapes, mirror, repeat, replace, copy, printing, supplies and undo.

**Route.** Our own client pack (it grows out of Game Look) draws the builder in the game. The proxy does the work with real blocks from your inventory. Native code comes later, and only if a cheap test shows it can run.

## Why this route

| Route | Gains | Problem today |
|---|---|---|
| **Our pack + proxy (chosen)** | Uses the AutoBuild code we have; survives most game updates | See-through ghosts and in-game buttons are unproven on 1.26.70 |
| Native mod in MuMu | Textured ghosts, own screens and touch controls | Loader lists ARM64 only; the x86_64 fix is [still open](https://github.com/LiteLDev/LeviLauncher-Android/pull/490); breaks with each game update |
| Native mod on Windows | Most mature: [LeviSchematic](https://github.com/LiteLDev/LeviSchematic) | [LeviLamina](https://github.com/LiteLDev/LeviLamina/blob/main/CHANGELOG.md) is on 1.26.60, the Realm is on 1.26.70 |

[BE-Matica](https://github.com/M-yer/BE-Matica/releases) is the closest Android mod (hologram, easy place, printer). Its 1.26.70 beta is marked untested, and it is GPL-3.0, so we may learn from it but not copy its code.

## One idea: a plan of wanted blocks

Every tool makes the same thing, a **plan**: which block goes in which cell. One engine builds any plan.

1. **Pick** a tool: shape, extend, copy, schematic, replace or level.
2. **Point** at one or two blocks in the game. The preview follows your aim.
3. **Adjust:** turn, mirror, repeat, block mix. The count shows what you have and what is missing.
4. **Build.** Undo takes the last build back.

## Controls in the game

Only while the Builder is on. Otherwise taps work as usual.

| You do | It does |
|---|---|
| Aim | Preview at the block you look at, up to 32 blocks away |
| Tap a block | Set the first corner, then the second |
| Tap the air, holding a block | Set the corner in the air, at a chosen distance |
| Change the held block | Preview changes to that block |
| Double-tap sneak | Build, or pause |
| Tool strip on screen, or PC keys | Next tool, turn, mirror, undo |

The web page has the same controls plus the long settings. If the tool strip fails its test, keys and the page cover everything.

## What it does, by time saved

| # | Feature | Taken from |
|---|---|---|
| 1 | Two-tap line, wall, floor, box (full or hollow), circle, cylinder, sphere, dome, pyramid | Effortless Building |
| 2 | Clear and level land: cut what is high, fill what is low | Nuker "flatten", WorldEdit |
| 3 | Print any plan, with stairs and slabs the right way round | Litematica, printers |
| 4 | Restock from inventory, shulkers and chests | Schematicannon, Construction Wand |
| 5 | Mirror, radial and repeat, for shapes, schematics and blocks you place by hand | Effortless Building, Axiom |
| 6 | Replace A with B, keeping the direction of stairs and slabs | Building Gadgets, Axiom |
| 7 | Extend a face: tap a wall, get another row | Construction Wand |
| 8 | Copy a building from the world, paste it, save it to the library | Litematica |
| 9 | Undo and redo | nearly all of them |
| 10 | Mixes and gradients, from blocks you own | WorldEdit, Axiom |

Later: roofs, arches, stairs, roads along waypoints, spawn-proof lighting (Dark Spots already finds the cells), Java files (`.litematic`, `.schem`).

Left out: terrain sculpting brushes (breaking one block at a time is too slow), copying chest contents or entities (survival cannot make them), flying like creative (the server refuses it), a voxel editor on the page.

## What limits speed

Placing is already fast: 32 blocks a batch, 7 blocks away, through walls and in the air for full blocks (measured on a local server). So the real limits are:

- **Carrying.** A full inventory is about 2,300 blocks. Restocking matters more than placing faster.
- **Breaking.** Normal tool speed, about one block at a time. Level and Replace are therefore slower than building.
- **Blocks that need care.** Torches, doors, top slabs and upside-down stairs need a real neighbour or an aimed click, so they go one at a time.

## Undo, honestly

The Builder records each block the server confirms, with what was there before. Undo breaks what it placed and puts back what it broke, from your inventory. It skips cells that changed since. It cannot bring back chest contents, spilled water, fallen sand, or blocks that drop nothing without Silk Touch; it lists those before you press a second time.

## Tests before building (local world, never the Realm)

| Test | Pass means | If it fails |
|---|---|---|
| 1. Add one see-through, walk-through block to `StartGame` with a pack texture; show 1,000 of them | They draw, you can walk and click through them, and they come back after a chunk reloads | Outlines plus today's solid preview |
| 2. Keep one form with two buttons on screen while playing ([example](https://github.com/YasserNull/server-form-overlay)) | You can still walk and place, and presses reach the proxy | Keys, sneak and the page |
| 3. Hold back a corner tap on soft dirt with a fast shovel | The dirt stays, in the game and on the server | Corners by key or by air tap |
| 4. Replace: break, then place in the same tick or after the server confirms | Item counts stay right over 50 blocks | Always wait for the server |
| 5. Take blocks from a chest left open far away, while placing | Both work together | Walk to the chest, as today |
| 6. LeviLauncher with 1.26.70 in a separate MuMu instance without your account | The game starts and one small mod loads | Drop native code on MuMu |

Tests 1, 2, 3 and 6 need the real game, so they need the player to press Continue on the trust prompt or look at the screen. 4 and 5 run without it.

## Phases, each useful alone

0. **Tests** 1 to 5. They decide the ghosts and the tool strip.
1. **Plan and shapes.** Two-tap shapes, live preview, block count, undo. Auto Place becomes part of it and goes away.
2. **The client mod.** See-through ghosts, tool strip and builder panel in the pack, with the fallbacks above.
3. **Edit.** Mirror, radial, repeat, extend, replace, mixes and gradients.
4. **Copy and level.** Copy from the world, paste, save; clear and level land.
5. **Supplies.** Fetch from a chest left open, one shopping list from the chest index, pack shulkers for a job.
6. **More sources.** Roofs, arches, roads, lighting, Java files.

After phase 2, run test 6 again and decide on native code with real results.

## Code

- **Plan:** `mcstructure.Structure` and `Blueprint` already hold cells, states, rotation, mirror and saving. Add `shapes.go` (pure functions, easy to test) and capture from the world next to them.
- **Engine:** AutoBuild. Its jobs are tied to a library file (`structure_id` in `mod_autobuilder_job.go`), so first let a job take a plan from memory. Reuse `mod_autobuilder_batch.go` (batches and item counts), `placement_tracker.go` (retries), `PlanPlacement` (support and facing), storage, shulkers and scaffolds.
- **Pointing:** `walkRay` and `lookedAt` from Auto Mine, block taps from Auto Place, air taps from AirPlace.
- **Remove:** `mod_autoplacer.go` once shapes cover it; it repeats the batch sender, support choice and restock. Keep AirPlace as a switch on the shared click code. Move saved Auto Place keys, macros and presets over.
- **Client mod:** `internal/clientpack` (block, texture, tool strip). The ghost block is added to a copy of `server.GameData()` just before `StartGameContext` in `relay.go`. Its ID must never go to the server.
- **Files near the size limit:** `relay.go`, `manager.go`, `mod_autobuilder.go` and `mod_autobuilder_job.go`, so new parts get their own files.
- **Page:** Builder takes the place of AutoBuild and Auto Place in Jobs, as one home.

## Open risks

- A game client may refuse a block the proxy adds, or a bad pack may block joining. Both stay behind a switch that is off by default.
- Shapes make big mistakes quickly. Undo ships in phase 1 for that reason.
- Fast placement has only been measured on a local server, not on the Realm.
- The Realm belongs to someone else: ask its owner before using automatic building there.

## Sources

Mods: [Effortless Building](https://modrinth.com/mod/effortless-building), [Effortless Structure](https://modrinth.com/mod/effortless), [Construction Wand](https://github.com/Theta-Dev/ConstructionWand), [Building Gadgets 2](https://github.com/Direwolf20-MC/BuildingGadgets2), [Tweakeroo](https://github.com/maruohon/tweakeroo), [Axiom](https://axiomdocs.moulberry.com/builder/intro.html), [Litematica](https://github.com/sakura-ryoko/litematica), [Litematica Printer](https://github.com/aleksilassila/litematica-printer), [Baritone](https://github.com/cabaletta/baritone/blob/master/src/main/java/baritone/process/BuilderProcess.java), [Schematicannon](https://wiki.createmod.net/users/schematics/printing-schematic), [Meteor](https://github.com/MeteorDevelopment/meteor-client), [WorldEdit-BE](https://worldedit-be-docs.readthedocs.io/en/stable/commands/).

Client side: [HoloPrint](https://holoprint-mc.github.io/wiki/hologram-controls), [Structura](https://github.com/RavinMaddHatter/Structura), [server forms](https://wiki.bedrock.dev/json-ui/modifying-server-forms), [see-through blocks](https://learn.microsoft.com/en-us/minecraft/creator/reference/content/blockreference/examples/blockcomponents/minecraftblock_material_instances?view=minecraft-bedrock-stable).

Formats: [.schem v3](https://github.com/SpongePowered/Schematic-Specification/blob/master/versions/schematic-3.md), [.litematic](https://github.com/sakura-ryoko/litematica/blob/26.4/src/main/java/fi/dy/masa/litematica/schematic/LitematicaSchematic.java), [.mcstructure](https://wiki.bedrock.dev/nbt/mcstructure).

The mod details come from these pages and source files, read on 2026-12-25; none of the mods was installed or run. Gemini reviewed the design from the repo and reached the same core (one plan, one engine). Codex was not available.
