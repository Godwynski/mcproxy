import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const src = (name) => readFile(new URL("./web/" + name, import.meta.url), "utf8");
const [coreSrc, partsSrc, uiSrc, autobuildCoreSrc, autobuildSrc] = await Promise.all(
  ["core.js", "parts.js", "ui.js", "autobuild-core.js", "autobuild.js"].map(src),
);

function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

function makeUI() {
  const { document, get, Element } = makeDom();
  document.hidden = false;
  document.querySelectorAll = () => [];
  document.body.append(get("app"), get("conn-pop"), get("stale"));
  get("conn-pop").hidden = true;
  get("stale").hidden = true;
  get("cmd-input").value = "";
  const stored = {};
  const intervals = [];
  const calls = [];
  let fetchImpl = async (path) => ({ ok: true, status: 200, json: async () => (path === "/api/health" ? { active_sessions: 0, upstream_state: "idle", checks: [] } : path === "/api/modules" ? { items: [] } : { in_game: false }) });

  const window = Object.assign(new EventTarget(), {
    innerWidth: 1280,
    innerHeight: 800,
    addEventListener: EventTarget.prototype.addEventListener,
    dispatchEvent: EventTarget.prototype.dispatchEvent,
    location: { pathname: "/" },
    history: { replaceState() {} },
  });
  const ctx = createContext({
    document,
    window,
    location: window.location,
    history: window.history,
    navigator: { clipboard: { writeText: async () => {} } },
    localStorage: {
      getItem: (k) => (k in stored ? stored[k] : null),
      setItem: (k, v) => { stored[k] = v; },
      removeItem: (k) => { delete stored[k]; },
      key: (i) => Object.keys(stored)[i] ?? null,
      get length() { return Object.keys(stored).length; },
    },
    Event,
    EventTarget,
    CustomEvent,
    URLSearchParams,
    console,
    setTimeout: () => 0,
    clearTimeout() {},
    setInterval: (fn, ms) => { intervals.push({ fn, ms }); return intervals.length; },
    clearInterval() {},
    requestAnimationFrame: (fn) => fn(),
    cancelAnimationFrame() {},
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    fetch: async (path, opts) => {
      calls.push(path);
      return fetchImpl(path, opts);
    },
  });
  for (const code of [coreSrc, partsSrc, uiSrc]) runInContext(code, ctx);
  return {
    ctx, document, calls, intervals,
    setFetch: (fn) => { fetchImpl = fn; },
    runInterval: (ms) => intervals.filter((x) => x.ms === ms).forEach((x) => x.fn()),
    setHidden: (hidden) => { document.hidden = hidden; },
    fireVisibility: () => document.dispatchEvent(new Event("visibilitychange")),
  };
}

const settle = () => new Promise((r) => setImmediate(r));

test("ui.js skips background polls when hidden and refreshes once on visibilitychange", async () => {
  const ui = makeUI();
  await settle();
  ui.calls.length = 0;

  ui.setHidden(true);
  ui.runInterval(2000); // pollHealth
  ui.runInterval(2500); // pollModules
  ui.runInterval(1000); // pollLive
  await settle();
  assert.deepEqual(ui.calls, [], "no polls should fire while document.hidden is true");

  ui.setHidden(false);
  ui.fireVisibility();
  await settle();
  assert.ok(ui.calls.includes("/api/health"), "health refreshes on visibilitychange");
  assert.ok(ui.calls.includes("/api/modules"), "modules refreshes on visibilitychange");
});

test("ui.js guards pollHealth, pollModules, and pollLive against overlapping requests", async () => {
  const ui = makeUI();
  await settle();
  ui.calls.length = 0;

  const healthDef = deferred();
  const modDef = deferred();
  const liveDef = deferred();
  ui.setFetch((path) => {
    if (path === "/api/health") return healthDef.promise;
    if (path === "/api/modules") return modDef.promise;
    if (path === "/api/live") return liveDef.promise;
    return Promise.resolve({ ok: true, status: 200, json: async () => ({}) });
  });

  // Start overlapping health and module polls while first requests are in flight.
  ui.runInterval(2000);
  ui.runInterval(2000);
  ui.runInterval(2500);
  ui.runInterval(2500);
  assert.deepEqual(ui.calls.filter((c) => c === "/api/health").length, 1, "pollHealth must not overlap");
  assert.deepEqual(ui.calls.filter((c) => c === "/api/modules").length, 1, "pollModules must not overlap");

  healthDef.resolve({ ok: true, status: 200, json: async () => ({ active_sessions: 1, upstream_state: "connected", checks: [] }) });
  modDef.resolve({ ok: true, status: 200, json: async () => ({ items: [] }) });
  await settle();
  await settle();

  // Now in game: pollLive must also guard overlapping requests.
  ui.runInterval(1000);
  ui.runInterval(1000);
  assert.equal(ui.calls.filter((c) => c === "/api/live").length, 1, "pollLive must not overlap");

  liveDef.resolve({ ok: true, status: 200, json: async () => ({ in_game: true, state: { x: 1, y: 64, z: 2 } }) });
  await settle();
  await settle();

  // After settling, subsequent polls run again.
  ui.setFetch(async (path) => ({ ok: true, status: 200, json: async () => (path === "/api/live" ? { in_game: true, state: { x: 2, y: 64, z: 2 } } : path === "/api/health" ? { active_sessions: 1, upstream_state: "connected", checks: [] } : { items: [] }) }));
  ui.runInterval(2000);
  ui.runInterval(2500);
  ui.runInterval(1000);
  await settle();
  assert.equal(ui.calls.filter((c) => c === "/api/health").length, 2);
  assert.equal(ui.calls.filter((c) => c === "/api/modules").length, 2);
  assert.equal(ui.calls.filter((c) => c === "/api/live").length, 2);
});

test("autobuild.js skips fetchView and drawPreview when hidden and fetches on visibilitychange", async () => {
  const { document, get, Element } = makeDom();
  document.hidden = true;
  document.querySelectorAll = () => [];
  Element.prototype.querySelectorAll = () => [];
  const form = get("build-settings");
  form.elements = [];
  const canvas = get("build-canvas");
  let contextCalls = 0;
  const origGetContext = canvas.getContext.bind(canvas);
  canvas.getContext = (type) => { contextCalls++; return origGetContext(type); };
  const dirtyDot = new Element("span");
  dirtyDot.className = "dirty-dot";
  get("build-apply").append(dirtyDot);
  const layer = get("build-preview-layer");
  layer.options = [];
  const library = get("build-library");
  library.value = "";
  const calls = [];
  const intervals = [];
  const rafs = [];
  let onResize;
  const window = Object.assign(new EventTarget(), {
    isJobVisible: (id) => id === "build",
    devicePixelRatio: 1,
    showJob() {},
  });
  const ctx = createContext({
    document,
    window,
    byId: get,
    el: (tag, cls, text) => { const n = new Element(tag); if (cls) n.className = cls; if (text !== undefined) n.textContent = text; return n; },
    Option: function Option(text, value) { const n = new Element("option"); n.textContent = text; n.value = value; return n; },
    ResizeObserver: class { constructor(cb) { onResize = cb; } observe() {} disconnect() {} },
    Event,
    CustomEvent,
    URLSearchParams,
    console,
    onHealth() {},
    onLive() {},
    toast() {},
    store: { get: (_, d) => d, set() {} },
    setInterval: (fn, ms) => { intervals.push({ fn, ms }); return intervals.length; },
    clearInterval() {},
    requestAnimationFrame: (fn) => { rafs.push(fn); return rafs.length; },
    cancelAnimationFrame() {},
    request: async (path) => {
      calls.push(path);
      if (path === "/api/autobuild") return { session: "s1", defaults: { anchor: { x: 0, y: 64, z: 0 }, local_anchor: { x: 0, y: 0, z: 0 } }, build: null };
      if (path === "/api/autobuild/structures") return [{ id: "st1", name: "Hut" }];
      if (path.startsWith("/api/autobuild/preview")) return { size: [1, 1, 1], count: 1, entry: { blocks: 1 }, cells: [{ x: 0, y: 0, z: 0, name: "stone" }] };
      return {};
    },
  });
  // Add required stub elements accessed unconditionally inside renderStatus/fetchView.
  for (const name of ["mode", "rotation", "mirror", "material", "region_enabled", "region_min_x", "region_min_y", "region_min_z", "region_max_x", "region_max_y", "region_max_z", "filter_block", "anchor_x", "anchor_y", "anchor_z", "dimension"]) {
    const node = new Element("input");
    node.name = name;
    node.value = name === "mode" ? "semi" : name === "rotation" ? "0" : name === "mirror" ? "none" : name === "material" ? "stock" : "0";
    node.checked = false;
    form.elements.push(node);
  }
  runInContext(autobuildCoreSrc, ctx);
  runInContext(autobuildSrc, ctx);
  await settle();

  assert.deepEqual(calls, [], "fetchView must not run on boot or interval while hidden");
  intervals.forEach((x) => x.fn());
  await settle();
  assert.deepEqual(calls, [], "fetchView must skip interval polls while hidden");
  onResize();
  assert.equal(rafs.length, 0, "scheduleDraw must not queue a frame while hidden");
  assert.equal(contextCalls, 0, "drawPreview must not touch canvas while hidden");

  // Becoming visible triggers fetchView once and allows drawing.
  document.hidden = false;
  document.dispatchEvent(new Event("visibilitychange"));
  await settle();
  await settle();
  assert.ok(calls.includes("/api/autobuild"), "fetchView runs when tab becomes visible");
});
