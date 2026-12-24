import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const src = (name) => readFile(new URL("./web/" + name, import.meta.url), "utf8");
const [coreSrc, partsSrc, panelSrc] = await Promise.all(["core.js", "parts.js", "automine.js"].map(src));
const plain = (v) => JSON.parse(JSON.stringify(v));

// A 3 by 3 layer at y 64: stone in the north-west, air next to it, the south-east corner not loaded.
const layer = { x: 10, y: 64, z: -5, size: 3, names: ["minecraft:stone", "minecraft:air"], cells: [0, 1, 1, 1, 1, 1, 1, 1, -1] };
const baseView = () => ({ enabled: false, tapping: false, types: [], marks: [], other: 0, nearby: [{ block: "diamond_ore", count: 2 }, { block: "stone", count: 40 }], layer: { ...layer } });

function load() {
  const { document, get, Element } = makeDom();
  document.hidden = false;
  document.querySelectorAll = () => [];
  const canvas = get("am-layer"), painted = [];
  canvas.getContext = () => ({ fillRect() {}, strokeRect: (...a) => painted.push(a), beginPath() {}, arc() {}, fill() {}, stroke() {} });
  canvas.getBoundingClientRect = () => ({ left: 0, top: 0, width: 300, height: 300 });
  for (const id of ["am-x", "am-y", "am-z"]) { // a real input always holds text
    let text = "";
    Object.defineProperty(get(id), "value", { get: () => text, set: (v) => { text = String(v); } });
  }
  const state = { view: baseView(), visible: true, inGame: true }, sent = [], asked = [], toasts = [];
  let tick;
  const ctx = createContext({
    document, byId: get, Element, Event, EventTarget, CustomEvent, console,
    window: Object.assign(new EventTarget(), { isJobVisible: (id) => id === "automine" && state.visible, liveState: () => ({ x: 1.6, y: 63.95, z: -2.2 }), captureKey() {} }),
    runCommand: async (line) => { sent.push(line); },
    request: async (path) => { asked.push(path); return state.inGame ? { in_game: true, view: plain(state.view), colors: ["#777777", "#ffffff"] } : { in_game: false }; },
    toast: (text) => toasts.push(text),
    setInterval: (fn) => { tick = fn; },
  });
  for (const s of [coreSrc, partsSrc, panelSrc]) runInContext(s, ctx);
  const settle = async () => { for (let i = 0; i < 6; i++) await Promise.resolve(); await new Promise((r) => setImmediate(r)); };
  const event = (type, props = {}) => Object.assign(new Event(type, { cancelable: true }), props);
  return { get, state, sent, asked, toasts, painted, settle, refresh: async () => { tick(); await settle(); },
    fire: async (id, type, props) => { get(id).dispatchEvent(event(type, props)); await settle(); } };
}

test("the layer view marks a block on click, unmarks a marked one and ignores air", async () => {
  const p = load();
  await p.refresh();
  assert.equal(p.get("am-pick").hidden, false);
  await p.fire("am-layer", "click", { clientX: 50, clientY: 50 });
  assert.deepEqual(p.sent, [".mark at 10 64 -5"]);
  p.state.view.marks = [{ x: 10, y: 64, z: -5, block: "stone", distance: 3.2, state: "waiting" }];
  await p.refresh();
  assert.ok(p.painted.length > 0, "the mark is outlined");
  await p.fire("am-layer", "click", { clientX: 50, clientY: 50 });
  await p.fire("am-layer", "click", { clientX: 150, clientY: 50 }); // air
  await p.fire("am-layer", "click", { clientX: 250, clientY: 250 }); // not loaded
  assert.deepEqual(p.sent.slice(1), [".mark remove 10 64 -5"]);
});

test("the layer view works from the keyboard and changes level", async () => {
  const p = load();
  await p.refresh();
  await p.fire("am-layer", "keydown", { key: "ArrowLeft" });
  await p.fire("am-layer", "keydown", { key: "ArrowUp" });
  await p.fire("am-layer", "keydown", { key: "Enter" });
  assert.deepEqual(p.sent, [".mark at 10 64 -5"]);
  await p.fire("am-up", "click");
  assert.equal(p.asked.at(-1), "/api/automine?up=1");
  await p.fire("am-layer", "keydown", { key: "PageDown" });
  await p.fire("am-down", "click");
  assert.equal(p.asked.at(-1), "/api/automine?up=-1");
  await p.fire("am-feet", "click");
  assert.equal(p.asked.at(-1), "/api/automine?up=0");
});

test("nearby kinds become types, and a chosen type can be dropped", async () => {
  const p = load();
  await p.refresh();
  await (p.get("am-nearby").children[0].dispatchEvent(new Event("click")), p.settle());
  assert.deepEqual(p.sent, [".mark type add diamond_ore"]);
  p.state.view.types = ["diamond_ore"];
  await p.refresh();
  assert.equal(p.get("am-nearby").children.length, 1, "a chosen type is no longer offered");
  await (p.get("am-types").children[0].children.at(-1).dispatchEvent(new Event("click")), p.settle());
  assert.equal(p.sent.at(-1), ".mark type remove diamond_ore");
});

test("the list says why a block is held back and keeps its buttons between refreshes", async () => {
  const p = load();
  p.state.view.marks = [{ x: 1, y: 2, z: 3, block: "iron_ore", distance: 2, state: "held", why: "lava next to it" }];
  p.state.view.other = 2;
  await p.refresh();
  const row = p.get("am-marks").children[0];
  assert.ok(row.children.some((c) => c.textContent === "lava next to it"));
  assert.match(p.get("am-other").textContent, /2 more/);
  p.state.view.marks[0].distance = 2.3;
  await p.refresh();
  assert.equal(p.get("am-marks").children[0], row, "the row was not rebuilt for a change nobody can see");
});

test("a position needs all three numbers", async () => {
  const p = load();
  p.get("am-x").value = "5";
  await p.fire("am-form", "submit");
  assert.deepEqual(p.sent, []);
  assert.equal(p.toasts.length, 1);
  await p.fire("am-here", "click");
  await p.fire("am-form", "submit");
  assert.deepEqual(p.sent, [".mark at 1 64 -3"]);
});

test("nothing is fetched while the panel is hidden, and the picker hides out of game", async () => {
  const p = load();
  p.state.visible = false;
  await p.refresh();
  assert.deepEqual(p.asked, []);
  p.state.visible = true;
  p.state.inGame = false;
  await p.refresh();
  assert.equal(p.get("am-pick").hidden, true);
  await p.fire("am-layer", "click", { clientX: 50, clientY: 50 });
  assert.deepEqual(p.sent, []);
});
