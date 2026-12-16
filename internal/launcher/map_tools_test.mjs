import assert from "node:assert/strict";
import { test } from "node:test";
import "./web/core.js";
import "./web/end-cities.js";

const { parseChunkbaseLink, chunkbaseURL, parseWaypointCoords } = globalThis;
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

test("Map buttons keep each world's settings and submit pasted waypoints through the existing form", async (t) => {
  const elements = new Map([
    "map-canvas", "chunkbase-open", "chunkbase-settings", "wp-paste", "wp-add-popover",
    "wp-add-form", "wp-add-name", "wp-add-coords", "map-status", "wp-coord-form", "wp-coord-name",
    "wp-coord-values", "wp-coord-dimension", "wp-coord-error", "wp-coord-cancel",
    "chunkbase-form", "chunkbase-link", "chunkbase-error", "chunkbase-cancel",
    "end-cities", "end-cities-show", "end-cities-hide-done", "end-cities-status", "end-cities-list",
    "end-city-selection", "end-city-coords", "end-city-waypoint", "end-city-go", "end-city-done",
  ].map((id) => [id, Object.assign(new EventTarget(), { hidden: true, focus() {} })]));
  elements.get("end-cities-show").checked = true;
  Object.assign(elements.get("end-cities-list"), { contains: () => false, replaceChildren() {} });
  const canvas = elements.get("map-canvas");
  canvas.width = 640;
  canvas.getContext = () => new Proxy({}, { get: () => () => {} });
  const document = Object.assign(new EventTarget(), {
    visibilityState: "visible",
    getElementById: (id) => elements.get(id),
  });
  const saved = new Map();
  let promptCalls = 0;
  const opened = [];
  const toasts = [];
  const writes = [];
  const scans = [];
  let meta = { target_id: "realm:7", player: { has_position: true, x: -112.4, y: 70.5, z: -1264, dimension: 2 } };
  const window = Object.assign(new EventTarget(), {
    currentView: () => "map",
    isViewVisible: (v) => v === "map", // panes: the map polls while its pane is on screen
    prompt: () => {
      promptCalls++;
      throw new Error("prompt() is not supported.");
    },
    open: (...args) => opened.push(args),
    toast: (...args) => toasts.push(args),
  });
  const globals = {
    document, window, Image: class {},
    localStorage: { getItem: (key) => saved.get(key), setItem: (key, value) => saved.set(key, value) },
    request: async (path, payload) => {
      if (path === "/api/map/meta") return meta;
      if (path.startsWith("/api/map/end-cities?")) {
        scans.push(new URLSearchParams(path.split("?")[1]));
        return { cities: [] };
      }
      assert.equal(path, "/api/waypoints");
      if (payload.name === "Existing waypoint") throw new Error("A waypoint with that name already exists.");
      writes.push(payload);
    },
  };
  const original = Object.getOwnPropertyDescriptors(globalThis);
  for (const [key, value] of Object.entries(globals)) {
    Object.defineProperty(globalThis, key, { value, configurable: true, writable: true });
  }
  t.after(() => {
    document.visibilityState = "hidden";
    document.dispatchEvent(new Event("visibilitychange"));
    for (const key of Object.keys(globals)) {
      if (original[key]) Object.defineProperty(globalThis, key, original[key]);
      else delete globalThis[key];
    }
  });
  const settle = () => new Promise(setImmediate);
  const click = (id) => elements.get(id).dispatchEvent(new Event("click"));
  await import("./web/map.js");
  await settle();
  assert.equal(elements.get("map-status").textContent, undefined);
  assert.equal(elements.get("chunkbase-open").disabled, false);

  const form = elements.get("chunkbase-form");
  const field = elements.get("chunkbase-link");
  const submit = () => form.dispatchEvent(new Event("submit", { cancelable: true }));
  click("chunkbase-open");
  assert.equal(form.hidden, false);
  field.value = link;
  submit();
  assert.equal(form.hidden, true);
  assert.equal(promptCalls, 0);
  await settle();
  assert.equal(scans.length, 1);
  assert.equal(scans[0].get("seed"), "6396214517958105095");
  assert.match(elements.get("end-cities-status").textContent, /No predicted/);
  const [openedURL, target, features] = opened[0];
  assert.equal(target, "_blank");
  assert.equal(features, "noopener,noreferrer");
  assert.equal(new URLSearchParams(new URL(openedURL).hash.slice(1)).get("x"), "-113");
  click("chunkbase-open");
  assert.equal(opened.length, 2);

  click("chunkbase-settings");
  assert.equal(field.value, link);
  field.value = "https://invalid.example/";
  submit();
  assert.equal(form.hidden, false);
  assert.match(elements.get("chunkbase-error").textContent, /Bedrock.*seed/i);
  assert.equal(saved.get("chunkbase-link:realm:7"), link);
  click("chunkbase-cancel");
  assert.equal(form.hidden, true);

  const coordsForm = elements.get("wp-coord-form");
  const coordsField = elements.get("wp-coord-values");
  const coordsName = elements.get("wp-coord-name");
  const coordsDimension = elements.get("wp-coord-dimension");
  const submitCoords = () => coordsForm.dispatchEvent(new Event("submit", { cancelable: true }));
  click("wp-paste");
  assert.equal(coordsForm.hidden, false);
  assert.equal(coordsDimension.value, "2");
  coordsName.value = "End City";
  coordsField.value = "10, nope";
  submitCoords();
  assert.match(elements.get("wp-coord-error").textContent, /X, Z/);
  assert.equal(writes.length, 0);
  coordsField.value = "-112, -1264";
  submitCoords();
  await settle();
  assert.equal(coordsForm.hidden, true);
  click("wp-paste");
  coordsName.value = "Nether portal";
  coordsField.value = "-17 92 -230";
  coordsDimension.value = "1";
  submitCoords();
  await settle();
  assert.deepEqual(writes, [
    { action: "add", target_id: "realm:7", name: "End City", x: -112, y: 70, z: -1264, dimension: 2 },
    { action: "add", target_id: "realm:7", name: "Nether portal", x: -17, y: 92, z: -230, dimension: 1 },
  ]);
  assert.equal(promptCalls, 0);

  click("chunkbase-settings");
  click("wp-paste");
  meta = { target_id: "realm:8", player: { ...meta.player, dimension: 1 } };
  window.dispatchEvent(new Event("launcher:view"));
  await settle();
  assert.equal(form.hidden, true);
  assert.equal(coordsForm.hidden, true);
  submitCoords();
  assert.equal(writes.length, 2);
  submit();
  assert.equal(saved.has("chunkbase-link:realm:8"), false);
  click("chunkbase-open");
  assert.equal(opened.length, 2);
  assert.equal(form.hidden, false);
  assert.equal(field.value, "");

  meta = { target_id: "realm:8", player: { has_position: false } };
  window.dispatchEvent(new Event("launcher:view"));
  await settle();
  assert.equal(elements.get("chunkbase-open").disabled, true);
  assert.equal(elements.get("wp-paste").disabled, false);
  assert.equal(elements.get("chunkbase-settings").disabled, false);
  click("wp-paste");
  coordsField.value = "25 40";
  coordsDimension.value = "";
  coordsName.value = "Existing waypoint";
  submitCoords();
  assert.match(elements.get("wp-coord-error").textContent, /choose a dimension/);
  coordsDimension.value = "2";
  submitCoords();
  await settle();
  assert.match(elements.get("wp-coord-error").textContent, /already exists/);
  assert.equal(coordsForm.hidden, false);
  coordsName.value = "End outpost";
  submitCoords();
  await settle();
  assert.deepEqual(writes.at(-1), { action: "add", target_id: "realm:8", name: "End outpost", x: 25, y: 64, z: 40, dimension: 2 });
});
