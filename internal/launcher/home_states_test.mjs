import assert from "node:assert/strict";
import { test } from "node:test";
import "./web/core.js";

// Fake DOM just deep enough for home.js: elements keep their text, attributes and children.
class Element extends EventTarget {
  dataset = {}; hidden = false; disabled = false; value = ""; textContent = ""; title = ""; className = "";
  attrs = {}; children = [];
  classList = { toggle() {}, add() {}, remove() {} };
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return this.attrs[k] ?? null; }
  append(...nodes) { this.children.push(...nodes); }
  replaceChildren(...nodes) { this.children = nodes; }
  querySelector() { return new Element(); }
  get firstElementChild() { return this.children[0]; }
}

test("Home says when a Realm list is empty, and quick chips report their real on/off state", async (t) => {
  const elements = new Map();
  const get = (id) => { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); };
  let healthChanged, modulesChanged;
  let realms = new Promise(() => {}); // first load never answers: still loading
  const globals = {
    byId: get,
    el: (tag, cls, text) => { const n = new Element(); n.className = cls || ""; if (text != null) n.textContent = text; return n; },
    window: Object.assign(new EventTarget(), { repairBridge() {}, toggleModule() {}, bindKeyFor: () => "" }),
    document: { querySelectorAll: () => [], activeElement: null, hidden: false, createTextNode: (s) => ({ textContent: s }) },
    onHealth: (fn) => { healthChanged = fn; },
    onModules: (fn) => { modulesChanged = fn; },
    onLive() {}, onFeed() {}, onChat() {}, hacksCache: [],
    isViewVisible: () => true,
    showView() {}, setInterval() {}, toast() {}, runCommand() {},
    store: { get: (k, d) => d, set() {} },
    request: async (url) => {
      if (url === "/api/realms") return realms;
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

  healthChanged(idle);
  await settle();
  assert.equal(realmText(), "Loading Realms…", "before /api/realms answers the list says it is loading");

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

  // Presets: Modules broadcasts the one presets fetch; an empty list hides the whole Preset group.
  globalThis.window.dispatchEvent(new CustomEvent("launcher:presets", { detail: [{ name: "pvp", on: [] }] }));
  assert.equal(get("preset-group").hidden, false);
  globalThis.window.dispatchEvent(new CustomEvent("launcher:presets", { detail: [] }));
  assert.equal(get("preset-group").hidden, true);

  modulesChanged({ items: [
    { id: "fullbright", hack_id: "fullbright", name: "Fullbright", state: "On" },
    { id: "autoeat", hack_id: "autoeat", name: "AutoEat", state: "Off" },
  ] });
  const chips = get("quick-chips").children.filter((c) => c.attrs);
  const pressed = Object.fromEntries(chips.map((c) => [c.children[0].textContent, c.getAttribute("aria-pressed")]));
  assert.equal(pressed.Fullbright, "true", "an On module's chip is announced as pressed");
  assert.equal(pressed.AutoEat, "false", "DEFAULT_STARTER_PINS seeds pinned off modules on fresh load");
});
