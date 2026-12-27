import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const src = (name) => readFile(new URL("./web/" + name, import.meta.url), "utf8");
const [coreSrc, partsSrc, modsSrc] = await Promise.all(["core.js", "parts.js", "mods.js"].map(src));

function modulesDom() {
  const { document, get } = makeDom();
  document.body.append(get("view-modules"), get("open-palette"));
  get("view-modules").append(get("mod-search"), get("mod-chips"), get("panel"), get("mod-sheet"));
  get("mod-sheet").hidden = true;
  get("mod-sheet").append(...["icon", "name", "go", "close", "body", "pin", "key", "default"].map((n) => get("mod-sheet-" + n)));
  return { document, get };
}

const modules = () => [
  { id: "hack_killaura", hack_id: "killaura", name: "KillAura", category: "Hacks · Combat", state: "Off", available: true, description: "Attacks nearby mobs.", command: ".t killaura",
    controls: [{ id: "range", name: "Range", type: "float", min: 1, max: 6, step: 0.1, value: "6" }, { id: "players", name: "Players", type: "bool", value: "false" }] },
  { id: "hack_breadcrumbs", hack_id: "breadcrumbs", name: "Breadcrumbs", category: "Hacks · Render", state: "Off", available: true, description: "Draws a trail.", controls: [] },
  { id: "hack_diamondminer", hack_id: "diamondminer", name: "Diamond Miner", category: "Hacks · World", state: "Off", available: true, description: "Mines diamonds.", controls: [{ id: "x", name: "X", type: "bool", value: "true" }] },
  { id: "coordinates", name: "Coordinates", category: "Render", state: "Off", available: true, description: "Shows your coordinates.", command: ".coords", controls: [] },
];

function load({ inGame = true, refuse = "", initialPresets = [] } = {}) {
  const { document, get } = modulesDom();
  const posts = [], commands = [], opened = [], captured = [], stored = {}, timers = [];
  const listeners = [];
  let presetItems = initialPresets.map((p) => ({ ...p }));
  const window = Object.assign(new EventTarget(), {
    holdModules: (fn) => fn(), refreshModules() {}, bindKeyFor: (id) => (id === "killaura" ? "F6" : ""),
    captureKey: (...a) => captured.push(a), showJob: (j) => opened.push(j),
  });
  const ctx = createContext({
    document, window, byId: get, Event, EventTarget, CustomEvent, CSS: { escape: (s) => s }, matchMedia: () => ({ matches: false }),
    onModules: (fn) => listeners.push(fn), onHealth() {}, onLive() {}, modulesCache: null, hacksCache: [],
    publishModules() {}, showView() {}, isViewVisible: () => true, toast() {}, requestAnimationFrame: (fn) => fn(),
    runCommand: (line) => commands.push(line), setInterval() {}, setTimeout: (fn) => timers.push(fn), clearTimeout() {},
    store: { get: (k, d) => (k in stored ? stored[k] : d), set: (k, v) => { stored[k] = v; } },
    request: async (url, body) => {
      if (url === "/api/presets") {
        if (!body) return { details: presetItems };
        posts.push([url, { ...body }]);
        if (body.action === "delete") presetItems = presetItems.filter((p) => p.name !== body.name);
        return {};
      }
      if (refuse) throw new Error(refuse);
      posts.push([url, { ...body }]);
      return {};
    },
  });
  for (const code of [coreSrc, partsSrc, modsSrc]) runInContext(code, ctx);
  const poll = (items = modules()) => { ctx.modulesCache = { items }; ctx.hacksCache = items.filter((m) => m.hack_id); for (const fn of listeners) fn({ in_game: inGame, defaults: { killaura: { range: "3.6", players: "false" } }, items }); };
  poll();
  const tiles = () => get("panel").children.filter((n) => n.dataset.id);
  const tile = (id) => tiles().find((n) => n.dataset.id === id);
  const sheet = get("mod-sheet");
  return {
    ctx, get, document, posts, commands, opened, captured, stored, timers, poll, tiles, tile, sheet,
    gear: (id) => tile(id).querySelector(".ib"),
    key: (key, target) => { const e = Object.assign(new Event("keydown", { cancelable: true }), { key }); Object.defineProperty(e, "target", { value: target }); document.dispatchEvent(e); return e; },
  };
}
const settle = () => new Promise((r) => setImmediate(r));

test("a gear opens one tray and leaves every tile where it was", () => {
  const p = load();
  const order = p.tiles().map((n) => n.dataset.id);
  assert.equal(p.sheet.hidden, true);

  p.gear("hack_killaura").click();
  assert.equal(p.sheet.hidden, false);
  assert.equal(p.get("mod-sheet-name").textContent, "KillAura");
  assert.equal(p.document.activeElement, p.sheet);
  assert.equal(p.gear("hack_killaura").getAttribute("aria-expanded"), "true");
  assert.equal(p.tile("hack_killaura").children.length, 1, "the tile holds its row and nothing else");
  assert.equal(p.tile("hack_killaura").scrolls.length, 1, "and is brought into sight above the tray");
  assert.deepEqual(p.tiles().map((n) => n.dataset.id), order);

  const untouched = p.tile("coordinates");
  p.gear("hack_breadcrumbs").click();
  assert.equal(p.get("mod-sheet-name").textContent, "Breadcrumbs");
  assert.deepEqual(p.tiles().filter((n) => n.classList.contains("open")).map((n) => n.dataset.id), ["hack_breadcrumbs"]);
  assert.equal(p.tile("coordinates"), untouched, "other tiles are not rebuilt");
  assert.deepEqual(p.tiles().map((n) => n.dataset.id), order);
});

test("the same gear, the close button and Esc close the tray and hand focus back", () => {
  const p = load();
  const ways = [() => p.gear("hack_killaura").click(), () => p.get("mod-sheet-close").click(), () => p.key("Escape", p.get("mod-sheet-body")), () => p.key("Escape", p.document.body)];
  for (const close of ways) {
    p.gear("hack_killaura").click();
    assert.equal(p.sheet.hidden, false);
    close();
    assert.equal(p.sheet.hidden, true);
    assert.equal(p.document.activeElement, p.gear("hack_killaura"));
    assert.equal(p.gear("hack_killaura").getAttribute("aria-expanded"), "false");
  }
  p.gear("hack_killaura").click();
  p.key("Escape", p.get("open-palette"));
  assert.equal(p.sheet.hidden, false, "Esc in the command box is not for the tray");
});

test("the tray switches the module, and says why when it can't", async () => {
  const p = load();
  p.gear("hack_killaura").click();
  const go = p.get("mod-sheet-go");
  assert.equal(go.textContent, "Turn on");
  go.click();
  await settle();
  assert.deepEqual(p.posts, [["/api/hack/toggle", { id: "killaura", on: true }]]);
  p.poll(modules().map((m) => (m.hack_id === "killaura" ? { ...m, state: "On" } : m)));
  assert.equal(go.textContent, "Turn off");
  assert.ok(p.sheet.classList.contains("is-on") && p.tile("hack_killaura").classList.contains("is-on"));

  p.gear("coordinates").click();
  go.click();
  await settle();
  assert.deepEqual(p.posts.at(-1), ["/api/hack/toggle", { id: "coordinates", on: true }], "a world tool is switched like any module");

  // Before joining, world tools switch too; what needs a player says so.
  const away = load({ inGame: false });
  away.gear("coordinates").click();
  assert.equal(away.get("mod-sheet-go").disabled, false);
  away.get("mod-sheet-go").click();
  await settle();
  assert.deepEqual(away.posts, [["/api/hack/toggle", { id: "coordinates", on: true }]]);
  away.poll([...modules(), { id: "hack_fly", hack_id: "fly", name: "Fly", category: "Hacks · Movement", state: "Off", available: true, transient: true, controls: [] }]);
  away.gear("hack_fly").click();
  assert.equal(away.get("mod-sheet-go").disabled, true);
  assert.equal(away.get("mod-sheet-go").title, "Fly needs an active game.");
});

test("a refused switch goes back to exactly what it was, and a world without a target says why", async () => {
  const xray = (extra) => ({ id: "xray", name: "X-ray", category: "Render", state: "On (Nether)", available: true, command: ".xray", controls: [{ id: "preset", name: "Preset", type: "enum", value: "nether", options: ["all", "nether"] }, { id: "search", name: "Search Block", type: "text", value: "" }], ...extra });
  const p = load({ refuse: "Pick a world first." });
  const items = [...modules(), xray()];
  p.poll(items);
  p.gear("xray").click();
  p.get("mod-sheet-go").click();
  assert.equal(items.at(-1).state, "Off (Nether)", "shown at once, keeping what it would frame");
  await settle();
  assert.equal(items.at(-1).state, "On (Nether)");
  p.poll(items);
  assert.match(p.tile("xray").textContent, /Pick a world first\./);

  const none = load({ inGame: false });
  none.poll([...modules(), xray({ state: "Off (All ores)", available: false, reason: "Select a Realm or server target first." })]);
  none.gear("xray").click();
  assert.equal(none.get("mod-sheet-go").disabled, true);
  assert.equal(none.get("mod-sheet-go").title, "Select a Realm or server target first.");

  const away = load({ inGame: false });
  away.poll([...modules(), xray()]);
  away.gear("xray").click();
  const box = (cls) => away.get("mod-sheet-body").querySelector(cls);
  assert.deepEqual([box(".sel").disabled, box(".txt").disabled], [false, true], "the preset can change before joining; a block search needs the game");
  const rows = away.get("mod-sheet-body").all().filter((n) => n.classList.contains("setting"));
  assert.deepEqual(rows.map((r) => r.title), ["", "Join a game to search for a block."]);
  assert.deepEqual(box(".sel").children.map((o) => [o.value, o.textContent]), [["all", "All"], ["nether", "Nether"]]);
});

test("loading a preset can be undone, world tools included, and names what would not start", async () => {
  const p = load({ initialPresets: [{ name: "night", enabled: ["breadcrumbs"], world: { coordinates: true } }] });
  const toasts = [];
  p.ctx.toast = (msg, opts) => toasts.push([msg, opts]);
  p.ctx.window.refreshModules = async () => p.poll(modules().map((m) => (["hack_breadcrumbs", "coordinates"].includes(m.id) ? { ...m, state: "On" } : m)));
  const real = p.ctx.request;
  p.ctx.request = async (url, body) => ({ ...(await real(url, body)), warnings: ["KillAura: no target"] });
  await p.ctx.window.loadPreset("night");
  assert.equal(toasts[0][0], "Loaded night (2 changes). KillAura: no target");
  p.posts.length = 0;
  await toasts[0][1].action.run();
  assert.deepEqual(p.posts, [["/api/hack/toggle", { id: "breadcrumbs", on: false }], ["/api/hack/toggle", { id: "coordinates", on: false }]]);
});

test("the tray shows the description, a plain risk note, the settings and only the actions that apply", () => {
  const p = load();
  const shown = () => ["pin", "key", "default"].filter((n) => !p.get("mod-sheet-" + n).hidden);
  const body = p.get("mod-sheet-body");
  p.gear("hack_killaura").click();
  assert.match(body.textContent, /Attacks nearby mobs\.Not proven in a live game yet\./);
  assert.equal(body.all().filter((n) => n.className.split(" ").includes("setting")).length, 2);
  assert.deepEqual(shown(), ["pin", "key"]);
  assert.equal(p.get("mod-sheet-key").textContent, "Key: F6");
  p.get("mod-sheet-key").click();
  assert.deepEqual(p.captured.map((a) => [a[0], a[2]]), [["killaura", "KillAura"]]);

  p.gear("coordinates").click();
  assert.deepEqual(shown(), ["pin", "key", "default"]);

  p.gear("hack_diamondminer").click();
  assert.deepEqual(shown(), ["key"]);
  assert.match(body.textContent, /Its settings are in Jobs, under Diamond Miner\./);
  assert.equal(body.querySelector(".setting"), null);
  p.get("mod-sheet-go").click();
  assert.deepEqual(p.opened, ["miner"]);
});

test("a module with sections lists its settings under one heading per section", () => {
  const elytra = { id: "hack_elytra", hack_id: "elytra", name: "Elytra", category: "Hacks · Movement", state: "Off", available: true, description: "Helps you fly.",
    controls: [
      { id: "hud", name: "Show speed, height, angle and rockets", type: "bool", value: "true", group: "While you glide" },
      { id: "warn", name: "Warn before walls and hard landings", type: "bool", value: "true", group: "While you glide" },
      { id: "auto_rocket", name: "Fire a rocket when you slow down", type: "bool", value: "false", group: "Done for you" },
    ] };
  const p = load();
  p.poll([...modules(), elytra]);
  p.gear("hack_elytra").click();
  const grid = p.get("mod-sheet-body").querySelector(".settings");
  const kinds = grid.children.map((n) => (n.className === "settings-h" ? "# " + n.textContent : n.className.split(" ")[0]));
  assert.deepEqual(kinds, ["# While you glide", "setting", "setting", "# Done for you", "setting"]);

  p.gear("hack_killaura").click();
  assert.equal(p.get("mod-sheet-body").querySelector(".settings-h"), null, "no headings for a module without sections");
});

test("pinning from the tray is saved and shown at once", () => {
  const p = load();
  p.gear("hack_breadcrumbs").click();
  const pin = p.get("mod-sheet-pin");
  assert.equal(pin.textContent, "Pin to Home");
  pin.click();
  assert.equal(pin.textContent, "Pinned to Home");
  assert.ok(p.stored["launcher.pins"].includes("breadcrumbs"));
  pin.click();
  assert.equal(pin.textContent, "Pin to Home");
  assert.ok(!p.stored["launcher.pins"].includes("breadcrumbs"));
});

test("a poll never rebuilds a setting in use; a change from elsewhere shows once it is free", () => {
  const p = load();
  p.gear("hack_killaura").click();
  const box = () => p.get("mod-sheet-body").querySelector(".num");
  const first = box();
  p.poll();
  assert.equal(box(), first, "nothing changed, nothing rebuilt");

  const changed = modules(); changed[0].controls[0].value = "4";
  first.focus();
  p.poll(changed);
  assert.equal(box(), first);
  p.sheet.focus();
  p.poll(changed);
  assert.equal(box().value, "4");
});

test("a save reports in the row, then gives its place to the reset; a refused one restores the value", async () => {
  const p = load();
  p.gear("hack_killaura").click();
  const row = p.get("mod-sheet-body").querySelector(".setting");
  const [num, out, reset] = [".num", ".s-out", ".ic-undo"].map((s) => row.querySelector(s));
  assert.deepEqual([reset.hidden, reset.title], [false, "Reset to 3.6"]);
  reset.click();
  assert.equal(out.textContent, "Saving…");
  await settle();
  assert.deepEqual(p.posts, [["/api/hack/set", { id: "killaura", setting: "range", value: "3.6" }]]);
  assert.deepEqual([out.textContent, num.value, reset.hidden], ["Saved", "3.6", true]);
  for (const fn of p.timers) fn();
  assert.equal(out.textContent, "");

  const no = load({ refuse: "Proxy offline." });
  no.gear("hack_killaura").click();
  const bad = no.get("mod-sheet-body").querySelector(".setting");
  bad.querySelector(".ic-undo").click();
  await settle();
  assert.equal(bad.querySelector(".s-out").textContent, "Proxy offline.");
  assert.equal(bad.querySelector(".s-out").dataset.error, "true");
  assert.equal(bad.querySelector(".num").value, "6");
});

test("searching the open tile away closes its tray, keeping the search box focused", () => {
  const p = load();
  const search = p.get("mod-search");
  p.gear("hack_killaura").click();
  search.focus();
  search.value = "kill";
  search.dispatchEvent(new Event("input"));
  assert.equal(p.sheet.hidden, false);
  search.value = "bread";
  search.dispatchEvent(new Event("input"));
  assert.equal(p.sheet.hidden, true);
  assert.equal(p.document.activeElement, search);
});

test("focusModule opens a module by hack id, and an unknown one opens nothing", () => {
  const p = load();
  p.ctx.window.focusModule("breadcrumbs");
  assert.equal(p.get("mod-sheet-name").textContent, "Breadcrumbs");
  const q = load();
  q.ctx.window.focusModule("gone");
  assert.equal(q.sheet.hidden, true);
});

test("the same setting shown in two jobs keeps its own label in each", () => {
  const p = load();
  const [miner, area] = [p.get("job-miner-settings"), p.get("job-area-settings")];
  for (const box of [miner, area]) p.ctx.window.renderModuleSettings("killaura", box);
  const ids = [miner, area].flatMap((box) => box.children.map((row) => {
    const control = row.querySelector(".s-ctl").children.find((n) => n.id);
    assert.equal(row.querySelector(".s-name").htmlFor, control.id, "a label belongs to the control next to it");
    return control.id;
  }));
  assert.equal(ids.length, 4);
  assert.equal(new Set(ids).size, 4, "and to no other one");
});

test("two-step preset delete disarms before deleting and removes the chip on re-render", async () => {
  const p = load({ initialPresets: [{ name: "mining", enabled: ["killaura"] }] });
  await settle();
  const list = p.get("preset-list");
  assert.equal(list.children.length, 1);
  assert.equal(list.querySelector(".chip-main").textContent, "mining");

  const del = list.querySelector(".ic-x");
  del.click();
  assert.equal(del.dataset.armed, "true");
  assert.equal(del.textContent, "Delete?");
  assert.deepEqual(p.posts, [], "first click only arms delete");

  // Second click must clear data-armed, disable the button, delete, and re-render without the chip.
  del.click();
  assert.equal(del.dataset.armed, "false");
  assert.equal(del.disabled, true);
  await settle();
  await settle();
  assert.deepEqual(p.posts, [["/api/presets", { action: "delete", name: "mining" }]]);
  assert.equal(list.querySelector(".chip-main"), null, "deleted chip must be removed after re-render");
  assert.match(list.textContent, /None yet\./);
});

// A proxy that refuses like the real one: a rename onto a taken name, and a save over a preset unless asked.
async function presetPage() {
  const p = load({ initialPresets: [{ name: "mining", enabled: ["killaura"] }, { name: "night", enabled: [] }] });
  const asked = [], toasts = [];
  const real = p.ctx.request;
  p.ctx.toast = (text, opts) => toasts.push([text, opts]);
  p.ctx.request = async (url, body) => {
    if (url === "/api/presets" && body) {
      asked.push({ ...body });
      const taken = (n) => n === "mining" || n === "night";
      if ((body.action === "rename" && taken(body.new_name)) || (body.action === "save" && body.if_new && taken(body.name))) {
        throw Object.assign(new Error("That preset already exists."), { status: 409 });
      }
    }
    return real(url, body);
  };
  await settle();
  const list = p.get("preset-list");
  const names = () => list.children.map((c) => c.querySelector(".chip-main")?.textContent);
  const rename = (at, value) => {
    list.children[at].querySelector(".ic-pencil").click();
    const field = list.querySelector("input");
    field.value = value;
    return field;
  };
  const save = async (name) => {
    if (name !== undefined) { p.get("preset-name").value = name; p.get("preset-name").dispatchEvent(new Event("input")); }
    p.get("preset-save").dispatchEvent(new Event("submit", { cancelable: true }));
    await settle(); await settle();
  };
  return { ...p, asked, toasts, list, names, rename, save };
}

test("a preset is renamed in place: Enter saves, Esc does not", async () => {
  const p = await presetPage();
  const field = p.rename(0, "quarry");
  assert.equal(p.document.activeElement, field);
  p.poll();
  assert.equal(p.list.querySelector("input"), field, "a poll keeps the half-typed name");
  field.press("Enter");
  await settle(); await settle();
  assert.deepEqual(p.asked, [{ action: "rename", name: "mining", new_name: "quarry" }]);
  assert.equal(p.list.querySelector("input"), null);
  assert.equal(p.toasts[0][0], "Renamed mining to quarry");

  p.asked.length = 0;
  p.rename(0, "other").press("Escape");
  await settle();
  assert.deepEqual(p.asked, []);
  assert.equal(p.list.querySelector("input"), null);
  assert.deepEqual(p.names(), ["mining", "night"]);
});

test("the keys, macros and worlds that load a preset are read again after its rename", async () => {
  const p = await presetPage();
  let reread = 0;
  p.ctx.window.addEventListener("launcher:restored", () => { reread++; });
  p.rename(0, "night").press("Enter"); // taken
  await settle(); await settle();
  assert.equal(reread, 0, "nothing changed");
  p.list.querySelector("input").press("Escape");
  await settle();
  p.rename(0, "quarry").press("Enter");
  await settle(); await settle();
  assert.equal(reread, 1);
  assert.deepEqual(p.names(), ["mining", "night"], "the list is back, as the server has it");
});

test("a refused rename keeps the field and shows why", async () => {
  const p = await presetPage();
  const field = p.rename(0, "night");
  field.press("Enter");
  await settle();
  assert.equal(p.list.querySelector("input"), field);
  assert.equal(field.value, "night");
  assert.equal(p.get("presets-msg").textContent, "That preset already exists.");
  assert.deepEqual(p.toasts, []);
});

test("saving over a preset takes a second press, and only that one may overwrite", async () => {
  const p = await presetPage();
  const button = p.get("preset-save-btn");
  await p.save("mining");
  assert.deepEqual(p.asked, [{ action: "save", name: "mining", if_new: true }]);
  assert.equal(button.textContent, "Replace mining");
  assert.ok(button.classList.contains("danger"));
  assert.equal(p.get("preset-name").value, "mining");
  await p.save();
  assert.deepEqual(p.asked.at(-1), { action: "save", name: "mining" });
  assert.deepEqual([button.textContent, p.get("preset-name").value, p.toasts.at(-1)[0]], ["Save what is on now", "", "Saved preset mining"]);

  p.asked.length = 0;
  await p.save("night");
  await p.save("mining"); // another name: the first press armed nothing for this one
  assert.deepEqual(p.asked.map((a) => a.if_new), [true, true]);
  p.get("preset-name").dispatchEvent(new Event("input"));
  assert.equal(button.textContent, "Save what is on now", "typing disarms");
  await p.save();
  assert.equal(p.asked.at(-1).if_new, true);
});

test("Reset changes writes the defaults back, and Undo restores what was there", async () => {
  const p = load();
  const toasts = [];
  p.ctx.toast = (text, opts) => toasts.push([text, opts]);
  p.gear("hack_killaura").click();
  const reset = p.get("mod-sheet-reset");
  assert.deepEqual([reset.hidden, reset.textContent], [false, "Reset 1 change"]);
  reset.click();
  await settle(); await settle();
  assert.deepEqual(p.posts, [["/api/hack/set", { id: "killaura", setting: "range", value: "3.6" }]]);
  assert.deepEqual([toasts[0][0], toasts[0][1].action.label], ["KillAura: 1 setting back to default.", "Undo"]);
  p.posts.length = 0;
  await toasts[0][1].action.run();
  assert.deepEqual(p.posts, [["/api/hack/set", { id: "killaura", setting: "range", value: "6" }]]);

  p.gear("hack_breadcrumbs").click();
  assert.equal(reset.hidden, true, "nothing to reset");
});

test("a module that met a problem says so on its row and in its tray, and stays usable", () => {
  const p = load();
  const [first, ...rest] = modules();
  p.poll([{ ...first, state: "On", reason: "The last join failed with it on." }, ...rest]);
  assert.equal(p.tile("hack_killaura").querySelector(".mod-err").textContent, "The last join failed with it on.");
  assert.equal(p.tile("hack_killaura").querySelector(".mod-main").disabled, false);
  p.gear("hack_killaura").click();
  assert.equal(p.get("mod-sheet-body").querySelector(".err").textContent, "The last join failed with it on.");
  p.poll();
  assert.equal(p.tile("hack_killaura").querySelector(".mod-err"), null, "it goes away once the problem does");
});

test("undoing a preset also puts back the settings it changed", async () => {
  const p = load({ initialPresets: [{ name: "far", enabled: [] }] });
  const toasts = [];
  p.ctx.toast = (msg, opts) => toasts.push([msg, opts]);
  p.ctx.window.refreshModules = async () => p.poll(modules().map((m) => (m.hack_id === "killaura" ? { ...m, controls: m.controls.map((c) => (c.id === "range" ? { ...c, value: "2" } : c)) } : m)));
  await p.ctx.window.loadPreset("far");
  assert.equal(toasts[0][0], "Loaded far (1 change)");
  p.posts.length = 0;
  await toasts[0][1].action.run();
  assert.deepEqual(p.posts, [["/api/hack/set", { id: "killaura", setting: "range", value: "6" }]]);
});

test("a pin made in another tab survives, and blocked storage loses none", () => {
  const pin = (p, id) => { p.gear(id).click(); p.get("mod-sheet-pin").click(); };
  const p = load();
  p.stored["launcher.pins"] = ["autoeat"]; // the other tab
  pin(p, "hack_breadcrumbs");
  assert.deepEqual([...p.stored["launcher.pins"]], ["autoeat", "breadcrumbs"]);

  const blocked = load();
  blocked.ctx.store.set = () => {};
  const pins = () => blocked.get("mod-chips").textContent.match(/Pinned\s*(\d+)/)?.[1];
  const before = Number(pins() || 0);
  const wasPinned = (blocked.gear("hack_breadcrumbs").click(), blocked.get("mod-sheet-pin").getAttribute("aria-pressed") === "true");
  blocked.get("mod-sheet-pin").click();
  assert.equal(Number(pins() || 0), before + (wasPinned ? -1 : 1), "only the one you pressed changes");
});

test("preset chips stay put until something changes", async () => {
  const p = load({ initialPresets: [{ name: "night", enabled: ["breadcrumbs"] }] });
  await settle();
  const chip = () => p.get("preset-list").children[0];
  const before = chip();
  p.poll(); p.poll();
  assert.equal(chip(), before);
  p.poll(modules().map((m) => (m.hack_id === "breadcrumbs" ? { ...m, state: "On" } : m)));
  assert.notEqual(chip(), before, "what loading it would change is up to date");
});
