import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const scripts = await Promise.all(["core.js", "parts.js", "end-cities.js", "slime.js", "places.js", "map.js"].map((name) => readFile(new URL("./web/" + name, import.meta.url), "utf8")));
const link = "https://www.chunkbase.com/apps/seed-map#seed=1234567890123456789&platform=bedrock_26_0";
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

async function open(meta = world(), { chests = [], refuse = "", stored = {} } = {}) {
  const { document, get } = makeDom();
  const sheets = ["place-sheet", "spot-sheet", "end-city-selection"];
  for (const id of [...sheets, "place-edit-form", "chunkbase-form", "mini-wp-popover", "wp-import-form"]) get(id).hidden = true;
  get("place-sheet").append(get("place-edit-form"), get("place-edit"), get("place-go"), get("place-track"), get("place-delete"));
  get("spot-sheet").append(get("spot-name"), get("spot-coords"), get("spot-go"), get("wp-use-corner"));
  get("view-map").append(get("map-dims"), get("map-canvas"), get("wp-add"), get("wp-filter"), get("wp-list"), get("chest-search-list"), ...sheets.map(get));
  document.body.append(get("view-map"), get("mini-map-canvas"));
  get("end-cities-show").checked = true;
  const toasts = [], writes = [], forgets = [], commands = [], walks = [], opened = [], tiles = [], saved = new Map();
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
      if (url.startsWith("/api/chests") && body) { assert.equal(url, "/api/chests"); if (state.refuse) throw new Error(state.refuse); forgets.push({ ...body }); return {}; }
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
    get, document, window, view, toasts, writes, forgets, commands, walks, opened, tiles, saved, stored, state, poll, canvas, rows,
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

test("edit and delete work on the open place, and Undo puts it back", async () => {
  const p = await open();
  opener(p.row("home")).click();
  p.get("place-edit").click();
  assert.deepEqual(["name", "coords", "dim"].map((f) => p.get("place-edit-" + f).value), ["home", "-100, 64, -1264", "0"], "the form starts from what is saved");
  p.get("place-edit-coords").value = "nowhere";
  p.submit("place-edit-form");
  await settle();
  assert.deepEqual([p.writes.length, p.get("place-edit-form").hidden], [0, false], "coordinates that make no sense are never sent");
  assert.match(p.get("place-edit-error").textContent, /X, Z or X, Y, Z/);
  p.get("place-edit-name").value = " base ";
  p.get("place-edit-coords").value = "-90 70 -1260";
  p.submit("place-edit-form");
  await settle();
  assert.deepEqual(p.writes.pop(), { action: "update", target_id: "realm:7", id: "near", name: "base", x: -90, y: 70, z: -1260, dimension: 0 });
  assert.deepEqual([p.get("place-name").textContent, p.get("place-where").textContent], ["base", "-90, 70, -1260"]);
  p.toasts.at(-1).action.run();
  await settle();
  assert.deepEqual(p.writes.pop(), { action: "update", target_id: "realm:7", id: "near", name: "home", x: -100, y: 64, z: -1264, dimension: 0 });
  p.get("place-edit").click();
  p.get("place-edit-name").value = "base";
  p.submit("place-edit-form");
  await settle();
  p.writes.pop();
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

test("the last death can be tracked but not edited or deleted", async () => {
  const p = await open(world({ last_death: { x: -110, y: 12, z: -1264, dimension: 0 } }));
  opener(p.row("Last death")).click();
  assert.deepEqual([p.get("place-edit").hidden, p.get("place-delete").hidden], [true, true]);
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

test("earlier deaths are listed apart, and one opens with Save as waypoint only", async () => {
  const none = await open(world({ last_death: { x: 1, y: 2, z: 3, dimension: 0 }, deaths: [{ x: 1, y: 2, z: 3, dimension: 0, at: new Date().toISOString() }] }));
  assert.equal(none.get("deaths-fold").hidden, true, "the newest death is already in the list");
  const never = await open();
  assert.equal(never.get("deaths-fold").hidden, true);

  const ago = (h) => new Date(Date.now() - h * 3600e3 - 60000).toISOString();
  const deaths = [{ x: -110, y: 12, z: -1264, dimension: 0, at: ago(0) }, { x: 8, y: 40, z: -16, dimension: 1, at: ago(2) }, { x: 5, y: 70, z: 6, at: ago(30) }];
  const p = await open(world({ last_death: deaths[0], deaths }));
  const rows = p.get("deaths-list").children;
  assert.equal(p.get("deaths-fold").hidden, false);
  assert.equal(p.get("deaths-n").textContent, "2");
  assert.deepEqual(rows.map((li) => [li.querySelector(".mod-name").textContent, li.querySelector(".far").textContent]), [["Died 2 h ago", "Nether"], ["Died 1 day ago", "Overworld"]]);
  opener(rows[0]).click();
  assert.deepEqual([p.shown(), p.trays(), p.get("place-name").textContent, p.get("place-where").textContent], [1, ["place-sheet"], "Died 2 h ago", "8, 40, -16"]);
  assert.deepEqual(["save-wp", "edit", "delete", "track", "forget"].map((b) => p.get("place-" + b).hidden), [false, true, true, true, true]);
  p.get("place-save-wp").click();
  assert.deepEqual([p.trays(), p.get("spot-name").value, p.get("spot-coords").value, p.get("spot-dim").value], [["spot-sheet"], "Death", "8, 40, -16", "1"]);
});

test("forgetting one chest tells the proxy which, and closes the tray", async () => {
  const chest = { x: -110, y: 70, z: -1264, dimension: 0, count: 3, items: { "minecraft:diamond": 3 } };
  const p = await open(world(), { chests: [chest] });
  p.get("chest-search-input").value = "diamond";
  p.submit("chest-search-form");
  await settle();
  opener(p.get("chest-search-list").children[0]).click();
  assert.equal(p.get("place-forget").hidden, false);
  p.state.refuse = "The world changed.";
  p.get("place-forget").click();
  await settle();
  assert.deepEqual([p.trays(), p.forgets], [["place-sheet"], []]);
  assert.deepEqual(p.toasts.at(-1), { text: "The world changed.", error: true });
  p.state.refuse = "";
  p.get("place-forget").click();
  await settle();
  assert.deepEqual(p.forgets, [{ action: "forget", dimension: 0, x: -110, y: 70, z: -1264 }]);
  assert.deepEqual([p.trays(), p.writes], [[], []]);
  assert.match(p.toasts.at(-1).text, /Forgot that chest/);
});

test("coordinates from the finder open the new-waypoint tray there", async () => {
  const p = await open();
  p.view.map = false;
  p.window.newWaypointAt({ x: 500, y: null, z: -20 });
  assert.equal(p.view.map, true);
  assert.deepEqual([p.trays(), p.get("spot-coords").value, p.get("spot-dim").value], [["spot-sheet"], "500, 70, -20", "0"]);
  assert.equal(p.tiles.at(-1).get("x"), "500", "the map goes there");
});

test("coordinates given before the map has loaded wait for it", async () => {
  const p = await open(world({ target_id: "" }));
  p.window.newWaypointAt({ x: 500, y: 12, z: -20 });
  assert.deepEqual([p.trays(), p.toasts], [[], []]);
  await p.poll(world());
  assert.deepEqual([p.trays(), p.get("spot-coords").value], [["spot-sheet"], "500, 12, -20"]);
  p.get("spot-close").click();
  await p.poll();
  assert.deepEqual(p.trays(), [], "asked once, opened once");
});

test("a waypoint edited into another dimension takes the map along", async () => {
  const p = await open();
  opener(p.row("home")).click();
  p.get("place-edit").click();
  p.get("place-edit-dim").value = "1";
  p.submit("place-edit-form");
  await settle();
  assert.equal(p.writes.at(-1).dimension, 1);
  assert.equal(p.shown(), 1);
  assert.deepEqual(p.names().toSorted(), ["fortress", "home"]);
  assert.deepEqual([p.trays(), p.get("place-name").textContent], [["place-sheet"], "home"]);
});

test("a refused edit keeps the form open with the reason", async () => {
  const p = await open(world(), { refuse: "A waypoint with that name already exists." });
  opener(p.row("home")).click();
  p.get("place-edit").click();
  p.get("place-edit-name").value = "village";
  p.submit("place-edit-form");
  await settle();
  assert.equal(p.get("place-edit-form").hidden, false);
  assert.equal(p.get("place-edit-error").textContent, "A waypoint with that name already exists.");
  assert.deepEqual([p.get("place-edit-name").value, p.get("place-name").textContent, p.writes, p.toasts], ["village", "home", [], []]);
});

test("the slime chunk layer is a switch on the Overworld map, and stays as you left it", async () => {
  const p = await open(world({ player: { ...world().player, x: -8, z: 8 } }));
  const chunks = () => p.canvas.rects.filter((r) => r.w === 32 && r.h === 32); // 16 blocks at 2 pixels each
  assert.deepEqual([p.get("map-slime").hidden, p.get("map-slime").getAttribute("aria-pressed"), chunks().length], [false, "false", 0]);
  p.get("map-slime").click();
  assert.equal(p.get("map-slime").getAttribute("aria-pressed"), "true");
  assert.ok(chunks().some((r) => r.x === 304 && r.y === 304), "chunk -1, 0, with you in its middle");
  assert.equal(p.stored["map.slime"], true);
  p.tabs()[1].click();
  assert.deepEqual([p.get("map-slime").hidden, chunks().length], [true, 0], "not in the Nether");
  p.tabs()[0].click();
  assert.ok(chunks().length > 0);
  p.get("map-slime").click();
  assert.equal(chunks().length, 0);
  const again = await open(world(), { stored: { "map.slime": true } });
  assert.equal(again.get("map-slime").getAttribute("aria-pressed"), "true");
});

test("the readout says when you stand in a slime chunk", async () => {
  const at = (x, z, dimension = 0) => world({ player: { ...world().player, x, z, dimension } });
  const p = await open(at(-0.5, 3));
  const says = () => !p.get("map-slime-here").hidden;
  assert.equal(says(), true, "with the layer off too");
  await p.poll(at(0.5, 3));
  assert.equal(says(), false);
  await p.poll(at(-0.5, 3, 1));
  assert.equal(says(), false, "the Nether has none");
  await p.poll(at(-0.5, 3));
  assert.equal(says(), true);
  await p.poll(world({ player: { has_position: false } }));
  assert.equal(says(), false);
});

test("a death shows how long the dropped items last at least", async () => {
  const now = new Date().toISOString(), before = new Date(Date.now() - 100e3).toISOString();
  const deaths = (a, b) => [{ x: -110, y: 12, z: -1264, dimension: 0, at: now, items_left: a }, { x: 8, y: 40, z: -16, dimension: 1, at: before, items_left: b }];
  const meta = (a, b) => world({ last_death: { x: -110, y: 12, z: -1264, dimension: 0 }, deaths: deaths(a, b) });
  const p = await open(meta(299, 187));
  const last = () => p.row("Last death").querySelector(".num-text")?.textContent ?? p.row("Last death").textContent;
  const old = p.get("deaths-list").children[0];
  assert.match(last(), /items for 4:59 or more/);
  assert.match(old.textContent, /items for 3:07 or more/);

  opener(old).click();
  assert.equal(p.get("place-items").textContent, "What you dropped lasts at least 3:07 more. The clock stops while nobody is near.");
  await p.poll(meta(240, 60));
  assert.match(p.get("place-items").textContent, /at least 1:00 more/, "the open tray counts down");
  assert.equal(p.get("deaths-list").children[0], old, "and so does the row, without being made again");
  assert.match(old.textContent, /items for 1:00 or more$/);

  await p.poll(meta(5, 0));
  assert.match(p.get("place-items").textContent, /may be gone/);
  assert.doesNotMatch(old.textContent, /items/);
  p.tabs()[0].click(); // the older one took the map to the Nether
  opener(p.row("Last death")).click();
  assert.match(p.get("place-items").textContent, /at least 0:05 more/);

  // Kept items or the void: the proxy sends no time, and the page says nothing.
  await p.poll(meta(undefined, undefined));
  assert.equal(p.get("place-items").hidden, true);
  assert.doesNotMatch(last(), /items/);
  opener(p.row("home")).click();
  assert.equal(p.get("place-items").hidden, true, "a waypoint has no items");
});

test("a spot on the map fills the Organizer corner that was asked for", async () => {
  const p = await open();
  const got = [];
  p.window.setOrganizerCorner = (...a) => got.push(a);
  p.window.newWaypointAt({ x: 12, y: 70, z: -8, dimension: 0 });
  await settle();
  p.get("wp-corner-target").value = "org2";
  p.get("wp-use-corner").click();
  assert.deepEqual(got, [["org2", 12, 70, -8, 0]]);
  assert.deepEqual(p.commands, [], "no command goes with it");
});
