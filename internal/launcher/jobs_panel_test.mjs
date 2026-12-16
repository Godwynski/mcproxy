import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";

const coreSrc = await readFile(new URL("./web/core.js", import.meta.url), "utf8");
const jobsSrc = await readFile(new URL("./web/jobs.js", import.meta.url), "utf8");

// Fake DOM just deep enough for jobs.js: elements keep values, classes, attributes and children.
class Element extends EventTarget {
  dataset = {}; hidden = false; disabled = false; textContent = ""; title = ""; className = ""; v = "";
  get value() { return this.v; }
  set value(x) { this.v = String(x); }
  attrs = {}; children = []; classes = new Set();
  classList = { toggle: (c, on) => { if (on) this.classes.add(c); else this.classes.delete(c); } };
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return this.attrs[k] ?? null; }
  append(...nodes) { this.children.push(...nodes); }
  replaceChildren(...nodes) { this.children = nodes; }
  closest() { return null; }
}

function loadJobs({ visible = "jobs" } = {}) {
  const elements = new Map();
  const get = (id) => { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); };
  const commands = [];
  const walks = [];
  const views = [];
  const startButtons = [get("start-a"), get("start-b")];
  const listeners = { health: [], modules: [], live: [], feed: [] };
  const stored = {};
  const globals = {
    byId: get,
    el: (tag, cls, text) => { const n = new Element(); n.className = cls || ""; if (text != null) n.textContent = text; return n; },
    window: Object.assign(new EventTarget(), { goTo: (...a) => walks.push(a), liveState: () => ({ x: 10.7, y: 64.2, z: -3.5 }) }),
    document: { querySelectorAll: (sel) => (sel.includes(".job-go") ? startButtons : []), querySelector: () => null, activeElement: null, hidden: false, createTextNode: (s) => ({ textContent: s }) },
    onHealth: (fn) => listeners.health.push(fn),
    onModules: (fn) => listeners.modules.push(fn),
    onLive: (fn) => listeners.live.push(fn),
    onFeed: (fn) => listeners.feed.push(fn),
    isViewVisible: (v) => v === visible,
    showView: (v) => views.push(v),
    setInterval() {}, toast() {},
    runCommand: (line) => commands.push(line),
    store: { get: (k, d) => (k in stored ? stored[k] : d), set: (k, v) => { stored[k] = v; } },
    request: async () => ({ macros: [] }),
  };
  const ctx = createContext({ ...globals, EventTarget, Event, CustomEvent });
  runInContext(coreSrc, ctx);
  runInContext(jobsSrc, ctx);
  return { ctx, get, commands, walks, views, startButtons, listeners, stored, click: (id) => get(id).dispatchEvent(new Event("click")) };
}

test("job panels start with the chosen options and the Move panel walks via goTo", () => {
  const j = loadJobs();
  j.get("tunnel-dir").value = "east";
  j.get("tunnel-len").value = "24";
  j.click("tunnel-debris-start"); // no direction: it goes to the nearest debris anywhere
  j.get("tunnel-len").value = "";
  j.click("tunnel-start");
  j.get("tunnel-len").value = "-5";
  j.click("tunnel-debris-start");
  j.get("surface-y").value = "";
  j.click("surface-start");
  j.get("surface-y").value = "70";
  j.click("surface-start");
  j.get("area-mode").value = "side";
  j.click("area-start");
  j.get("cut-ms").value = "99999";
  j.click("cut-arm");
  assert.deepEqual(j.commands, [
    ".autotunnel start debris 24", ".autotunnel start regular east 0", ".autotunnel start debris 0",
    ".surface", ".surface 70", ".miner area start side", ".cut 5000",
  ]);

  j.click("goto-here");
  assert.deepEqual([j.get("goto-x").value, j.get("goto-y").value, j.get("goto-z").value], ["10", "64", "-4"]);
  j.get("goto-form").dispatchEvent(Object.assign(new Event("submit"), { preventDefault() {} }));
  assert.deepEqual(j.walks, [["10", "64", "-4"]]);
});

test("running jobs mark their panel and Start buttons explain why they are disabled", () => {
  const j = loadJobs();
  for (const fn of j.listeners.health) fn({ active_sessions: 0, upstream_state: "idle", bridge: { status: "healthy" }, running_jobs: [] });
  assert.ok(j.startButtons.every((b) => b.disabled && b.title === "Join a game first."));
  assert.equal(j.get("jobs-note").hidden, false);

  j.startButtons[0].title = "";
  for (const fn of j.listeners.health) fn({ active_sessions: 1, upstream_state: "connected", bridge: { status: "healthy" }, running_jobs: ["tunnel", "surface"] });
  assert.ok(j.startButtons.every((b) => !b.disabled));
  assert.ok(j.get("job-tunnel").classes.has("running"));
  assert.ok(!j.get("job-miner").classes.has("running"));
  assert.equal(j.get("surface-line").textContent, "Digging up");
  assert.equal(j.get("jobs-note").hidden, true);
});

test("showJob shows one panel, remembers it, and opens the Jobs view when hidden", () => {
  const j = loadJobs({ visible: "home" });
  j.ctx.window.showJob("tunnel");
  assert.equal(j.get("job-tunnel").hidden, false);
  assert.equal(j.get("job-miner").hidden, true);
  assert.equal(j.stored["ui.job"], "tunnel");
  assert.deepEqual(j.views, ["jobs"]);
  j.ctx.window.showJob("bogus");
  assert.equal(j.stored["ui.job"], "tunnel", "unknown jobs are ignored");
});

test("job logs only receive the messages that belong to them", () => {
  const j = loadJobs();
  const logs = {};
  j.ctx.document.querySelector = (sel) => {
    const id = sel.match(/data-log="(\w+)"/)?.[1];
    if (!id) return null;
    logs[id] ||= new Element();
    return logs[id];
  };
  for (const fn of j.listeners.feed) fn([{ text: "AutoTunnel: stopped (lava ahead)", time: "2026-12-16T00:00:00Z" }, { text: "Packet cut armed", time: "2026-12-16T00:00:01Z" }]);
  assert.deepEqual(Object.keys(logs).sort(), ["cut", "tunnel"]);
  assert.equal(logs.tunnel.children.length, 1);
});
