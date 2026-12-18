import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { runInThisContext } from "node:vm";
import "./web/core.js";

runInThisContext(await readFile(new URL("./web/parts.js", import.meta.url), "utf8")); // el, iconWell, addLine

test("the header launches the first playable Realm from Map and guards duplicate starts", async (t) => {
  class Element extends EventTarget {
    dataset = {}; children = [];
    classList = { toggle() {} };
    setAttribute() {}
    append() {}
    replaceChildren() {}
    querySelector() { return new Element(); }
  }
  const elements = new Map();
  const get = (id) => {
    if (!elements.has(id)) elements.set(id, new Element());
    return elements.get(id);
  };
  const launches = [];
  let healthChanged;
  let finishLaunch;
  const repaired = [];
  const globals = {
    byId: get,
    window: Object.assign(new EventTarget(), { repairBridge: (button) => repaired.push(button) }),
    onHealth: (fn) => { healthChanged = fn; },
    onModules() {},
    onLive() {}, onFeed() {}, onChat() {},
    store: { get: (k, d) => d, set() {} },
    document: { createElement: () => new Element(), querySelectorAll: () => [], activeElement: null, createTextNode: (x) => ({ textContent: x }) },
    isViewVisible: (view) => view === "map",
    setInterval() {},
    renderChecks() {},
    toast() {},
    runCommand() {},
    request: async (url, payload) => {
      if (url === "/api/realms") {
        return { active_id: 1, items: [{ id: 1, state: "CLOSED" }, { id: 2, name: "Example", state: "OPEN" }] };
      }
      if (url === "/api/realm/play") {
        launches.push(payload);
        return new Promise((resolve) => { finishLaunch = resolve; });
      }
      return {};
    },
  };
  const descriptors = Object.getOwnPropertyDescriptors(globalThis);
  for (const [key, value] of Object.entries(globals)) Object.defineProperty(globalThis, key, { configurable: true, value });
  t.after(() => {
    for (const key of Object.keys(globals)) {
      if (descriptors[key]) Object.defineProperty(globalThis, key, descriptors[key]);
      else delete globalThis[key];
    }
  });

  await import("./web/home.js");
  const idle = { bridge: { status: "healthy" }, upstream_state: "idle", active_sessions: 0 };
  const settle = () => new Promise(setImmediate);
  healthChanged(idle);
  await settle();
  const button = get("quick-play");
  const click = () => button.dispatchEvent(new Event("click"));
  assert.equal(button.hidden, false);
  assert.equal(button.textContent, "Play Example");
  click();
  click();
  assert.deepEqual(launches, [{ id: 2 }]);
  assert.equal(button.disabled, true);
  assert.equal(button.textContent, "Joining…");
  finishLaunch({});
  await settle();

  healthChanged({ ...idle, bridge: { status: "offline" } });
  click();
  assert.deepEqual(repaired, [button]);
  assert.equal(launches.length, 1);
  healthChanged({ ...idle, upstream_state: "connected", active_sessions: 1 });
  assert.equal(button.hidden, true);

});
