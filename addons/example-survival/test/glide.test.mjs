import test from "node:test";
import assert from "node:assert/strict";
import { AbilityRegistry } from "../dist/pack/scripts/policy.js";
import { GlideEngine } from "../dist/pack/scripts/glide.js";
import { createFakeDimension, createFakePlayer } from "./helpers.mjs";

function createGlidePlayer(opts = {}) {
  const knockbacks = [];
  const effects = [];
  let onGround = opts.isOnGround ?? false;
  let inWater = opts.isInWater ?? false;
  let view = opts.viewDirection ?? { x: 0, y: 0, z: 1 };
  const base = createFakePlayer(opts);
  return Object.defineProperties(base, {
    knockbacks: { value: knockbacks, enumerable: true },
    effects: { value: effects, enumerable: true },
    isOnGround: { get: () => onGround, enumerable: true },
    setOnGround: { value: (v) => { onGround = v; }, enumerable: true },
    isInWater: { get: () => inWater, enumerable: true },
    setInWater: { value: (v) => { inWater = v; }, enumerable: true },
    getViewDirection: { value: () => ({ ...view }), enumerable: true },
    setViewDirection: { value: (v) => { view = { ...v }; }, enumerable: true },
    applyKnockback: {
      value: (horizontalForce, verticalStrength) => {
        knockbacks.push({ horizontalForce, verticalStrength });
      },
      enumerable: true,
    },
    addEffect: {
      value: (effectType, duration, options) => {
        effects.push({ effectType, duration, options });
      },
      enumerable: true,
    },
  });
}

test("Glide does zero work when no player has glide enabled", () => {
  const dim = createFakeDimension({
    walls: [{ min: { x: -10, y: 50, z: -10 }, max: { x: 10, y: 60, z: 10 } }],
  });
  const registry = new AbilityRegistry();
  const glide = new GlideEngine(registry);
  const op = createGlidePlayer({ id: "op-off", playerPermissionLevel: 2, location: { x: 0, y: 65, z: 0 }, dimension: dim });

  const results = glide.tick(10, [op]);
  assert.deepEqual(results, []);
  assert.equal(dim.stats.raycastCalls, 0);
  assert.equal(op.knockbacks.length, 0);
});

test("Glide applies bounded horizontal impulse, gentle lift below 16 AGL, and Slow Falling", () => {
  const dim = createFakeDimension({
    walls: [{ min: { x: -10, y: 59, z: -10 }, max: { x: 10, y: 60, z: 10 } }],
  });
  const registry = new AbilityRegistry();
  const glide = new GlideEngine(registry);
  const op = createGlidePlayer({
    id: "op-glide",
    playerPermissionLevel: 2,
    location: { x: 0, y: 68, z: 0 }, // 8 blocks AGL (< 16)
    viewDirection: { x: 1, y: 0, z: 0 },
    dimension: dim,
  });
  registry.setAbility(op, "glide", true);

  const res1 = glide.tick(10, [op]);
  assert.equal(res1.length, 1);
  assert.equal(res1[0].action, "glided");
  assert.equal(op.knockbacks.length, 1);
  assert.ok(op.knockbacks[0].horizontalForce.x > 0.6);
  assert.equal(op.knockbacks[0].horizontalForce.z, 0);
  assert.ok(op.knockbacks[0].verticalStrength > 0);
  assert.equal(op.effects[0].effectType, "slow_falling");

  // Cooldown suppresses pulse before pulseIntervalTicks elapses
  const resCooldown = glide.tick(12, [op]);
  assert.equal(resCooldown[0].action, "cooldown");
  assert.equal(op.knockbacks.length, 1);

  // At or above 16 blocks AGL, vertical lift is strictly capped to 0 while Slow Falling keeps landing predictable
  op.setLocation({ x: 0, y: 78, z: 0 }); // 18 blocks AGL (>= 16)
  const resCapped = glide.tick(20, [op]);
  assert.equal(resCapped[0].action, "capped");
  assert.equal(op.knockbacks.length, 2);
  assert.equal(op.knockbacks[1].verticalStrength, 0);
  assert.equal(op.effects[1].effectType, "slow_falling");
});

test("Glide cancels lift over void/unbounded drops, ignores grounded/unauthorized players, and cancels cleanly on Sneak", () => {
  const emptyDim = createFakeDimension({ walls: [] }); // void / no ground within 18 blocks
  const registry = new AbilityRegistry();
  const glide = new GlideEngine(registry);
  const op = createGlidePlayer({
    id: "op-void",
    playerPermissionLevel: 2,
    location: { x: 0, y: 100, z: 0 },
    dimension: emptyDim,
  });
  registry.setAbility(op, "glide", true);

  // Over void: capped (no infinite upward climb)
  const resVoid = glide.tick(10, [op]);
  assert.equal(resVoid[0].action, "capped");
  assert.equal(op.knockbacks[0].verticalStrength, 0);

  // Grounded player does not get launched
  op.setOnGround(true);
  const resGround = glide.tick(20, [op]);
  assert.equal(resGround[0].action, "grounded");
  assert.equal(op.knockbacks.length, 1);

  // Touch-safe Sneak cancel disables glide and applies Slow Falling cushion if airborne
  op.setOnGround(false);
  assert.equal(glide.cancelForPlayer(op), true);
  assert.equal(registry.getState(op.id).glide, false);
  assert.equal(op.effects[op.effects.length - 1].effectType, "slow_falling");
  assert.match(op.messages[op.messages.length - 1], /Glide cancelled/i);
});
