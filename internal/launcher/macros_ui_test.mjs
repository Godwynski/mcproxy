import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const src = (name) => readFile(new URL("./web/" + name, import.meta.url), "utf8");
const [coreSrc, partsSrc, macrosSrc] = await Promise.all(["core.js", "parts.js", "macros.js"].map(src));
const settle = async () => { for (let i = 0; i < 4; i++) await new Promise((r) => setImmediate(r)); };

const hacksCache = [
  { hack_id: "autoeat", name: "AutoEat", controls: [] },
  { hack_id: "killaura", name: "KillAura", controls: [{ id: "range", name: "Range", type: "float", value: "3.5" }, { id: "players", name: "Players", type: "bool", value: "false" }] },
];

async function load(raw, { refuse = "" } = {}) {
  const { document, get } = makeDom();
  document.hidden = false;
  const state = { raw, posts: [], saves: 0 };
  const window = Object.assign(new EventTarget(), { isJobVisible: () => true });
  const ctx = createContext({
    document, window, byId: get, Event, EventTarget, CustomEvent, hacksCache, setTimeout: () => 0, setInterval() {},
    request: async (_path, body) => {
      if (body) { state.posts.push(JSON.parse(JSON.stringify(body))); return {}; }
      let list = [];
      try { list = JSON.parse(state.raw).macros; } catch { /* a broken file lists nothing */ }
      return { raw: state.raw, path: "C:/x/macros.json", macros: list.map((m) => ({ name: m.name, trigger: m.trigger?.type || "manual", steps: m.steps.length })) };
    },
    fetch: async (_url, opts) => {
      if (refuse) return { ok: false, json: async () => ({ error: refuse }) };
      state.raw = opts.body; state.saves++;
      return { ok: true, json: async () => ({}) };
    },
  });
  for (const s of [coreSrc, partsSrc, macrosSrc]) runInContext(s, ctx);
  get("macro-form").hidden = true;
  window.dispatchEvent(new CustomEvent("launcher:job", { detail: "macros" }));
  await settle();
  const within = (id) => get(id).all();
  const labelled = (id, name, nth = 0) => within(id).filter((n) => n.attrs?.["aria-label"] === name)[nth];
  const input = (id, label, nth = 0) => within(id).filter((n) => n.tag === "label" && n.textContent.trim() === label)[nth].children[0];
  const choose = (node, value) => { node.value = value; node.dispatchEvent(new Event("change")); };
  const type = (node, value) => { node.value = value; node.dispatchEvent(new Event("input")); };
  const press = async (id, text, nth = 0) => { within(id).filter((n) => n.tag === "button" && n.textContent === text)[nth].click(); await settle(); };
  const save = async () => { get("macro-form").dispatchEvent(new Event("submit", { cancelable: true })); await settle(); };
  return { get, state, labelled, input, choose, type, press, save, macros: () => JSON.parse(state.raw).macros };
}

test("a new macro is built from the form and saved next to the others", async () => {
  const other = { name: "other", note: "kept", steps: [{ type: "wait", ms: 5 }] };
  const m = await load(JSON.stringify({ version: 3, macros: [other] }));
  m.get("macro-new").click();
  assert.equal(m.get("macro-form").hidden, false);
  assert.equal(m.labelled("macro-steps", "Action").value, "", "a new step starts without an action");
  assert.equal(m.labelled("macro-steps", "Action").required, true, "and the browser asks for one before saving");
  m.get("macro-name").value = "Night shift";
  m.choose(m.labelled("macro-trigger", "When this macro runs"), "interval");
  m.type(m.input("macro-trigger", "Seconds"), "90");
  m.choose(m.labelled("macro-steps", "Action"), ".hud");
  await m.press("macro-steps", "Add a step");
  m.choose(m.labelled("macro-steps", "What step 2 does"), "wait");
  m.type(m.input("macro-steps", "Seconds"), "1.5");
  await m.press("macro-steps", "Add a step");
  m.choose(m.labelled("macro-steps", "What step 3 does"), "form");
  m.type(m.input("macro-steps", "X"), "12");
  m.type(m.input("macro-steps", "Z"), "-7");
  await m.save();
  assert.equal(JSON.parse(m.state.raw).version, 3);
  assert.deepEqual(m.macros(), [other, {
    name: "Night shift", trigger: { type: "interval", seconds: 90 },
    steps: [{ type: "cmd", cmd: ".hud" }, { type: "wait", ms: 1500 }, { type: "cmd", cmd: ".goto 12 64 -7" }],
  }]);
  assert.equal(m.get("macro-form").hidden, true);
  assert.equal(m.get("macros-msg").textContent, "Saved.");
});

test("settings, repeats and conditions are picked from lists", async () => {
  const m = await load('{"macros":[]}');
  m.get("macro-new").click();
  m.choose(m.labelled("macro-steps", "What step 1 does"), "setting");
  m.choose(m.labelled("macro-steps", "Module"), "killaura");
  m.choose(m.labelled("macro-steps", "Setting"), "players");
  m.choose(m.labelled("macro-steps", "Value"), "true");
  await m.press("macro-steps", "Add a step");
  m.choose(m.labelled("macro-steps", "What step 2 does"), "if");
  m.choose(m.labelled("macro-steps", "Condition"), "module_off");
  m.choose(m.labelled("macro-steps", "Module", 1), "autoeat");
  await m.press("macro-steps", "Add a step", 1);
  m.choose(m.labelled("macro-steps", "What step 3 does"), "repeat");
  m.choose(m.labelled("macro-steps", "How often"), "forever");
  await m.save();
  const [setting, cond, repeat] = m.macros()[0].steps;
  assert.deepEqual(setting, { type: "cmd", cmd: ".set killaura players true" });
  assert.deepEqual([cond.condition, cond.steps.length], [{ type: "module_off", module: "autoeat" }, 1]);
  assert.deepEqual(repeat, { type: "repeat", steps: [{ type: "wait", ms: 1000 }], until_stopped: true });
});

test("editing keeps what the form does not show, and Cancel changes nothing", async () => {
  const mine = { name: "mine", description: "d", trigger: { type: "manual" }, steps: [{ type: "cmd", cmd: ".wp select home" }, { type: "chat", message: "hi" }] };
  const m = await load(JSON.stringify({ macros: [mine] }));
  await m.press("macro-list", "Edit");
  assert.equal(m.labelled("macro-steps", "Action").value, ".wp select home", "an action without a button stays as it is");
  m.labelled("macro-steps", "Move down, step 1").click();
  m.get("macro-cancel").click();
  assert.equal(m.state.saves, 0);
  await m.press("macro-list", "Edit");
  m.labelled("macro-steps", "Move down, step 1").click();
  await m.save();
  assert.deepEqual(m.macros(), [{ ...mine, steps: [mine.steps[1], mine.steps[0]] }]);
});

test("a refused macro stays open with the reason", async () => {
  const m = await load('{"macros":[]}', { refuse: 'macro "": name must not be empty' });
  m.get("macro-new").click();
  m.get("macro-name").value = "";
  await m.save();
  assert.equal(m.get("macro-form").hidden, false);
  assert.match(m.get("macros-msg").textContent, /name must not be empty/);
});

test("delete asks twice, and a file that cannot be read is never overwritten", async () => {
  const m = await load('{"macros":[{"name":"a","steps":[{"type":"wait","ms":1}]}]}');
  const del = () => m.get("macro-list").all().find((n) => n.tag === "button" && /elete/.test(n.textContent));
  del().click(); await settle();
  assert.equal(m.state.saves, 0);
  del().click(); await settle();
  assert.deepEqual(m.macros(), []);

  const broken = await load('{"macros": [ half');
  assert.equal(broken.get("macro-new").disabled, true);
  assert.match(broken.get("macros-msg").textContent, /can't be read/);
});
