import assert from "node:assert/strict";
import { test } from "node:test";
import "./web/core.js";

const { parseChunkbaseLink, chunkbaseURL, parseWaypointCoords, placesIn, waypointCounts, bearingTo, portalSide, peekCenter, claimBox } = globalThis;
const link = "https://www.chunkbase.com/apps/seed-map#seed=6396214517958105095&platform=bedrock_26_0&dimension=end&x=-112&z=-1264&zoom=0.25";

test("Chunkbase opens at native block coordinates in each dimension and keeps the exact seed", () => {
  const settings = parseChunkbaseLink(link);
  assert.deepEqual(settings, {
    seed: "6396214517958105095", platform: "bedrock_26_0", zoom: "0.25",
  });
  for (const [dimension, label] of [[0, "overworld"], [1, "nether"], [2, "end"]]) {
    const url = new URL(chunkbaseURL(settings, { has_position: true, dimension, x: -0.2, z: 124.9 }));
    assert.equal(url.origin + url.pathname, "https://www.chunkbase.com/apps/seed-map");
    assert.deepEqual(Object.fromEntries(new URLSearchParams(url.hash.slice(1))), {
      ...settings, dimension: label, x: "-1", z: "124",
    });
  }
  assert.equal(parseChunkbaseLink(link.replace("6396214517958105095", "-9223372036854775808")).seed, "-9223372036854775808");
});

test("Chunkbase accepts only genuine Bedrock Seed Map links and needs a live position", () => {
  for (const invalid of [
    link.replace("www.chunkbase.com", "www.chunkbase.com.example.com"),
    link.replace("https:", "http:"),
    link.replace("/seed-map", "/seed-finder"),
    link.replace("bedrock_26_0", "java_26_0"),
    link.replace("6396214517958105095", "9223372036854775808"),
    link.replace("6396214517958105095", ""),
    "javascript:alert(1)",
  ]) assert.equal(parseChunkbaseLink(invalid), null);
  const settings = parseChunkbaseLink(link);
  assert.equal(chunkbaseURL(settings, { has_position: false, x: 0, z: 0, dimension: 0 }), null);
  assert.equal(chunkbaseURL(settings, { has_position: true, x: Infinity, z: 0, dimension: 0 }), null);
  assert.equal(chunkbaseURL(settings, { has_position: true, x: 0, z: 0, dimension: 3 }), null);
});

test("waypoint coordinates accept X/Z or X/Y/Z and validate signed block positions", () => {
  assert.deepEqual(parseWaypointCoords(" -112, -1264 "), { x: -112, z: -1264 });
  assert.deepEqual(parseWaypointCoords("+112\t-1264"), { x: 112, z: -1264 });
  assert.deepEqual(parseWaypointCoords("-30000000, 30000000"), { x: -30000000, z: 30000000 });
  assert.deepEqual(parseWaypointCoords("-112 73 -1264"), { x: -112, y: 73, z: -1264 });
  assert.deepEqual(parseWaypointCoords("0, -64, 100"), { x: 0, y: -64, z: 100 });
  for (const invalid of [null, "", "1", "1,,2", "1 2 3 4", "0x10 2", "1.2 3", "30000001, 0", "10, nope"]) {
    assert.equal(parseWaypointCoords(invalid), null);
  }
});

const world = (over = {}) => ({
  player: { has_position: true, x: 0, y: 64, z: 0, dimension: 2 },
  waypoints: [
    { id: "a", name: "home", x: 10, y: 64, z: 0, dimension: 0 },
    { id: "b", name: "gateway", x: 300, y: 70, z: 0, dimension: 2 },
    { id: "c", name: "end farm", x: 0, y: 4, z: -40, dimension: 2 },
    { name: "old save", x: 1, y: 1, z: 1 }, // saved before waypoints had an id or a dimension
  ],
  last_death: { x: 5, y: 60, z: 5, dimension: 2 }, tracking: "", ...over,
});

test("a dimension lists only its own places: tracked first, then nearest, by name when you are elsewhere", () => {
  assert.deepEqual(placesIn(world(), 2).map((p) => p.name), ["Last death", "end farm", "gateway"]);
  assert.deepEqual(placesIn(world({ tracking: "b" }), 2).map((p) => [p.name, p.tracked]), [["gateway", true], ["Last death", false], ["end farm", false]]);
  assert.equal(placesIn(world({ tracking: "death" }), 2)[0].kind, "death");
  const away = placesIn(world(), 0);
  assert.deepEqual(away.map((p) => [p.key, p.distance]), [["a", null], ["old save", null]]);
  assert.deepEqual(placesIn(world({ player: { has_position: false }, last_death: null }), 2).map((p) => p.name), ["end farm", "gateway"]);
  assert.deepEqual(placesIn(null, 0), []);
  assert.deepEqual(waypointCounts(world()), [2, 0, 2], "the last death is not a waypoint");
  assert.deepEqual(waypointCounts(null), [0, 0, 0]);
});

test("bearings name the way on the map, and portals convert both ways", () => {
  const from = { x: 0, z: 0 };
  assert.deepEqual([[0, -10], [10, 0], [0, 10], [-10, 0], [-30, 40]].map(([x, z]) => bearingTo(from, x, z)), ["10m N", "10m E", "10m S", "10m W", "50m SW"]);
  assert.equal(bearingTo(from, 0, 0), "0m", "no direction to where you stand");
  assert.deepEqual(portalSide(-112, 402, 0), { x: -14, z: 50, dimension: 1 });
  assert.deepEqual(portalSide(-14, 50, 1), { x: -112, z: 400, dimension: 0 });
  assert.equal(portalSide(0, 0, 2), null);
});

test("looking into another dimension starts at your portal's other side, else at its first place", () => {
  const inOverworld = world({ player: { has_position: true, x: 800, y: 64, z: -80, dimension: 0 } });
  assert.deepEqual(peekCenter(inOverworld, 1), { x: 100, z: -10 });
  assert.deepEqual(peekCenter(inOverworld, 2), { x: 0, z: -40 });
  assert.deepEqual(peekCenter(world({ player: { has_position: false }, tracking: "b" }), 2), { x: 300, z: 0 });
  assert.deepEqual(peekCenter({}, 1), { x: 0, z: 0 });
  // Between games the map opens where you last were, in that dimension only.
  const last = { x: 70, z: -5, dimension: 2 };
  assert.deepEqual(peekCenter(world({ player: { has_position: false }, tracking: "b" }), 2, last), { x: 70, z: -5 });
  assert.deepEqual(peekCenter({}, 1, last), { x: 0, z: 0 });
  assert.deepEqual(peekCenter(inOverworld, 1, { x: 9, z: 9, dimension: 1 }), { x: 100, z: -10 }, "a portal at your feet wins");
});

test("a map label is kept only where it covers no other", () => {
  const taken = [];
  assert.equal(claimBox(taken, { x: 0, y: 0, w: 50, h: 14 }), true);
  assert.equal(claimBox(taken, { x: 49, y: 13, w: 50, h: 14 }), false);
  assert.equal(claimBox(taken, { x: 50, y: 0, w: 50, h: 14 }), true, "touching is not covering");
  assert.equal(taken.length, 2);
});
