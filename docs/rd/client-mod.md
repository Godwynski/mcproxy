# A client-side mod of our own: research, 2026-12-25

Question: what can we build that changes the game on the player's own screen, for Bedrock 1.26.70 on Android (MuMu), joined through this proxy, without the Realm needing anything?

**Pick: a resource pack that the proxy builds in memory and hands to the game on join.** Most of the delivery already exists: the proxy has been sending a small fog pack this way since the 1.26.70 update. It is built as the **Game Look** module: [version 1](#version-1), then [version 2](#version-2) on the same day. Both have only been tested with a gophertunnel client, never in the real game. What still needs a look on screen is listed under [Not proven](#not-proven).

## What the code did before

- `listen` in `internal/proxy/relay.go` puts one pack in `minecraft.ListenConfig.ResourcePacks` and sets `TexturePacksRequired`. The pack comes from `internal/proxy/fogpack.go` (`BuildClearFogPack`): a manifest and two fog files, zipped in memory. RakNet and NetherNet both go through `listen`.
- `DisableEducationPacks` is on because the 1.26.70 Android client quits with "Resource pack failed to load" when gophertunnel's built-in pack entry sits next to a server pack. `packstack_test.go` guards this. Keep it.
- The Realm's packs and ours never meet. The proxy finishes the pack exchange with the game first and dials the Realm afterwards (`handle`), and `session.go` drops the game's later pack replies. Packs a Realm sends are downloaded by the proxy and not passed on. On 2026-12-18 the Realm sent none ([packet experiments](packet-experiments-2026-12-18.md)).
- Text on screen: the action bar (`SetTitle`, once a second from `runHUDLoop`, and `World.ShowActionbar` for warnings), chat lines, and forms. Frames: `PrimitiveShapes`. Fog: `PlayerFog`, sent only by LavaGuard.
- The action bar HUD is one long line, shares its place with every warning, and fades after 3 seconds. The vanilla file shows why: `hud_actionbar_text` has a fixed 3-second fade that destroys it.
- **Trap in the current pack:** its version is always 1.0.0. The game caches server packs by UUID and version, so changed contents under the same version can keep showing the old files.

The gophertunnel fork we pin has what is needed: `FetchResourcePacks` (picks the packs for each join), `Conn.ResourcePacks`, `Pack.HasResourceFile` and `Pack.ReadFile`.

## The three ways

| | (a) Pack served by the proxy | (b) `.mcpack` installed by hand | (c) Native mod (`.so`) |
|---|---|---|---|
| Works on this setup | Yes, the delivery already runs | Should; packs of this kind are published for it | Unknown on MuMu |
| Player effort | Accept a download when the pack changed | Import, activate, repeat for each update | Other launcher, other install, repeat after game updates |
| Switch from our page | Yes, on the next join; HUD text and fog live | No | Only with our own link into the mod |
| Can do | HUD layout, textures, fog, sounds | The same, but the HUD is empty without the proxy | Nearly anything |
| Main risk | A bad pack can block joining | Stale copy | Crashes, account risk, foreign native code |

### (a) and (b): what a pack can still do in 1.26.70

- **The HUD is still JSON UI.** Mojang is moving screens to Ore UI, which packs cannot change, and the wiki warns that JSON UI add-ons will break "in the coming years" ([wiki](https://wiki.bedrock.dev/json-ui/json-ui-intro), [Ore UI](https://minecraft.wiki/w/Ore_UI)). The HUD is not on the list of moved screens we could read. We compared Mojang's own `hud_screen.json` for [1.26.70.3](https://github.com/Mojang/bedrock-samples/blob/v1.26.70.3/resource_pack/ui/hud_screen.json) and [1.27.0.22 preview](https://github.com/Mojang/bedrock-samples/blob/v1.27.0.22-preview/resource_pack/ui/hud_screen.json): **identical**.
- **HUD elements can read text a server sends.** The vanilla title label binds `#hud_title_text_string`; the action bar gets `$actionbar_text` from its factory. The wiki has a pattern for our case: a panel that keeps the last title containing a keyword and ignores all others ([preserve title texts](https://wiki.bedrock.dev/json-ui/preserve-title-texts)).
- **Use the title, not the action bar.** The action bar element is destroyed after 3 seconds and replaced by every new message. A panel fed by the title stays, and leaves the action bar to warnings.
- **Small edits only.** JSON UI has no versions, so ship only the changed properties and use `modifications`, never a copy of the vanilla file ([best practices](https://wiki.bedrock.dev/json-ui/best-practices)). Since 26.70, malformed JSON UI is reported in the content log ([26.70](https://minecraft.wiki/w/Bedrock_Edition_26.70)).
- **Fog is a stack.** The `/fog` layer, which `PlayerFog` feeds, wins over biome fog, and settings left out fall through. Packs may not use the `minecraft` namespace for fog names ([fog docs](https://learn.microsoft.com/en-us/minecraft/creator/documents/foginresourcepacks?view=minecraft-bedrock-stable)). Vanilla underwater fog ends at 60 blocks, in the Nether at 15.
- **Vibrant Visuals.** A pack without the `pbr` capability limits graphics to Fancy or lower ([wiki](https://minecraft.wiki/w/Vibrant_Visuals); [Microsoft](https://learn.microsoft.com/en-us/minecraft/creator/documents/vibrantvisuals/vvresourcepacks?view=minecraft-bedrock-stable) describes the capability). So our fog pack probably does this already; no source says it outright for server packs. In Vibrant Visuals the water texture is not drawn, so clear water would do nothing there. v1 targets Fancy and does not claim `pbr`.

(b) uses the same files. Since version 2 the module's page has a **Download the pack** button for it.

### (c) Native loaders

[LeviLauncher for Android](https://github.com/LiteLDev/LeviLauncher-Android) loads `.so` mods, is updated often (v1.7.8 on 2026-12-14), and mods for 1.26.70 exist. For us:

- It supports [ARM64 only](https://levimc.org/faq/play/android/versions/). MuMu on a PC normally translates ARM code. A [fix for x86_64 devices with ARM64 translation](https://github.com/LiteLDev/LeviLauncher-Android/pull/490) was still open when read. We found no report of it on MuMu.
- We found no finished LeviLamina for Android, only community ports. A mod would be C++ against game internals that can move with each update.
- It runs third-party native code beside a signed-in Microsoft account, and the project disclaims bans.
- The mod clause in the [Minecraft EULA](https://www.minecraft.net/en-us/eula) speaks of Java Edition, according to search excerpts; the page itself did not load for us.

Not worth it for a first mod. Everything on the v1 list works without it.

## Pitfalls of a served pack

- **Join prompt.** The pack is required, so the choice is download or leave. A new version may ask again.
- **Changes need a new join.** Packs are only exchanged at login.
- **Caching.** Derive the version from a hash of the contents and zip without timestamps: same options, same version, no new download.
- **Realm packs.** If the Realm adds packs later, the game will not get them through the proxy (already true today). A fix would remember the Realm's packs from the last join and offer them below ours with `PrepareResourcePackOffer`. Encrypted packs also need their content key passed on.
- **Mojang's files.** The samples are "(c) Mojang AB. All rights reserved", and this repo is public. Draw our own textures in Go; commit none of theirs.
- **Server titles.** The HUD uses the title text, so it must pause while a real server title is on screen.
- **A bad pack blocks joining.** Off must mean exactly today's fog pack.

## Version 1

Built on 2026-12-25: one new module, **Game Look** (`gamelook`), off by default. Off means only the two fog files, as version 1.0.0, like before.

| Setting | What the player gets | Takes effect |
|---|---|---|
| **Info panel** (`hud_panel`) | A steady panel at the left edge, half way up, clear of the chat. It shows what the HUD line shows, one fact per line: position, heading, dimension, speed, ping, waypoint, X-ray on, hostiles nearby. The action bar is left to warnings. | Next join, then the existing HUD switch works live |
| **Low fire** (`low_fire`) | Flames fill about the bottom third of their texture, so burning no longer hides the view. Fire blocks look lower too. | Next join |
| **Clear water** (`clear_water`) | Fainter water surface, and no short fog under water. | Surface: next join. Fog: live |
| **No pumpkin blur** (`no_pumpkin_blur`) | A clear view with a carved pumpkin on, useful around Endermen. | Next join |

Lava fog stays in LavaGuard, its one home.

Left out: ore textures (Bedrock ores are whole pictures, so we would redraw or copy Mojang's; X-ray already does the job), see-through lava (no sign that the game honours transparency there), sounds (now in version 2), restyled hearts and hotbar (most likely to break).

## Version 2

New settings, all under **Modules → Game Look**. Everything but the last panel row is part of the pack, so it needs a rejoin.

| Setting | What the player gets | Why it should work |
|---|---|---|
| **Place** (`panel_spot`: left, right, top) and **Text size** (`panel_size`: normal, small, large) | The panel where it is least in the way. At the top the facts share rows, so the box stays low. | The anchors are the ones the game's own screens use, and its chat label scales its text with the same `font_scale_factor`. The right side is also the place of a scoreboard sidebar. |
| **Running jobs, low food and worn gear** (`panel_extras`, live) | A line per running job, with percent and bar when the job knows its total. Low food from 6 of 20, where sprinting stops. Held, worn and off-hand gear with a tenth of its uses left. | Text only, sent by the proxy with the rest of the panel. |
| **Clear glass** (`clear_glass`) | Plain glass and panes show only their corners. | Mojang's `glass.png` is 16x16 and every pixel is fully drawn or not at all; ours keeps to that. Panes use the same picture. |
| **No dark edges underground** (`no_vignette`) | No darkening of the screen edges in deep places. | Bedrock fades a vignette in below Y=32 and has no switch for it ([wiki](https://minecraft.wiki/w/Vignette)). It is one HUD element, `vignette_renderer`. We only set `visible` to false; the game itself hides neighbouring renderers such as the status effects through `#visible`. A [published pack](https://mcpedl.com/no-more-vignette-2/) removes the same element another way, listed for up to 1.21.50. |
| **Quieter rain, portals, furnaces, minecarts and elytra** (`quiet_sounds`, off by default) | These and the hum of beacons and conduits at a quarter of their volume. | Our own `sound_definitions.json` for ten sound names, pointing at the files already in the game. Everything but the volume equals Mojang's definition. Thunder, lava, fire and mobs stay as they are: they are warnings. |
| **Download the pack** (button) | The look as `mcproxy-game-look.mcpack`, also while the module is off. | A pack with its own UUID, so the game never mistakes it for the served one. The panel is left out: only the proxy can fill it, and with both packs on there would be two. Clear water is then only the surface, because the fog is switched on by the proxy. |

The pumpkin picture is now 256x256, the size of the original.

Looked at and dropped:

- **Blindness, Darkness and the powder snow overlay:** no picture for them in Mojang's 1.26.70.3 resource pack, only effect icons. What cannot be replaced by a picture is not a job for this pack.
- **Nausea** (`textures/misc/nausea.png`): a picture exists, but we found nothing on when Bedrock draws it, and the wobble is not a picture.
- **Spyglass frame:** a picture, but it is only there when you ask for it.
- **Stained and tinted glass:** the colour is what people chose it for.
- **Louder warnings:** the game does not play a sound above how it was recorded ([wiki](https://wiki.bedrock.dev/concepts/sounds)).

### Checked against Mojang's own files

On 2026-12-25 the built pack was compared with `hud_screen.json` and `sound_definitions.json` from Mojang's samples, tag v1.26.70.3 (read in a temp folder, not in this repo):

- The three elements we change exist: `root_panel` (has `controls`), `hud_title_text` (a stack panel without bindings of its own, so ours replace nothing) and `vignette_renderer` (type `custom`).
- `#hud_title_text_string` is a global binding there. No element of theirs has a `mcproxy` name.
- The ten sound names, their files and categories match.

`hud_test.go` keeps those facts as a short list and checks every place and size against it: known elements, only the allowed changes, known bindings, variables that are set, controls that are found, closed brackets. It cannot notice when a new game version changes the original. Compare again after an update.

## See-through building preview

Built on 2026-12-25 as the Game Look setting **See-through building preview** (`ghosts`), off by default, needs a rejoin. **Nobody has seen it in the real game yet**: see the [check list](#check-list-for-the-see-through-blocks). With the setting off, or in a world it does not fit, the outlines and the solid preview work as before.

**The blocks.** `clientpack.AddGhosts` adds three blocks to a copy of the server's `StartGame` data, for the player's game only:

| Block | Looks like | Means |
|---|---|---|
| `mcproxy:ghost` | blue pane | place a block here |
| `mcproxy:ghost_wrong` | red with a cross | another block stands here |
| `mcproxy:ghost_clear` | yellow with a bar | this block has to go |

- Full cube, `blend` material, no collision, no selection box, takes and gives no light, and `replaceable`, because otherwise the game would refuse to build into the cell. The names and types of the fields follow what a 1.26.70 server itself sends for its red shrub, as captured by Geyser.
- **Network ID:** FNV-1a (32 bits) over the little-endian NBT of name and states, the same as for every block when `UseBlockNetworkIDHashes` is on. Nothing has to be agreed on with the server.
- `ServerBlockStateChecksum` is set to 0 in the copy. The server's sum does not count our blocks, and 0 means do not compare.
- **Refused**, with a log line and a chat line, when the server numbers its blocks (new names would shift all the numbers), already has one of our names, or leaves no free block number. A server with blocks of its own is fine: since 1.26.50 the game's own server sends about 125 that way.
- The pack holds the three pictures and a `terrain_texture.json` that names them. There is no `blocks.json`: it would only add a sound.

**What is shown.** `World.showGhosts` in `internal/hack/mod_autobuilder_ghost.go` is the one owner. AutoBuild gives it the cells its outlines mark, for a preview, a guide or a running job. It draws the nearest 1,000 within 32 blocks, never in the player's body.

- **Over a real block** (wrong, to clear, or a plant or water in the way) a ghost is only shown from 12 blocks away, and the real block is back at 10. A ghost has nothing to click or to stand on, so nearer than that it would be in the way. Up close the outlines mark these blocks.
- What the server sends always wins. A changed block or a chunk that is sent again takes the ghost away; it comes back a few ticks later if the cell is still open. A block the player puts into a ghost is left alone for 2 seconds, until the server answers.
- The solid preview takes over the cells while it is on.

**Never to the server.** `World.guardGhosts` sees every packet of the game before any module does. A click that names a ghost gets the real block's ID, or is dropped when there is only air, and the game is then told again what is there and what the player holds. Starting to break a cell with only a ghost, picking it, and the sound of hitting it are dropped. Stop and abort always pass. The proxy's own world is filled from server packets only, so it never holds a ghost.

Sources: Geyser ([block registration](https://github.com/GeyserMC/Geyser), `CustomBlockRegistryPopulator.java` and its capture `data_driven_blocks.26_70.nbt`), [PowerNukkitX](https://github.com/PowerNukkitX/PowerNukkitX) `CustomBlockDefinition.java`, [Customies](https://github.com/CustomiesDevs/Customies), [Dragonfly](https://github.com/df-mc/dragonfly) `blockinternal/components.go`, [Microsoft's component list](https://learn.microsoft.com/en-us/minecraft/creator/reference/content/blockreference/examples/blockcomponents/minecraftblock_material_instances?view=minecraft-bedrock-stable), [wiki.bedrock.dev](https://wiki.bedrock.dev/blocks/block-components).

## How it is built

| Where | What |
|---|---|
| `internal/clientpack` | `Build(Options)`: zips our files and drawings in memory. Same options, same bytes. The version comes from a hash of the contents. `OptionsOf` tells from the version what a pack holds. `File` makes the `.mcpack`. `hud.go` fills in `hud_screen.json.tmpl`. |
| `internal/hack/fog.go` | `World.SetFog`: the one owner of the game's fog list. LavaGuard and Game Look add to it, on top of the server's fogs. |
| `internal/hack/mod_gamelook.go` | The settings, the water fog, and the chat line that asks for a rejoin. |
| `internal/hack/mod_gamelook_panel.go` | The job lines and warnings, looked up once a second. |
| `internal/proxy/gamelook.go` | Picks the pack for each join, notices failed joins, lays out the panel text and sends it. |
| `internal/clientpack/ghosts.go`, `internal/proxy/ghosts.go`, `internal/hack/mod_autobuilder_ghost.go` | The [see-through building preview](#see-through-building-preview): the blocks and pictures, adding them on join, and drawing and guarding them. |
| `internal/launcher/gamelook_api.go` | `GET /api/gamelook/pack`, the download. |

- **Pack choice:** `FetchResourcePacks` reads the saved module on every join.
- **Panel:** the HUD line goes out as a title that starts with `mcpx_`. The panel keeps the last text with that key and the game's own title stays hidden for it. The key alone empties and hides the panel; HUD off, Game Look off and panic send that. Without the panel the line goes to the action bar as before.
- **Server titles:** the panel sends nothing while a server title is on screen, for the title's own times, else the server's last times, else 5 seconds. Panic does not wait.
- **Failed join:** a game that was offered Game Look and quits before it is in the world counts as a failed join. The next joins get only the fogs, and the module page and the game chat say so, until the module is turned off and on. A server that cannot be reached, or the proxy stopping, does not count. A player who cancels while the packs or the world load does count: the proxy cannot tell that from a crash. The note is kept in memory, so a proxy restart also clears it.
- **Who gets it:** every game that joins through this proxy, before the proxy knows whether private modules are allowed. The pack only changes looks; the panel stays empty without them.

Tested with a real gophertunnel client: download through the proxy, new version after a changed setting, fallback and retry, panel, pause and panic. That proves delivery, not looks.

## Not proven

1. **The panel on the real 1.26.70 Android client.** The binding is in Mojang's file and the pattern is documented, but we have not seen it run here from a server pack. Try this first, on the local world. Look for: the panel shows, its box fits the text, line breaks work, it survives a dimension change, and server titles still show. Plan B needs no pack: the vanilla scoreboard sidebar, filled by the proxy.
2. Which fire picture the first-person flames use. v1 changes `fire_0` and `fire_1`, and the soul fire pair.
3. How the title's fade settings behave after our packets; a server title could inherit them.
4. Whether the game asks again for each new pack version.
5. How our fire, water and glass look.
6. That a pack the game rejects ends the connection, which is what the fallback listens for. A pack part it only ignores shows as nothing at all.
7. Whether `visible` alone hides the vignette. If not, try the published way: `"type": "image"`. The pumpkin blur or the frost of powder snow may be drawn by the same renderer and go with it.
8. Whether a sound definition in a served pack replaces the game's. Microsoft says packs can replace sounds, but we found no source that describes it for a name the game already has, or for a pack that comes from a server. The wiki asks for a full restart of the game after sound files change.
9. How the top panel sits under the touch buttons and a boss bar, and how the text looks at 0.75 and 1.5.
10. That the downloaded file installs, and what happens when it is on while the proxy serves its own.
11. The see-through blocks, all of it: that the game accepts the join with three more blocks, works out the same IDs, draws them see-through, and lets you walk, click and build through them. The tests only prove what is sent.
12. Whether the game wants an item for each block. Geyser registers one; Dragonfly allows blocks without. We send none.
13. Whether 0 really turns the block checksum off in this version. If not, the join fails, and the next one leaves Game Look out.
14. How ghosts look side by side. Nothing hides the faces between them, so a thick build may look dense. The game draws `blend` blocks only up to half the render distance.

### Check list for the see-through blocks

On the local world, with MuMu Minecraft restarted first:

1. Turn on **Modules → Game Look → See-through building preview**, leave and rejoin. Does the world load, with all normal blocks as they were?
2. Preview a small plan in open air. Blue panes, not black, white, purple or the "update!" block?
3. Walk through one, click a block behind one, and place a block into one by hand. Does the block stay?
4. Put a wrong block in the plan and step back 15 blocks. Red with a cross? Come back: is the real block there at about 10 blocks?
5. Preview a big plan. Is the game still smooth with 1,000 ghosts? Can you see through a thick wall?
6. Fly away until the chunks unload, and come back. Are they there again, and no old ones left behind?
7. Turn the preview off, then the setting. Is every ghost gone?
8. Look for shadows or dark patches under the ghosts.

If 1 fails, look at 12 and 13. If 2 fails, the pictures or the IDs are wrong.

Mojang's official 26.70 changelog did not load, so 26.70 facts come from the Minecraft Wiki and Mojang's sample files.
