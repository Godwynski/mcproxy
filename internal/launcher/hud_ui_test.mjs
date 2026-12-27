import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const src = (name) => readFile(new URL("./web/" + name, import.meta.url), "utf8");
const scripts = await Promise.all(["core.js", "parts.js", "strata.js", "hud.js"].map(src));

const inGame = (running_jobs = []) => ({ active_sessions: 1, upstream_state: "connected", target_name: "Home", running_jobs });
const away = { active_sessions: 0, upstream_state: "idle", running_jobs: [] };
const state = (over = {}) => ({ in_game: true, state: { health: 20, hunger: 20, y: 70, dimension: 0, ...over } });

function load({ items = [], pins, prefs } = {}) {
  const { document, get } = makeDom();
  document.title = "mcproxy";
  Object.assign(get("ground"), { clientWidth: 120, clientHeight: 48 });
  const on = {}, toasts = [], toggles = [], views = [], jobs = [], announced = [], events = [];
  const stored = { ...(pins ? { "launcher.pins": pins } : {}), ...(prefs ? { "launcher.prefs": prefs } : {}) };
  const window = Object.assign(new EventTarget(), {
    toggleModule: (...a) => toggles.push(a), showJob: (id) => jobs.push(id), announce: (...a) => announced.push(a),
  });
  for (const name of ["launcher:runs", "launcher:session"]) window.addEventListener(name, () => events.push(name));
  let now = 1_000_000;
  const ctx = createContext({
    document, window, byId: get, Event, EventTarget, CustomEvent,
    Date: class extends Date { static now() { return now; } },
    store: { get: (k, d = null) => (k in stored ? stored[k] : d), set: (k, v) => { stored[k] = JSON.parse(JSON.stringify(v)); } },
    modulesCache: { items }, showView: (v) => views.push(v), toast: (text, opts = {}) => toasts.push({ text, ...opts }),
    onHealth: (fn) => { on.health = fn; }, onLive: (fn) => { on.live = fn; }, onFeed: (fn) => { on.feed = fn; }, onModules: (fn) => { on.modules = fn; },
  });
  for (const code of scripts) runInContext(code, ctx);
  return {
    ctx, get, document, window, toasts, toggles, views, jobs, announced, events, stored,
    health: (h, stale = false) => on.health(h, stale), live: (d) => on.live(d), modules: () => on.modules({ items: ctx.modulesCache.items }),
    pass: (ms) => { now += ms; }, slots: () => get("hot-pins").children, press: (n) => window.pressHotbar(n),
  };
}

test("hearts and food are drawn with their numbers and half hearts, and go away with the game", () => {
  const h = load();
  h.health(inGame());
  h.live(state({ health: 13, hunger: 20 }));
  const [hp] = h.get("hud-hp").children, [food] = h.get("hud-food").children;
  assert.deepEqual([hp.getAttribute("aria-label"), food.getAttribute("aria-label")], ["Health 13 of 20", "Food 20 of 20"]);
  const pips = (row) => row.children.filter((n) => n.tag === "i").map((n) => n.className);
  assert.deepEqual(pips(hp), [...Array(6).fill("full"), "half", ...Array(3).fill("empty")]);
  assert.deepEqual(pips(food), Array(10).fill("full"));
  assert.equal(h.get("hud").classList.contains("is-hurt"), false);
  h.live(state({ health: 9 }));
  assert.equal(h.get("hud").classList.contains("is-hurt"), true);
  h.live(state({ health: 9 }));
  assert.equal(h.get("hud").classList.contains("is-hurt"), false, "only the drop flashes");
  h.health(away);
  assert.deepEqual([h.get("hud-hp").children.length, h.get("hud-food").children.length], [0, 0]);
});

test("a running job fills the XP bar and names itself in the line and the title", () => {
  const h = load();
  h.health(inGame());
  assert.deepEqual([h.get("xp").hidden, h.get("hud-line").textContent, h.document.title, h.get("hud-line").disabled], [true, "", "mcproxy", true]);
  h.live(state({ miner: "30 of 120 blocks" }));
  h.health(inGame(["miner"]));
  assert.equal(h.get("xp").hidden, false);
  assert.equal(h.get("xp-fill").style.width, "25%");
  assert.equal(h.get("xp").getAttribute("aria-valuenow"), "25");
  assert.equal(h.get("xp").getAttribute("aria-valuetext"), "Diamond Miner, 30 of 120");
  assert.equal(h.get("hud-line").textContent, "Diamond Miner 25%");
  assert.equal(h.document.title, "25% Diamond Miner");
  h.get("hud-line").click();
  assert.deepEqual(h.jobs, ["miner"]);

  // A job with nothing to count runs an open-ended bar.
  h.health(inGame(["tunnel", "move"]));
  assert.equal(h.get("hud-line").textContent, "Tunnel, and 1 more");
  assert.equal(h.document.title, "Tunnel");
  assert.equal(h.get("xp").classList.contains("is-open-ended"), true);
  assert.equal(h.get("xp").getAttribute("aria-valuenow"), null);
  h.health(inGame());
  assert.deepEqual([h.get("xp").hidden, h.get("xp-fill").style.width, h.document.title], [true, "0", "mcproxy"]);
});

test("a job that ends says so once, and leaves the history to the proxy", () => {
  const h = load();
  h.live(state({ miner: "120 of 120 blocks" }));
  h.health(inGame(["miner"]));
  h.pass(65000);
  h.health(inGame());
  h.health(inGame());
  assert.deepEqual(h.toasts.map((t) => t.text), ["Diamond Miner ended after 1 min, 120 of 120 blocks."]);
  assert.equal(h.stored["launcher.jobRuns"], undefined, "the page keeps no copy of its own");
  assert.deepEqual(h.announced, [["Diamond Miner ended.", "done"]]);
  assert.deepEqual(h.events, ["launcher:runs"]);
  h.toasts[0].action.run();
  assert.deepEqual(h.jobs, ["miner"]);

  // One that never got going is not news.
  h.health(inGame(["tunnel"]));
  h.pass(500);
  h.health(inGame());
  assert.equal(h.toasts.length, 1);
});

test("losing the proxy ends nothing, neither the job nor the session", () => {
  const h = load();
  h.health(inGame(["miner"]));
  h.pass(10000);
  h.health(null, true);
  h.health(away, true);
  h.health(null, false);
  assert.deepEqual([h.toasts, h.events, h.stored["launcher.lastSession"]], [[], [], undefined]);
  h.health(inGame(["miner"]));
  assert.equal(h.toasts.length, 0);
  h.pass(10000);
  h.health(inGame());
  assert.equal(h.toasts.length, 1);
  assert.match(h.toasts[0].text, /after 20 s/, "timed from when it began, outage included");
  h.health(away);
  assert.equal(h.stored["launcher.lastSession"].world, "Home");
  assert.equal(h.stored["launcher.lastSession"].runs, 1);
});

const hack = (hack_id, over = {}) => ({ id: "hack_" + hack_id, hack_id, name: hack_id.toUpperCase(), state: "Off", available: true, category: "Hacks · World", ...over });
const items = [hack("fly", { transient: true }), hack("esp", { state: "On" }), hack("nofall", { available: false }), { id: "coordinates", name: "Coordinates", state: "On", available: true }];
const pins = ["fly", "esp", "nofall", "w:coordinates"];

test("slots 6 to 9 flip the pinned switches; 1 to 5 open a view; a dead slot does nothing", () => {
  const h = load({ items, pins });
  h.health(inGame());
  assert.deepEqual(h.slots().map((b) => [b.getAttribute("aria-pressed"), Boolean(b.disabled)]), [["false", false], ["true", false], ["false", true], ["true", false]]);
  assert.equal(h.press(6), true);
  assert.equal(h.press(7), true);
  h.slots()[3].click();
  assert.deepEqual(h.toggles, [["fly", true], ["esp", false], ["coordinates", false]]);
  assert.equal(h.press(8), false);
  assert.equal(h.toggles.length, 3);
  assert.deepEqual([1, 2, 3, 4, 5].map((n) => h.press(n)), [true, true, true, true, true]);
  assert.deepEqual(h.views, ["home", "modules", "jobs", "map", "system"]);

  h.health(away);
  assert.equal(h.slots()[0].disabled, true, "needs a game");
  assert.equal(Boolean(h.slots()[1].disabled), false, "this one can be set before joining");
  assert.equal(h.press(6), false);
  assert.equal(h.toggles.length, 3);
});

test("an empty slot does nothing, and an unchanged poll keeps the same buttons", () => {
  const h = load({ items: [hack("esp")], pins: ["esp"] });
  h.health(inGame());
  assert.equal(h.press(9), false);
  const before = h.slots()[0];
  h.health(inGame());
  h.modules();
  h.window.dispatchEvent(new Event("launcher:pins"));
  assert.equal(h.slots()[0], before);
  h.ctx.modulesCache = { items: [hack("esp", { state: "On" })] };
  h.modules();
  assert.notEqual(h.slots()[0], before);
  assert.equal(h.slots()[0].getAttribute("aria-pressed"), "true");
});

test("the page knows if you are in game, what is around you and whether to draw it", () => {
  const h = load();
  const look = () => [h.document.body.dataset.game, h.document.body.dataset.sky, h.document.body.dataset.scenery, h.get("ground").hidden];
  assert.deepEqual(look().slice(1), ["sky", "true", false]);
  assert.deepEqual([h.get("ground").width, h.get("ground").height], [10, 4]);
  h.health(inGame());
  h.live(state({ y: -30 }));
  assert.deepEqual(look(), ["true", "deep", "true", false]);
  h.live(state({ y: 40, dimension: 1 }));
  assert.equal(h.document.body.dataset.sky, "nether");
  h.stored["launcher.prefs"] = { scenery: false };
  h.window.dispatchEvent(new Event("launcher:prefs"));
  assert.deepEqual(look(), ["true", "nether", "false", true]);
  h.health(away);
  assert.deepEqual(look(), ["false", "sky", "false", true]);
});
