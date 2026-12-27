import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const src = (name) => readFile(new URL("./web/" + name, import.meta.url), "utf8");
const scripts = await Promise.all(["core.js", "parts.js", "prefs.js"].map(src));
const settle = async () => { for (let i = 0; i < 6; i++) await new Promise((r) => setImmediate(r)); };

function load({ saved, permission = "default", answer = "granted", api = () => ({}) } = {}) {
  const { document, get, Element } = makeDom();
  const state = { focused: false, now: 1_000_000 };
  document.hasFocus = () => state.focused;
  const links = [];
  const create = document.createElement;
  document.createElement = (tag) => { const n = create(tag); if (tag === "a") links.push(n); return n; };
  const stored = saved ? { "launcher.prefs": saved } : {};
  const requests = [], toasts = [], events = [], notes = [], tones = [];
  let asked = 0, refreshed = 0;
  class Notification {
    static permission = permission;
    static async requestPermission() { asked++; Notification.permission = answer; return answer; }
    constructor(title, opts) { notes.push([title, opts.body]); }
  }
  class AudioContext {
    currentTime = 0;
    createOscillator() { const osc = { frequency: {}, connect: (n) => n, start: () => tones.push(osc.frequency.value), stop() {} }; return osc; }
    createGain() { return { gain: { setValueAtTime() {}, exponentialRampToValueAtTime() {} }, connect: (n) => n }; }
  }
  const window = Object.assign(new EventTarget(), { refreshModules: () => { refreshed++; } });
  for (const name of ["launcher:prefs", "launcher:macros", "launcher:restored"]) window.addEventListener(name, () => events.push(name));
  const blobs = [];
  const ctx = createContext({
    document, window, byId: get, Event, EventTarget, CustomEvent, Notification, AudioContext, setTimeout: () => 0,
    Date: class extends Date { static now() { return state.now; } },
    Blob: class { constructor(parts) { this.text = parts.join(""); } },
    URL: { createObjectURL: (b) => { blobs.push(b); return "blob:1"; }, revokeObjectURL() {} },
    store: { get: (k, d = null) => (k in stored ? stored[k] : d), set: (k, v) => { stored[k] = JSON.parse(JSON.stringify(v)); } },
    toast: (text, opts = {}) => toasts.push({ text, ...opts }),
    request: async (url, body) => { requests.push(body === undefined ? [url] : [url, JSON.parse(JSON.stringify(body))]); return api(body); },
  });
  for (const code of scripts) runInContext(code, ctx);
  const set = async (id, prop, value) => { get(id)[prop] = value; get(id).dispatchEvent(new Event("change")); await settle(); };
  const pickFile = async (text, name = "mine.json") => { await set("backup-file", "files", [{ name, text: async () => text }]); };
  return { get, document, window, state, stored, requests, toasts, events, notes, tones, links, blobs, set, pickFile, asked: () => asked, refreshed: () => refreshed };
}

test("size, scenery and sound are applied at once and remembered", async () => {
  const p = load({ saved: { size: "large", scenery: false } });
  assert.equal(p.document.documentElement.dataset.size, "large");
  assert.deepEqual([p.get("pref-size").value, p.get("pref-scenery").checked, p.get("pref-sound").checked], ["large", false, false]);
  await p.set("pref-size", "value", "small");
  await p.set("pref-scenery", "checked", true);
  assert.equal(p.document.documentElement.dataset.size, "small");
  assert.deepEqual(p.stored["launcher.prefs"], { size: "small", sound: false, notify: false, scenery: true });
  assert.deepEqual(p.events, ["launcher:prefs", "launcher:prefs"]);
  assert.deepEqual(p.tones, []);
  await p.set("pref-sound", "checked", true);
  assert.equal(p.stored["launcher.prefs"].sound, true);
  assert.equal(p.tones.length, 2, "you hear what to listen for");
});

test("notifications are only saved as on when the browser allows them", async () => {
  const yes = load();
  await yes.set("pref-notify", "checked", true);
  assert.deepEqual([yes.asked(), yes.stored["launcher.prefs"].notify, yes.get("pref-notify").checked, yes.toasts.length], [1, true, true, 0]);
  await yes.set("pref-notify", "checked", false);
  assert.deepEqual([yes.asked(), yes.stored["launcher.prefs"].notify], [1, false]);

  const no = load({ answer: "denied" });
  await no.set("pref-notify", "checked", true);
  assert.deepEqual([no.stored["launcher.prefs"].notify, no.get("pref-notify").checked], [false, false]);
  assert.equal(no.toasts.length, 1);
  assert.equal(no.toasts[0].error, true);
  assert.match(no.toasts[0].text, /blocks notifications/);
});

test("announce stays quiet while you look at the page, and speaks once in four seconds", () => {
  const p = load({ saved: { sound: true, notify: true }, permission: "granted" });
  p.state.focused = true;
  assert.equal(p.window.announce("You died.", "err"), false);
  assert.deepEqual([p.notes, p.tones], [[], []]);
  p.state.focused = false;
  assert.equal(p.window.announce("You died.", "err"), true);
  assert.deepEqual(p.notes, [["mcproxy", "You died."]]);
  assert.deepEqual(p.tones, [440, 330]);
  p.state.now += 3999;
  assert.equal(p.window.announce("Lava near.", "warn"), false);
  assert.equal(p.notes.length, 1);
  p.state.now += 1;
  p.window.announce("Miner ended.", "done");
  assert.deepEqual(p.tones.slice(2), [523, 784]);
  assert.equal(p.notes.length, 2);

  const off = load({ permission: "granted" });
  assert.equal(off.window.announce("x", "err"), false);
  assert.deepEqual([off.notes, off.tones], [[], []]);

  const revoked = load({ saved: { notify: true }, permission: "denied" });
  revoked.window.announce("x", "err");
  assert.deepEqual(revoked.notes, []);
});

test("the backup download asks the proxy and saves its answer as a file", async () => {
  const p = load({ api: () => ({ macros: [1] }) });
  p.get("backup-save").click();
  await settle();
  assert.deepEqual(p.requests, [["/api/backup"]]);
  assert.match(p.links[0].download, /^mcproxy-backup-\d{4}-\d\d-\d\d\.json$/);
  assert.equal(p.links[0].href, "blob:1");
  assert.deepEqual(JSON.parse(p.blobs[0].text), { macros: [1] });

  const down = load({ api: () => { throw new Error("The proxy is not answering."); } });
  down.get("backup-save").click();
  await settle();
  assert.equal(down.get("backup-msg").textContent, "The proxy is not answering.");
  assert.equal(down.links.length, 0);
});

test("restore sends the backup, shows the warnings and can be undone", async () => {
  const p = load({ api: (body) => (body?.backup ? { warnings: ["One macro was skipped.", "Old keys kept."] } : {}) });
  await p.pickFile('{"version":1}');
  assert.deepEqual(p.requests, [["/api/backup", { backup: { version: 1 } }]]);
  assert.equal(p.get("backup-msg").textContent, "One macro was skipped. Old keys kept.");
  assert.equal(p.get("backup-file").value, "", "the same file can be picked again");
  assert.deepEqual([p.toasts[0].text, p.toasts[0].action.label], ["Restored mine.json", "Undo"]);
  assert.equal(p.refreshed(), 1);
  assert.deepEqual(p.events, ["launcher:macros", "launcher:restored"]);
  await p.toasts[0].action.run();
  assert.deepEqual(p.requests.at(-1), ["/api/backup", { action: "undo" }]);
  assert.equal(p.toasts.at(-1).text, "Your settings are back as they were.");
  assert.equal(p.refreshed(), 2);
});

test("a file that is not JSON is refused without a request; a refused restore says why", async () => {
  const p = load();
  await p.pickFile("not json {");
  assert.deepEqual([p.requests, p.toasts], [[], []]);
  assert.match(p.get("backup-msg").textContent, /not a backup/);

  const no = load({ api: () => { throw new Error("This backup is from a newer version."); } });
  await no.pickFile("{}");
  assert.equal(no.get("backup-msg").textContent, "This backup is from a newer version.");
  assert.deepEqual([no.toasts, no.refreshed()], [[], 0]);
});
