import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const src = (name) => readFile(new URL("./web/" + name, import.meta.url), "utf8");
const scripts = await Promise.all(["core.js", "parts.js", "mods.js"].map(src));
const settle = async () => { for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r)); };

const items = [
  { id: "hack_gamelook", hack_id: "gamelook", name: "Game Look", category: "Hacks · Render", state: "Off", available: true, description: "Changes how your game looks.",
    controls: [{ id: "panel_spot", name: "Place", type: "enum", options: ["left", "right", "top"], value: "left", group: "Info panel" }] },
  { id: "hack_breadcrumbs", hack_id: "breadcrumbs", name: "Breadcrumbs", category: "Hacks · Render", state: "Off", available: true, description: "Draws a trail.", controls: [] },
];

function load(answer) {
  const { document, get } = makeDom();
  document.body.append(get("view-modules"));
  get("view-modules").append(get("panel"), get("mod-sheet"));
  get("mod-sheet").append(...["icon", "name", "go", "close", "body", "pin", "key", "default", "reset"].map((n) => get("mod-sheet-" + n)));
  const fetched = [], toasts = [], blobs = [], links = [], listeners = [];
  const create = document.createElement.bind(document);
  document.createElement = (tag) => { const n = create(tag); if (tag === "a") n.addEventListener("click", () => links.push([n.href, n.download])); return n; };
  const ctx = createContext({
    document, byId: get, Event, EventTarget, CustomEvent, CSS: { escape: (s) => s }, matchMedia: () => ({ matches: false }),
    window: Object.assign(new EventTarget(), { holdModules: (fn) => fn(), refreshModules() {}, bindKeyFor: () => "" }),
    onModules: (fn) => listeners.push(fn), onHealth() {}, onLive() {}, modulesCache: null, hacksCache: [], publishModules() {}, showView() {}, isViewVisible: () => true,
    toast: (text, opts) => toasts.push([text, Boolean(opts?.error)]), requestAnimationFrame: (fn) => fn(), runCommand() {}, setInterval() {}, setTimeout() {}, clearTimeout() {},
    store: { get: (k, d) => d, set() {} }, request: async () => ({ details: [] }),
    URL: { createObjectURL: (b) => { blobs.push(b); return "blob:pack"; }, revokeObjectURL() {} },
    fetch: async (url) => { fetched.push(url); return answer(); },
  });
  for (const code of scripts) runInContext(code, ctx);
  for (const fn of listeners) fn({ in_game: false, defaults: {}, items });
  const open = (id) => get("panel").children.find((n) => n.dataset.id === id).querySelector(".ib").click();
  const button = () => get("mod-sheet-body").all().find((n) => n.tag === "button" && n.textContent === "Download the pack");
  return { open, button, fetched, toasts, blobs, links };
}

test("Game Look offers its pack as a file, also while it is off and nobody is in game", async () => {
  const p = load(() => ({ ok: true, blob: async () => "zip" }));
  p.open("hack_gamelook");
  p.button().click();
  assert.equal(p.button().disabled, true, "a second press waits for the first");
  await settle();
  assert.deepEqual(p.fetched, ["/api/gamelook/pack"]);
  assert.deepEqual(p.blobs, ["zip"]);
  assert.deepEqual(p.links, [["blob:pack", "mcproxy-game-look.mcpack"]]);
  assert.deepEqual([p.toasts, p.button().disabled], [[], false]);
});

test("a refused download says why and can be tried again", async () => {
  const answers = [
    { ok: false, json: async () => ({ error: "Turn on something first." }) },
    { ok: false, json: async () => { throw new Error("not JSON"); } },
  ];
  const p = load(() => answers.shift());
  p.open("hack_gamelook");
  for (const said of ["Turn on something first.", "The pack could not be downloaded."]) {
    p.button().click();
    await settle();
    assert.deepEqual(p.toasts.pop(), [said, true]);
    assert.equal(p.button().disabled, false);
  }
  assert.deepEqual(p.links, []);
});

test("other modules have no pack to download", () => {
  const p = load(() => ({}));
  p.open("hack_breadcrumbs");
  assert.equal(p.button(), undefined);
});
