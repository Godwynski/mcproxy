import test from "node:test";
import assert from "node:assert/strict";
import { AbilityRegistry, OWNER_MEMBER_TAG } from "../dist/pack/scripts/policy.js";
import { DEFAULT_KILLAURA_CONFIG, KillAuraEngine } from "../dist/pack/scripts/killaura.js";
import { createFakeDimension, createFakeEntity, createFakePlayer } from "./helpers.mjs";

test("KillAura skips all dimension scans when no player has aura enabled", () => {
  const registry = new AbilityRegistry();
  const engine = new KillAuraEngine(registry);
  const dim = createFakeDimension({
    entities: [createFakeEntity({ id: "z1", typeId: "minecraft:zombie", location: { x: 1.5, y: 64, z: 0 } })],
  });
  const op = createFakePlayer({ id: "op-1", playerPermissionLevel: 2, dimension: dim });

  const results = engine.tick(100, [op]);
  assert.deepEqual(results, []);
  assert.equal(dim.stats.getEntitiesCalls, 0);
  assert.equal(dim.stats.raycastCalls, 0);
});

test("KillAura enforces exact 3.0-block radius boundary (hits at 3.0, misses at 3.01)", () => {
  assert.equal(DEFAULT_KILLAURA_CONFIG.radius, 3.0);
  assert.equal(DEFAULT_KILLAURA_CONFIG.cooldownTicks, 10);
  assert.equal(DEFAULT_KILLAURA_CONFIG.damage, 2);

  const registry = new AbilityRegistry();
  const engine = new KillAuraEngine(registry);

  const zombieAt301 = createFakeEntity({
    id: "z-301",
    typeId: "minecraft:zombie",
    location: { x: 3.01, y: 64, z: 0 },
  });
  const dim = createFakeDimension({ entities: [zombieAt301] });
  const player = createFakePlayer({
    id: "p-bound",
    playerPermissionLevel: 2,
    location: { x: 0, y: 64, z: 0 },
    dimension: dim,
  });
  registry.setAbility(player, "killAura", true);

  let results = engine.tick(10, [player]);
  assert.equal(results.length, 0);
  assert.equal(zombieAt301.damageLog.length, 0);

  const zombieAt300 = createFakeEntity({
    id: "z-300",
    typeId: "minecraft:zombie",
    location: { x: 3.0, y: 64, z: 0 },
  });
  dim.setEntities([zombieAt301, zombieAt300]);

  results = engine.tick(11, [player]);
  assert.equal(results.length, 1);
  assert.equal(results[0].targetId, "z-300");
  assert.equal(zombieAt300.damageLog.length, 1);
  assert.equal(zombieAt300.damageLog[0].amount, 2);
  assert.equal(zombieAt300.damageLog[0].options.cause, "entityAttack");
  assert.equal(zombieAt300.damageLog[0].options.damagingEntity, player);
  assert.equal(zombieAt301.damageLog.length, 0);
});

test("KillAura blocks targets behind solid walls and picks closest visible hostile mob", () => {
  const registry = new AbilityRegistry();
  const engine = new KillAuraEngine(registry);

  const blockedZombie = createFakeEntity({
    id: "z-blocked",
    typeId: "minecraft:zombie",
    location: { x: 2.0, y: 64, z: 0 },
  });
  const visibleFurtherSkeleton = createFakeEntity({
    id: "s-visible",
    typeId: "minecraft:skeleton",
    location: { x: -2.5, y: 64, z: 0 },
  });
  const visibleEvenFurtherCreeper = createFakeEntity({
    id: "c-visible",
    typeId: "minecraft:creeper",
    location: { x: 0, y: 64, z: 2.8 },
  });

  // Solid stone wall between player (x=0) and blockedZombie (x=2.0)
  const dim = createFakeDimension({
    entities: [blockedZombie, visibleFurtherSkeleton, visibleEvenFurtherCreeper],
    walls: [{ min: { x: 0.9, y: 63, z: -1 }, max: { x: 1.5, y: 67, z: 1 } }],
  });
  const player = createFakePlayer({
    id: "p-los",
    playerPermissionLevel: 2,
    location: { x: 0, y: 64, z: 0 },
    dimension: dim,
  });
  registry.setAbility(player, "killAura", true);

  const results = engine.tick(20, [player]);
  assert.equal(results.length, 1);
  assert.equal(results[0].targetId, "s-visible");
  assert.equal(blockedZombie.damageLog.length, 0);
  assert.equal(visibleFurtherSkeleton.damageLog.length, 1);
  assert.equal(visibleEvenFurtherCreeper.damageLog.length, 0);
});

test("KillAura enforces 10-tick cooldown per player and hits only one mob per pulse", () => {
  const registry = new AbilityRegistry();
  const engine = new KillAuraEngine(registry);

  const z1 = createFakeEntity({ id: "z1", typeId: "minecraft:zombie", location: { x: 1.0, y: 64, z: 0 } });
  const z2 = createFakeEntity({ id: "z2", typeId: "minecraft:husk", location: { x: 1.5, y: 64, z: 0 } });
  const dim = createFakeDimension({ entities: [z2, z1] });
  const player = createFakePlayer({
    id: "p-cd",
    playerPermissionLevel: 2,
    location: { x: 0, y: 64, z: 0 },
    dimension: dim,
  });
  registry.setAbility(player, "killAura", true);

  assert.equal(engine.tick(100, [player]).length, 1);
  assert.equal(z1.damageLog.length, 1);
  assert.equal(z2.damageLog.length, 0);

  // Ticks 101..109 must not attack (and should not even scan)
  const scansBefore = dim.stats.getEntitiesCalls;
  for (let t = 101; t <= 109; t++) {
    assert.equal(engine.tick(t, [player]).length, 0);
  }
  assert.equal(dim.stats.getEntitiesCalls, scansBefore);
  assert.equal(z1.damageLog.length, 1);

  // Tick 110 (10 ticks later) attacks again
  assert.equal(engine.tick(110, [player]).length, 1);
  assert.equal(z1.damageLog.length, 2);
});

test("KillAura strictly excludes players, villagers, wandering traders, golems, pets/tamed entities, and passive mobs", () => {
  const registry = new AbilityRegistry();
  const engine = new KillAuraEngine(registry);

  const otherPlayer = createFakePlayer({
    id: "p-other",
    location: { x: 1.0, y: 64, z: 0 },
  });
  const villager = createFakeEntity({ id: "e-vil", typeId: "minecraft:villager_v2", location: { x: 1.1, y: 64, z: 0 } });
  const villagerLegacy = createFakeEntity({ id: "e-vil1", typeId: "minecraft:villager", location: { x: 1.15, y: 64, z: 0 } });
  const trader = createFakeEntity({ id: "e-trd", typeId: "minecraft:wandering_trader", location: { x: 1.2, y: 64, z: 0 } });
  const ironGolem = createFakeEntity({ id: "e-ig", typeId: "minecraft:iron_golem", location: { x: 1.25, y: 64, z: 0 } });
  const snowGolem = createFakeEntity({ id: "e-sg", typeId: "minecraft:snow_golem", location: { x: 1.3, y: 64, z: 0 } });
  const tamedWolf = createFakeEntity({
    id: "e-wolf",
    typeId: "minecraft:wolf",
    location: { x: 1.35, y: 64, z: 0 },
    components: { "minecraft:is_tamed": {}, "minecraft:tameable": { isTamed: true } },
  });
  const tamedCustomHostileTag = createFakeEntity({
    id: "e-tamed-slime",
    typeId: "minecraft:slime",
    location: { x: 1.4, y: 64, z: 0 },
    components: { "minecraft:is_tamed": {} },
  });
  const tamedMountHostile = createFakeEntity({
    id: "e-tamed-mount",
    typeId: "minecraft:ravager",
    location: { x: 1.45, y: 64, z: 0 },
    components: { "minecraft:tamemount": { isTamed: true } },
  });
  const tamedTameableHostile = createFakeEntity({
    id: "e-tamed-tameable",
    typeId: "minecraft:zombie",
    location: { x: 1.48, y: 64, z: 0 },
    components: { "minecraft:tameable": { isTamed: true } },
  });
  const cow = createFakeEntity({ id: "e-cow", typeId: "minecraft:cow", location: { x: 1.5, y: 64, z: 0 } });
  const cat = createFakeEntity({ id: "e-cat", typeId: "minecraft:cat", location: { x: 1.6, y: 64, z: 0 } });
  const allay = createFakeEntity({ id: "e-allay", typeId: "minecraft:allay", location: { x: 1.7, y: 64, z: 0 } });
  const piglinNeutral = createFakeEntity({ id: "e-pig", typeId: "minecraft:piglin", location: { x: 1.8, y: 64, z: 0 } });

  const dim = createFakeDimension({
    entities: [
      otherPlayer,
      villager,
      villagerLegacy,
      trader,
      ironGolem,
      snowGolem,
      tamedWolf,
      tamedCustomHostileTag,
      tamedMountHostile,
      tamedTameableHostile,
      cow,
      cat,
      allay,
      piglinNeutral,
    ],
  });

  const player = createFakePlayer({
    id: "p-safe",
    playerPermissionLevel: 2,
    location: { x: 0, y: 64, z: 0 },
    dimension: dim,
  });
  registry.setAbility(player, "killAura", true);

  const results = engine.tick(50, [player, otherPlayer]);
  assert.equal(results.length, 0);
  for (const e of [
    villager,
    villagerLegacy,
    trader,
    ironGolem,
    snowGolem,
    tamedWolf,
    tamedCustomHostileTag,
    tamedMountHostile,
    tamedTameableHostile,
    cow,
    cat,
    allay,
    piglinNeutral,
  ]) {
    assert.equal(e.damageLog.length, 0, `Entity ${e.typeId} (${e.id}) must never be damaged`);
  }
});

test("KillAura skips invalid, despawned, or already-dead entities without throwing", () => {
  const registry = new AbilityRegistry();
  const engine = new KillAuraEngine(registry);

  const despawned = createFakeEntity({
    id: "z-despawn",
    typeId: "minecraft:zombie",
    location: { x: 1.0, y: 64, z: 0 },
    isValid: false,
  });
  const dead = createFakeEntity({
    id: "z-dead",
    typeId: "minecraft:zombie",
    location: { x: 1.2, y: 64, z: 0 },
    health: 0,
  });
  const alive = createFakeEntity({
    id: "z-alive",
    typeId: "minecraft:breeze",
    location: { x: 2.2, y: 64, z: 0 },
    health: 30,
  });

  const dim = createFakeDimension({ entities: [despawned, dead, alive] });
  const player = createFakePlayer({
    id: "p-invalid",
    playerPermissionLevel: 2,
    location: { x: 0, y: 64, z: 0 },
    dimension: dim,
  });
  registry.setAbility(player, "killAura", true);

  const results = engine.tick(60, [player]);
  assert.equal(results.length, 1);
  assert.equal(results[0].targetId, "z-alive");
  assert.equal(alive.damageLog.length, 1);
  assert.equal(despawned.damageLog.length, 0);
  assert.equal(dead.damageLog.length, 0);
});

test("KillAura revokes and skips unauthorized or non-Survival players and cleans up on leave/respawn/dimension/reset", () => {
  const registry = new AbilityRegistry();
  const engine = new KillAuraEngine(registry);
  const zombie = createFakeEntity({ id: "z1", typeId: "minecraft:zombie", location: { x: 1.5, y: 64, z: 0 } });
  const dim = createFakeDimension({ entities: [zombie] });

  const player = createFakePlayer({
    id: "p-auth",
    playerPermissionLevel: 1,
    tags: [OWNER_MEMBER_TAG],
    gameMode: "Survival",
    location: { x: 0, y: 64, z: 0 },
    dimension: dim,
  });

  // Enable, attack at tick 10
  registry.setAbility(player, "killAura", true);
  assert.equal(engine.tick(10, [player]).length, 1);

  // Mid-session tag removal revokes immediately
  player.removeTag(OWNER_MEMBER_TAG);
  assert.equal(engine.tick(25, [player]).length, 0);
  assert.equal(registry.getState(player.id).killAura, false);

  // Restore tag, re-opt-in, switch to Creative -> revokes
  player.addTag(OWNER_MEMBER_TAG);
  registry.setAbility(player, "killAura", true);
  player.setGameMode("Creative");
  assert.equal(engine.tick(40, [player]).length, 0);
  assert.equal(registry.getState(player.id).killAura, false);

  // Back to Survival, re-opt-in, reset clears cooldown too so immediate re-opt-in can strike
  player.setGameMode("Survival");
  registry.setAbility(player, "killAura", true);
  assert.equal(engine.tick(50, [player]).length, 1);
  registry.resetPlayer(player.id);
  engine.clearPlayer(player.id);
  assert.equal(engine.tick(51, [player]).length, 0);

  // Dimension change & leave cleanup
  registry.setAbility(player, "killAura", true);
  registry.onPlayerDimensionChange(player.id);
  engine.clearPlayer(player.id);
  assert.equal(engine.tick(70, [player]).length, 0);

  registry.setAbility(player, "killAura", true);
  registry.onPlayerLeave(player.id);
  engine.clearPlayer(player.id);
  assert.equal(engine.tick(90, [player]).length, 0);
});

test("KillAura enforces 3D diagonal radius boundary, isolated per-player cooldowns, and empty-pulse non-cooldown", () => {
  const registry = new AbilityRegistry();
  const engine = new KillAuraEngine(registry);

  // Distance sqrt(2^2 + 2^2 + 1^2) = sqrt(9) = 3.0 exact -> HIT
  const diagHit = createFakeEntity({
    id: "z-diag-hit",
    typeId: "minecraft:enderman",
    location: { x: 2, y: 66, z: 1 },
  });
  // Distance sqrt(2^2 + 2^2 + 1.1^2) = 3.0348 -> MISS
  const diagMiss = createFakeEntity({
    id: "z-diag-miss",
    typeId: "minecraft:witch",
    location: { x: 2, y: 66, z: 1.1 },
  });
  const dim = createFakeDimension({ entities: [diagMiss] });
  const p1 = createFakePlayer({ id: "p1", playerPermissionLevel: 2, location: { x: 0, y: 64, z: 0 }, dimension: dim });
  const p2 = createFakePlayer({ id: "p2", playerPermissionLevel: 2, location: { x: 0, y: 64, z: 0 }, dimension: dim });
  registry.setAbility(p1, "killAura", true);
  registry.setAbility(p2, "killAura", true);

  // Tick 10: only out-of-range mob -> zero hits, cooldown NOT consumed
  assert.equal(engine.tick(10, [p1, p2]).length, 0);

  // Tick 11: diagHit enters range -> both p1 and p2 can strike independently without waiting 10 ticks
  dim.setEntities([diagMiss, diagHit]);
  const res = engine.tick(11, [p1, p2]);
  assert.equal(res.length, 2);
  assert.equal(diagHit.damageLog.length, 2);
  assert.equal(diagMiss.damageLog.length, 0);
});

test("KillAura handles applyDamage errors safely without consuming cooldown", () => {
  const registry = new AbilityRegistry();
  const engine = new KillAuraEngine(registry);

  let shouldFail = true;
  const flakyMob = createFakeEntity({
    id: "z-flaky",
    typeId: "minecraft:warden",
    location: { x: 1.5, y: 64, z: 0 },
    onApplyDamage() {
      if (shouldFail) {
        throw new Error("Simulated transient engine error");
      }
      return true;
    },
  });
  const dim = createFakeDimension({ entities: [flakyMob] });
  const player = createFakePlayer({ id: "p-err", playerPermissionLevel: 2, dimension: dim });
  registry.setAbility(player, "killAura", true);

  assert.equal(engine.tick(100, [player]).length, 0);
  shouldFail = false;
  // Next tick immediately succeeds because failed attempt did not set cooldown
  assert.equal(engine.tick(101, [player]).length, 1);
  assert.equal(flakyMob.damageLog.length, 1);
});

test("KillAura allowlist covers all required vanilla hostile mob families", () => {
  const registry = new AbilityRegistry();
  const requiredHostiles = [
    "minecraft:zombie",
    "minecraft:skeleton",
    "minecraft:creeper",
    "minecraft:spider",
    "minecraft:cave_spider",
    "minecraft:enderman",
    "minecraft:witch",
    "minecraft:blaze",
    "minecraft:ghast",
    "minecraft:wither_skeleton",
    "minecraft:hoglin",
    "minecraft:piglin_brute",
    "minecraft:warden",
    "minecraft:phantom",
    "minecraft:drowned",
    "minecraft:husk",
    "minecraft:stray",
    "minecraft:pillager",
    "minecraft:vindicator",
    "minecraft:evocation_illager",
    "minecraft:ravager",
    "minecraft:slime",
    "minecraft:magma_cube",
    "minecraft:silverfish",
    "minecraft:endermite",
    "minecraft:guardian",
    "minecraft:elder_guardian",
    "minecraft:shulker",
    "minecraft:breeze",
    "minecraft:bogged",
  ];

  const player = createFakePlayer({ id: "p-allow", playerPermissionLevel: 2, location: { x: 0, y: 64, z: 0 } });
  registry.setAbility(player, "killAura", true);

  let tick = 100;
  for (const typeId of requiredHostiles) {
    const engine = new KillAuraEngine(registry);
    const mob = createFakeEntity({ id: `m-${typeId}`, typeId, location: { x: 1.5, y: 64, z: 0 } });
    player.setDimension(createFakeDimension({ entities: [mob] }));
    const hits = engine.tick(tick, [player]);
    assert.equal(hits.length, 1, `Expected hostile mob "${typeId}" to be targeted`);
    assert.equal(mob.damageLog.length, 1);
    tick += 20;
  }
});
