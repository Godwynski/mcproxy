# Survival Flight & Free Camera Compatibility Report (Ticket E)

**Target baseline:** Minecraft: Bedrock Edition **1.26.x / 26.66** (protocol `2225`, MuMu Android client) · `@minecraft/server` stable **2.x** (2.10.0 shipped in 1.26.50; 2.11.0 in 1.26.60+)  
**Parent plan:** [2026-11-22-example-bedrock-capabilities.md](./2026-11-22-example-bedrock-capabilities.md) (Ticket E)  
**Evidence standard:** Every row below distinguishes **Documented / API-verified** (Microsoft Learn / Mojang official docs) from **Needs MuMu / Realm test** (empirical verification required on a disposable retail world or test Realm slot before integrating into Tickets D or A).

---

## Executive Verdict (Early Decision for Integrator)

1. **Real Survival Hover (`/ability ... mayfly true`) is UNSUPPORTED on ordinary retail Bedrock Realms without enabling Education Edition + Cheats.**
   - `/ability` is unregistered in standard retail Bedrock worlds and BDS unless the **Education Edition** world flag (`educationFeaturesEnabled=1`) and **Activate Cheats** are enabled.
   - Retail Realms has no in-place Education toggle: enabling it requires downloading the world, enabling Cheats + Education Edition locally (which forks an `[EDU]` copy and **permanently disables Xbox/PS achievements**), and re-uploading via **Replace World**.
   - `@minecraft/server` stable 2.x has **no** `Player.setAbility()` or `mayfly` setter (`Player.isFlying` is read-only).
2. **Recommended path for Example Realm:**
   - **Baseline #1 (Zero world modification):** Vanilla **Elytra** (full Realm & achievement parity).
   - **Approved Add-on Movement Alternative (Ticket D extension, if owner accepts a custom Behavior Pack):** Stable-API **Glide + Bounded Lift** using `Entity.applyKnockback` / `Entity.applyImpulse`, `slow_falling`, downward raycast AGL cap (`Dimension.getBlockFromRay`), energy budget, and touch-safe cancel controls.
   - **Observer View (Separate feature, NOT flight):** Bounded **`minecraft:free` Camera** via `player.camera.setCamera(...)` + `InputPermissionCategory.Movement` lock + mandatory multi-trigger restoration (`player.camera.clear()` + input unlock).

---

## Versioned Compatibility Matrix (Bedrock 1.26.x / 26.66)

| Capability | Mechanism | Retail Local World (No Cheats / No EDU) | BDS (Default `server.properties`) | Retail Bedrock Realm (Ordinary Survival) | Achievements Impact (1.26.x) | Verification Status |
| --- | --- | --- | --- | --- | --- | --- |
| **1. Vanilla Elytra** | Equipped Elytra + Firework Rockets | **Supported** | **Supported** | **Supported** | **Preserved** | **Documented** · Needs MuMu baseline check |
| **2a. Native Survival Hover (Chat Command)** | `/ability <player> mayfly true` | **Unsupported** (command absent without EDU + Cheats) | **Unsupported** (`server.properties` has no EDU toggle; requires `level.dat` edit + `allow-cheats=true`) | **Conditional / Unsupported on ordinary Realm** (requires download → Cheats + EDU `[EDU]` copy → Replace World) | **Permanently disabled** (requires Cheats + EDU) | **Documented** · Needs MuMu `/help ability` & Realm UI check |
| **2b. Native Survival Hover (Script API)** | `Player.setAbility` / `mayfly` setter | **Unsupported** (API does not exist in `@minecraft/server` 2.x; `isFlying` is read-only) | **Unsupported** | **Unsupported** | N/A | **Documented / API-verified** |
| **3. Add-on Glide / Bounded Lift** | `@minecraft/server` 2.x (`applyKnockback` / `applyImpulse`, `addEffect("slow_falling")`, `getBlockFromRay`) | **Supported** (with custom BP) | **Supported** (with custom BP) | **Supported** (with owner-installed BP; no Cheats/EDU required) | **Disabled** (non-Marketplace third-party BPs disable achievements in 1.26.x; Marketplace packs only retain them) | **Documented / API-verified** · Needs MuMu & scratch-world physics test |
| **4a. Free Camera (Chat Command)** | `/camera <player> set minecraft:free ...` | **Conditional** (requires Cheats + Operator / Game Director) | **Conditional** (`allow-cheats=true` + Op) | **Conditional** (requires Cheats + Op) | **Permanently disabled** (requires Cheats) | **Documented** · Needs MuMu scratch test |
| **4b. Free Camera (Script API)** | `player.camera.setCamera("minecraft:free", ...)` + `clear()` | **Supported** (with custom BP; observer-only, NOT flight) | **Supported** (with custom BP) | **Supported** (with owner-installed BP; no Cheats/EDU required) | **Disabled** (third-party BP) | **Documented / API-verified** · Needs MuMu render-boundary & restore test |

> **Achievement Policy Note (Bedrock 1.21.70 → 1.26.60+):** Since Bedrock 1.21.70 (and clarified after hotfixes 26.52 / 26.60 for `MCPE-242586`), **Minecraft Marketplace add-ons** preserve achievements, whereas **third-party / custom behavior packs**, **Activate Cheats**, and **Education Edition** disable achievements on the world. Purely visual resource packs do not disable achievements. Always verify the exact warning banner shown in World Settings on a scratch copy before touching the live Realm.

---

## 1. Vanilla Survival Flight Baseline (Elytra)

**Why it is Baseline #1:** Elytra is the only true airborne traversal available on an unmodified retail Bedrock Realm with **zero cheats, zero behavior packs, zero achievement loss, and zero server-validation mismatch** over the Go proxy.

### Documented Capabilities & Hard Limits
- **Availability:** End-game Survival item (End City ships); works identically across retail local worlds, BDS, and Realms without operator privileges.
- **Sustained Flight:** Requires Firework Rockets (without firework stars, to avoid self-explosion damage) for thrust and consumes Elytra durability (1 point/second; mitigated by Unbreaking III + Mending).
- **No Stationary Hover:** Requires forward airspeed to maintain lift; cannot hover in place for mid-air building or stationary inspection.
- **Equipment Trade-off:** Occupies the chestplate slot (significantly lowers armor/toughness protection while airborne).
- **Hazard & Landing Limits:** High-speed horizontal wall impact deals kinetic damage (`flyIntoWall`); steep dives deal fall damage unless flared, countered with Slow Falling, or landed in water; awkward or unusable in tight 2-block tunnels/caves and underwater.
- **Script API Observability:** Detectable via read-only `Player.isGliding` (`@minecraft/server` 1.6.0+ / 2.x), allowing any future add-on movement ability to yield cleanly when the player is using an Elytra.

---

## 2. Native Survival Hover (`/ability` & Script API)

### 2.1 `/ability <target> mayfly true` Behavior by Environment

| Environment | Requirement to Expose `/ability` | Notes & Caveats |
| --- | --- | --- |
| **Retail Local World** | **Activate Cheats = ON** AND **Education Edition = ON** in World Settings | Enabling Education Edition prompts Minecraft to duplicate the world as an `[EDU]` copy and permanently disables achievements. Without the toggle, `/ability` is not in the standard Bedrock command registry (Microsoft Learn's Bedrock command table jumps from `/aimassist` to `/allowlist`). |
| **Bedrock Dedicated Server (BDS)** | `allow-cheats=true` + Operator (`permissions.json`) **AND** `educationFeaturesEnabled=1` in `worlds/<level>/level.dat` | BDS `server.properties` has **no** Education toggle and **no** Java-style `allow-flight` key. You must either generate/enable the `[EDU]` world in a Bedrock client and copy it to `worlds/`, or edit `level.dat` with a Bedrock NBT editor. |
| **Retail Bedrock Realm** | Offline world download → enable Cheats + Education Edition locally (`[EDU]` copy) → **Replace World** on Realm | Realms settings do not offer an in-place Education toggle. Standalone *Minecraft Education* clients cannot join consumer Bedrock Realms. Permanently disables achievements on that Realm world unless later reverted via backup restore. |

**Known Mojang Bug (`MCPE-168299`):** Explicitly running `/ability <target> mayfly false` while a player is in Survival or Adventure persists across gamemode switches—switching that player to Creative leaves them unable to fly until `/ability <target> mayfly true` is explicitly re-run.

### 2.2 `@minecraft/server` Stable 2.x (1.26.x) API Audit

Verified against Microsoft Learn `@minecraft/server` 2.x reference (`2.0.0` through `2.11.0`):

- **No `Player.setAbility()` or `mayfly` mutator exists** in `@minecraft/server` stable 2.x.
- **`Player.isFlying: boolean` (read-only):** Reports whether the player is currently flying (e.g., Creative, Spectator, or EDU `mayfly`), but cannot grant flight.
- **`minecraft:has_ability` (JSON entity filter):** Tests `mayfly`, `flying`, `flySpeed`, `verticalFlySpeed`, `instabuild`, `invulnerable`, `mute`, `noclip`, `worldbuilder`, `walkSpeed` — read-only predicate only; does not mutate abilities.
- **`EntityCanFlyComponent` (`minecraft:can_fly`):** Mob pathfinding component only (allows AI pathfinder to ignore solid ground); does not grant player hover.
- **`SimulatedPlayer.fly()` / `stopFlying()`:** Exists only on `@minecraft/server-gametest.SimulatedPlayer` for automated GameTest bots, not real players.
- **`player.runCommand("ability ...")` fallback:** Fails on ordinary retail worlds/Realms because `/ability` is unregistered unless Education features are enabled on the world.

**Verdict:** Native Survival hover (`mayfly`) is **Unsupported on ordinary retail Bedrock Realms** (Conditional on Education Edition + Cheats, permanently disabling achievements). Do **not** build Example's default movement path on `mayfly`.

---

## 3. Stable Add-on Movement Alternative (Glide vs Lift / Leap)

Because retail Realms without Education Edition lack `mayfly`, any Survival movement assist must be built exclusively on **stable `@minecraft/server` 2.x** APIs (no experimental flags, no Education toggle, no chat cheats) and clearly named as a distinct ability (**Glide** or **Lift**), never disguised as Creative hover.

### 3.1 Verified `@minecraft/server` 2.x Method Signatures

| API | Verified Stable 2.x Signature | Version / Behavior Notes |
| --- | --- | --- |
| **`Entity.applyKnockback`** | `applyKnockback(horizontalForce: VectorXZ, verticalStrength: number): void` | **2.0.0 breaking change** from 1.x's 4-arg `(directionX, directionZ, horizontalStrength, verticalStrength)`. `VectorXZ` is `{ x: number, z: number }`. Throws `InvalidEntityError`, `UnsupportedFunctionalityError`. Cannot run in restricted-execution mode. |
| **`Entity.applyImpulse`** | `applyImpulse(vector: Vector3): void` | **Enabled on `Player` in stable 2.2.0+** (Bedrock 1.21.110+, with choppiness fixes from 1.21.100). Adds to current velocity; bounds `[-1000, 1000]` per axis. Throws `ArgumentOutOfBoundsError`, `InvalidEntityError`. |
| **`Entity.clearVelocity`** | `clearVelocity(): void` | **Enabled on `Player` in stable 2.2.0+**. Resets entity velocity to zero. Throws `InvalidEntityError`. |
| **`Entity.addEffect` / `removeEffect`** | `addEffect(effectType: EffectType \| string, duration: number, options?: EntityEffectOptions): Effect \| undefined`<br>`removeEffect(effectType: EffectType \| string): boolean` | `duration` in ticks (`[1, 20000000]`; `TicksPerSecond = 20`). Options: `{ amplifier?: number, showParticles?: boolean }`. Used for `"slow_falling"` and `"levitation"`. |
| **`Dimension.getBlockFromRay`** | `getBlockFromRay(location: Vector3, direction: Vector3, options?: BlockRaycastOptions): BlockRaycastHit \| undefined` | Preferred for **Height-Above-Ground (AGL)** checks (`direction: { x: 0, y: -1, z: 0 }`, `{ maxDistance, includeLiquidBlocks: true, includePassableBlocks: false }`). Works reliably inside caves and the Nether (unlike `Dimension.getTopmostBlock`, which hits the Nether bedrock roof). |
| **`Player.inputInfo` & `world.afterEvents.playerButtonInput`** | `player.inputInfo.getButtonState(button: InputButton): ButtonState`<br>`world.afterEvents.playerButtonInput.subscribe(cb, { buttons })` | `InputButton.Jump`, `InputButton.Sneak`; `ButtonState.Pressed`, `ButtonState.Released`. **Critical MuMu Android / Touch caveat:** On touch interfaces, `InputButton.Sneak` is documented to register `Pressed` for **≤ 1 tick** and immediately release even if held. Always use `playerButtonInput` edge events (or toggle/item triggers), never held-Sneak polling. |
| **`Entity.getViewDirection` / `getVelocity` / `isOnGround`** | `getViewDirection(): Vector3`, `getVelocity(): Vector3`, `read-only isOnGround: boolean` | `isOnGround` caveat: documented as always `true` on initial spawn and potentially inaccurate when gravity is altered—combine with `getVelocity().y` and downward raycast. |

### 3.2 Design Comparison: Glide vs Lift / Leap

| Criterion | Option A: **Controlled Glide** (`slow_falling` + bounded forward `applyKnockback`) | Option B: **Bounded Lift / Leap** (short upward `applyKnockback` / `levitation` burst + AGL cap + `slow_falling` landing) |
| --- | --- | --- |
| **Primary Use Case** | Crossing ravines, descending mountains/cliffs, horizontal mobility over terrain | Scaling cliffs/walls, brief aerial vantage, short vertical repositioning |
| **Client Prediction / Smoothness over Proxy** | **High** — `slow_falling` is predicted smoothly by the Bedrock client; periodic small horizontal knockback pulses (`every 4–5 ticks`) avoid harsh rubber-banding | **Medium** — single upward knockback pulse feels crisp; repeated vertical knockback ticks can feel jerky over proxy latency (`levitation` amplifier 1–2 is smoother than tick-spamming impulses, but slower) |
| **Fall Safety** | **Inherently safe** — `slow_falling` prevents fall damage throughout and for a short landing grace window | **Requires explicit landing guard** — must apply short `slow_falling` (e.g., 40–60 ticks) on peak/cancel/energy depletion until touchdown |
| **Abuse / Out-of-Bounds Risk** | **Very Low** — cannot gain unbounded altitude; strictly descends or holds near-level glide | **Bounded** — requires strict **AGL cap** (downward raycast ≤ 16 blocks) + **energy/cooldown budget** so players cannot climb to build limit |
| **MuMu Touch Ergonomics** | Easy: hold Jump while airborne (or toggle via pack menu/item); tap Sneak once to cancel | Easy: tap Jump twice or activate Lift charge (with cooldown HUD in actionbar); tap Sneak once to cancel into Slow Falling |

### 3.3 Concrete Implementable Spec (Recommended for Ticket D/A if Approved)

**Recommended Ability:** **Example Glide + Optional Bounded Lift** (two clearly separated, opt-in switches inside the Ticket D behavior pack; both default **OFF** on join and require operator/authorized-player policy check).

#### A. Shared Guardrails & State Machine
- **Eligibility:** Player is opted in (`example:glide` or `example:lift` enabled in pack session state), in `GameMode.Survival`, valid, not swimming/climbing, and **`!player.isGliding`** (yields immediately to vanilla Elytra).
- **Safe Cancellation (Touch-Compatible):**
  - Any `playerButtonInput` event with `button === InputButton.Sneak && newButtonState === ButtonState.Pressed` **immediately cancels** active Lift/Glide thrust (works on MuMu touch where Sneak only pulses ≤ 1 tick).
  - Pack menu **Reset Abilities** or **Disable** switch cancels immediately.
  - On cancel while airborne (`agl > 2.5`), grant **40 ticks (2 s)** of `slow_falling` (`amplifier: 0, showParticles: false`) for a predictable, non-lethal landing; remove `levitation` immediately if active.
- **Cleanup Triggers:** Clear ability state, remove pack-applied `levitation` (and pack-tracked `slow_falling` once grounded), and reset energy/cooldown on:
  - `world.afterEvents.playerLeave` (purge session map entry by `playerId`)
  - `world.afterEvents.entityDie` (when `deadEntity.id === player.id`)
  - `world.afterEvents.playerDimensionChange`
  - Pack Reset / permission revocation / player respawn.

#### B. Mode 1: **Glide** (Safest First Release)
- **Trigger:** Opted-in player is airborne (`!player.isOnGround` and downward raycast distance ≥ 2.0 blocks) and holding `InputButton.Jump === ButtonState.Pressed` (or toggled active) while descending (`player.getVelocity().y < -0.05`).
- **Physics Loop (every 4 ticks via `system.runInterval`):**
  1. Refresh `player.addEffect("slow_falling", 15, { amplifier: 0, showParticles: false })`.
  2. Read horizontal look vector from `dir = player.getViewDirection()`, normalize `(dir.x, dir.z)` to `(nx, nz)`.
  3. Cap horizontal speed: if `Math.hypot(vel.x, vel.z) < 0.65`, call:
     ```ts
     player.applyKnockback({ x: nx * 0.35, z: nz * 0.35 }, 0.02);
     ```
     *(2-argument `@minecraft/server` 2.x signature — do NOT pass 4 arguments.)*
  4. Decrement **glide stamina** (e.g., max **160 ticks = 8 s** continuous glide; recharges only while `isOnGround` at 2× rate). When stamina reaches 0, stop horizontal knockback pulses while maintaining `slow_falling` until touchdown.
- **Predictable Landing:** As soon as `player.isOnGround` becomes `true` (or downward raycast hits ≤ 0.3 blocks), stop glide loop and let remaining short `slow_falling` expire cleanly.

#### C. Mode 2: **Bounded Lift** (Optional Vertical Burst)
- **Trigger:** Opted-in player triggers Lift via double-Jump edge (`playerButtonInput` `Jump` `Pressed` twice within ≤ 7 ticks) or dedicated opt-in trigger.
- **Altitude Cap (AGL Check):** Cast downward ray from `player.location` with `direction: { x: 0, y: -1, z: 0 }`, `{ maxDistance: 16, includeLiquidBlocks: true, includePassableBlocks: false }`.
  - If `hit === undefined` (player is already > 16 blocks above solid/liquid ground, e.g. over void or high cliff), **refuse Lift** and show actionbar feedback (`Lift blocked: >16m AGL`).
  - Also clamp hard ceiling to `player.location.y < dimension.heightRange.max - 8`.
- **Lift Impulse (Two Tunable Candidates — test both in MuMu):**
  - **Candidate B1 (Discrete Leap — crispest):** Single `player.applyKnockback({ x: nx * 0.25, z: nz * 0.25 }, 0.72)` (≈ 5–7 block vertical boost) + **60 ticks (3 s) cooldown** + automatic `slow_falling` (60 ticks) applied once `vel.y < 0` until grounded.
  - **Candidate B2 (Controlled Levitation Burst — smoothest over latency):** `player.addEffect("levitation", 25, { amplifier: 2, showParticles: false })` (≈ 4–6 block smooth ascent over 1.25 s), cancelable immediately by Sneak tap (removes `levitation` + applies 40 ticks `slow_falling`), followed by **80 ticks (4 s) cooldown**.
- **Ticket D/A Scratch-World Test Plan (Before Merging):**
  1. Unit/policy tests (pure TS): stamina drain/recharge, cooldown gating, AGL refusal when raycast returns `undefined`, Sneak-tap instant cancel state transition, Elytra yield (`isGliding === true`), cleanup on death/dimension/leave.
  2. Scratch-world MuMu tests: Overworld cliff glide, Nether ceiling AGL check (verifies raycast does not confuse Nether roof with floor), End void refusal (`hit === undefined`), rapid Sneak tap on touch screen, Elytra + Glide coexistence, ordinary non-opted-in second player unaffected.

---

## 4. Free Camera Preset (`minecraft:free`) — Observer-Only Specification

### 4.1 Verified Bedrock 1.26.x / `@minecraft/server` 2.x Capabilities

- **Built-in Preset:** `"minecraft:free"` is stable in Bedrock 1.26.x for both `/camera` (requires Cheats + Game Directors/Op) and `@minecraft/server` `player.camera.setCamera(...)` (stable 2.x; runs via behavior pack without enabling chat cheats).
- **Verified 2.x `Camera` API Signatures:**
  ```ts
  player.camera.setCamera("minecraft:free", {
    location: { x, y, z },      // Vector3 (world coordinates)
    rotation: { x: pitch, y: yaw }, // Vector2: pitch clamped [-90, 90], yaw [-180, 180]
    easeOptions?: { easeTime: number, easeType: EasingType }
  });
  player.camera.clear(); // Immediately ends active camera preset & any ease, restores player view
  ```
  - Other verified 2.x option unions: `CameraSetLocationOptions`, `CameraSetPosOptions` (`facingLocation`), `CameraSetFacingOptions` (`facingEntity`), `CameraTargetOptions` (`targetEntity`, `offsetFromTargetCenter`).
  - `setCameraWithEase(preset, easeOptions)` and `setDefaultCamera(preset, easeOptions?)` replace 1.x's `CameraDefaultOptions`.
  - `Camera.isValid: boolean` should be checked before calling `setCamera` or `clear`.
- **Body Input Behavior (Critical Default):** Microsoft Learn explicitly documents that while `"minecraft:free"` is active, **user input is still handled as if the player were in first-person** (they can still walk off ledges, turn, or break/place blocks blindly). To keep the Survival body safely stationary during observer mode, lock movement input via:
  ```ts
  player.inputPermissions.setPermissionCategory(InputPermissionCategory.Movement, false);
  ```
  *(and re-enable on every exit/recovery path).*
- **Rendering & Chunk Distance Limits:**
  - Chunks, lighting, and entity ticking remain centered on the **stationary Survival body**, **not** on the free camera.
  - Microsoft Learn explicitly warns that placing the free camera in unloaded chunks is **unsupported** and produces missing terrain/entities depending on the client's render distance and server simulation distance.
  - `extend_player_rendering` (behavior-pack preset option) improves entity sync between player and camera **only inside already loaded and ticking chunks**. Focus-target tracking auto-detaches at 64 chunks (1024 blocks).
  - **Recommended hard bound for Example:** Clamp free-camera offset to **≤ 32 blocks** (configurable max **48 blocks**) radius around `player.location`, well inside typical Realm simulation/render distance (4–10 chunks).
- **Audio & Player Effects Defaults:**
  - Default audio listener moves with the `"minecraft:free"` camera (can be pinned to the body via `"listener": "player"` in a custom preset inheriting from `"minecraft:free"`).
  - Default `"player_effects": false` prevents fire/blindness overlays from obscuring the camera; player-inside-block blackout is disabled for `"minecraft:free"`.
- **Session Persistence:** Camera preset state does **not** persist across disconnect/rejoin (Minecraft automatically resets the camera on rejoin). However, **`InputPermissionCategory.Movement` lock must be explicitly re-enabled on `playerSpawn`** (with `initialSpawn === true`) if the player disconnected while locked!

### 4.2 Mandatory Restoration Triggers

Every free-camera session **must** invoke a single idempotent `restoreObserverCamera(player)` routine that runs:
1. `if (player.camera.isValid) player.camera.clear();`
2. `player.inputPermissions.setPermissionCategory(InputPermissionCategory.Movement, true);`
3. `player.inputPermissions.setPermissionCategory(InputPermissionCategory.Camera, true);`
4. Clear player's observer-mode session record.

| Trigger | Hook / Mechanism | Required Behavior |
| --- | --- | --- |
| **Menu close / explicit exit** | Pack UI cancel / toggle off / Sneak tap (`playerButtonInput`) | Immediate `restoreObserverCamera(player)` |
| **Damage taken** | `world.afterEvents.entityHurt` (`hurtEntity.id === player.id`) | Immediate `restoreObserverCamera(player)` so the player can react to mobs/hazards |
| **Death** | `world.afterEvents.entityDie` (`deadEntity.id === player.id`) | Immediate restore + purge session record |
| **Dimension change** | `world.afterEvents.playerDimensionChange` | Immediate restore (old world coordinates are invalid in the new dimension) |
| **Disconnect & Rejoin** | `world.afterEvents.playerLeave` + `world.afterEvents.playerSpawn` (`initialSpawn`) | Purge map on `playerLeave`; on `playerSpawn`, unconditionally restore `InputPermissionCategory.Movement` & `Camera` to `true` and call `camera.clear()` if flagged |
| **Panic / Reset** | Pack **Reset Abilities** action (and proxy `.panic` notice reminding user to trigger pack Reset if camera is pack-owned) | Immediate restore across all active camera/input overrides |

### 4.3 Why Free Camera Is Observer-Only (NOT Survival Flight)
- The player's **physical Survival body stays stationary** at its original coordinates: mobs still aggro and damage the body, drowning/burning/hunger still tick on the body, and fall/lava hazards apply to the body.
- **World loading & ticking do not follow the camera**; moving the camera cannot explore unloaded chunks or load farms.
- **Block interaction & inventory pickup remain anchored to the body's reach**, not the camera's floating position.
- Therefore, a passing free-camera test is **never** evidence of Survival flight and must be tracked separately in Example's capability matrix.

---

## 5. Scratch-World Verification Checklist (For Integrator in MuMu)

Execute these commands on a **disposable local retail Bedrock 26.66 world** in MuMu first (and optionally an **empty test Realm slot** — never live Example) to promote each matrix cell from `Documented` to `MuMu Verified` / `Realm Verified`.

### Phase 1 — Retail World WITHOUT Education Edition (Cheats ON for command probing)
1. **Confirm baseline Elytra (Cheats OFF copy first, or Survival):**
   - Equip Elytra + plain Firework Rockets in Survival; verify launch, sustained flight, landing, and achievements status in World Settings (**No warning banner**).
2. **Confirm `/ability` is absent without Education toggle:**
   ```mcfunction
   /help ability
   /ability @s mayfly true
   ```
   - **Expected:** Unknown command / syntax error (`ability` not listed). Record exact output string and classify native hover as **Unsupported (Retail default)**.
3. **Verify `/camera` with `minecraft:free` and movement lock:**
   ```mcfunction
   /inputpermission set @s movement disabled
   /camera @s set minecraft:free pos ~ ~8 ~-8 facing @s
   ```
   - Confirm body stays stationary while camera floats 8 blocks up/back looking at the body.
   - Test render boundary:
     ```mcfunction
     /camera @s set minecraft:free pos ~ ~20 ~-48 facing @s
     /camera @s set minecraft:free pos ~ ~20 ~-128 facing @s
     ```
     Record at what distance chunks/entities stop rendering on MuMu's active render distance.
   - Test restoration (manual, then repeat while taking mob/fall damage, entering a Nether portal, dying, and disconnecting/rejoining):
     ```mcfunction
     /camera @s clear
     /inputpermission set @s movement enabled
     ```
   - **Critical check:** Disconnect while `movement` is `disabled` and camera is `minecraft:free`, then rejoin. Confirm whether camera auto-clears AND whether `movement` remains disabled until re-enabled.

### Phase 2 — Disposable Copy WITH Education Edition Enabled (Optional Conditional Proof)
1. Duplicate scratch world → World Settings → **Activate Cheats = ON** → **Education Edition = ON** (confirm `[EDU]` copy prompt and **Achievements disabled** warning).
2. Run:
   ```mcfunction
   /help ability
   /ability @s mayfly true
   ```
3. Verify in Survival: double-tap jump to hover, ascend/descend, land safely, verify inventory & Survival HUD intact, die & respawn, change dimension (Overworld ↔ Nether), disconnect & rejoin, verify a second non-op player cannot fly.
4. Revoke and test `MCPE-168299`:
   ```mcfunction
   /ability @s mayfly false
   ```
   Confirm hover is immediately revoked in Survival (and note if Creative flight is affected until `mayfly true`).
5. **Realm Slot Check (Empty Test Slot Only):** Open Realm World Settings in MuMu and confirm whether any in-place Education toggle exists (expected: **None** — only Download / Replace World).

### Phase 3 — Behavior Pack Scratch-World Check (When Ticket D Adds Optional Movement/Camera)
1. Import disposable `.mcpack` targeting `@minecraft/server` `2.10.0` (stable, no Experiments enabled, Cheats OFF).
2. Record the exact **Achievements warning** displayed in World Settings for a non-Marketplace behavior pack on Bedrock 26.66.
3. Verify:
   - `applyKnockback({ x, z }, vertical)` (2-arg 2.x signature) executes with zero script errors.
   - Touch Sneak tap fires `playerButtonInput` (`InputButton.Sneak`, `ButtonState.Pressed`) and cancels Glide/Lift immediately.
   - `player.camera.setCamera("minecraft:free", ...)` and `player.camera.clear()` execute without Cheats enabled.
   - Damage, death, dimension change, disconnect/rejoin, and Reset all restore camera + `InputPermissionCategory.Movement`.

### Verification Sign-Off Ledger

| Check | Target | Status | Recorded Build / Notes |
| --- | --- | --- | --- |
| Vanilla Elytra baseline | MuMu Local / Test Realm | **Needs MuMu test** | Confirm protocol `2225` / Bedrock `26.66` |
| `/help ability` absent (no EDU) | MuMu Local | **Needs MuMu test** | Record exact chat error |
| Realm Education toggle absent in UI | Empty Test Realm Slot | **Needs Realm test** | Confirm Download/Replace requirement |
| `[EDU]` `/ability @s mayfly` lifecycle | MuMu Local `[EDU]` copy | **Needs MuMu test** | Optional; only if owner wants `[EDU]` fallback |
| `minecraft:free` render radius & disconnect input-lock | MuMu Local | **Needs MuMu test** | Confirm `playerSpawn` input unlock requirement |
| Custom BP achievement warning (Cheats OFF) | MuMu Local / Test Realm | **Needs MuMu test** | Confirm 26.66 non-Marketplace BP banner |

---

## Official References

- **Script API — `Entity` (`applyKnockback` 2.x, `applyImpulse`, `clearVelocity`, `addEffect`, `removeEffect`, `getViewDirection`, `getVelocity`, `isOnGround`):** https://learn.microsoft.com/en-us/minecraft/creator/scriptapi/minecraft/server/entity?view=minecraft-bedrock-stable
- **Script API — `Player` (`isFlying`, `isGliding`, `inputInfo`, `inputPermissions`, `camera`):** https://learn.microsoft.com/en-us/minecraft/creator/scriptapi/minecraft/server/player?view=minecraft-bedrock-stable
- **Script API — `Camera` (`setCamera`, `clear`, `setCameraWithEase`, `setDefaultCamera`, `fade`):** https://learn.microsoft.com/en-us/minecraft/creator/scriptapi/minecraft/server/camera?view=minecraft-bedrock-stable
- **Script API — `PlayerInputPermissions` & `InputPermissionCategory`:** https://learn.microsoft.com/en-us/minecraft/creator/scriptapi/minecraft/server/playerinputpermissions?view=minecraft-bedrock-stable
- **Script API — `InputInfo` & `PlayerButtonInputAfterEvent` (including touch Sneak ≤ 1 tick note):** https://learn.microsoft.com/en-us/minecraft/creator/scriptapi/minecraft/server/inputinfo?view=minecraft-bedrock-stable
- **Script API — `Dimension.getBlockFromRay` & `BlockRaycastOptions`:** https://learn.microsoft.com/en-us/minecraft/creator/scriptapi/minecraft/server/dimension?view=minecraft-bedrock-stable
- **Script API — `@minecraft/server` Changelog (2.0.0 `applyKnockback` breaking change; 2.2.0 `Player.applyImpulse`; 2.6.0–2.11.0):** https://learn.microsoft.com/en-us/minecraft/creator/scriptapi/minecraft/server/changelog?view=minecraft-bedrock-stable
- **Bedrock 1.26.10 & 1.26.50 Update Notes for Creators:** https://learn.microsoft.com/en-us/minecraft/creator/documents/update1.26.10?view=minecraft-bedrock-stable · https://learn.microsoft.com/en-us/minecraft/creator/documents/update1.26.50?view=minecraft-bedrock-stable
- **Camera System Introduction & Free Camera Preset Tutorial:** https://learn.microsoft.com/en-us/minecraft/creator/documents/CameraSystem/CameraCommandIntroduction?view=minecraft-bedrock-stable · https://learn.microsoft.com/en-us/minecraft/creator/documents/camerasystem/camerapresetfree?view=minecraft-bedrock-stable
- **Minecraft Commands Reference (`/camera` Game Directors + Cheats; absence of `/ability` in retail Bedrock):** https://learn.microsoft.com/en-us/minecraft/creator/commands/commands/camera?view=minecraft-bedrock-stable · https://learn.microsoft.com/en-us/minecraft/creator/commands/commands?view=minecraft-bedrock-stable
- **Minecraft Education Essential Commands (`/ability`, `mayfly`):** https://edusupport.minecraft.net/hc/en-us/articles/360047555451-Essential-Commands
- **Vanilla Elytra & Achievements with Add-Ons Policy:** https://www.minecraft.net/en-us/article/taking-inventory--elytra · https://www.minecraft.net/en-us/article/achievements-now-work-with-add-ons
