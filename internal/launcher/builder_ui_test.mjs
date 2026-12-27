import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const src = (name) => readFile(new URL("./web/" + name, import.meta.url), "utf8");
const [coreSrc, partsSrc, panelSrc] = await Promise.all(["core.js", "parts.js", "builder.js"].map(src));
const plain = (v) => JSON.parse(JSON.stringify(v));

const options = () => ({ hollow: false, thickness: 1, height: 0, inside: false, clear: false, rotation: 0, mirror: "none", symmetry: "none", repeat_step: { x: 0, y: 0, z: 0 }, repeat_times: 0, gradient: false, seed: 0, from: "", to: "", limit: 128 });
const base = () => ({ enabled: true, tool: "wall", tools: ["wall", "box", "extend", "copy", "paste", "replace", "level"], hint: "", options: options(), undo: [] });
const planned = () => ({ ...base(), a: { x: 1, y: 64, z: 2 }, b: { x: 5, y: 66, z: 2 }, held: "minecraft:stone",
  plan: { min: { x: 1, y: 64, z: 2 }, size: [5, 3, 1], blocks: 15, done: 0, breaks: 0, warnings: ["2 places too far away to check yet."],
    materials: [{ item_name: "minecraft:stone", needed: 15, have: 12, missing: 3, stack_size: 64 }] } });

function load(status = base()) {
  const { document, get, Element } = makeDom();
  document.hidden = false;
  const panel = get("job-builder");
  const made = (key, value) => { const b = new Element("button"); b.dataset[key] = value; panel.append(b); return b; };
  const seg = {
    north: made("btNudge", "north"), hollow: made("btHollow", "true"), mix: made("btBlocks", "mix"), held: made("btBlocks", "held"),
    walkOff: made("btWalk", "false"), walkOn: made("btWalk", "true"),
  };
  panel.querySelectorAll = () => panel.children;
  for (const id of ["bt-x", "bt-y", "bt-z", "bt-name", "bt-count"]) { // a real input always holds text
    let text = "";
    Object.defineProperty(get(id), "value", { get: () => text, set: (v) => { text = String(v); } });
  }
  const state = { status, inGame: true, visible: true, live: { x: 1.6, y: 63.95, z: -2.2, items: [{ name: "minecraft:dirt", count: 4 }, { name: "minecraft:diamond_pickaxe", count: 1, max_durability: 1561 }] }, fail: "", after: (s) => s };
  const asked = [], sent = [], toasts = [], settings = [], shown = [];
  let tick, modules;
  const reply = () => (state.inGame ? { in_game: true, status: plain(state.status) } : { in_game: false, reason: "join the game through the proxy first" });
  const ctx = createContext({
    document, byId: get, Element, Event, EventTarget, CustomEvent, console,
    window: Object.assign(new EventTarget(), { isJobVisible: (id) => id === "builder" && state.visible, liveState: () => state.live,
      setOption: (...a) => settings.push(a), showJob: (id) => shown.push(id) }),
    request: async (path, body) => {
      asked.push(path);
      if (!body) return reply();
      sent.push(plain(body));
      if (state.fail) throw new Error(state.fail);
      if (body.options) state.status.options = plain(body.options);
      state.after(state.status, body);
      return reply();
    },
    toast: (text) => toasts.push(text),
    onModules: (fn) => { modules = fn; },
    setInterval: (fn) => { tick = fn; },
  });
  for (const s of [coreSrc, partsSrc, panelSrc]) runInContext(s, ctx);
  const settle = async () => { for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r)); };
  const fire = async (node, type = "click") => { (typeof node === "string" ? get(node) : node).dispatchEvent(new Event(type, { cancelable: true })); await settle(); };
  const tool = (name) => get("bt-tools").children.find((b) => b.textContent === name);
  return { get, state, asked, sent, toasts, settings, shown, seg, settle, fire, tool, document,
    refresh: async () => { tick(); await settle(); }, modules: (d) => modules(d) };
}

test("it says what to do next and follows the points to a plan with materials", async () => {
  const p = load();
  await p.refresh();
  assert.equal(p.get("bt-hint").textContent, "Tap a block in the game to set the first corner");
  assert.equal(p.get("bt-build").disabled, true);
  assert.equal(p.get("bt-build").title, "Set a point first.");
  assert.equal(p.tool("Wall").attrs["aria-pressed"], "true");
  assert.equal(p.tool("Sphere").hidden, true, "only the tools the proxy offers");
  p.state.status = planned();
  await p.refresh();
  assert.equal(p.get("bt-points").textContent, "First: 1, 64, 2. Second: 5, 66, 2");
  assert.match(p.get("bt-plan").textContent, /Size 5 × 3 × 1\. 15 to place\./);
  assert.match(p.get("bt-materials").textContent, /need 15, have 12missing 3/);
  assert.match(p.get("bt-warnings").textContent, /Warning: 2 places/);
  assert.equal(p.get("bt-build").disabled, false);
});

test("each tool shows only the changes it uses", async () => {
  const p = load(planned());
  const shown = () => ["bt-turns", "bt-fill", "bt-height-row", "bt-limit-row", "bt-replace", "bt-target", "bt-level-row", "bt-blocks", "bt-nudge"].filter((id) => !p.get(id).hidden);
  await p.refresh();
  assert.deepEqual(shown(), ["bt-turns", "bt-height-row", "bt-blocks", "bt-nudge"]);
  for (const [name, want] of [["extend", ["bt-limit-row"]], ["replace", ["bt-replace", "bt-target", "bt-nudge"]], ["level", ["bt-height-row", "bt-target", "bt-level-row", "bt-nudge"]], ["box", ["bt-turns", "bt-fill", "bt-height-row", "bt-blocks", "bt-nudge"]]]) {
    p.state.status.tool = name;
    await p.refresh();
    assert.deepEqual(shown(), want, name);
  }
});

test("a change is made on top of the newest options, not the ones on screen", async () => {
  const p = load(planned());
  p.state.status.tool = "box";
  await p.refresh();
  p.state.status.options.rotation = 90; // turned in the game meanwhile
  await p.fire(p.seg.hollow);
  assert.deepEqual(p.sent.map((c) => c.action), ["options"]);
  assert.equal(p.sent[0].options.hollow, true);
  assert.equal(p.sent[0].options.rotation, 90);
});

test("two quick changes both survive, and repeating gets a distance", async () => {
  const p = load(planned());
  await p.refresh();
  p.get("bt-times").value = "3";
  p.get("bt-inside").checked = true;
  p.get("bt-times").dispatchEvent(new Event("change"));
  await p.fire("bt-inside", "change");
  const last = p.sent.at(-1).options;
  assert.equal(last.inside, true);
  assert.equal(last.repeat_times, 3);
  assert.deepEqual(last.repeat_step, { x: 5, y: 0, z: 0 });
});

test("a field the player is in is not redrawn, and nonsense changes nothing", async () => {
  const p = load(planned());
  await p.refresh();
  p.get("bt-height").value = "1";
  p.document.activeElement = p.get("bt-height");
  p.state.status.options.height = 7;
  await p.refresh();
  assert.equal(p.get("bt-height").value, "1");
  p.get("bt-thickness").value = "many";
  await p.fire("bt-thickness", "change");
  assert.deepEqual(p.sent, []);
});

test("a mix is made of blocks the player carries, and the held block takes it away again", async () => {
  const p = load(planned());
  await p.refresh();
  await p.fire(p.seg.mix);
  assert.deepEqual(p.sent.at(-1).options.mix, [{ name: "minecraft:stone", weight: 1 }]);
  await p.fire("bt-mix-add");
  assert.deepEqual(p.sent.at(-1).options.mix.map((m) => m.name), ["minecraft:stone", "minecraft:dirt"], "no tools");
  assert.equal(p.get("bt-mix").children.length, 2);
  await p.fire(p.seg.held);
  assert.equal(p.sent.at(-1).options.mix, undefined);
});

test("points come from the aim, the feet or typed coordinates, which all need filling in", async () => {
  const p = load();
  await p.refresh();
  await p.fire("bt-aim");
  await p.fire("bt-feet");
  p.get("bt-x").value = "4";
  await p.fire("bt-at", "submit");
  assert.equal(p.sent.length, 2);
  assert.equal(p.toasts.at(-1), "Enter X, Y and Z.");
  await p.fire("bt-here");
  await p.fire("bt-at", "submit");
  await p.fire(p.seg.north);
  assert.deepEqual(p.sent, [{ action: "point", from: "aim" }, { action: "point", from: "feet" },
    { action: "point", point: 0, from: "at", pos: { x: 1, y: 64, z: -3 } }, { action: "nudge", direction: "north", count: 1 }]);
});

test("build asks for a second press when the proxy does, and undo and redo name their build", async () => {
  const p = load(planned());
  p.state.status.undo = [{ id: 3, name: "Box", blocks: 8, undone: true }, { id: 2, name: "Dome", blocks: 9, undone: true }, { id: 1, name: "Wall", blocks: 5 }];
  p.state.after = (s, cmd) => { if (cmd.action === "build") { s.confirm = "build"; s.message = "This ends the unfinished build. Press again to go on."; } };
  await p.refresh();
  assert.equal(p.get("bt-undo").textContent, "Undo Wall");
  assert.equal(p.get("bt-redo").textContent, "Redo Dome");
  await p.fire("bt-build");
  assert.equal(p.get("bt-build").textContent, "Press again to build");
  assert.match(p.get("bt-say").textContent, /Press again/);
  await p.fire("bt-build");
  assert.deepEqual(p.sent, [{ action: "build" }, { action: "build" }]);
});

test("a running job shows its progress with Stop and a way to AutoBuild", async () => {
  const p = load(planned());
  p.state.status.job = { name: "Wall 5×3×1", state: "running", placed: 7 };
  await p.refresh();
  assert.equal(p.get("bt-job").hidden, false);
  assert.match(p.get("bt-job-text").textContent, /7 placed/);
  assert.equal(p.get("bt-build").title, "Stop the running build first.");
  await p.fire("bt-job-open");
  await p.fire("bt-job-stop");
  assert.deepEqual(p.shown, ["build"]);
  assert.deepEqual(p.sent, [{ action: "stop" }]);
  p.state.status.job.state = "completed";
  await p.refresh();
  assert.equal(p.get("bt-job").hidden, true);
});

test("off, refused and not connected are said in words", async () => {
  const p = load({ ...base(), enabled: false });
  await p.refresh();
  assert.match(p.get("bt-off").textContent, /The Builder is off/);
  p.state.fail = "set a point first";
  await p.fire("bt-on");
  assert.equal(p.toasts.at(-1), "set a point first");
  p.state.inGame = false;
  await p.refresh();
  assert.equal(p.get("bt-off").textContent, "Not connected. Join the game through the proxy first.");
  assert.equal(p.tool("Wall").disabled, true);
  assert.equal(p.get("bt-build").disabled, true);
  assert.equal(p.get("bt-changes").hidden, true);
});

test("saving needs a name, and the walk choice is the module's setting", async () => {
  const p = load(planned());
  await p.refresh();
  await p.fire("bt-save", "submit");
  assert.deepEqual(p.sent, []);
  p.get("bt-name").value = "Gate";
  await p.fire("bt-save", "submit");
  assert.deepEqual(p.sent, [{ action: "save", name: "Gate" }]);
  p.modules({ items: [{ hack_id: "buildtool", settings: { walk: "true" } }] });
  assert.equal(p.seg.walkOn.attrs["aria-pressed"], "true");
  await p.fire(p.seg.walkOff);
  assert.deepEqual(plain(p.settings), [["buildtool", "walk", false]]);
});

test("nothing is fetched while the panel is hidden", async () => {
  const p = load();
  p.state.visible = false;
  await p.refresh();
  assert.deepEqual(p.asked, []);
});

test("the rare changes are folded and say when they change the plan, and a plan needs a game", async () => {
  const p = load(planned());
  p.state.status.tool = "box";
  await p.refresh();
  assert.equal(p.get("bt-more").hidden, false);
  assert.equal(p.get("bt-more-h").textContent, "Turn, copy, move");
  p.state.status.options.rotation = 90;
  await p.refresh();
  assert.equal(p.get("bt-more-h").textContent, "Turn, copy, move (changed)");
  p.state.status.tool = "copy";
  delete p.state.status.a;
  await p.refresh();
  assert.equal(p.get("bt-more").hidden, true, "nothing to fold");
  p.state.inGame = false;
  await p.refresh();
  assert.deepEqual([p.get("bt-plan-sec").hidden, p.get("bt-go-sec").hidden], [true, true]);
});

test("a refused share is drawn over with the real one", async () => {
  const p = load(planned());
  p.state.status.options.mix = [{ name: "minecraft:stone", weight: 2 }];
  await p.refresh();
  const share = () => p.get("bt-mix").children[0].children[1].children[0];
  p.state.fail = "A share is 1 to 1000.";
  share().value = "5000";
  await p.fire(share(), "change");
  assert.equal(share().value, "2");
  assert.equal(p.toasts.at(-1), "A share is 1 to 1000.");
});
