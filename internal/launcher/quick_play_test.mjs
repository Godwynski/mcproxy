import assert from "node:assert/strict";
import { test } from "node:test";
import "./web/core.js";

test("the header launches the first playable Realm from Map and guards duplicate starts", async (t) => {
  class Element extends EventTarget {
    dataset = {};
    classList = { toggle() {} };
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
  const commands = [];
  let healthChanged;
  let finishLaunch;
  const repaired = [];
  const globals = {
    byId: get,
    el: () => new Element(),
    window: Object.assign(new EventTarget(), { repairBridge: (button) => repaired.push(button) }),
    onHealth: (fn) => { healthChanged = fn; },
    onModules() {},
    isViewVisible: (view) => view === "map",
    setInterval() {},
    toast() {},
    runCommand: (command) => commands.push(command),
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

  await import("./web/play.js");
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

  get("tunnel-mode").value = "debris";
  get("tunnel-dir").value = "east";
  get("tunnel-len").value = "24";
  get("tunnel-start").dispatchEvent(new Event("click"));
  get("tunnel-mode").value = "regular";
  get("tunnel-len").value = "";
  get("tunnel-start").dispatchEvent(new Event("click"));
  assert.deepEqual(commands, [".autotunnel start debris east 24", ".autotunnel start regular east 0"]);
});
