import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const src = (name) => readFile(new URL("./web/" + name, import.meta.url), "utf8");
const scripts = await Promise.all(["core.js", "parts.js", "jobs.js"].map(src));
const settle = async () => { for (let i = 0; i < 6; i++) await new Promise(setImmediate); };

// The proxy's history, as GET and POST /api/history behave.
function load({ runs = [], old, refuse = "", visible = true } = {}) {
  const { document, get } = makeDom();
  document.querySelectorAll = () => [];
  document.querySelector = () => null;
  const posts = [], toasts = [], timers = [];
  let held = runs;
  const stored = old ? { "launcher.jobRuns": old } : {};
  const window = Object.assign(new EventTarget(), { liveState: () => null });
  const ctx = createContext({
    document, window, byId: get, Event, EventTarget, CustomEvent,
    onHealth() {}, onModules() {}, onLive() {}, onFeed() {}, isViewVisible: () => visible, showView() {}, runCommand() {},
    setInterval() {}, setTimeout: (fn) => timers.push(fn), clearTimeout() {}, toast: (text, opts = {}) => toasts.push({ text, ...opts }),
    store: { get: (k, d) => (stored[k] ?? d), set: (k, v) => { stored[k] = v; } },
    request: async (url, body) => {
      assert.equal(url, "/api/history");
      if (refuse) throw new Error(refuse);
      if (!body) return { runs: held };
      posts.push(JSON.parse(JSON.stringify(body)));
      if (body.action === "clear") { const removed = held; held = []; return { removed, runs: [] }; }
      held = [...held, ...body.runs];
      return { runs: held };
    },
  });
  for (const code of scripts) runInContext(code, ctx);
  const fold = get("runs-fold"), list = get("runs-list");
  const open = async () => { fold.open = true; fold.dispatchEvent(new Event("toggle")); await settle(); };
  const button = () => list.all().find((n) => n.tag === "button" && n.textContent === "Clear history");
  return { get, window, list, open, button, posts, toasts, timers, stored, add: (r) => held.push(r) };
}

const run = (over = {}) => ({ id: "miner", at: Date.now() - 100000, ms: 65000, status: "120 of 120 blocks", ...over });

test("the list comes from the proxy, with why it stopped, and refreshes after a job ends", async () => {
  const p = load({ runs: [run({ why: "Diamond Miner: inventory full" })] });
  await p.open();
  assert.match(p.list.textContent, /1 min, 120 of 120\. Diamond Miner: inventory full/);
  p.add(run({ id: "tunnel", at: 5 }));
  p.window.dispatchEvent(new Event("launcher:runs"));
  p.timers.forEach((fn) => fn());
  await settle();
  assert.match(p.list.textContent, /2 runs/);
});

test("nothing is fetched while the fold is shut or the view hidden; errors are shown", async () => {
  const hidden = load({ visible: false, old: [run()] });
  await hidden.open();
  assert.deepEqual([hidden.posts, hidden.list.textContent], [[], ""]);
  const broken = load({ refuse: "The proxy is not running.", old: [run()] });
  await broken.open();
  assert.match(broken.list.textContent, /The proxy is not running/);
  assert.equal(broken.stored["launcher.jobRuns"].length, 1, "kept until the proxy has them");
});

test("runs the page used to keep are carried over once", async () => {
  const p = load({ old: Array.from({ length: 50 }, (_, i) => run({ at: 1000 + i })) });
  await p.open();
  await p.open();
  assert.deepEqual(p.posts.map((b) => [b.action, b.runs.length]), [["add", 40], ["add", 10]]);
  assert.equal(p.stored["launcher.jobRuns"], null);
});

test("Clear history empties the list and Undo puts it back", async () => {
  const p = load({ runs: [run()] });
  await p.open();
  p.button().click();
  await settle();
  assert.match(p.list.textContent, /Nothing yet/);
  assert.equal(p.button(), undefined);
  p.toasts[0].action.run();
  await settle();
  assert.match(p.list.textContent, /Diamond Miner/);
  assert.deepEqual(p.posts.map((b) => b.action), ["clear", "add"]);
});
