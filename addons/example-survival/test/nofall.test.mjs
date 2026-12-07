import test from "node:test";
import assert from "node:assert/strict";
import { AbilityRegistry, OWNER_MEMBER_TAG } from "../dist/pack/scripts/policy.js";
import { handleEntityHurtBefore } from "../dist/pack/scripts/nofall.js";
import { createFakeEntity, createFakePlayer, createHurtEvent } from "./helpers.mjs";

test("NoFall cancels real fall damage ONLY for opted-in authorized Survival player", () => {
  const registry = new AbilityRegistry();
  const optedIn = createFakePlayer({ id: "p-opted", playerPermissionLevel: 2, gameMode: "Survival" });
  const otherAuthorized = createFakePlayer({ id: "p-other-op", playerPermissionLevel: 2, gameMode: "Survival" });
  const ordinaryMember = createFakePlayer({ id: "p-member", playerPermissionLevel: 1, gameMode: "Survival" });
  const mob = createFakeEntity({ id: "mob-1", typeId: "minecraft:zombie" });

  assert.equal(registry.setAbility(optedIn, "noFall", true).ok, true);

  const evOpted = createHurtEvent({ hurtEntity: optedIn, cause: "fall", damage: 8 });
  const resOpted = handleEntityHurtBefore(evOpted, registry);
  assert.equal(resOpted.cancelled, true);
  assert.equal(evOpted.cancel, true);

  // Another player (even operator, not opted in) still takes fall damage
  const evOther = createHurtEvent({ hurtEntity: otherAuthorized, cause: "fall", damage: 8 });
  const resOther = handleEntityHurtBefore(evOther, registry);
  assert.equal(resOther.cancelled, false);
  assert.equal(evOther.cancel, false);

  // Ordinary member still takes fall damage
  const evMember = createHurtEvent({ hurtEntity: ordinaryMember, cause: "fall", damage: 8 });
  assert.equal(handleEntityHurtBefore(evMember, registry).cancelled, false);
  assert.equal(evMember.cancel, false);

  // Non-player entity still takes fall damage
  const evMob = createHurtEvent({ hurtEntity: mob, cause: "fall", damage: 8 });
  assert.equal(handleEntityHurtBefore(evMob, registry).cancelled, false);
  assert.equal(evMob.cancel, false);
});

test("NoFall NEVER cancels mob, lava, fire, explosion, void, drowning, suffocation, magic, or other non-fall causes", () => {
  const registry = new AbilityRegistry();
  const player = createFakePlayer({
    id: "p-nofall",
    playerPermissionLevel: 1,
    tags: [OWNER_MEMBER_TAG],
    gameMode: "Survival",
  });
  assert.equal(registry.setAbility(player, "noFall", true).ok, true);

  const nonFallCauses = [
    "entityAttack",
    "lava",
    "fire",
    "fireTick",
    "entityExplosion",
    "blockExplosion",
    "void",
    "drowning",
    "suffocation",
    "magic",
    "projectile",
    "contact",
    "campfire",
    "magma",
    "wither",
    "anvil",
    "fallingBlock",
    "flyIntoWall",
    "sonicBoom",
  ];

  for (const cause of nonFallCauses) {
    const ev = createHurtEvent({ hurtEntity: player, cause, damage: 5 });
    const res = handleEntityHurtBefore(ev, registry);
    assert.equal(res.cancelled, false, `Expected cause "${cause}" not to be cancelled`);
    assert.equal(ev.cancel, false, `Expected event.cancel to stay false for "${cause}"`);
  }
});

test("ordinary fall damage resumes immediately after disable, permission loss, reset, respawn, and rejoin", () => {
  const registry = new AbilityRegistry();
  const player = createFakePlayer({
    id: "p-resume",
    playerPermissionLevel: 1,
    tags: [OWNER_MEMBER_TAG],
    gameMode: "Survival",
  });

  // 1. Disable
  registry.setAbility(player, "noFall", true);
  let ev = createHurtEvent({ hurtEntity: player, cause: "fall", damage: 6 });
  handleEntityHurtBefore(ev, registry);
  assert.equal(ev.cancel, true);

  registry.setAbility(player, "noFall", false);
  ev = createHurtEvent({ hurtEntity: player, cause: "fall", damage: 6 });
  handleEntityHurtBefore(ev, registry);
  assert.equal(ev.cancel, false);

  // 2. Permission loss mid-session
  registry.setAbility(player, "noFall", true);
  player.removeTag(OWNER_MEMBER_TAG);
  ev = createHurtEvent({ hurtEntity: player, cause: "fall", damage: 6 });
  handleEntityHurtBefore(ev, registry);
  assert.equal(ev.cancel, false);
  // Re-adding tag does NOT auto-restore without explicit re-opt-in
  player.addTag(OWNER_MEMBER_TAG);
  ev = createHurtEvent({ hurtEntity: player, cause: "fall", damage: 6 });
  handleEntityHurtBefore(ev, registry);
  assert.equal(ev.cancel, false);

  // 3. Explicit reset
  registry.setAbility(player, "noFall", true);
  registry.resetPlayer(player.id);
  ev = createHurtEvent({ hurtEntity: player, cause: "fall", damage: 6 });
  handleEntityHurtBefore(ev, registry);
  assert.equal(ev.cancel, false);

  // 4. Respawn
  registry.setAbility(player, "noFall", true);
  registry.onPlayerSpawn(player, false);
  ev = createHurtEvent({ hurtEntity: player, cause: "fall", damage: 6 });
  handleEntityHurtBefore(ev, registry);
  assert.equal(ev.cancel, false);

  // 5. Leave + rejoin
  registry.setAbility(player, "noFall", true);
  registry.onPlayerLeave(player.id);
  registry.onPlayerSpawn(player, true);
  ev = createHurtEvent({ hurtEntity: player, cause: "fall", damage: 6 });
  handleEntityHurtBefore(ev, registry);
  assert.equal(ev.cancel, false);

  // 6. Switching out of Survival revokes NoFall and stays OFF when returning to Survival
  registry.setAbility(player, "noFall", true);
  player.setGameMode("Creative");
  ev = createHurtEvent({ hurtEntity: player, cause: "fall", damage: 6 });
  handleEntityHurtBefore(ev, registry);
  assert.equal(ev.cancel, false);

  player.setGameMode("Survival");
  ev = createHurtEvent({ hurtEntity: player, cause: "fall", damage: 6 });
  handleEntityHurtBefore(ev, registry);
  assert.equal(ev.cancel, false);

  // 7. Existing event.cancel = true from another pack is never cleared by NoFall
  const preCancelled = createHurtEvent({ hurtEntity: player, cause: "lava", damage: 4 });
  preCancelled.cancel = true;
  handleEntityHurtBefore(preCancelled, registry);
  assert.equal(preCancelled.cancel, true);
});
