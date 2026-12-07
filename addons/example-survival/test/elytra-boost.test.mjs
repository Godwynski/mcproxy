import test from "node:test";
import assert from "node:assert/strict";
import { ElytraBoost } from "../dist/pack/scripts/elytra-boost.js";
import { AbilityRegistry } from "../dist/pack/scripts/policy.js";
import { createFakePlayer } from "./helpers.mjs";

function fixture(options = {}) {
  const registry = new AbilityRegistry();
  const boost = new ElytraBoost(registry);
  const impulses = [];
  const player = Object.assign(createFakePlayer({ playerPermissionLevel: 2, ...options }), {
    isGliding: true,
    isOnGround: false,
    getViewDirection: () => ({ x: 0, y: 0, z: 1 }),
    getVelocity: () => ({ x: 0, y: 0, z: 1 }),
    applyImpulse: (impulse) => impulses.push(impulse),
  });
  const press = (tick, button = "Sneak", state = "Pressed") => boost.onButton(player, button, state, tick);
  return { registry, boost, player, impulses, press };
}

test("an opted-in gliding player can repeatedly boost with Sneak without any item input", () => {
  const { registry, player, impulses, press } = fixture();
  assert.equal(press(100), false);
  assert.equal(registry.setAbility(player, "elytraBoost", true).enabled, true);
  assert.equal(press(100, "Jump"), false);
  assert.equal(press(100, "Sneak", "Released"), false);
  assert.equal(press(100), true);
  assert.deepEqual(impulses, [{ x: 0, y: 0, z: 0.7 }]);
  assert.equal(press(119), false);
  assert.equal(press(120), true);
  assert.equal(impulses.length, 2);
});

test("boost requires active Elytra flight and never pushes past the speed cap", () => {
  const { registry, player, impulses, press } = fixture();
  registry.setAbility(player, "elytraBoost", true);
  player.isGliding = false;
  assert.equal(press(100), false);
  player.isGliding = true;
  player.isOnGround = true;
  assert.equal(press(100), false);
  player.isOnGround = false;
  player.getVelocity = () => ({ x: 0, y: 0, z: 2.2 });
  assert.equal(press(100), false);
  player.getVelocity = () => ({ x: 0, y: 0, z: 2 });
  player.getViewDirection = () => ({ x: 0, y: 3, z: 4 });
  assert.equal(press(100), true);
  assert.ok(Math.abs(impulses[0].y - 0.12) < 1e-9);
  assert.ok(Math.abs(impulses[0].z - 0.16) < 1e-9);
});

test("boost respects authorization and revokes opt-in after demotion or dimension change", () => {
  const { registry, player, impulses, press } = fixture({ playerPermissionLevel: 1 });
  assert.equal(registry.setAbility(player, "elytraBoost", true).reason, "unauthorized");
  assert.equal(press(20), false);
  player.setPlayerPermissionLevel(2);
  registry.setAbility(player, "elytraBoost", true);
  player.setPlayerPermissionLevel(1);
  assert.equal(press(20), false);
  player.setPlayerPermissionLevel(2);
  assert.equal(press(21), false);
  registry.setAbility(player, "elytraBoost", true);
  registry.onPlayerDimensionChange(player.id);
  assert.equal(press(22), false);
  assert.equal(impulses.length, 0);
});

test("a failed impulse or invalid movement state does not consume the cooldown", () => {
  const { registry, boost, player, impulses, press } = fixture();
  registry.setAbility(player, "elytraBoost", true);
  const apply = player.applyImpulse;
  player.applyImpulse = () => { throw new Error("player disconnected"); };
  assert.equal(press(100), false);
  player.applyImpulse = apply;
  player.getViewDirection = () => ({ x: 0, y: 0, z: 0 });
  assert.equal(press(100), false);
  player.getViewDirection = () => ({ x: 0, y: 1, z: 0 });
  assert.equal(press(100), true);
  boost.clearPlayer(player.id);
  assert.equal(press(101), true);
  boost.clearAll();
  assert.equal(press(102), true);
  assert.equal(impulses.length, 3);
});
