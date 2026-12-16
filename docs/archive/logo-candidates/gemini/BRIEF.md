# Logo brief: mcproxy (6 candidates)

## What the product is
mcproxy is a personal, local tool: a man-in-the-middle proxy that sits between a Minecraft Bedrock client (running in an Android emulator on the same PC) and the server. Its web UI, the "World Launcher", runs at localhost in a narrow browser window next to the game. The user glances at it mid-game: a world map, mod (cheat) toggles, a structure auto-builder, connection health. It is a tool, not a product for sale. One user. No marketing.

What the logo has to say, in order: (1) something sits *in between* / relays / intercepts a connection, (2) it belongs to a blocky voxel world, (3) it is a precise, quiet, slightly sly utility.

## Where the logo is used
- 16x16 browser favicon (most important: must read at 16 px).
- 22x22 in the top bar of the web UI, left of the wordmark "mcproxy".
- Optionally 64-128 px on an empty/offline screen.
Light UI only, background `#fefaf3` (cream). There is no dark mode.

## Palette (use only these, plus near-black)
- `#84a282` sage (brand accent; means "on / selected")
- `#b8cfb3` light sage
- `#f6e2e9` pink (means "attention"; use sparingly or not at all)
- `#fefaf3` cream (background)
- `#1f2a1f` or `#0a0a0a` near-black for ink
- dark sage `#4f6b4d` is allowed for contrast

## Style rules
- Pixel art on a grid: draw with `<rect>`/`<path>` on an integer grid (16x16 viewBox preferred, 8x8 or 12x12 also fine), `shape-rendering="crispEdges"`. No gradients, no shadows, no glow, no blur, no sparkles, no rounded "app icon" tile behind it, no circles.
- At most 3 colors per mark (ink + 1-2 palette colors).
- Must be readable as a silhouette at 16 px. Test that by imagining it 16 px tall.
- ORIGINAL. Do not copy or imitate Minecraft/Mojang art: no creeper face, no grass block, no pickaxe or sword icons, no Minecraft logo lettering, no Steve/Alex. Generic voxel/cube/pixel ideas are fine.
- Avoid clichés: no padlock, no shield, no globe, no lightning bolt, no generic network-node graph, no rocket.

## Directions to explore (one each; you may swap one for a better idea)
1. **Relay block**: a single cube/block with a path running *through* it (in one side, out the other), like a signal routed through a block.
2. **Interceptor**: two arrows/streams with a small block sitting in the middle of them, catching and passing on.
3. **Monogram**: "mp" or "m" built from pixel blocks with a hidden pass-through gap.
4. **Lens over a block**: a square pixel magnifier / scanning frame over a block (X-ray / seeing inside). No circles: a square lens.
5. **Splice**: two wires/cables meeting at a block joint, pixel style.
6. **Your best idea** that fits "sits in between, blocky world, quiet and sly".

The current logo for reference (being replaced, but keep anything good):
`<svg viewBox="0 0 16 16" shape-rendering="crispEdges"><rect x="1" y="1" width="14" height="14" fill="#0a0a0a"/><path fill="#84a282" d="M0 9h5V5h6v4h5v2H9V7H7v4H0z"/></svg>`

## Deliverables (write these files in the current directory)
- `logo-1.svg` ... `logo-6.svg`: each a standalone SVG, `viewBox` on an integer grid, `shape-rendering="crispEdges"`, no external refs, no text elements, no embedded raster.
- If you have an image-generation tool, you MAY also render a PNG preview per logo (`logo-N.png`), but the SVGs are required.
- `preview.html`: a static page showing each logo at 16, 22, 64 and 128 px on the cream background `#fefaf3`, each next to the wordmark "mcproxy" set in a plain monospace font, with the direction name under it. Use `image-rendering: pixelated` for scaled images.
- `NOTES.md`: for each logo, one line on the idea, one line on how it reads at 16 px, and your own ranking of the 6 with a reason.

Done when: the 6 SVGs, preview.html and NOTES.md exist and every SVG parses (well-formed XML). Do not edit any file outside this directory.
