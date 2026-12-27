import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const src = (name) => readFile(new URL("./web/" + name, import.meta.url), "utf8");
const scripts = await Promise.all(["core.js", "parts.js", "mods.js"].map(src));
const settle = async () => { for (let i = 0; i < 6; i++) await new Promise(setImmediate); };

// The proxy: it already has "mining", and leaves out a module it does not know.
function load() {
  const { document, get } = makeDom();
  const posts = [], toasts = [], timers = [];
  const window = Object.assign(new EventTarget(), { holdModules: (fn) => fn(), refreshModules() {}, bindKeyFor: () => "" });
  const ctx = createContext({
    document, window, byId: get, Event, EventTarget, CustomEvent, CSS: { escape: (s) => s }, matchMedia: () => ({ matches: false }),
    onModules() {}, onHealth() {}, onLive() {}, modulesCache: null, hacksCache: [], publishModules() {}, showView() {}, isViewVisible: () => true,
    toast: (text) => toasts.push(text), requestAnimationFrame: (fn) => fn(), runCommand() {}, setInterval() {}, setTimeout: (fn) => timers.push(fn), clearTimeout() {},
    store: { get: (k, d) => d, set() {} },
    request: async (url, body) => {
      if (url === "/api/presets" && body) { posts.push({ ...body }); return {}; }
      if (url === "/api/presets") return { details: [{ name: "my base", enabled: [] }] };
      assert.equal(url, "/api/presets/import");
      posts.push(JSON.parse(JSON.stringify(body)));
      if (body.file.name === "mining" && !body.replace) throw Object.assign(new Error("exists"), { status: 409 });
      if (!body.file.mcproxy_preset) throw Object.assign(new Error("that is not a preset file"), { status: 400 });
      return { name: body.file.name, skipped: ["module nope"] };
    },
  });
  for (const code of scripts) runInContext(code, ctx);
  const pick = async (text, size = text.length) => {
    get("preset-file").files = [{ size, text: async () => text }];
    get("preset-file").dispatchEvent(new Event("change"));
    await settle();
  };
  return { document, window, get, posts, toasts, timers, pick, button: get("preset-import-btn"), msg: get("presets-msg") };
}

const file = (name) => JSON.stringify({ mcproxy_preset: 1, name, modules: {} });

test("each preset links to its own export", async () => {
  const p = load();
  await settle();
  const link = p.get("preset-list").querySelector("a");
  assert.equal(link.href, "/api/presets/export?name=my%20base");
});

test("an import names what it left out", async () => {
  const p = load();
  await p.pick(file("night"));
  assert.deepEqual(p.posts.map((b) => b.replace), [false]);
  assert.equal(p.toasts.at(-1), "Imported preset night, 1 left out");
  assert.match(p.msg.textContent, /module nope/);
});

test("a name clash asks first, and the second press replaces", async () => {
  const p = load();
  await p.pick(file("mining"));
  assert.equal(p.button.textContent, "Replace mining");
  assert.equal(p.toasts.length, 0);
  p.button.click();
  await settle();
  assert.deepEqual(p.posts.map((b) => b.replace), [false, true]);
  assert.equal(p.button.textContent, "Import");
});

test("junk, oversized and refused files say so", async () => {
  const p = load();
  await p.pick("not json");
  assert.equal(p.msg.textContent, "That is not a preset file.");
  await p.pick(file("night"), 70000);
  assert.deepEqual(p.posts, []);
  await p.pick("{}");
  assert.equal(p.msg.textContent, "that is not a preset file");
});

test("a name clash you leave alone goes away, so a later click cannot replace the preset", async () => {
  const p = load();
  await p.pick(file("mining"));
  assert.equal(p.button.textContent, "Replace mining");
  for (const fn of p.timers.splice(0)) fn();
  assert.equal(p.button.textContent, "Import");
  assert.equal(p.msg.textContent, "");
  p.button.click();
  await settle();
  assert.deepEqual(p.posts.map((b) => b.replace), [false]);
});

test("Enter twice renames once, and says what it was called", async () => {
  const p = load();
  await settle();
  const said = [];
  p.window.addEventListener("launcher:preset-renamed", (e) => said.push({ ...e.detail }));
  p.get("preset-list").all().find((n) => n.getAttribute?.("aria-label") === "Rename preset my base").click();
  const field = p.document.activeElement;
  field.value = "fort";
  field.press("Enter");
  field.press("Enter");
  await settle();
  assert.deepEqual(p.posts, [{ action: "rename", name: "my base", new_name: "fort" }]);
  assert.deepEqual(said, [{ from: "my base", to: "fort" }]);
  assert.equal(p.msg.textContent, "");
});
