import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { runInThisContext } from "node:vm";
import "./web/core.js";

runInThisContext(await readFile(new URL("./web/parts.js", import.meta.url), "utf8")); // el, iconWell, addLine

// Fake DOM just deep enough for home.js: elements keep their text, attributes and children.
class Element extends EventTarget {
  dataset = {}; hidden = false; disabled = false; value = ""; textContent = ""; title = ""; className = "";
  attrs = {}; style = {}; children = [];
  classList = { toggle() {}, add() {}, remove() {} };
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return this.attrs[k] ?? null; }
  append(...nodes) { this.children.push(...nodes); }
  replaceChildren(...nodes) { this.children = nodes; }
  contains(n) { return n === this || this.children.some((c) => c === n || c.contains?.(n)); }
  // ".class" and [data-key="x"], anywhere below; other lookups get a throwaway element.
  querySelector(sel) {
    const hit = sel.startsWith(".") ? (n) => n.className?.split(" ").includes(sel.slice(1)) : sel.startsWith("[data-key") ? (n) => n.dataset?.key === sel.slice(11, -2) : null;
    if (!hit) return new Element();
    for (const c of this.children) { if (hit(c)) return c; const deep = c.children?.length ? c.querySelector(sel) : null; if (deep) return deep; }
    return null;
  }
  focus() { document.activeElement = this; }
  get firstElementChild() { return this.children[0]; }
}

test("Home says when a Realm list is empty, and quick chips report their real on/off state", async (t) => {
  const elements = new Map();
  const get = (id) => { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); };
  let healthChanged, modulesChanged, liveChanged, feedChanged;
  const commands = [], toggled = [];
  let worldLoads = 0;
  let live = null; // ui.js keeps the last live state
  let realms = new Promise(() => {}); // first load never answers: still loading
  const globals = {
    byId: get,
    window: Object.assign(new EventTarget(), { repairBridge() {}, toggleModule: (...a) => toggled.push(a), bindKeyFor: () => "", liveState: () => live }),
    CSS: { escape: (s) => s },
    document: { createElement: () => new Element(), querySelectorAll: () => [], activeElement: null, hidden: false, createTextNode: (s) => ({ textContent: s }) },
    onHealth: (fn) => { healthChanged = fn; },
    onModules: (fn) => { modulesChanged = fn; },
    onLive: (fn) => { liveChanged = fn; }, onFeed: (fn) => { feedChanged = fn; }, onChat() {}, hacksCache: [],
    isViewVisible: () => true,
    renderChecks: (box, health, faultsOnly) => box.replaceChildren(...checkRows(health, faultsOnly)),
    showView() {}, setInterval() {}, toast() {}, runCommand: (line) => commands.push(line),
    store: { get: (k, d) => d, set() {} },
    request: async (url) => {
      if (url === "/api/realms") return realms;
      if (url === "/api/worlds") { worldLoads++; return []; }
      if (url === "/api/presets") return { details: [] };
      if (url.startsWith("/api/feed")) return { lines: [] };
      return {};
    },
  };
  const saved = Object.getOwnPropertyDescriptors(globalThis);
  for (const [k, v] of Object.entries(globals)) Object.defineProperty(globalThis, k, { configurable: true, value: v });
  t.after(() => { for (const k of Object.keys(globals)) { if (saved[k]) Object.defineProperty(globalThis, k, saved[k]); else delete globalThis[k]; } });

  await import("./web/home.js");
  const settle = () => new Promise(setImmediate);
  const idle = { bridge: { status: "healthy" }, upstream_state: "idle", active_sessions: 0, checks: [] };
  const realmText = () => get("realm-list").children.map((c) => c.textContent).join(" | ");

  assert.equal(get("home-wait").hidden, false, "Home says it is checking until the first health answer");
  healthChanged(idle);
  assert.equal(get("home-wait").hidden, true);
  await settle();
  assert.equal(realmText(), "Loading Realms…", "before /api/realms answers the list says it is loading");

  // The Join card names only what is wrong; a healthy proxy shows nothing but the Play button.
  const faults = () => get("join-faults").children.map((c) => c.label);
  assert.deepEqual(faults(), []);
  healthChanged({ ...idle, checks: [{ label: "Local proxy", state: "ready" }, { label: "MuMu device", state: "problem" }, { label: "Realm connection", state: "unknown" }] });
  assert.deepEqual(faults(), ["MuMu device"]);
  healthChanged(idle);
  assert.deepEqual(faults(), []);

  realms = Promise.resolve({ items: [], active_id: 0 });
  healthChanged({ ...idle, active_sessions: 1, upstream_state: "connected" });
  healthChanged(idle); // leaving the game reloads Realms
  await settle(); await settle();
  assert.match(realmText(), /No Realms on this account/, "an answered, empty list must not keep saying Loading");

  realms = Promise.reject(new Error("Sign in again from the proxy terminal."));
  healthChanged({ ...idle, active_sessions: 1, upstream_state: "connected" });
  healthChanged(idle);
  await settle(); await settle();
  assert.equal(realmText(), "Sign in again from the proxy terminal.", "a failed load shows its error, not an empty state");

  // Without the proxy nothing is known about local worlds; back again, an open list loads anew.
  const fold = get("worlds-fold");
  assert.equal(fold.hidden, false);
  fold.open = true;
  worldLoads = 0;
  healthChanged(null, true);
  assert.deepEqual([fold.hidden, worldLoads], [true, 0]);
  assert.match(realmText(), /The proxy is not running/);
  healthChanged(idle, false);
  healthChanged(idle, false);
  assert.deepEqual([fold.hidden, worldLoads], [false, 1]);
  fold.open = false;

  // A Realm list that failed while the proxy was down loads by itself once it answers.
  realms = Promise.resolve({ items: [], active_id: 0 });
  healthChanged(null, true);
  healthChanged(idle, false);
  await settle(); await settle();
  assert.match(realmText(), /No Realms on this account/, "no Refresh needed after a restart");

  // Presets: Modules broadcasts the one presets fetch; an empty list hides the whole Preset group.
  globalThis.window.dispatchEvent(new CustomEvent("launcher:presets", { detail: [{ name: "pvp", on: [] }] }));
  assert.equal(get("preset-group").hidden, false);
  globalThis.window.dispatchEvent(new CustomEvent("launcher:presets", { detail: [] }));
  assert.equal(get("preset-group").hidden, true);

  modulesChanged({ items: [
    { id: "fullbright", hack_id: "fullbright", name: "Fullbright", state: "On" },
    { id: "autoeat", hack_id: "autoeat", name: "AutoEat", state: "Off" },
  ] });
  const tiles = get("quick-chips").children;
  const pressed = Object.fromEntries(tiles.map((c) => [c.querySelector(".tile-name").textContent, c.getAttribute("aria-pressed")]));
  assert.equal(get("quick-chips").querySelector('[data-key="autoeat"]').querySelector(".ic").className, "ic ic-food", "each switch carries its module's icon");
  assert.equal(pressed.Fullbright, "true", "an On module's chip is announced as pressed");
  assert.equal(pressed.AutoEat, "false", "DEFAULT_STARTER_PINS seeds pinned off modules on fresh load");

  // Polls must never swap a button out from under the mouse: same state, same elements.
  const quick = get("quick-chips");
  const chipOf = (id) => quick.querySelector(`[data-key="${id}"]`);
  const items = (eat) => ({ items: [
    { id: "fullbright", hack_id: "fullbright", name: "Fullbright", state: "On" },
    { id: "autoeat", hack_id: "autoeat", name: "AutoEat", state: eat },
  ] });
  const before = chipOf("autoeat");
  modulesChanged(items("Off"));
  assert.equal(chipOf("autoeat"), before, "an unchanged poll keeps the same button");
  before.focus();
  const order = quick.children.map((c) => c.dataset.key);
  modulesChanged(items("On"));
  assert.notEqual(chipOf("autoeat"), before);
  assert.equal(chipOf("autoeat").getAttribute("aria-pressed"), "true");
  assert.equal(document.activeElement, chipOf("autoeat"), "keyboard focus follows the rebuilt button");
  assert.deepEqual(quick.children.map((c) => c.dataset.key), order, "switching on does not move the tile");

  // A pinned world tool is switched like a module. X-ray's block search shows what is being framed.
  store.get = (k, d) => (k === "launcher.pins" ? ["w:daylight"] : d);
  const xray = { id: "xray", name: "X-ray", state: "On (Search: stone)", controls: [{ id: "preset", value: "custom" }, { id: "search", value: "stone" }] };
  modulesChanged({ items: [{ id: "daylight", name: "Local Daylight", state: "On", available: true }, xray] });
  chipOf("daylight").dispatchEvent(new Event("click"));
  assert.deepEqual(toggled, [["daylight", false]]);
  assert.deepEqual([get("xray-search").value, get("xray-search-clear").hidden], ["stone", false]);
  xray.controls[1].value = "";
  modulesChanged({ items: [xray] });
  assert.deepEqual([get("xray-search").value, get("xray-search-clear").hidden], ["", true]);

  // Jobs: one row each, pinned first, with what it is doing; updated in place.
  const playing = { ...idle, active_sessions: 1, upstream_state: "connected", running_jobs: ["miner", "vein"] };
  healthChanged(playing);
  assert.equal(get("home-jobs").hidden, false);
  const rows = get("running").children;
  const button = (job) => get("running").querySelector(`[data-key="act-${job}"]`);
  assert.deepEqual(rows.map((r) => r.dataset.job), ["miner", "tunnel", "move", "vein"], "pins keep their order, then what else runs; nothing is listed twice");
  assert.deepEqual(["miner", "tunnel", "vein"].map((j) => button(j).textContent), ["Stop", "Start", "Stop"]);
  assert.equal(button("miner").getAttribute("aria-label"), "Stop Diamond Miner");
  live = { x: 0, y: 64, z: 0, items: [], miner: "Mining diamond 3 of 14" };
  liveChanged({ in_game: true, state: live });
  healthChanged(playing);
  assert.equal(get("running").children, rows, "a health poll keeps the Stop buttons in place");
  assert.deepEqual(rows.map((r) => r.querySelector(".run-status").textContent), ["Mining diamond 3 of 14", "", "", "Running"]);
  button("miner").dispatchEvent(new Event("click"));
  button("tunnel").dispatchEvent(new Event("click"));
  get("running").querySelector('[data-key="move .nudge left 3"]').dispatchEvent(new Event("click"));
  assert.equal(button("move"), null, "nothing to stop while standing still");
  healthChanged({ ...playing, running_jobs: ["move"] });
  assert.equal(button("move").textContent, "Stop");
  assert.equal(get("running").querySelector('[data-key="move .nudge left 3"]'), null, "no nudging while walking somewhere");
  button("move").dispatchEvent(new Event("click"));
  assert.deepEqual(commands, [".miner stop", ".autotunnel start regular facing 0", ".nudge left 3", ".goto stop"]);
  healthChanged({ ...playing, running_jobs: [] });
  assert.deepEqual(get("running").children.map((r) => r.dataset.job), ["miner", "tunnel", "move"], "stopping a pinned job leaves its row where it was");
  assert.equal(button("miner").textContent, "Start");

  // Activity: the time shows once per minute and the source stands apart from the message.
  const at = (s) => new Date(2026, 11, 17, 9, 30, s).toISOString();
  feedChanged([{ text: "AutoTotem: totem in off hand", time: at(1) }, { text: "Packet cut armed", time: at(40) }, { text: "Low food: 6 of 20", time: at(75) }], true);
  const feed = get("feed").children;
  assert.deepEqual(feed.map((li) => li.children[0].textContent !== ""), [true, false, true]);
  assert.deepEqual(feed[0].children[1].children.map((n) => n.textContent), ["AutoTotem:", " ", "totem in off hand"]);
  assert.deepEqual(feed[1].children[1].children.map((n) => n.textContent), ["Packet cut armed"]);
  assert.equal(feed[2].className, "warn");

  // Live state: the position button survives polls, and the hotbar and worn gear match the game.
  const vitals = get("vitals");
  const state = { x: -112.4, y: 63.9995, z: 402.8, yaw: 0, health: 5, hunger: 20, dimension: 1, held_slot: 1, items: [{ slot: 1, name: "minecraft:torch", count: 23 }] };
  liveChanged({ in_game: true, state });
  const pos = vitals.querySelector(".pos");
  assert.equal(pos.dataset.xyz, "-113 64 402", "block coordinates round down, not toward zero");
  assert.equal(vitals.querySelector(".where").children[0].textContent, "Nether");
  const slots = get("hotbar").children;
  assert.equal(slots.length, 9);
  assert.equal(get("inv-count").textContent, "1 stack, holding torch");
  assert.equal(slots[1].className, "slot held");
  assert.equal(slots[1].title, "Slot 2: torch, 23");
  assert.equal(slots[0].className, "slot empty");

  assert.deepEqual(get("worn").children.map((s) => s.title), ["Hand: torch"]);
  const gear = { armor: [{ slot: 1, name: "minecraft:elytra", count: 1, durability: 0, max_durability: 432 }, { slot: 3, name: "minecraft:iron_boots", count: 1, durability: 195, max_durability: 195 }], offhand: { slot: 0, name: "minecraft:shield", count: 1, durability: 168, max_durability: 336 } };
  liveChanged({ in_game: true, state: { ...state, ...gear } });
  assert.deepEqual(get("worn").children.map((s) => s.title), ["Hand: torch", "Chest: elytra, 0% left", "Feet: iron boots, 100% left", "Off hand: shield, 50% left"]);
  const wear = get("worn").children.map((s) => s.querySelector(".wear")?.className || "");
  assert.deepEqual(wear, ["", "wear low", "", "wear"], "only used items carry a bar, and a nearly broken one stands out");

  liveChanged({ in_game: true, state: { ...state, x: 10 } });
  assert.equal(vitals.querySelector(".pos"), pos, "a poll must not replace a button the user may be clicking");
  assert.equal(pos.dataset.xyz, "10 64 402");

  liveChanged({ in_game: false, reason: "Not spawned yet" });
  assert.equal(vitals.children[0].textContent, "Not spawned yet");
  assert.equal(slots === get("hotbar").children, false);
  assert.equal(get("hotbar").children.length, 0);
});
