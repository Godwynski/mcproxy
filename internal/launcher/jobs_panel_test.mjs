import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";

const coreSrc = await readFile(new URL("./web/core.js", import.meta.url), "utf8");
const partsSrc = await readFile(new URL("./web/parts.js", import.meta.url), "utf8");
const jobsSrc = await readFile(new URL("./web/jobs.js", import.meta.url), "utf8");

// Fake DOM just deep enough for jobs.js: elements keep values, classes, attributes and children.
class Element extends EventTarget {
  dataset = {}; hidden = false; disabled = false; textContent = ""; title = ""; className = ""; v = "";
  get value() { return this.v; }
  set value(x) { this.v = String(x); }
  get type() { return this.checked === undefined ? "text" : "checkbox"; }
  attrs = {}; children = []; classes = new Set();
  classList = { toggle: (c, on) => { if (on) this.classes.add(c); else this.classes.delete(c); } };
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return this.attrs[k] ?? null; }
  append(...nodes) { this.children.push(...nodes); }
  replaceChildren(...nodes) { this.children = nodes; }
  closest() { return null; }
  querySelector(sel) { return sel.startsWith(".job-head") ? (this.head ??= new Element()) : null; }
}

function loadJobs({ visible = "jobs" } = {}) {
  const elements = new Map();
  const get = (id) => { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); };
  const commands = [];
  const options = [];
  const macroFile = { macros: [], raw: '{"macros": []}\n', path: "C:/x/macros.json" };
  const walks = [];
  const views = [];
  const startButtons = [get("start-a"), get("start-b")];
  const listeners = { health: [], modules: [], live: [], feed: [] };
  const stored = {};
  const globals = {
    byId: get,
    window: Object.assign(new EventTarget(), { goTo: (...a) => walks.push(a), setOption: (...a) => options.push(a), liveState: () => ({ x: 10.7, y: 64.2, z: -3.5 }) }),
    document: { createElement: () => new Element(), querySelectorAll: (sel) => (sel.includes(".job-go") ? startButtons : []), querySelector: () => null, activeElement: null, hidden: false, createTextNode: (s) => ({ textContent: s }) },
    onHealth: (fn) => listeners.health.push(fn),
    onModules: (fn) => listeners.modules.push(fn),
    onLive: (fn) => listeners.live.push(fn),
    onFeed: (fn) => listeners.feed.push(fn),
    isViewVisible: (v) => v === visible,
    showView: (v) => views.push(v),
    setInterval() {}, toast() {},
    runCommand: (line) => commands.push(line),
    store: { get: (k, d) => (k in stored ? stored[k] : d), set: (k, v) => { stored[k] = v; } },
    request: async () => ({ ...macroFile }),
    fetch: async (_url, opts) => { macroFile.raw = opts.body; return { ok: true, json: async () => ({}) }; },
  };
  const ctx = createContext({ ...globals, EventTarget, Event, CustomEvent });
  runInContext(coreSrc, ctx);
  runInContext(partsSrc, ctx);
  runInContext(jobsSrc, ctx);
  return { ctx, get, commands, options, macroFile, walks, views, startButtons, listeners, stored, click: (id) => get(id).dispatchEvent(new Event("click")) };
}

test("job panels start with the chosen options and the Move panel walks via goTo", () => {
  const j = loadJobs();
  j.get("tunnel-dir").value = "east";
  j.get("tunnel-len").value = "24";
  j.click("tunnel-debris-start"); // no direction: it goes to the nearest debris anywhere
  j.get("tunnel-len").value = "";
  j.click("tunnel-start");
  j.get("t3-dir").value = "ne";
  j.get("tunnel-len").value = "64";
  j.click("tunnel3x3-start");
  j.get("t3-x").value = "120";
  j.get("t3-y").value = "70";
  j.get("t3-z").value = "-40";
  j.get("t3-to-form").dispatchEvent(Object.assign(new Event("submit"), { preventDefault() {} }));
  j.get("tunnel-len").value = "-5";
  j.click("tunnel-debris-start");
  j.get("surface-y").value = "";
  j.click("surface-start");
  j.get("surface-y").value = "70";
  j.click("surface-start");
  j.get("area-mode").value = "side";
  j.click("area-start");
  j.click("area-down-1");
  j.click("area-down-2");
  j.get("cut-ms").value = "99999";
  j.click("cut-arm");
  assert.deepEqual(j.commands, [
    ".autotunnel start debris 24", ".autotunnel start regular east 0", ".autotunnel start 3x3 ne 64", ".autotunnel to 120 70 -40", ".autotunnel start debris 0",
    ".surface", ".surface 70", ".miner area start side", ".miner area down 1", ".miner area down 2", ".cut 5000",
  ]);

  j.commands.length = 0;
  for (const fn of j.listeners.modules) {
    fn({
      items: [{
        hack_id: "diamondminer",
        settings: {
          areaMode: "top",
          areaFillFloor: "true",
          areaPlugFluids: "false",
          lookAtMining: "false",
        },
      }, {
        hack_id: "autotunnel",
        settings: {
          direction: "follow",
          walk_mode: "manual",
          pace: "sprint_jump",
          slope: "down",
          dig_interior: "false",
          build_floor: true,
          build_walls: "true",
          build_ceiling: "false",
          clear_lava: "true",
          mend_pick: "true",
        },
      }],
    });
  }
  assert.equal(j.get("area-fill-floor").checked, true);
  assert.equal(j.get("area-plug-fluids").checked, false);
  assert.equal(j.get("area-free-look").checked, true);
  j.get("area-fill-floor").checked = false;
  j.get("area-fill-floor").dispatchEvent(new Event("change"));
  j.get("area-plug-fluids").checked = true;
  j.get("area-plug-fluids").dispatchEvent(new Event("change"));
  j.get("area-free-look").checked = false;
  j.get("area-free-look").dispatchEvent(new Event("change"));
  assert.deepEqual(j.options, [["diamondminer", "areaFillFloor", false], ["diamondminer", "areaPlugFluids", true], ["diamondminer", "lookAtMining", true]]);
  j.options.length = 0;

  assert.equal(j.get("tunnel-dir").value, "follow");
  assert.equal(j.get("t3-dir").value, "follow");
  assert.equal(j.get("t3-walk").value, "manual");
  assert.equal(j.get("t3-pace").value, "sprint_jump");
  assert.equal(j.get("t3-slope").value, "down");
  assert.equal(j.get("t3-dig").checked, false);
  assert.equal(j.get("t3-floor").checked, true);
  assert.equal(j.get("t3-walls").checked, true);
  assert.equal(j.get("t3-ceiling").checked, false);
  assert.equal(j.get("t3-lava").checked, true);
  assert.equal(j.get("t3-mend").checked, true);

  j.get("t3-walk").value = "auto";
  j.get("t3-walk").dispatchEvent(new Event("change"));
  j.get("t3-pace").value = "sprint";
  j.get("t3-pace").dispatchEvent(new Event("change"));
  j.get("t3-slope").value = "up";
  j.get("t3-slope").dispatchEvent(new Event("change"));
  j.get("t3-floor").checked = false;
  j.get("t3-floor").dispatchEvent(new Event("change"));
  j.get("t3-dig").checked = true;
  j.get("t3-dig").dispatchEvent(new Event("change"));
  j.get("t3-mend").checked = false;
  j.get("t3-mend").dispatchEvent(new Event("change"));
  assert.deepEqual(j.options.map(([m, k, v]) => [m, k, v]), [
    ["autotunnel", "walk_mode", "auto"], ["autotunnel", "pace", "sprint"], ["autotunnel", "slope", "up"],
    ["autotunnel", "build_floor", false], ["autotunnel", "dig_interior", true], ["autotunnel", "mend_pick", false],
  ]);
  assert.deepEqual(j.commands, []);

  j.ctx.window.setTunnel3x3Target(300.9, "", -12.2);
  assert.deepEqual([j.get("t3-x").value, j.get("t3-y").value, j.get("t3-z").value], ["300", "", "-13"]);
  assert.equal(j.stored["ui.job"], "tunnel");
  assert.equal(j.stored["ui.tunnelMode"], "3x3");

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
  const tabs = j.get("job-strip").children.filter((b) => String(b.className || "").includes("job-tab"));
  assert.deepEqual(tabs.filter((b) => b.className.includes(" on")).map((b) => b.children[1].textContent), ["Tunnel", "Surface"]);
  assert.equal(tabs[0].children[0].children[0].className, "ic ic-gem", "each job tab carries its icon");
  assert.equal(tabs[0].getAttribute("aria-pressed"), "true");
  assert.equal(j.get("jobs-note").hidden, true);
});

test("options are saved before joining; in game a running job hears about them too", () => {
  const j = loadJobs();
  const change = (id, prop, value) => { j.get(id)[prop] = value; j.get(id).dispatchEvent(new Event("change")); };
  change("miner-unsafe", "checked", true);
  change("area-mode", "value", "side");
  change("place-mode", "value", "brush");
  change("tunnel-food", "value", "900");
  assert.deepEqual(j.options, [["diamondminer", "unsafe", true], ["diamondminer", "areaMode", "side"], ["autoplacer", "mode", "brush"], ["autotunnel", "food_reserve", "64"]]);
  assert.equal(j.get("tunnel-food").value, "64", "out of range is corrected in the box");
  assert.deepEqual(j.commands, []);

  j.options.length = 0;
  j.listeners.health[0]({ active_sessions: 1, upstream_state: "connected", running_jobs: ["area"] });
  change("miner-unsafe", "checked", false);
  change("area-mode", "value", "nearest");
  change("place-mode", "value", "top");
  change("miner-move", "value", "keys");
  assert.deepEqual(j.commands, [".miner unsafe off", ".miner area mode nearest", ".place mode top"]);
  assert.deepEqual(j.options, [["diamondminer", "move", "keys"]]);
});

test("macro edits survive leaving the panel, can be undone, and start from a working example", async () => {
  const j = loadJobs();
  const settle = () => new Promise((r) => setImmediate(r));
  const editor = j.get("macros-editor"), type = (text) => { editor.value = text; editor.dispatchEvent(new Event("input")); };
  j.ctx.window.showJob("macros");
  await settle();
  assert.equal(editor.value, j.macroFile.raw);
  assert.equal(j.get("macro-revert").disabled, true);

  type('{"macros": [ half');
  j.ctx.window.showJob("miner");
  j.ctx.window.showJob("macros");
  await settle();
  assert.equal(editor.value, '{"macros": [ half', "coming back does not throw the edit away");
  assert.equal(j.get("macro-revert").disabled, false);
  j.click("macro-example");
  assert.match(j.get("macros-msg").textContent, /^Fix the text first: /);
  assert.equal(editor.value, '{"macros": [ half');

  j.click("macro-revert");
  assert.equal(editor.value, j.macroFile.raw);
  j.click("macro-example");
  assert.equal(JSON.parse(editor.value).macros[0].name, "example");
  j.click("save-btn");
  await settle(); await settle();
  assert.equal(JSON.parse(j.macroFile.raw).macros.length, 1);
  assert.equal(j.get("macros-msg").textContent, "Saved.");
  assert.equal(j.get("macro-revert").disabled, true);

  j.macroFile.raw = '{"macros": [], "note": "changed elsewhere"}';
  j.ctx.window.showJob("macros");
  await settle();
  assert.equal(editor.value, j.macroFile.raw, "with nothing unsaved the editor follows the file");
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
  for (const fn of j.listeners.feed) fn([
    { text: "Tunnel: stopped (lava ahead)", time: "2026-12-16T00:00:00Z" },
    { text: "Tunnel: reached target (10, 20) (15 blocks)", time: "2026-12-16T00:00:00Z" },
    { text: "Packet cut armed", time: "2026-12-16T00:00:01Z" },
  ]);
  assert.deepEqual(Object.keys(logs).sort(), ["cut", "tunnel"]);
  assert.equal(logs.tunnel.children.length, 2);
});

test("the pin in a job's header puts it on Home, takes it off again, and says which it is", () => {
  const j = loadJobs();
  const pin = j.get("job-area").head.children[0];
  let told = 0;
  j.ctx.window.addEventListener("launcher:jobpins", () => told++);
  assert.equal(pin.getAttribute("aria-pressed"), "false");
  pin.dispatchEvent(new Event("click"));
  assert.ok(j.stored["launcher.jobPins"].includes("area"));
  assert.equal(pin.getAttribute("aria-pressed"), "true");
  assert.equal(pin.textContent, "Pinned to Home");
  pin.dispatchEvent(new Event("click"));
  assert.ok(!j.stored["launcher.jobPins"].includes("area"));
  assert.equal(pin.textContent, "Pin to Home");
  assert.equal(told, 2, "Home hears about every change");
});

test("area jobs cannot start until an area is chosen, except the floor brush", () => {
  const j = loadJobs();
  j.listeners.health[0]({ active_sessions: 1, upstream_state: "connected", running_jobs: [] });
  const say = (state) => j.listeners.live[0]({ in_game: true, state });
  const area = j.get("area-start");
  const place = j.get("place-start");
  j.get("place-mode").value = "bottom";
  say({});
  assert.equal(area.disabled, true);
  assert.equal(area.title, "Choose an area first.");
  assert.equal(place.disabled, true);
  assert.match(j.get("area-line").textContent, /No area selected/);
  say({ area: "Tap corner 1 in game…" });
  assert.equal(area.disabled, true, "half a selection is not an area");
});

test("areaBlocker allows a selected area, the brush, and an unknown state", () => {
  const { ctx } = loadJobs();
  assert.equal(ctx.areaBlocker("area", { area: "Selected 16×1×16 (0 64 0 → 15 64 15)" }), "");
  assert.equal(ctx.areaBlocker("place", {}, "brush"), "");
  assert.equal(ctx.areaBlocker("place", {}, "bottom"), "Choose an area first.");
  assert.equal(ctx.areaBlocker("area", null), "", "before the first live update nothing is blocked");
});

test("the flight panel offers a place, free flight, landing and stopping, each a command the proxy knows", async () => {
  const html = await readFile(new URL("./web/index.html", import.meta.url), "utf8");
  const panel = html.slice(html.indexOf('id="job-elytra"'), html.indexOf('id="job-macros"'));
  const buttons = [...panel.matchAll(/<button ([^>]*)>([^<]*)<\/button>/g)].map(([, attrs, text]) => ({
    text, cmd: /data-cmd="([^"]*)"/.exec(attrs)?.[1], when: /when-(idle|running)/.exec(attrs)?.[1],
  }));
  const of = (cmd) => buttons.find((b) => b.cmd === cmd);
  assert.deepEqual([of(".efly")?.when, of(".efly land")?.when, of(".efly stop")?.when], ["idle", "running", "running"]);
  assert.equal(of(".efly up"), undefined, "taking off without a goal is gone");
  const { ctx } = loadJobs();
  const subs = runInContext('SUBCOMMANDS[".efly"].map((s) => s.sub)', ctx);
  assert.deepEqual([...subs], ["land", "stop"]);
});
