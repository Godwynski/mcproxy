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

test("a command shows what the proxy answered, and a failure never looks like success", async () => {
  const ui = makeUI();
  await settle();
  const toasts = [];
  ui.ctx.document.getElementById("toasts").append = (n) => toasts.push([n.textContent, n.dataset.error]);
  const answer = (status, body) => ui.setFetch(async (path) => ({ ok: status < 400, status, json: async () => (path === "/api/command" ? body : { items: [] }) }));
  const run = async (opts) => { toasts.length = 0; const r = await ui.ctx.window.runCommand(".miner start", opts); return r; };

  answer(200, { ok: true, replies: ["Miner: no pickaxe in the hotbar."] });
  await run({ toast: "Starting Diamond Miner" });
  assert.match(toasts[0][0], /^Miner: no pickaxe in the hotbar\./, "the real answer, not what was asked for");
  assert.equal(toasts[0][1], "false");
  answer(200, { ok: true, replies: ["Miner error: cannot reach the server"] });
  await run();
  assert.equal(toasts[0][1], "true");
  answer(200, { ok: true, replies: [] });
  await run({ toast: "Starting Diamond Miner" });
  assert.match(toasts[0][0], /^Starting Diamond Miner/);
  await run();
  assert.equal(toasts.length, 0, "nothing to say, nothing shown");
  answer(409, { error: "Not in game." });
  assert.equal(await run({ toast: "Starting Diamond Miner" }), false);
  assert.match(toasts[0][0], /^\.miner start: Not in game\./);
});

test("Undo after Panic brings back switches and world tools, not jobs", async () => {
  const ui = makeUI();
  await settle();
  const posts = [];
  const items = [
    { id: "hack_fly", hack_id: "fly", name: "Fly", state: "On" }, { id: "hack_diamondminer", hack_id: "diamondminer", name: "Diamond Miner", state: "On" },
    { id: "xray", name: "X-ray", state: "On (Nether)" }, { id: "hud", name: "HUD", state: "Off" },
  ];
  ui.setFetch(async (path, opts) => {
    if (opts?.body) posts.push([path, JSON.parse(opts.body)]);
    return { ok: true, status: 200, json: async () => (path === "/api/modules" ? { items } : { ok: true, replies: [] }) };
  });
  ui.runInterval(2500);
  await settle(); await settle();
  const toasts = [];
  ui.ctx.document.getElementById("toasts").append = (n) => toasts.push(n);
  ui.ctx.document.getElementById("panic").click();
  await settle(); await settle();
  assert.deepEqual(posts.map((p) => p[1]), [{ line: ".panic" }]);
  assert.match(toasts[0].textContent, /Panic: 3 modules and all macros off\./);
  posts.length = 0;
  toasts[0].all().find((n) => n.textContent === "Undo").click();
  await settle(); await settle();
  assert.deepEqual(posts, [["/api/hack/toggle", { id: "fly", on: true }], ["/api/hack/toggle", { id: "xray", on: true }]]);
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

// The AutoBuild page script on a fake page. answer(path, options) may replace any response.
async function bootAutobuild(answer = () => undefined) {
  const { document, get, Element } = makeDom();
  document.hidden = true;
  document.querySelectorAll = () => [];
  Element.prototype.querySelectorAll = () => [];
  const form = get("build-settings");
  form.elements = [];
  const canvas = get("build-canvas");
  const seen = { drawn: 0, toasts: [] };
  const origGetContext = canvas.getContext.bind(canvas);
  canvas.getContext = (type) => { seen.drawn++; return origGetContext(type); };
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
    toast: (text, opts) => { seen.toasts.push([text, Boolean(opts?.error)]); },
    store: { get: (_, d) => d, set() {} },
    setInterval: (fn, ms) => { intervals.push({ fn, ms }); return intervals.length; },
    clearInterval() {},
    requestAnimationFrame: (fn) => { rafs.push(fn); return rafs.length; },
    cancelAnimationFrame() {},
    request: async (path, body) => {
      calls.push(path);
      const own = answer(path, body);
      if (own !== undefined) return own;
      if (path === "/api/autobuild") return { session: "s1", defaults: { anchor: { x: 0, y: 64, z: 0 }, local_anchor: { x: 0, y: 0, z: 0 } }, build: null };
      if (path === "/api/autobuild/structures") return [{ id: "st1", name: "Hut" }];
      if (path.startsWith("/api/autobuild/preview")) return { size: [1, 1, 1], count: 1, entry: { blocks: 1 }, cells: [{ x: 0, y: 0, z: 0, name: "stone" }] };
      return {};
    },
  });
  // Add required stub elements accessed unconditionally inside renderStatus/fetchView.
  for (const name of ["mode", "rotation", "mirror", "material", "region_enabled", "region_min_x", "region_min_y", "region_min_z", "region_max_x", "region_max_y", "region_max_z", "filter_block", "anchor_x", "anchor_y", "anchor_z", "dimension", "scaffold", "max_scaffold", "storage"]) {
    const node = new Element("input");
    node.name = name;
    node.value = name === "mode" ? "semi" : name === "rotation" ? "0" : name === "mirror" ? "none" : name === "material" ? "stock" : "0";
    node.checked = false;
    form.elements.push(node);
  }
  runInContext(autobuildCoreSrc, ctx);
  runInContext(autobuildSrc, ctx);
  await settle();
  const show = async () => {
    document.hidden = false;
    document.dispatchEvent(new Event("visibilitychange"));
    await settle();
    await settle();
  };
  return { document, get, calls, intervals, rafs, seen, show, resize: () => onResize(), field: (name) => form.elements.find((node) => node.name === name) };
}

test("autobuild.js skips fetchView and drawPreview when hidden and fetches on visibilitychange", async () => {
  const { calls, intervals, rafs, seen, show, resize } = await bootAutobuild();
  assert.deepEqual(calls, [], "fetchView must not run on boot or interval while hidden");
  intervals.forEach((x) => x.fn());
  await settle();
  assert.deepEqual(calls, [], "fetchView must skip interval polls while hidden");
  resize();
  assert.equal(rafs.length, 0, "scheduleDraw must not queue a frame while hidden");
  assert.equal(seen.drawn, 0, "drawPreview must not touch canvas while hidden");

  // Becoming visible triggers fetchView once and allows drawing.
  await show();
  assert.ok(calls.includes("/api/autobuild"), "fetchView runs when tab becomes visible");
});

test("Use chests near me lists the containers around the player and turns chests on", async () => {
  let found = [{ x: 7, y: 64, z: -2 }, { x: 8, y: 64, z: -2 }];
  const page = await bootAutobuild((path) => (path === "/api/autobuild/storage" ? found : undefined));
  await page.show();
  const press = async () => { page.get("build-find-storage").click(); await settle(); await settle(); };
  page.field("mode").value = "automatic";
  page.field("material").value = "inventory";
  await press();
  assert.equal(page.field("storage").value, "7 64 -2\n8 64 -2");
  assert.equal(page.field("material").value, "storage");
  assert.equal(page.get("build-supply").hidden, false);
  assert.equal(page.get("build-storage-fields").hidden, false);
  assert.match(page.get("build-supply-note").textContent, /the 2 chests below/);
  assert.deepEqual(page.seen.toasts.at(-1), ["2 chests listed. Remove the ones AutoBuild must not touch.", false]);

  page.field("material").value = "full";
  found = [{ x: 1, y: 2, z: 3 }];
  await press();
  assert.equal(page.field("material").value, "full", "it does not take the other supplies away");

  found = [];
  await press();
  assert.equal(page.field("storage").value, "1 2 3", "an empty search keeps the list");
  assert.match(page.seen.toasts.at(-1)[0], /no chests, barrels or shulker boxes within 16 blocks/);
  assert.equal(page.seen.toasts.at(-1)[1], true);

  page.field("mode").value = "semi";
  await page.show();
  assert.equal(page.get("build-supply").hidden, true, "Easy place fetches nothing");
});
