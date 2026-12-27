import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const scripts = await Promise.all(["core.js", "parts.js", "places.js"].map((name) => readFile(new URL("./web/" + name, import.meta.url), "utf8")));
const settle = async () => { for (let i = 0; i < 6; i++) await new Promise(setImmediate); };

const chest = (x, items, dimension = 0) => ({ x, y: 64, z: 0, dimension, items });

function load({ chests = [], inventory = null, refuse = "" } = {}) {
  const { document, get } = makeDom();
  const shown = [];
  const window = Object.assign(new EventTarget(), { liveState: () => inventory });
  const ctx = createContext({
    document, window, byId: get, Event, EventTarget, CustomEvent, matchMedia: () => ({ matches: true }),
    showView() {}, toast() {}, runCommand: async () => {}, goTo() {}, setTimeout() {}, clearTimeout() {},
    store: { get: (k, d) => d, set() {} },
    request: async (url) => {
      assert.equal(url, "/api/chests");
      if (refuse) throw new Error(refuse);
      return { containers: chests };
    },
  });
  for (const code of scripts) runInContext(code, ctx);
  const map = { meta: () => ({ player: { has_position: false }, waypoints: [] }), dim: () => 0, show: (...at) => shown.push(at), redraw() {}, refresh() {}, closeCity() {} };
  ctx.createPlaces({ map, request: ctx.request });
  const open = async () => { get("stock-fold").open = true; get("stock-fold").dispatchEvent(new Event("toggle")); await settle(); };
  const names = (id) => get(id).children.map((li) => li.querySelector(".mod-name").textContent);
  const click = (id, at) => get(id).children[at].querySelector(".mod-main").click();
  return { ctx, get, shown, open, names, click };
}

const chests = [chest(10, { "minecraft:dirt": 5, "minecraft:diamond": 2 }), chest(20, { "minecraft:diamond": 4 })];
const inventory = { items: [{ name: "minecraft:diamond", count: 1 }, { name: "minecraft:bread", count: 9 }], offhand: { name: "minecraft:totem_of_undying", count: 1 } };

test("totals cover every chest and what you carry, most first, and filter by name", async () => {
  const p = load({ chests, inventory });
  await p.open();
  assert.deepEqual(p.names("stock-list"), ["bread ×9", "diamond ×7", "dirt ×5", "totem of undying ×1"]);
  p.get("stock-filter").value = "dia";
  p.get("stock-filter").dispatchEvent(new Event("input"));
  assert.deepEqual(p.names("stock-list"), ["diamond ×7"]);
  p.get("stock-filter").value = "zzz";
  p.get("stock-filter").dispatchEvent(new Event("input"));
  assert.deepEqual([p.names("stock-list"), p.get("stock-status").textContent], [[], "Nothing called “zzz”."]);
});

test("a row shows where the item is, and opens the only chest holding it", async () => {
  const p = load({ chests, inventory });
  await p.open();
  p.click("stock-list", 1); // diamond, in two chests
  assert.deepEqual(p.names("chest-search-list"), ["diamond ×2", "diamond ×4"]);
  assert.equal(p.get("chest-search-status").textContent, "1 diamond on you. In 2 containers.");
  assert.equal(p.shown.length, 0);
  p.click("stock-list", 2); // dirt, in one
  assert.equal(p.shown.length, 1);
  assert.equal(p.shown[0][0], 10);
  p.click("stock-list", 0); // bread, only carried
  assert.deepEqual(p.names("chest-search-list"), []);
});

test("the list is capped, empty says what to do, and a failure is shown", async () => {
  const many = load({ chests: [chest(1, Object.fromEntries(Array.from({ length: 130 }, (_, i) => ["minecraft:item_" + i, i + 1])))] });
  await many.open();
  assert.equal(many.names("stock-list").length, 100);
  assert.match(many.get("stock-status").textContent, /of 130 kinds/);
  const none = load();
  await none.open();
  assert.match(none.get("stock-status").textContent, /Open a chest/);
  const broken = load({ refuse: "World tools need the running proxy." });
  await broken.open();
  assert.equal(broken.get("stock-status").textContent, "World tools need the running proxy.");
});
