import test from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const src = (name) => readFile(new URL("./web/" + name, import.meta.url), "utf8");
const [coreSrc, partsSrc, panelSrc] = await Promise.all(["core.js", "parts.js", "organizer.js"].map(src));
const plain = (v) => JSON.parse(JSON.stringify(v));

const chest = (i, over = {}) => ({
  id: `0:${i}:64:0`, kind: "chest", pos: [i, 64, 0], distance: 2, rule: { mode: "auto" }, slots: 27, used: 1,
  items: [{ name: "minecraft:iron_ingot", count: 12 }], looked: true, ...over,
});
const baseStatus = () => ({
  state: "idle", done: 0, total: 0, moved: 0, chest: false, area: null, containers: [], plan: null, notes: [],
  kit: {}, junk: [], locked: [], hotbar: [], options: {}, categories: [{ ID: "ores", Name: "Ores and metals" }],
});

function load(over = {}) {
  const { document, get, Element } = makeDom();
  const state = { status: { ...baseStatus(), ...over }, connected: true, visible: true, refuse: "",
    items: [{ slot: 0, name: "minecraft:dirt", count: 5 }, { slot: 9, name: "minecraft:dirt", count: 12 }, { slot: 10, name: "minecraft:rotten_flesh", count: 3 }] };
  const sent = [], toasts = [], options = [], toggled = [];
  let tick, modules, asked = 0;
  const window = Object.assign(new EventTarget(), {
    isJobVisible: () => state.visible, liveState: () => ({ x: 10.5, y: 63.95, z: -2.5, dimension: 0, items: state.items }),
    setOption: async (id, k, v) => { options.push([id, k, v]); }, refreshModules() {}, showJob() {},
  });
  const ctx = createContext({
    document, byId: get, Element, Event, EventTarget, console, window,
    request: async (path, body) => {
      if (path === "/api/hack/toggle") { toggled.push(plain(body)); return { ok: true }; }
      if (body) { if (state.refuse) throw new Error(state.refuse); sent.push(plain(body)); return { ok: true }; }
      asked++;
      return state.connected ? { in_game: true, status: plain(state.status) } : { in_game: false, reason: "not connected to a game" };
    },
    toast: (text, opts) => toasts.push({ text, opts }),
    onModules: (fn) => { modules = fn; },
    setInterval: (fn) => { tick = fn; }, setTimeout: () => 1, clearTimeout() {},
  });
  for (const s of [coreSrc, partsSrc, panelSrc]) runInContext(s, ctx);
  const settle = async () => { for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r)); };
  const event = (type, props) => Object.assign(new Event(type, { cancelable: true }), props);
  return {
    get, state, sent, toasts, options, toggled, window, asked: () => asked,
    refresh: async () => { tick(); await settle(); },
    press: async (node) => { (typeof node === "string" ? get(node) : node).click(); await settle(); },
    fire: async (id, type, value) => { const n = get(id); if (typeof value === "boolean") n.checked = value; else if (value !== undefined) n.value = value; n.dispatchEvent(event(type)); await settle(); },
    modules: async (on, settings = {}) => { modules({ items: [{ hack_id: "organizer", state: on ? "On" : "Off", settings }] }); await settle(); },
    slot: (n) => get("org-slots").children.find((b) => b.dataset.slot === String(n)),
  };
}

test("the slot picture shows what you carry and a click locks or unlocks a slot", async () => {
  const p = load({ locked: [3] });
  await p.refresh();
  assert.equal(p.get("org-slots").children.length, 36);
  assert.match(p.slot(9).title, /12 dirt/);
  await p.press(p.slot(9));
  assert.deepEqual(p.sent.at(-1), { action: "lock_slots", slots: [3, 9] });
  await p.press(p.slot(3));
  assert.deepEqual(p.sent.at(-1), { action: "lock_slots", slots: [] });
});

test("chest buttons are greyed with the reason until a chest is open", async () => {
  const p = load();
  await p.refresh();
  assert.equal(p.get("org-sort-open").disabled, true);
  assert.match(p.get("org-chest-why").textContent, /Open a chest/);
  p.state.status.chest = true;
  await p.refresh();
  assert.equal(p.get("org-sort-open").disabled, false);
  await p.press("org-take-all");
  assert.deepEqual(p.sent, [{ action: "take_all" }]);
});

test("not connected is said in words, and a refusal reaches the player", async () => {
  const p = load();
  p.state.connected = false;
  await p.refresh();
  assert.equal(p.get("org-note").hidden, false);
  assert.match(p.get("org-note").textContent, /Join a game/);
  assert.equal(p.get("org-unload").disabled, true);
  p.state.connected = true;
  p.state.refuse = "Another job is running.";
  await p.refresh();
  await p.press("org-unload");
  assert.equal(p.toasts.at(-1).text, "Another job is running.");
});

test("module off and a damaged file are said plainly", async () => {
  const p = load({ unsaved: true });
  await p.modules(false);
  await p.refresh();
  assert.match(p.get("org-note").textContent, /switched off/);
  assert.match(p.get("org-note").textContent, /damaged/);
  await p.fire("org-sort-opened", "change", true);
  assert.deepEqual(p.options, [["organizer", "sort_opened", true]]);
  assert.deepEqual(p.toggled, [{ id: "organizer", on: true }], "sorting on opening needs the module on");
});

test("the kit is changed from the newest copy, and removing can be undone", async () => {
  const p = load({ kit: { "minecraft:torch": 64 } });
  await p.refresh();
  p.state.status.kit["minecraft:bread"] = 16; // added elsewhere after the last refresh
  p.get("org-kit-item").value = "Iron Pickaxe";
  p.get("org-kit-n").value = "1";
  await p.fire("org-kit-form", "submit");
  assert.deepEqual(p.sent.at(-1), { action: "set_kit", kit: { "minecraft:torch": 64, "minecraft:bread": 16, "minecraft:iron_pickaxe": 1 } });
  assert.equal(p.get("org-kit-item").value, "");
  await p.press(p.get("org-kit").children[0].children.at(-1).children[0]); // bread
  assert.deepEqual(p.sent.at(-1).kit, { "minecraft:torch": 64 });
  p.state.status.kit = { "minecraft:torch": 64 };
  p.toasts.at(-1).opts.action.run();
  await p.refresh();
  assert.equal(p.sent.at(-1).kit["minecraft:bread"], 16);
  p.get("org-kit-item").value = "";
  const before = p.sent.length;
  await p.fire("org-kit-form", "submit");
  assert.equal(p.sent.length, before, "no item, nothing sent");
});

test("throwing away junk needs a second press that says what goes", async () => {
  const p = load({ junk: ["minecraft:dirt", "minecraft:rotten_flesh"], locked: [10] });
  await p.modules(true, { junk: "false" });
  await p.refresh();
  assert.equal(p.get("org-drop").disabled, true);
  await p.modules(true, { junk: "true", hotbar: "false" });
  await p.refresh();
  p.get("org-drop").textContent = "Throw away junk";
  await p.press("org-drop");
  assert.deepEqual(p.sent, []);
  assert.equal(p.get("org-drop").textContent, "Click again: throw away 12 dirt", "the hotbar and the locked slot stay");
  await p.press("org-drop");
  assert.deepEqual(p.sent, [{ action: "drop_junk" }]);
  assert.equal(p.get("org-drop").textContent, "Throw away junk");
});

test("an area around you is sent at once, and a second press is needed once there is a scan", async () => {
  const p = load();
  await p.refresh();
  p.get("org-size").value = "200";
  await p.press("org-around");
  assert.deepEqual(p.sent.at(-1), { action: "set_area", area: { dimension: 0, min: [-53, 61, -66], max: [73, 72, 60] } }, "the size is held to 63");
  p.state.status.containers = [chest(1)];
  await p.refresh();
  const before = p.sent.length;
  await p.press("org-forget");
  assert.equal(p.sent.length, before);
});

test("two corners need all six numbers; a map pick fills one and keeps its dimension", async () => {
  const p = load();
  await p.refresh();
  await p.press("org-corners");
  assert.deepEqual(p.sent, []);
  p.window.setOrganizerCorner("org1", 1, 2, 3, 1);
  p.window.setOrganizerCorner("org2", 4, 5, 6, 1);
  await p.press("org-corners");
  assert.deepEqual(p.sent, [{ action: "set_area", area: { dimension: 1, min: [1, 2, 3], max: [4, 5, 6] } }]);
});

test("the steps open one after the other and Start waits for a plan", async () => {
  const p = load();
  await p.refresh();
  assert.equal(p.get("org-scan").disabled, true);
  assert.match(p.get("org-count").textContent, /Mark the area/);
  p.state.status.area = { dimension: 0, min: [0, 0, 0], max: [4, 4, 4] };
  await p.refresh();
  assert.equal(p.get("org-scan").disabled, false);
  assert.match(p.get("org-count").textContent, /Press Scan/);
  assert.equal(p.get("org-start").disabled, true);
  Object.assign(p.state.status, { state: "planned", containers: [chest(1)], plan: { misplaced: 2, moves: 3, notes: ["One chest is full."] } });
  await p.refresh();
  assert.match(p.get("org-plan").textContent, /3 moves/);
  assert.deepEqual(p.sent, [], "nothing moves before Start");
  await p.press("org-start");
  assert.deepEqual(p.sent, [{ action: "start" }]);
});

test("a run shows its progress with Pause and Stop, a paused one Resume", async () => {
  const p = load({ state: "running", activity: "Taking things out of a chest", done: 2, total: 8 });
  await p.refresh();
  assert.equal(p.get("org-now").hidden, false);
  assert.match(p.get("org-activity").textContent, /2 of 8 moves/);
  assert.deepEqual([p.get("org-pause").hidden, p.get("org-resume").hidden, p.get("org-stop").hidden], [false, true, false]);
  assert.equal(p.get("org-unload").disabled, true);
  p.state.status.state = "paused";
  await p.refresh();
  assert.deepEqual([p.get("org-pause").hidden, p.get("org-resume").hidden], [true, false]);
  Object.assign(p.state.status, { state: "done", done: 8, moved: 8, activity: "", notes: ["The storage is sorted: 8 moves."] });
  await p.refresh();
  assert.equal(p.get("organize-line").textContent, "Done");
  assert.equal(p.get("org-now").hidden, true);
  assert.equal(p.get("org-unload").disabled, false);
});

test("256 containers: filtered by item and problem, rows kept between refreshes", async () => {
  const many = Array.from({ length: 256 }, (_, i) => chest(i));
  many[7] = chest(7, { problem: "it could not be reached", looked: false, items: [] });
  many[9] = chest(9, { items: [{ name: "minecraft:diamond", count: 1 }] });
  const p = load({ area: { dimension: 0, min: [0, 0, 0], max: [4, 4, 4] }, containers: many });
  await p.refresh();
  const rows = p.get("org-list").children;
  assert.equal(rows.length, 256);
  const visible = () => p.get("org-list").children.filter((r) => !r.hidden).length;
  await p.fire("org-filter", "input", "diamond");
  assert.equal(visible(), 1);
  await p.fire("org-filter", "input", "");
  await p.fire("org-show", "change", "problem");
  assert.equal(visible(), 1);
  assert.match(p.get("org-count").textContent, /1 of 256/);
  const first = p.get("org-list").children[0];
  await p.refresh();
  assert.equal(p.get("org-list").children[0], first);
});

test("a rule is chosen per container and 'only' waits for its first choice", async () => {
  const p = load({ containers: [chest(1)] });
  await p.refresh();
  await p.press(p.get("org-list").children[0].children[2].children[0]);
  assert.equal(p.get("org-rule").hidden, false);
  await p.fire("org-rule-mode", "change", "only");
  await p.refresh();
  assert.deepEqual(p.sent, []);
  assert.equal(p.get("org-rule-mode").value, "only", "a refresh does not undo the pick");
  await p.fire("org-rule-group", "change", "@ores");
  assert.deepEqual(p.sent.at(-1), { action: "set_rule", container: "0:1:64:0", rule: { mode: "only", want: ["@ores"] } });
  p.state.status.containers[0].rule = { mode: "only", want: ["@ores"] };
  p.get("org-rule-item").value = "dirt";
  await p.fire("org-rule-form", "submit");
  assert.deepEqual(p.sent.at(-1).rule.want, ["@ores", "minecraft:dirt"]);
  await p.fire("org-rule-mode", "change", "ignore");
  assert.deepEqual(p.sent.at(-1).rule, { mode: "ignore" });
});

test("a saved hotbar is only replaced on a second press", async () => {
  const p = load();
  await p.refresh();
  assert.equal(p.get("org-restore-hotbar").disabled, true);
  await p.press("org-save-hotbar");
  assert.deepEqual(p.sent, [{ action: "save_hotbar" }]);
  p.state.status.hotbar = ["minecraft:torch"];
  await p.refresh();
  await p.press("org-save-hotbar");
  assert.equal(p.sent.length, 1);
  await p.press("org-save-hotbar");
  assert.equal(p.sent.length, 2);
});

test("nothing is fetched while the panel is hidden", async () => {
  const p = load();
  p.state.visible = false;
  await p.refresh();
  assert.equal(p.asked(), 0);
});

test("a refused add keeps what you typed, a taken one empties the box", async () => {
  const p = load();
  await p.refresh();
  p.state.refuse = "There is no such item.";
  p.get("org-kit-item").value = "torchh";
  p.get("org-kit-n").value = "4";
  await p.fire("org-kit-form", "submit");
  p.get("org-junk-item").value = "rottn flesh";
  await p.fire("org-junk-form", "submit");
  assert.deepEqual([p.get("org-kit-item").value, p.get("org-junk-item").value], ["torchh", "rottn flesh"]);
  p.state.refuse = "";
  await p.fire("org-junk-form", "submit");
  assert.equal(p.get("org-junk-item").value, "");
});

test("only what can be used is shown, and one button is the green one", async () => {
  const p = load({ kit: { "minecraft:torch": 64 } });
  await p.refresh();
  const hidden = (id) => p.get(id).hidden;
  const green = () => ["org-sort-inv", "org-sort-open", "org-start"].filter((id) => p.get(id).classList.contains("primary"));
  assert.deepEqual([hidden("org-chest-row"), hidden("org-forget"), hidden("org-plan-drop"), hidden("org-filter")], [true, true, true, true]);
  assert.equal(p.get("org-kit-h").textContent, "My kit (1)");
  assert.deepEqual(green(), ["org-sort-inv"]);
  Object.assign(p.state.status, { area: { dimension: 0, min: [0, 0, 0], max: [4, 4, 4] }, containers: [chest(1)], plan: { misplaced: 1, moves: 1, notes: [] } });
  await p.refresh();
  assert.deepEqual([hidden("org-forget"), hidden("org-plan-drop"), hidden("org-filter")], [false, false, false]);
  assert.deepEqual(green(), ["org-start"]);
  p.state.status.chest = true;
  await p.refresh();
  assert.equal(hidden("org-chest-row"), false);
  assert.deepEqual(green(), ["org-sort-open"]);
});

test("corners typed after a map pick use the dimension you are in", async () => {
  const p = load();
  await p.refresh();
  p.window.setOrganizerCorner("org1", 1, 2, 3, 1);
  p.window.setOrganizerCorner("org2", 4, 5, 6, 1);
  await p.press("org-corners");
  await p.press("org-corners");
  assert.deepEqual(p.sent.map((s) => s.area.dimension), [1, 0]);
});
