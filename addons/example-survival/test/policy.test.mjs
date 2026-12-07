import test from "node:test";
import assert from "node:assert/strict";
import {
  AbilityRegistry,
  OWNER_ADMIN_TAG,
  OWNER_MEMBER_TAG,
  canUseSurvivalAbility,
  isAuthorized,
  isSurvivalMode,
} from "../dist/pack/scripts/policy.js";
import { createFakePlayer } from "./helpers.mjs";

test("authorization distinguishes ordinary member, visitor, operator, BDS admin, and tagged members", () => {
  const visitor = createFakePlayer({ id: "p-vis", playerPermissionLevel: 0, commandPermissionLevel: 0 });
  const ordinaryMember = createFakePlayer({ id: "p-mem", playerPermissionLevel: 1, commandPermissionLevel: 0 });
  const realmOperator = createFakePlayer({ id: "p-op", playerPermissionLevel: 2, commandPermissionLevel: 0 });
  const bdsDirector = createFakePlayer({ id: "p-bds", playerPermissionLevel: 1, commandPermissionLevel: 1 });
  const taggedMember = createFakePlayer({
    id: "p-tag",
    playerPermissionLevel: 1,
    commandPermissionLevel: 0,
    tags: [OWNER_MEMBER_TAG],
  });
  const taggedAdmin = createFakePlayer({
    id: "p-adm",
    playerPermissionLevel: 1,
    commandPermissionLevel: 0,
    tags: [OWNER_ADMIN_TAG],
  });
  const invalidOperator = createFakePlayer({ id: "p-inv", playerPermissionLevel: 2, isValid: false });

  assert.equal(isAuthorized(visitor), false);
  assert.equal(isAuthorized(ordinaryMember), false);
  assert.equal(isAuthorized(realmOperator), true);
  assert.equal(isAuthorized(bdsDirector), true);
  assert.equal(isAuthorized(taggedMember), true);
  assert.equal(isAuthorized(taggedAdmin), true);
  assert.equal(isAuthorized(invalidOperator), false);
});

test("Survival mode gate accepts only GameMode.Survival", () => {
  const survival = createFakePlayer({ gameMode: "Survival", playerPermissionLevel: 2 });
  const creative = createFakePlayer({ gameMode: "Creative", playerPermissionLevel: 2 });
  const adventure = createFakePlayer({ gameMode: "Adventure", playerPermissionLevel: 2 });
  const spectator = createFakePlayer({ gameMode: "Spectator", playerPermissionLevel: 2 });

  assert.equal(isSurvivalMode(survival), true);
  assert.equal(canUseSurvivalAbility(survival), true);

  for (const nonSurvival of [creative, adventure, spectator]) {
    assert.equal(isSurvivalMode(nonSurvival), false);
    assert.equal(canUseSurvivalAbility(nonSurvival), false);
  }
});

test("abilities start disabled on join and require explicit opt-in by authorized Survival players", () => {
  const registry = new AbilityRegistry();
  const op = createFakePlayer({ id: "op-1", playerPermissionLevel: 2, gameMode: "Survival" });
  const member = createFakePlayer({ id: "mem-1", playerPermissionLevel: 1, gameMode: "Survival" });
  const creativeOp = createFakePlayer({ id: "op-2", playerPermissionLevel: 2, gameMode: "Creative" });

  assert.deepEqual(registry.getState(op.id), { noFall: false, killAura: false, glide: false, elytraBoost: false });
  assert.equal(registry.isAbilityActiveFor(op, "noFall"), false);
  assert.equal(registry.isAbilityActiveFor(op, "killAura"), false);

  const memberResult = registry.setAbility(member, "noFall", true);
  assert.equal(memberResult.ok, false);
  assert.equal(memberResult.reason, "unauthorized");
  assert.equal(registry.getState(member.id).noFall, false);

  const creativeResult = registry.setAbility(creativeOp, "killAura", true);
  assert.equal(creativeResult.ok, false);
  assert.equal(creativeResult.reason, "not_survival");
  assert.equal(registry.getState(creativeOp.id).killAura, false);

  const opResult = registry.setAbility(op, "noFall", true);
  assert.equal(opResult.ok, true);
  assert.equal(registry.isAbilityActiveFor(op, "noFall"), true);
  assert.equal(registry.isAbilityActiveFor(op, "killAura"), false);
});

test("state is keyed by stable player.id rather than display name", () => {
  const registry = new AbilityRegistry();
  const playerA = createFakePlayer({ id: "stable-id-A", name: "Alex", playerPermissionLevel: 2 });
  const playerB = createFakePlayer({ id: "stable-id-B", name: "Alex", playerPermissionLevel: 2 });

  assert.equal(registry.setAbility(playerA, "noFall", true).ok, true);
  assert.equal(registry.isAbilityActiveFor(playerA, "noFall"), true);
  assert.equal(registry.isAbilityActiveFor(playerB, "noFall"), false);
});

test("full revocation occurs on logout, permission loss, respawn, dimension change, gamemode change, and reset", () => {
  const registry = new AbilityRegistry();
  const op = createFakePlayer({ id: "op-lifecycle", playerPermissionLevel: 2, gameMode: "Survival" });

  // Logout cleanup
  registry.setAbility(op, "noFall", true);
  registry.setAbility(op, "killAura", true);
  assert.equal(registry.onPlayerLeave(op.id), true);
  assert.deepEqual(registry.getState(op.id), { noFall: false, killAura: false, glide: false, elytraBoost: false });

  // Permission loss immediately revokes active state and stays off even if re-promoted
  registry.setAbility(op, "noFall", true);
  op.setPlayerPermissionLevel(1);
  assert.equal(registry.isAbilityActiveFor(op, "noFall"), false);
  op.setPlayerPermissionLevel(2);
  assert.equal(registry.isAbilityActiveFor(op, "noFall"), false);

  // Respawn cleanup (both initialSpawn=true and initialSpawn=false)
  registry.setAbility(op, "noFall", true);
  assert.equal(registry.onPlayerSpawn(op, false), true);
  assert.deepEqual(registry.getState(op.id), { noFall: false, killAura: false, glide: false, elytraBoost: false });

  registry.setAbility(op, "killAura", true);
  assert.equal(registry.onPlayerSpawn(op, true), true);
  assert.deepEqual(registry.getState(op.id), { noFall: false, killAura: false, glide: false, elytraBoost: false });

  // Dimension change cleanup
  registry.setAbility(op, "noFall", true);
  assert.equal(registry.onPlayerDimensionChange(op.id), true);
  assert.deepEqual(registry.getState(op.id), { noFall: false, killAura: false, glide: false, elytraBoost: false });

  // Game mode change out of Survival revokes
  registry.setAbility(op, "killAura", true);
  assert.equal(registry.onPlayerGameModeChange(op.id, "Creative"), true);
  assert.deepEqual(registry.getState(op.id), { noFall: false, killAura: false, glide: false, elytraBoost: false });

  // Explicit resetPlayer and resetAll
  const op2 = createFakePlayer({ id: "op-2", playerPermissionLevel: 2, gameMode: "Survival" });
  registry.setAbility(op, "noFall", true);
  registry.setAbility(op2, "killAura", true);
  assert.equal(registry.resetPlayer(op.id), true);
  assert.equal(registry.getState(op.id).noFall, false);
  assert.equal(registry.getState(op2.id).killAura, true);

  assert.equal(registry.resetAll(), 1);
  assert.deepEqual(registry.getEnabledPlayerIds("killAura"), []);
});
