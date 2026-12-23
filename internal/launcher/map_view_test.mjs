import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const scripts = await Promise.all(["core.js", "parts.js", "end-cities.js", "places.js", "map.js"].map((name) => readFile(new URL("./web/" + name, import.meta.url), "utf8")));
const link = "https://www.chunkbase.com/apps/seed-map#seed=6396214517958105095&platform=bedrock_26_0";
const settle = async () => { for (let i = 0; i < 4; i++) await new Promise(setImmediate); };

const world = (over = {}) => ({
  target_id: "realm:7", beacons: true, tracking: "",
  player: { has_position: true, x: -112.4, y: 70.5, z: -1264, yaw: 0, dimension: 0 },
  waypoints: [
    { id: "far", name: "village", x: 900, y: 64, z: -1264, dimension: 0 },
    { id: "near", name: "home", x: -100, y: 64, z: -1264, dimension: 0 },
    { id: "fort", name: "fortress", x: -14, y: 60, z: -158, dimension: 1 },
    { id: "gate", name: "gateway", x: -100, y: 75, z: -1200, dimension: 2 },
  ],
  ...over,
});
const many = (n, dimension = 0) => Array.from({ length: n }, (_, i) => ({ id: "w" + i, name: "spot " + i, x: -112 + i * 10, y: 64, z: -1264, dimension }));

async function open(meta = world(), { chests = [], refuse = "" } = {}) {
  const { document, get } = makeDom();
  const sheets = ["place-sheet", "spot-sheet", "end-city-selection"];
  for (const id of [...sheets, "place-rename-form", "chunkbase-form", "mini-wp-popover", "wp-import-form"]) get(id).hidden = true;
  get("place-sheet").append(get("place-rename-form"), get("place-rename"), get("place-go"), get("place-track"), get("place-delete"));
  get("spot-sheet").append(get("spot-name"), get("spot-coords"), get("spot-go"), get("wp-use-corner"));
  get("view-map").append(get("map-dims"), get("map-canvas"), get("wp-add"), get("wp-filter"), get("wp-list"), get("chest-search-list"), ...sheets.map(get));
  document.body.append(get("view-map"), get("mini-map-canvas"));
  get("end-cities-show").checked = true;
  const toasts = [], writes = [], commands = [], walks = [], opened = [], tiles = [], saved = new Map(), stored = {};
  const view = { map: true, home: false };
  const window = Object.assign(new EventTarget(), { open: (...a) => opened.push(a) });
  const state = { meta, refuse };
  document.visibilityState = "visible";
  const ctx = createContext({
    document, window, byId: get, Event, EventTarget, URL, URLSearchParams, matchMedia: () => ({ matches: true }),
    Image: class { set src(url) { tiles.push(new URLSearchParams(url.split("?")[1])); } },
    setInterval: () => 1, clearInterval() {}, setTimeout: () => 1, clearTimeout() {},
    localStorage: { getItem: (k) => saved.get(k) ?? null, setItem: (k, v) => saved.set(k, v), removeItem: (k) => saved.delete(k) },
    store: { get: (k, d) => (k in stored ? stored[k] : d), set: (k, v) => { stored[k] = v; } },
    ResizeObserver: class { constructor(fn) { state.resized = fn; } observe() {} },
    modulesCache: null, isViewVisible: (v) => view[v], showView: (v) => { view[v] = true; },
    toast: (text, opts = {}) => toasts.push({ text, ...opts }), goTo: (...at) => walks.push(at),
    runCommand: async (line) => { commands.push(line); },
    request: async (url, body) => {
      if (url === "/api/map/meta") return structuredClone(state.meta);
      if (url.startsWith("/api/map/end-cities")) return { cities: [{ x: 300, y: 60, z: -1200 }] };
      if (url.startsWith("/api/chests")) return { total_count: chests.length, containers: chests };
      assert.equal(url, "/api/waypoints");
      if (state.refuse) throw new Error(state.refuse);
      writes.push({ ...body });
    },
  });
  for (const code of scripts) runInContext(code, ctx);
  const poll = async (next) => { if (next) state.meta = next; window.dispatchEvent(new Event("launcher:view")); await settle(); };
  await settle();
  const canvas = get("map-canvas");
  const rows = () => get("wp-list").children;
  return {
    get, document, window, view, toasts, writes, commands, walks, opened, tiles, saved, state, poll, canvas, rows,
    resized: () => state.resized(),
    names: () => rows().map((li) => li.querySelector(".mod-name").textContent),
    row: (name) => rows().find((li) => li.querySelector(".mod-name").textContent === name),
    tabs: () => get("map-dims").children,
    shown: () => get("map-dims").children.findIndex((b) => b.getAttribute("aria-pressed") === "true"),
    labels: () => canvas.drawn.map((d) => d.text),
    trays: () => sheets.filter((id) => !get(id).hidden),
    submit: (id) => get(id).dispatchEvent(new Event("submit", { cancelable: true })),
    type: (id, value) => { get(id).value = value; get(id).dispatchEvent(new Event("input")); },
    click: (x, y, on = canvas) => { for (const t of ["pointerdown", "pointerup"]) on.dispatchEvent(Object.assign(new Event(t), { button: 0, pointerId: 1, clientX: x, clientY: y })); },
  };
}
const opener = (li) => li.querySelector(".mod-main");
const track = (li) => li.querySelector(".btn");

test("the map and the list show only the dimension you are in", async () => {
  const p = await open();
  assert.equal(p.shown(), 0);
  assert.deepEqual(p.names(), ["home", "village"], "nearest first, nothing from the Nether or the End");
  assert.deepEqual(p.labels(), ["home", "village 1.0km"]);
  assert.deepEqual(p.tabs().map((b) => b.querySelector(".n").textContent), ["2", "1", "1"]);
  assert.deepEqual(p.tabs().map((b) => b.querySelector(".you").hidden), [false, true, true]);
  assert.equal(p.row("home").querySelector(".far").textContent, "12m E");
});

test("going through a portal takes the map along", async () => {
  const p = await open();
  opener(p.row("home")).click();
  const end = world({ player: { ...world().player, dimension: 2 } });
  await p.poll(end);
  assert.equal(p.shown(), 2);
  assert.deepEqual(p.names(), ["gateway"]);
  assert.deepEqual(p.trays(), [], "a tray for a place back there closes");
  assert.equal(p.tiles.at(-1).get("dim"), "2");
  // Half-typed names are not thrown away: the map stays until you are done.
  p.click(320, 320);
  p.type("spot-name", "my portal");
  await p.poll(world());
  assert.equal(p.shown(), 2);
  assert.equal(p.get("spot-name").value, "my portal");
  p.tabs()[0].click();
  assert.deepEqual(p.names(), ["home", "village"]);
});

test("another tab is a look: it holds through polls, has no distances, and ends when you pick your own", async () => {
  const p = await open();
  p.tabs()[1].click();
  await p.poll();
  assert.equal(p.shown(), 1);
  assert.deepEqual(p.names(), ["fortress"]);
  assert.equal(p.row("fortress").querySelector(".far").textContent, "");
  assert.equal(p.tiles.at(-1).get("x"), "-15", "it opens at the other side of your portal");
  opener(p.row("fortress")).click();
  assert.equal(p.get("place-go").disabled, true, "nobody walks to another dimension");
  p.tabs()[0].click();
  assert.deepEqual([p.shown(), p.trays()], [0, []]);
  await p.poll();
  assert.equal(p.tiles.at(-1).get("x"), "-112", "back on you");
});

test("out of game, switching tabs and back shows the places again", async () => {
  const p = await open(world({ player: { has_position: false } }));
  assert.equal(p.tiles.at(-1).get("x"), "-100", "opens at the first place, by name");
  p.tabs()[2].click();
  p.tabs()[0].click();
  assert.equal(p.tiles.at(-1).get("x"), "-100");
  assert.equal(track(p.row("home")).disabled, true);
  assert.equal(p.get("map-coords").textContent, "Not in game");
});

test("a long list gets a search box, and an empty result says why", async () => {
  const few = await open(world({ waypoints: many(8) }));
  assert.equal(few.get("wp-filter").hidden, true);
  const p = await open(world({ waypoints: many(12) }));
  assert.equal(p.get("wp-filter").hidden, false);
  p.type("wp-filter", "SPOT 1");
  assert.deepEqual(p.names(), ["spot 1", "spot 10", "spot 11"]);
  p.type("wp-filter", "castle");
  assert.deepEqual([p.names(), p.get("wp-empty").hidden, p.get("wp-empty").textContent], [[], false, "No waypoint here matches “castle”."]);
  p.tabs()[2].click();
  assert.equal(p.get("wp-filter").value, "", "a search does not carry over to another dimension");
  assert.match(p.get("wp-empty").textContent, /No waypoints in the End yet/);
});

test("rows keep their order while the list is in use", async () => {
  const p = await open();
  const atVillage = world({ player: { ...world().player, x: 890 } });
  const [home, village] = p.rows();
  p.get("wp-list").hovered = true;
  await p.poll(atVillage);
  assert.deepEqual(p.names(), ["home", "village"]);
  assert.equal(village.querySelector(".far").textContent, "10m E", "distances still update");
  p.get("wp-list").hovered = false;
  await p.poll();
  assert.deepEqual(p.rows(), [village, home], "the same rows, moved");
});

test("Track points the HUD at a place, marks it on top, and Untrack lets go", async () => {
  const p = await open();
  track(p.row("village")).click();
  await settle();
  assert.deepEqual(p.writes, [{ action: "select", target_id: "realm:7", id: "far" }]);
  assert.deepEqual(p.names(), ["village", "home"]);
  assert.ok(p.row("village").classList.contains("is-on"));
  track(p.row("village")).click();
  await settle();
  assert.deepEqual(p.commands, [".wp select off"]);
  assert.ok(!p.row("village").classList.contains("is-on"));
  p.state.refuse = "The world changed.";
  track(p.row("home")).click();
  await settle();
  assert.deepEqual(p.toasts.at(-1), { text: "The world changed.", error: true });
  assert.ok(!p.row("home").classList.contains("is-on"));
});

test("one tray at a time: a place, a new spot, or an End City; Esc closes it and gives the focus back", async () => {
  const p = await open(world({ player: { ...world().player, dimension: 2 } }));
  p.saved.set("chunkbase-link:realm:7", link);
  await p.poll();
  opener(p.row("gateway")).click();
  assert.deepEqual([p.trays(), p.get("place-name").textContent, p.get("place-where").textContent], [["place-sheet"], "gateway", "-100, 75, -1200"]);
  const city = p.get("end-cities-list").children[0];
  opener(city).click();
  assert.deepEqual(p.trays(), ["end-city-selection"]);
  p.get("wp-add").focus();
  p.get("wp-add").click();
  assert.deepEqual(p.trays(), ["spot-sheet"]);
  assert.equal(p.document.activeElement, p.get("spot-name"));
  p.get("spot-name").press("Escape");
  assert.deepEqual([p.trays(), p.document.activeElement], [[], p.get("wp-add")]);
  opener(p.row("gateway")).click();
  p.get("place-sheet").press("Escape");
  assert.deepEqual([p.trays(), p.document.activeElement], [[], opener(p.row("gateway"))]);
});

test("rename and delete work on the open place, and Undo puts it back", async () => {
  const p = await open();
  opener(p.row("home")).click();
  p.get("place-rename").click();
  p.get("place-rename-name").value = " base ";
  p.submit("place-rename-form");
  await settle();
  assert.deepEqual(p.writes.pop(), { action: "rename", id: "near", name: "base", target_id: "realm:7" });
  assert.equal(p.get("place-name").textContent, "base");
  p.get("place-delete").click();
  await settle();
  assert.deepEqual(p.writes.pop(), { action: "remove", id: "near", target_id: "realm:7" });
  assert.deepEqual(p.trays(), []);
  const undo = p.toasts.at(-1);
  assert.deepEqual([undo.text, undo.action.label], ["Deleted base", "Undo"]);
  undo.action.run();
  await settle();
  assert.deepEqual(p.writes.pop(), { action: "add", target_id: "realm:7", name: "base", x: -100, y: 64, z: -1264, dimension: 0 });
});

test("the last death can be tracked but not renamed or deleted", async () => {
  const p = await open(world({ last_death: { x: -110, y: 12, z: -1264, dimension: 0 } }));
  opener(p.row("Last death")).click();
  assert.deepEqual([p.get("place-rename").hidden, p.get("place-delete").hidden], [true, true]);
  p.get("place-track").click();
  await settle();
  assert.deepEqual(p.writes, [{ action: "select-death", target_id: "realm:7" }]);
});

test("a click lands on the block under it, also after the canvas is resized", async () => {
  const p = await open(world({ waypoints: [] }));
  p.click(320 + 40, 320 - 80);
  assert.equal(p.get("spot-coords").value, "-93, 70, -1304");
  p.get("spot-name").press("Escape");
  p.canvas.clientWidth = 320; // the pane got narrower, so the canvas has half the pixels
  p.resized();
  assert.equal(p.canvas.width, 320);
  p.click(160 + 20, 160 - 40);
  assert.equal(p.get("spot-coords").value, "-103, 70, -1284");
});

test("a marker on the Home minimap opens that place in the Map view", async () => {
  const p = await open();
  p.view.map = false;
  p.view.home = true;
  p.get("mini-map-canvas").offsetParent = p.document.body;
  await p.poll();
  p.click(320 + 25, 320, p.get("mini-map-canvas"));
  assert.equal(p.view.map, true);
  assert.deepEqual([p.trays(), p.get("place-name").textContent], [["place-sheet"], "home"]);
});

test("a new waypoint takes typed coordinates and another dimension, and explains what is wrong", async () => {
  const p = await open();
  p.get("wp-add").click();
  assert.deepEqual([p.get("spot-coords").value, p.get("spot-dim").value], ["-113, 70, -1264", "0"]);
  p.get("spot-name").value = "End City";
  p.type("spot-coords", "10, nope");
  p.submit("spot-form");
  await settle();
  assert.match(p.get("spot-error").textContent, /X, Z/);
  assert.equal(p.writes.length, 0);
  p.type("spot-coords", "-17 92 -230");
  p.get("spot-dim").value = "1";
  p.get("spot-dim").dispatchEvent(new Event("change"));
  assert.equal(p.shown(), 1, "the map goes where the waypoint goes");
  assert.equal(p.get("spot-go").hidden, true);
  p.state.refuse = "A waypoint with that name already exists.";
  p.submit("spot-form");
  await settle();
  assert.equal(p.get("spot-error").textContent, p.state.refuse);
  assert.deepEqual(p.trays(), ["spot-sheet"]);
  p.state.refuse = "";
  p.submit("spot-form");
  await settle();
  assert.deepEqual(p.writes, [{ action: "add", name: "End City", target_id: "realm:7", x: -17, y: 92, z: -230, dimension: 1 }]);
  assert.deepEqual(p.trays(), []);
});

test("with many places off the map only the nearest three, and the tracked one, point in from the edge", async () => {
  const waypoints = many(9).map((w, i) => ({ ...w, x: 2000 + i * 500 }));
  const p = await open(world({ waypoints, tracking: "w8" }));
  assert.deepEqual(p.labels().map((t) => t.replace(/ [\d.]+km$/, "")), ["spot 8", "spot 0", "spot 1", "spot 2"]);
  const boxes = p.canvas.drawn.map((d) => d.y).sort((a, b) => a - b);
  assert.ok(boxes.every((y, i) => !i || y - boxes[i - 1] >= 19), "their names stack instead of overlapping");
});

test("the map of one world never acts on another", async () => {
  const p = await open();
  p.get("wp-add").click();
  p.get("spot-name").value = "late";
  p.get("chunkbase-settings").click();
  assert.equal(p.get("chunkbase-form").hidden, false);
  await p.poll(world({ target_id: "realm:8" }));
  assert.deepEqual([p.trays(), p.get("chunkbase-form").hidden], [[], true]);
  p.submit("spot-form");
  p.get("chunkbase-link").value = link;
  p.submit("chunkbase-form");
  await settle();
  assert.deepEqual([p.writes, [...p.saved]], [[], []]);
});

test("Chunkbase opens at once when the server sent its seed", async () => {
  const p = await open(world({ seed: "42" }));
  p.get("chunkbase-open").click();
  assert.equal(p.get("chunkbase-form").hidden, true);
  assert.match(p.opened[0][0], /seed=42&/);
});

test("Chunkbase asks for the link once, then opens at the spot on show", async () => {
  const p = await open();
  p.get("chunkbase-open").click();
  p.get("chunkbase-link").value = "https://invalid.example/";
  p.submit("chunkbase-form");
  assert.match(p.get("chunkbase-error").textContent, /Bedrock.*seed/i);
  assert.equal(p.saved.size, 0);
  p.get("chunkbase-link").value = link;
  p.submit("chunkbase-form");
  const at = (i) => Object.fromEntries(new URLSearchParams(new URL(p.opened[i][0]).hash.slice(1)));
  assert.deepEqual([at(0).x, at(0).z, at(0).dimension], ["-113", "-1264", "overworld"]);
  assert.deepEqual(p.opened[0].slice(1), ["_blank", "noopener,noreferrer"]);
  p.tabs()[2].click();
  p.get("chunkbase-open").click();
  assert.deepEqual([at(1).x, at(1).dimension], ["-100", "end"], "the dimension you look at, not the one you are in");
});

test("an item found in a chest opens in the place tray with save-as-waypoint option", async () => {
  const chest = { x: 4, y: 70, z: 9, dimension: 1, count: 3, items: { "minecraft:diamond": 3 } }; // as /api/chests sends it
  const p = await open(world(), { chests: [chest, { ...chest, x: -110, z: -1264, dimension: 0 }] });
  p.get("chest-search-input").value = "diamond";
  p.submit("chest-search-form");
  await settle();
  const found = p.get("chest-search-list").children;
  assert.deepEqual(found.map((li) => li.querySelector(".far").textContent), ["2m E", "Nether"], "yours first, the others say where they are");
  opener(found[1]).click();
  assert.deepEqual([p.shown(), p.trays(), p.get("place-name").textContent, p.get("place-where").textContent], [1, ["place-sheet"], "diamond ×3", "4, 70, 9"]);
  assert.equal(p.get("place-save-wp").hidden, false);
  p.get("place-save-wp").click();
  assert.deepEqual([p.trays(), p.get("spot-name").value, p.get("spot-coords").value], [["spot-sheet"], "Chest: diamond", "4, 70, 9"]);
});
