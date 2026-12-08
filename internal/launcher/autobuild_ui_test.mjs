import assert from "node:assert/strict";
import { test } from "node:test";
import "./web/autobuild-core.js";

test("AutoBuild keeps the authored anchor, section, and supply coordinates", () => {
  const defaults = { mode: "semi", algorithm: "adaptive" };
  const config = buildConfig(defaults, {
    anchor_x: -20, anchor_y: 64, anchor_z: 21,
    local_anchor_x: 1, local_anchor_y: 0, local_anchor_z: 0,
    region_enabled: true, region_min_x: 0, region_min_y: 0, region_min_z: 1,
    region_max_x: 1, region_max_y: 2, region_max_z: 3,
    rotation: "90", interval: "4", storage: "9 71 -8\n\n10 71 -8",
  }, "id", { layer: 2 });
  assert.deepEqual(config.anchor, { x: -20, y: 64, z: 21 });
  assert.deepEqual(config.local_anchor, { x: 1, y: 0, z: 0 });
  assert.deepEqual(config.region.max, { x: 1, y: 2, z: 3 });
  assert.equal(config.layer, 2);
  assert.equal(config.rotation, 90);
  assert.equal(config.interval, 4);
  assert.deepEqual(config.storage, [{ x: 9, y: 71, z: -8 }, { x: 10, y: 71, z: -8 }]);
  assert.throws(() => buildConfig(defaults, { anchor_x: "1.5", anchor_y: 0, anchor_z: 0 }, "id"), /integers/);
});

test("AutoBuild commands are scoped to a live session", () => {
  assert.throws(() => buildActionPayload({ target_id: "a" }, "start"), /Join/);
  assert.deepEqual(buildActionPayload({ target_id: "a", session: "fresh" }, "pause", { session: "old", action: "start" }),
    { target_id: "a", session: "fresh", action: "pause" });
});

test("full AutoBuild keeps furnace and workbench permissions explicit", () => {
  const fields = {
    anchor_x: 1, anchor_y: 64, anchor_z: 0, local_anchor_x: 0, local_anchor_y: 0, local_anchor_z: 0,
    mode: "full", material: "full", crafting: true, terrain: false, return_unused: true,
    workbench: "-2 64 1", furnace: "3 63 1", storage: "1 64 2", deposit: "minecraft:dirt, minecraft:gravel",
  };
  const config = buildConfig({}, fields, "structure");
  assert.deepEqual(config.workbench, {x: -2, y: 64, z: 1});
  assert.deepEqual(config.furnace, {x: 3, y: 63, z: 1});
  assert.deepEqual(config.deposit, ["minecraft:dirt", "minecraft:gravel"]);
  assert.equal(config.gather, null);
  assert.equal(config.terrain, false);
  assert.equal(config.crafting, true);
  assert.equal(config.return_unused, true);
  assert.throws(() => buildConfig({}, {...fields, furnace: "3 63"}, "structure"), /three integers/);
});

test("voxel projection culls interior faces and recomputes on rotation", () => {
  const cells = [{ x: 0, y: 0, z: 0, name: "stone" }, { x: 1, y: 0, z: 0, name: "wood", item: "oak_slab" }];
  const faces = buildProjection(cells, Math.PI / 4, Math.PI / 6);
  assert.equal(faces.length, 5);
  assert.ok(faces.some((f) => f.item === "oak_slab"));
  assert.deepEqual(faces.map((f) => f.depth), faces.map((f) => f.depth).sort((a, b) => a - b));
  assert.notDeepEqual(buildProjection(cells, -Math.PI / 4, Math.PI / 6), faces);
  assert.deepEqual(buildProjection([], 0, 0), []);
});

test("AutoBuild preserves guided visualization and Realm-safe settings", () => {
  const config = buildConfig({}, {
    anchor_x: 0, anchor_y: 64, anchor_z: 0,
    local_anchor_x: 0, local_anchor_y: 0, local_anchor_z: 0,
    filter_block: "held", labels: true, auto_select: true, realm_safe: true,
  }, "id");
  assert.equal(config.filter_block, "held");
  assert.equal(config.labels, true);
  assert.equal(config.auto_select, true);
  assert.equal(config.realm_safe, true);
});

test("AutoBuild carries the air place toggle both ways and leaves it out when the form has none", () => {
  const base = { anchor_x: 0, anchor_y: 64, anchor_z: 0, local_anchor_x: 0, local_anchor_y: 0, local_anchor_z: 0 };
  assert.equal(buildConfig({ air_place: false }, { ...base, air_place: true }, "id").air_place, true);
  assert.equal(buildConfig({ air_place: true }, { ...base, air_place: false }, "id").air_place, false);
  assert.equal(buildConfig({ air_place: true }, base, "id").air_place, true); // server default kept
});

test("AutoBuild sends reach and batch size as numbers and the line-of-sight toggle both ways", () => {
  const base = { anchor_x: 0, anchor_y: 64, anchor_z: 0, local_anchor_x: 0, local_anchor_y: 0, local_anchor_z: 0 };
  const config = buildConfig({ reach: 6, blocks_per_tick: 4 }, { ...base, reach: "6.5", blocks_per_tick: "8", line_of_sight: true }, "id");
  assert.strictEqual(config.reach, 6.5);
  assert.strictEqual(config.blocks_per_tick, 8);
  assert.equal(config.line_of_sight, true);
  assert.equal(buildConfig({ line_of_sight: true }, { ...base, line_of_sight: false }, "id").line_of_sight, false);
  const kept = buildConfig({ reach: 6, blocks_per_tick: 4 }, base, "id"); // form without the fields
  assert.strictEqual(kept.reach, 6);
  assert.strictEqual(kept.blocks_per_tick, 4);
});

test("preview fitting keeps large and narrow structures inside the canvas", () => {
  const narrowWall = buildProjection(Array.from({ length: 44 }, (_, y) => ({ x: 0, y, z: 0, name: "stone" })), Math.PI / 4, Math.PI / 6);
  const fitWall = fitProjection(narrowWall, 1000, 400);
  const wallPoints = narrowWall.flatMap((face) => face.points);
  const projectedWall = wallPoints.map(([x, y]) => [fitWall.ox + x * fitWall.scale, fitWall.oy + y * fitWall.scale]);
  assert.ok(Math.min(...projectedWall.map(([x]) => x)) >= 20);
  assert.ok(Math.max(...projectedWall.map(([x]) => x)) <= 980);
  assert.ok(Math.min(...projectedWall.map(([, y]) => y)) >= 20);
  assert.ok(Math.max(...projectedWall.map(([, y]) => y)) <= 380);

  const large = buildProjection(Array.from({ length: 63 * 44 }, (_, i) => ({ x: 0, y: i % 44, z: Math.floor(i / 44), name: "stone" })), Math.PI / 4, Math.PI / 6);
  const fitLarge = fitProjection(large, 1000, 400);
  const largePoint = large.flatMap((face) => face.points).map(([x, y]) => [fitLarge.ox + x * fitLarge.scale, fitLarge.oy + y * fitLarge.scale]);
  assert.ok(Math.min(...largePoint.map(([x]) => x)) >= 20);
  assert.ok(Math.max(...largePoint.map(([x]) => x)) <= 980);
  assert.ok(fitProjection([], 1000, 400) === null);
  assert.ok(fitProjection(narrowWall, 0, 400) === null);
});

test("AutoBuild nudgeAnchor, stepRotation, and nextMirror adjust placement safely", () => {
  assert.equal(nudgeAnchor({ x: 10, y: 64, z: -5 }, "x", 5), 15);
  assert.equal(nudgeAnchor({ x: 10, y: 64, z: -5 }, "z", -16), -21);
  assert.equal(nudgeAnchor({ x: 0, y: 318, z: 0 }, "y", 10), 319);
  assert.equal(nudgeAnchor({ x: 0, y: -60, z: 0 }, "y", -10), -64);
  assert.throws(() => nudgeAnchor({ x: 0, y: 0, z: 0 }, "w", 1), /Unsupported axis/);
  assert.throws(() => nudgeAnchor({ x: 0, y: 0, z: 0 }, "x", 1.5), /integer/);

  assert.equal(stepRotation(0, 90), 90);
  assert.equal(stepRotation(270, 90), 0);
  assert.equal(stepRotation(0, -90), 270);

  assert.equal(nextMirror("none"), "x");
  assert.equal(nextMirror("x"), "z");
  assert.equal(nextMirror("z"), "none");
});

test("AutoBuild preview state allows live placement adjustment and direct Start", () => {
  const beforeApply = buildActionStates({ state: "idle", connected: true, alive: true, hasLibrary: true, buildExists: false, busy: false });
  assert.equal(beforeApply.preview, false);
  assert.equal(beforeApply.start, false);
  assert.equal(beforeApply.apply, false);
  assert.equal(beforeApply.nudge, false);
  assert.equal(beforeApply.stop, true);

  const previewing = buildActionStates({ state: "preview", connected: true, alive: true, hasLibrary: true, buildExists: true, busy: false });
  assert.equal(previewing.start, false);
  assert.equal(previewing.preview, false);
  assert.equal(previewing.apply, false);
  assert.equal(previewing.nudge, false);
  assert.equal(previewing.stop, false);
  assert.equal(previewing.emergency, false);
  assert.equal(previewing.pause, true);
  assert.equal(previewing.takeover, true);
  assert.equal(previewing.resume, true);

  const building = buildActionStates({ state: "running", connected: true, alive: true, hasLibrary: true, buildExists: true, busy: false });
  assert.equal(building.start, true);
  assert.equal(building.preview, true);
  assert.equal(building.peek_solid, true);
  assert.equal(building.apply, true);
  assert.equal(building.nudge, true);
  assert.equal(building.pause, false);
  assert.equal(building.stop, false);
  assert.equal(building.takeover, false);
  assert.equal(building.emergency, false);
  assert.equal(previewing.peek_solid, false);
  assert.equal(beforeApply.peek_solid, false);
});

test("placeAheadOfPlayer computes Bedrock yaw-relative anchor coordinates", () => {
  assert.deepEqual(placeAheadOfPlayer({ x: 10.2, y: 72.9, z: -5.1, yaw: 0, dimension: 0 }, 5), { x: 10, y: 72, z: -1, dimension: 0 });
  assert.deepEqual(placeAheadOfPlayer({ x: 10, y: 72, z: 0, yaw: 90, dimension: 0 }, 5), { x: 5, y: 72, z: 0, dimension: 0 });
  assert.deepEqual(placeAheadOfPlayer({ x: 10, y: 72, z: 0, yaw: 180, dimension: 1 }, 5), { x: 10, y: 72, z: -5, dimension: 1 });
  assert.deepEqual(placeAheadOfPlayer({ x: 10, y: 72, z: 0, yaw: 270, dimension: 2 }, 5), { x: 15, y: 72, z: 0, dimension: 2 });
  assert.throws(() => placeAheadOfPlayer(null, 5), /unavailable/);
});

test("Build's player card shows health and hunger as whole points out of 20", () => {
  assert.equal(outOf20(15.354061), "15 / 20");
  assert.equal(outOf20(12), "12 / 20");
  assert.equal(outOf20(0), "0 / 20");
  assert.equal(outOf20(undefined), "—");
  assert.equal(outOf20(null), "—");
});

test("stackLabel shows stacks plus remainder using the item's own stack size", () => {
  assert.equal(stackLabel(0), "0");
  assert.equal(stackLabel(63), "63");
  assert.equal(stackLabel(64), "1×64");
  assert.equal(stackLabel(148), "2×64+20");
  assert.equal(stackLabel(20, 16), "1×16+4");
  assert.equal(stackLabel(5, 1), "5");
  assert.equal(stackLabel(-3), "0");
  assert.equal(stackLabel(100, undefined), "1×64+36");
});

test("materialPlan counts ready rows, stacks and shulkers, and lists only what is left", () => {
  const rows = [
    { item_name: "minecraft:stone", needed: 1800, missing: 1800, stack_size: 64 },
    { item_name: "minecraft:oak_sign", needed: 20, missing: 20, stack_size: 16 },
    { item_name: "minecraft:glass", needed: 10, missing: 10, stack_size: 64 },
  ];
  const plan = materialPlan(rows, ["minecraft:glass"], false, "Tower");
  assert.equal(plan.total, 3);
  assert.equal(plan.ready, 1);
  assert.equal(plan.slots, 29 + 2); // 1800/64 -> 29 slots, 20/16 -> 2 slots
  assert.equal(plan.shulkers, 2);
  assert.deepEqual(plan.items.map((r) => r.item_name), ["minecraft:stone", "minecraft:oak_sign", "minecraft:glass"]);
  assert.equal(plan.text, "Materials for Tower\n[ ] stone: 28×64+8 (1800)\n[ ] oak sign: 1×16+4 (20)");
});

test("materialPlan treats live rows covered by the inventory as ready and counts only the shortfall", () => {
  const rows = [
    { item_name: "minecraft:dirt", needed: 64, have: 64, missing: 0, stack_size: 64 },
    { item_name: "minecraft:stone", needed: 200, have: 136, missing: 64, stack_size: 64 },
  ];
  const plan = materialPlan(rows, [], true);
  assert.equal(plan.ready, 1);
  assert.equal(plan.items.find((r) => r.item_name === "minecraft:dirt").auto, true);
  assert.equal(plan.slots, 1);
  assert.equal(plan.text, "[ ] stone: 1×64 (64)");
  const done = materialPlan(rows, ["minecraft:stone"], true);
  assert.equal(done.slots, 0);
  assert.equal(done.text, "Everything is gathered.");
  assert.deepEqual(materialPlan(undefined), { items: [], ready: 0, total: 0, slots: 0, shulkers: 0, text: "Everything is gathered." });
});

test("unsupportedNote explains the importer's skip counts in plain words", () => {
  assert.equal(unsupportedNote("block entity data", 24), "24 blocks have extra data (chest contents, sign text, colors) that won't be copied");
  assert.equal(unsupportedNote("block entity data", 1), "1 block has extra data (chest contents, sign text, colors) that won't be copied");
  assert.equal(unsupportedNote("entities", 1), "1 entity (mobs, item frames, armor stands) won't be placed");
  assert.equal(unsupportedNote("entities", 3), "3 entities (mobs, item frames, armor stands) won't be placed");
  assert.equal(unsupportedNote("minecraft:end_portal", 2, (n) => n.replace("minecraft:", "")), "end_portal × 2 · AutoBuild can't place this block");
  assert.equal(unsupportedNote("minecraft:barrier", "x"), "minecraft:barrier × 0 · AutoBuild can't place this block");
});

test("during a build only live options stay editable; everything is editable otherwise", () => {
  for (const name of ["air_place", "auto_select", "realm_safe", "avoid_mobs", "allow_night", "reach", "blocks_per_tick", "line_of_sight", "mode"]) {
    assert.equal(settingLocked(name, true), false, name);
  }
  for (const name of ["anchor_x", "rotation", "material", "storage", "hologram", "replace"]) {
    assert.equal(settingLocked(name, true), true, name);
    assert.equal(settingLocked(name, false), false, name);
  }
});
