import assert from "node:assert/strict";
import { test } from "node:test";
import "./web/core.js";
import "./web/end-cities.js";

const link = "https://www.chunkbase.com/apps/seed-map#seed=1234567890123456789&platform=bedrock_26_0";
const city = { x: 143, y: 60, z: -1456 };
const other = { x: 600, y: 65, z: -1900 };
const player = { has_position: true, dimension: 2, x: -112, z: -1264 };

class Element extends EventTarget {
  textContent = "";
  children = [];
  dataset = {};
  append(...items) { this.children.push(...items); }
  replaceChildren(...items) { this.children = items; }
  click() { this.dispatchEvent(new Event("click")); }
  setAttribute() {}
  contains() { return false; }
  focus() {}
}

function fixture(values = new Map([["chunkbase-link:realm:7", link], ["chunkbase-link:realm:8", link]])) {
  const elements = new Map(["end-cities", "end-cities-show", "end-cities-hide-done", "end-cities-status",
    "end-cities-list", "end-city-selection", "end-city-coords", "end-city-waypoint", "end-city-go", "end-city-done"]
    .map((id) => [id, new Element()]));
  const get = (id) => elements.get(id);
  get("end-cities-show").checked = true;
  const requests = [];
  const waypoints = [];
  const walks = [];
  const focused = [];
  let load = async () => ({ cities: [other, city] });
  const create = () => globalThis.createEndCityLayer({
    document: { getElementById: get, createElement: () => new Element() },
    storage: () => ({
      getItem: (key) => values.get(key),
      setItem: (key, value) => values.set(key, value),
      removeItem: (key) => values.delete(key),
    }),
    load: (url) => { requests.push(url); return load(); },
    redraw() {},
    focus: (p) => focused.push(p),
    waypoint: (p) => waypoints.push(p),
    go: (p) => walks.push(p),
    reportError: () => {},
  });
  return { create, get, values, requests, waypoints, walks, focused, setLoad: (next) => { load = next; } };
}

test("End Cities requests use the full world seed, follow the viewport, and show distance-sorted pins", async () => {
  const f = fixture();
  const layer = f.create();
  await layer.update({ target_id: "realm:7", player }, player);
  assert.equal(f.get("end-cities").hidden, false);
  const url = new URL(f.requests[0], "http://localhost");
  assert.equal(url.pathname, "/api/map/end-cities");
  assert.equal(url.searchParams.get("seed"), "1234567890123456789");
  assert.match(f.get("end-cities-list").children[0].children[0].textContent, /143, -1456/);
  f.get("end-cities-list").children[0].children[0].click();
  assert.deepEqual(f.focused, [city]);
  f.get("end-city-waypoint").click();
  assert.deepEqual(f.waypoints, [city]);
  f.get("end-city-go").click();
  assert.deepEqual(f.walks, [city], "Go walks to the selected city");

  await layer.update({ target_id: "realm:7", player }, { x: -101, z: -1260 });
  assert.equal(f.requests.length, 1);
  await layer.update({ target_id: "realm:7", player }, { x: -2039871, z: -1259777 });
  assert.equal(f.requests.length, 2);
});

test("Done is reversible and persists by world and seed; hiding completed also hides the selected city", async () => {
  let f = fixture();
  const scope = { target_id: "realm:7", player };
  const layer = f.create();
  await layer.update(scope, player);
  layer.select(city);
  f.get("end-city-done").click();
  assert.equal(f.get("end-city-done").textContent, "Mark as open");
  f = fixture(f.values);
  const restored = f.create();
  await restored.update(scope, player);
  restored.select(city);
  assert.equal(f.get("end-city-done").textContent, "Mark as open");
  f.get("end-cities-hide-done").checked = true;
  f.get("end-cities-hide-done").dispatchEvent(new Event("change"));
  assert.equal(f.get("end-cities-list").children.length, 1);
  assert.equal(f.get("end-city-selection").hidden, true);
  const ctx = new Proxy({}, { get: () => () => {} });
  const surface = { ctx, size: 640, hitTargets: [] };
  restored.draw(surface, () => ({ px: 80, py: 80 }));
  assert.deepEqual(surface.hitTargets.map((hit) => hit.city), [other]);
  f.get("end-cities-hide-done").checked = false;
  f.get("end-cities-hide-done").dispatchEvent(new Event("change"));
  restored.select(city);
  f.get("end-city-done").click();
  assert.equal(f.get("end-city-done").textContent, "Mark done");
  f.get("end-city-done").click();
  await restored.update({ target_id: "realm:8", player }, player);
  restored.select(city);
  assert.equal(f.get("end-city-done").textContent, "Mark done");
  f.values.set("chunkbase-link:realm:7", link.replace("1234567890123456789", "7"));
  await restored.update(scope, player);
  restored.select(city);
  assert.equal(f.get("end-city-done").textContent, "Mark done");
});

test("Unconfigured worlds, failed scans, and late responses cannot display stale pins", async () => {
  const f = fixture();
  const layer = f.create();
  await layer.update({ target_id: "realm:9", player }, player);
  assert.equal(f.requests.length, 0);
  assert.match(f.get("end-cities-status").textContent, /Set a Chunkbase link/);
  f.setLoad(async () => { throw new Error("offline"); });
  await layer.update({ target_id: "realm:7", player }, player);
  assert.match(f.get("end-cities-status").textContent, /offline/);
  let finish;
  f.setLoad(() => new Promise((resolve) => { finish = resolve; }));
  const pending = layer.update({ target_id: "realm:7", player }, player);
  await layer.update({ target_id: "realm:7", player: { ...player, dimension: 0 } }, player);
  finish({ cities: [city] });
  await pending;
  assert.equal(f.get("end-cities").hidden, true);
  assert.equal(f.get("end-cities-list").children.length, 0);
});
