import assert from "node:assert/strict";
import { test } from "node:test";
import "./web/core.js";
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

  const building = buildActionStates({ state: "running", connected: true, alive: true, hasLibrary: true, buildExists: true, busy: false });
  assert.equal(building.start, true);
  assert.equal(building.preview, true);
  assert.equal(building.peek_solid, true);
  assert.equal(building.apply, true);
  assert.equal(building.nudge, true);
  assert.equal(building.stop, false);
  assert.equal(buildActionStates({ state: "running", connected: true, buildExists: true, busy: true }).stop, false, "Stop never waits for another request");
  assert.equal(previewing.peek_solid, false);
  assert.equal(beforeApply.peek_solid, false);
});

test("placeAheadOfPlayer computes Bedrock yaw-relative anchor coordinates", () => {
  assert.deepEqual(placeAheadOfPlayer({ x: 10.2, y: 72.5, z: -5.1, yaw: 0, dimension: 0 }, 5), { x: 10, y: 72, z: -1, dimension: 0 });
  // On a village path the feet are at 71.9375, but the block to build on is still at 72.
  assert.deepEqual(placeAheadOfPlayer({ x: 10.2, y: 71.9375, z: -5.1, yaw: 0, dimension: 0 }, 5), { x: 10, y: 72, z: -1, dimension: 0 });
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

test("the job bar only holds what can be done in this state", () => {
  const bar = (state) => ["preview", "peek_solid", "start", "stop"].filter((a) => !buildActionHidden(a, state));
  assert.deepEqual(bar("idle"), ["preview", "peek_solid", "start"]);
  assert.deepEqual(bar("preview"), ["preview", "peek_solid", "start", "stop"]);
  assert.deepEqual(bar("running"), ["stop"]);
  assert.deepEqual(bar("paused"), ["preview", "peek_solid", "start"]);
  assert.equal(buildActionHidden("verify", "running"), false);
});

test("the start button says whether it continues the job", () => {
  assert.equal(startLabel("idle", false), "Start build");
  assert.equal(startLabel("paused", false), "Resume build");
  assert.equal(startLabel("paused", true), "Start build"); // new settings: not the same job
  assert.equal(startLabel("complete", false), "Start build");
});

test("whyBlocked names the first thing to do about a disabled control", () => {
  const ready = { connected: true, alive: true, hasLibrary: true, activeBuild: false };
  assert.match(whyBlocked({}), /^Join a world/);
  assert.match(whyBlocked({ ...ready, alive: false }), /alive/);
  assert.match(whyBlocked({ ...ready, hasLibrary: false }), /structure/);
  assert.match(whyBlocked({ ...ready, activeBuild: true }, "Pick a layer."), /^Stop the build/);
  assert.equal(whyBlocked(ready, "Pick a layer."), "Pick a layer.");
  assert.equal(whyBlocked(ready), "One moment.", "only a running request is left");
});

test("jobShown hides another structure's numbers unless that job is still at work", () => {
  const job = (state) => ({ state, config: { structure_id: "a" } });
  assert.equal(jobShown(job("paused"), "a"), true);
  assert.equal(jobShown(job("complete"), ""), true, "nothing else picked");
  for (const state of ["idle", "ready", "paused", "stopped", "complete"]) assert.equal(jobShown(job(state), "b"), false, state);
  for (const state of ["running", "cleanup", "preview"]) assert.equal(jobShown(job(state), "b"), true, state);
  assert.equal(jobShown({ ...job("stopped"), scaffolds: 3 }, "b"), true, "Remove scaffolding must stay in reach");
  assert.equal(jobShown(undefined, "b"), false);
  assert.equal(jobShown({ state: "idle", config: {} }, ""), false);
});

test("idleText tells a stopped build to resume, not to start over", () => {
  assert.match(idleText("paused", false), /^Resume build/);
  assert.match(idleText("stopped", false), /^Resume build/);
  assert.match(idleText("paused", true), /^Start build/, "new settings start a new job");
  assert.match(idleText("complete", false), /in place/);
  assert.match(idleText("idle", false), /^Set the anchor/);
});

test("gatherSummary counts in words and only calls things missing when the inventory is known", () => {
  const rows = (needed, missing) => [{ item_name: "minecraft:stone", needed, missing, stack_size: 64 }];
  assert.equal(gatherSummary(materialPlan(rows(18, 18), [], false), false), "1 stack needed");
  assert.equal(gatherSummary(materialPlan(rows(130, 70), [], true), true), "0 / 1 ready, 2 stacks to get");
  assert.equal(gatherSummary(materialPlan(rows(18, 0), [], true), true), "All gathered");
  assert.equal(gatherSummary(materialPlan(rows(64 * 28, 64 * 28), [], true), true), "0 / 1 ready, 28 stacks to get (about 2 shulkers)");
  assert.equal(gatherSummary(materialPlan([]), true), "");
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
  assert.deepEqual(materialPlan(undefined), { items: [], ready: 0, total: 0, slots: 0, shulkers: 0, support: "", text: "Everything is gathered." });
});

test("unsupportedNote explains the importer's skip counts in plain words", () => {
  assert.equal(unsupportedNote("block entity data", 24), "24 blocks have extra data (chest contents, sign text, colors) that won't be copied");
  assert.equal(unsupportedNote("block entity data", 1), "1 block has extra data (chest contents, sign text, colors) that won't be copied");
  assert.equal(unsupportedNote("entities", 1), "1 entity (mobs, item frames, armor stands) won't be placed");
  assert.equal(unsupportedNote("entities", 3), "3 entities (mobs, item frames, armor stands) won't be placed");
  assert.equal(unsupportedNote("minecraft:end_portal", 2, (n) => n.replace("minecraft:", "")), "end_portal × 2: AutoBuild can't place this block");
  assert.equal(unsupportedNote("minecraft:lava", 2, () => "Lava"), "Lava × 2: turn on Fill with water and lava, under Terrain and materials");
  assert.equal(unsupportedNote("water in the Nether", 4), "Water × 4: it dries up in the Nether");
  assert.equal(unsupportedNote("flowing liquid", 1), "1 block of flowing water or lava will flow there again from the source");
  assert.equal(unsupportedNote("waterlogged", 1), "1 block built dry instead of waterlogged: turn on Fill with water and lava, under Terrain and materials");
  assert.equal(unsupportedNote("waterlogged door", 2), "2 waterlogged doors or beds are built dry");
  assert.equal(dryNote(1), "1 block stands dry that should be waterlogged: the water would run out there, or the block was there first");
  assert.match(dryNote(3), /^3 blocks stand dry that should be waterlogged/);
  assert.equal(unsupportedNote("minecraft:barrier", "x"), "minecraft:barrier × 0: AutoBuild can't place this block");
});

test("the list of left-out blocks follows the form, not the job saved before", () => {
  const job = { unsupported: { "minecraft:water": 67, "minecraft:barrier": 1 } };
  assert.deepEqual([...leftOut({ unsupported: { "minecraft:barrier": 1 } }, job)].map(([n]) => n), ["minecraft:barrier"]);
  assert.equal(leftOut({}, job).length, 0); // the preview leaves nothing out
  assert.equal(leftOut(null, job).length, 2); // no preview yet
  assert.equal(leftOut(null, null).length, 0);
});

test("the Temporary support note says what it does in each mode", () => {
  assert.equal(supportNote("manual", "minecraft:dirt"), "", "Guide me places nothing");
  assert.match(supportNote("automatic", ""), /too high to reach/);
  assert.match(supportNote("full", "minecraft:dirt"), /lift you to high parts, and are taken away/);
  assert.doesNotMatch(supportNote("semi", ""), /too high/, "only Full auto climbs");
  assert.doesNotMatch(supportNote("semi", "minecraft:dirt"), /lift you/);
});

test("during a build only live options stay editable; everything is editable otherwise", () => {
  for (const name of ["air_place", "auto_select", "realm_safe", "avoid_mobs", "allow_night", "reach", "blocks_per_tick", "line_of_sight", "scaffold", "max_scaffold", "mode"]) {
    assert.equal(settingLocked(name, true), false, name);
  }
  for (const name of ["anchor_x", "rotation", "material", "storage", "hologram", "replace"]) {
    assert.equal(settingLocked(name, true), true, name);
    assert.equal(settingLocked(name, false), false, name);
  }
});

test("blocks in carried shulker boxes are not listed as still to get", () => {
  const rows = [
    { item_name: "minecraft:stone", needed: 200, have: 64, missing: 136, boxed: 136, stack_size: 64 },
    { item_name: "minecraft:glass", needed: 100, have: 0, missing: 100, boxed: 64, stack_size: 64 },
  ];
  const plan = materialPlan(rows, [], true);
  assert.deepEqual(plan.items.map((row) => [row.item_name, row.toGet, row.ready]), [["minecraft:glass", 36, false], ["minecraft:stone", 0, true]]);
  assert.equal(plan.slots, 1);
  assert.equal(plan.text, "[ ] glass: 36");
  assert.equal(materialPlan(rows, [], false).slots, 6, "a preview does not know the inventory");
});

test("the materials list names the support blocks on top of the build's own", () => {
  const rows = [{ item_name: "minecraft:glass", needed: 3, stack_size: 64 }];
  const plan = materialPlan(rows, [], false, "Tower", { block: "minecraft:cobblestone", max: 32 });
  assert.equal(plan.support, "Extra, for temporary supports: up to 32 cobblestone. You get them back.");
  assert.equal(plan.text, "Materials for Tower\n[ ] glass: 3\n" + plan.support);
  assert.equal(plan.total, 1, "supports are no row of the build");
  assert.match(materialPlan(rows, [], true, "", { block: "minecraft:dirt", max: 8, have: 0 }).support, /up to 8 dirt \(you have 0\)/);
  for (const none of [null, { block: "", max: 32 }, { block: "minecraft:dirt", max: 0 }]) assert.equal(materialPlan(rows, [], false, "", none).support, "");
  assert.equal(materialPlan([], [], false, "", { block: "minecraft:dirt", max: 8 }).support, "", "nothing chosen, nothing extra");
});

test("supplyNote says where the blocks come from, only in modes that fetch", () => {
  for (const mode of ["manual", "semi"]) assert.equal(supplyNote(mode, "storage", 3), "");
  assert.match(supplyNote("automatic", "inventory"), /shulker boxes in it: it puts one down.*picks it up again\.$/);
  assert.match(supplyNote("automatic", "storage", 0), /Use chests near me/);
  assert.match(supplyNote("automatic", "storage", 1), /walks to the chest below/);
  assert.match(supplyNote("full", "full", 5), /the 5 chests below\. Shulker boxes in a chest are used too and put back\.$/);
  assert.match(supplyNote("automatic", "full", 5), /need the Autonomous mode/);
  assert.doesNotMatch(supplyNote("full", "full", 0), /No chests/, "chests are optional there");
});
