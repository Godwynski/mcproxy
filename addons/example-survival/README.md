# Example Survival Abilities (Bedrock Behavior Pack)

Opt-in Survival gameplay Behavior Pack for **Example Realm** targeting **Minecraft Bedrock 1.26.60+ / 26.66** using **stable Script APIs only** (no Beta APIs, no required experiment toggles).

## Pinned Stable Versions

| Component | Pinned Version | Notes |
| --- | --- | --- |
| Manifest Format | `format_version: 2` | Deterministic fixed UUIDs (`8a4f2c10-6b3e-4d91-9e52-c71b4083a201` / `...a202`) |
| `min_engine_version` | `[1, 26, 60]` | Compatible with Bedrock `26.60`–`26.66` (`1.26.60`+) |
| `@minecraft/server` | `2.11.0` | Stable release verified on npm (`latest` for Bedrock 26.60–26.66); includes stable `world.beforeEvents.entityHurt` and `customCommandRegistry` |
| `@minecraft/server-ui` | `2.3.0` | Stable release verified on npm (`latest` for Bedrock 26.60–26.66); provides `ActionFormData` |
| Experiments Required | **None** | Zero `-beta` dependencies |

## Features & Safety Guarantees

All abilities are **opt-in**, **always start OFF on join**, are keyed by stable `player.id`, require **Survival mode** (`GameMode.Survival`), and automatically **revoke and clear** on:
- Logout (`playerLeave`)
- Respawn or fresh join (`playerSpawn`)
- Dimension change (`playerDimensionChange`)
- Game mode switch out of Survival (`playerGameModeChange`)
- Permission loss (operator demotion or tag removal)
- Explicit reset (`/example:reset`, `/scriptevent example:reset`, or **Reset Abilities** in the menu)

### 1. NoFall (`src/nofall.ts`)
- Uses stable read-only `world.beforeEvents.entityHurt` filtered to `EntityDamageCause.fall`.
- Cancels **only** `fall` damage for an opted-in, authorized Survival player.
- Never cancels mob attacks, lava, fire, fire ticks, explosions (`entityExplosion` / `blockExplosion`), void, drowning, suffocation, magic, projectiles, or damage to any other player or non-player entity.
- Ordinary fall damage resumes immediately after disable, permission loss, reset, respawn, dimension change, or rejoin.

### 2. Hostile-Mob Aura (`src/killaura.ts`)
- **Default starting balance:** `3.0`-block exact Euclidean radius, `10`-tick per-player cooldown, `2 HP` (1 heart) fixed damage, **1 closest visible** allowlisted hostile mob per pulse.
- **Strict allowlist:** Vanilla hostile mobs only (`zombie`, `skeleton`, `creeper`, `spider`, `cave_spider`, `enderman`, `witch`, `blaze`, `ghast`, `wither_skeleton`, `hoglin`, `piglin_brute`, `warden`, `phantom`, `drowned`, `husk`, `stray`, `pillager`, `vindicator`, `evocation_illager`, `ravager`, `slime`, `magma_cube`, `silverfish`, `endermite`, `guardian`, `elder_guardian`, `shulker`, `breeze`, `bogged`, `creaking`, `vex`, `zoglin`, `zombie_villager`, `wither`, `ender_dragon`).
- **Strict exclusions:** Never targets players, villagers (`villager` / `villager_v2`), wandering traders, iron/snow golems, neutral bartering/pack mobs (`piglin`, `zombie_pigman`, `wolf`, `bee`), passive mobs, or **any tamed entity** (`minecraft:is_tamed`, `minecraft:tameable` with `isTamed`, or `minecraft:tamemount` with `isTamed`).
- **Line of sight:** Raycasts from player head to target head against solid blocks (`includePassableBlocks: false`, `includeLiquidBlocks: false`) so mobs behind walls are never struck.
- **Zero idle overhead:** When no player has Hostile Aura enabled, the tick interval returns immediately without calling `dimension.getEntities(...)`.

### Kill Attribution, Armor & Enchantment Parity
- Aura damage is applied via `entity.applyDamage(2, { cause: EntityDamageCause.entityAttack, damagingEntity: player })`.
- **Kill attribution, XP, and drops:** Because `damagingEntity` is the opted-in player, vanilla kill attribution, player-kill loot tables, and XP orb drops credit that player cleanly.
- **Armor & enchantment parity:** Damage is a flat `2 HP` `entityAttack` pulse. Mob armor reduces `entityAttack` damage normally, while the player's held weapon base damage, Sharpness/Smite/Bane, Fire Aspect, Knockback, Looting, and weapon durability are **not** automatically applied by `applyDamage`. Keep these fixed numbers as a conservative baseline until evaluated in a disposable Survival world.

### 3. Bounded Glide (`src/glide.ts`) — Survival Flight Alternative
- Native Survival hover (`/ability mayfly`) is **not supported** on ordinary retail Bedrock Realms without Education Edition + Cheats (see `docs/superpowers/plans/2026-11-22-flight-camera-compatibility.md`).
- **Behavior:** Opt-in, bounded Survival mobility alternative using stable `player.applyKnockback({ x, z }, verticalStrength)` + short-duration `slow_falling` (40 ticks) while airborne.
- **Safety bounds:** Downward `getBlockFromRay` caps upward lift (`0.16`) at `16` blocks AGL (and over void/unbounded drops), horizontal impulse is bounded (`0.65`), `4`-tick cooldown per player, and **Sneak** immediately cancels glide with a Slow Falling landing cushion (touch-safe via `world.afterEvents.playerButtonInput`).
- Vanilla **Elytra** remains the unmodified first-class Survival flight path; Glide automatically stays passive on the ground or in water.

### 4. Rocketless Elytra Boost

- Enable the ability in `/example:menu`, start gliding with an Elytra, then tap **Sneak** to boost in the direction you are looking.
- Boosts use no items and can be repeated once per second. The ability caps the speed it adds and requires an active glide.
- On touch controls, tap the crouch button. Glide cancellation still uses Sneak outside Rocketless Elytra flight.

## Authorization & Permissions (Realm vs. BDS)

`isAuthorized(player)` in `src/policy.ts` grants access if **any** of the following hold:
1. **Realm / Hosted World Operator:** `player.playerPermissionLevel === PlayerPermissionLevel.Operator` (`2`).
2. **Bedrock Dedicated Server (BDS) Operator:** `player.commandPermissionLevel >= CommandPermissionLevel.GameDirectors` (`1`–`4`).
3. **Owner-Tagged Trusted Survival Member:** The player has tag `example:member` or `example:admin`.

Ordinary members (`Member`, `commandPermissionLevel === 0`, no tag) and visitors cannot open toggle controls or activate abilities.

To grant or revoke access for a specific non-operator member:
```mcfunction
/tag <playerName> add example:member
/tag <playerName> remove example:member
```

## In-Game Controls

- **Open Menu:** `/example:menu` (or `/scriptevent example:menu`)
  - Button 1: `NoFall (Fall Damage Only): ON / OFF`
  - Button 2: `Hostile Aura (3b / 10t / 2 HP): ON / OFF`
  - Button 3: `Glide (Bounded 16b): ON / OFF`
  - Button 4: `Rocketless Elytra Boost (tap Sneak): ON / OFF`
  - Button 5: `Reset Abilities`
- **Quick Reset (Self):** `/example:reset` (or `/scriptevent example:reset`) — available to any player at any time to immediately clear their own abilities.
- **Admin / Server Reset All:** `/scriptevent example:reset all` (Server console or authorized operator/admin).

## Development, Build & Verification

```bash
cd addons/example-survival
npm install
npm run typecheck   # Strict tsc --noEmit against @minecraft/server@2.11.0 & @minecraft/server-ui@2.3.0
npm run build       # Compiles ESM JS and creates dist/example-survival.mcpack
npm test            # Builds pack + runs all behavioral and .mcpack integrity tests
```

Output archive: `addons/example-survival/dist/example-survival.mcpack` (reproducible ZIP with POSIX paths and `manifest.json` at archive root).

## Achievement Eligibility Warning

> **Important (Bedrock World Settings):** Activating **any** custom Behavior Pack on a Bedrock world or Realm can permanently **disable Achievements** for that world. Starting in Bedrock `26.50+`, `metadata.product_type: "addon"` no longer preserves Achievements for non-Marketplace behavior packs.
>
> Always test on a **disposable scratch world** first and inspect the **Achievements** status banner in **World Settings → Behavior Packs** before enabling this pack on the live Example Realm Realm.

## Scratch-World Installation & Testing Checklist

1. Build `dist/example-survival.mcpack` with `npm run build`.
2. Import `example-survival.mcpack` into Minecraft Bedrock (double-click on Windows or import into MuMu Android).
3. Create a **new disposable Survival world** (do not touch the live Realm yet).
4. In **World Settings → Behavior Packs**, activate **Example Survival Abilities**.
   - Record the exact client version (e.g. `26.66`), confirm zero Experiment flags are prompted, and note the Achievement eligibility notice shown by Minecraft.
5. Join with both an **Operator** account and an **Ordinary Member** account and verify:
   - Abilities start OFF on join for both players.
   - Ordinary Member running `/example:menu` receives access denied and takes normal fall damage.
   - Operator enables NoFall -> fall from height cancels fall damage, while lava/fire/mob/explosion/void damage still applies; disabling or rejoining immediately restores fall damage.
   - Operator enables Hostile Aura -> damages single closest visible hostile mob within 3 blocks every 10 ticks, ignores mobs behind walls, ignores villagers, pets, and the other player, and credits kills/XP to the operator.
   - Respawn, Nether portal transition, logout, and `/example:reset` all return both toggles to OFF.

## Realm Staging, Deactivation & Rollback

### Staging
1. Download a **fresh backup** of the live Realm world and verify its world slot.
2. Upload the backup into an **empty Realm staging slot** (if available) and attach `example-survival.mcpack` there first.
3. Obtain explicit owner approval before modifying the live Realm slot, changing cheats, or changing Achievement eligibility.

### Turning Off Features vs. Deactivating the Pack
- **Disable for one player:** Open `/example:menu` and toggle an ability OFF, click **Reset Abilities**, or run `/example:reset`.
- **Disable for everyone immediately:** Run `/scriptevent example:reset all` from an operator or server console.
- **Deactivate the pack cleanly:** Open **Realm Settings → Edit World → Behavior Packs**, deactivate **Example Survival Abilities**, and restart the Realm. Because this pack stores no persistent world data, entities, or custom blocks, deactivating it leaves the world completely clean without losing progress.
- **Full Realm backup restore:** Restoring an automatic Realm backup reverts **all gameplay progress** back to the backup timestamp. Reserve backup restore strictly for the Realm owner's explicit decision.
