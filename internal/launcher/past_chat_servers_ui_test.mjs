import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const scripts = await Promise.all(["core.js", "parts.js", "system.js"].map((n) => readFile(new URL("./web/" + n, import.meta.url), "utf8")));
const settle = async () => { for (let i = 0; i < 6; i++) await new Promise((r) => setImmediate(r)); };
const plain = (v) => JSON.parse(JSON.stringify(v));

// answer(url, body) is the launcher API; it may return a value, a promise or an Error.
function load(section, answer) {
  const { document, get } = makeDom();
  document.hidden = false;
  document.querySelectorAll = () => [];
  const calls = [], toasts = [];
  const ctx = createContext({
    document, window: new EventTarget(), byId: get, Event, EventTarget, CustomEvent, navigator: {},
    onChat() {}, onModules() {}, isViewVisible: (v) => v === "system", showView() {}, runCommand() {}, setInterval() {}, setTimeout: () => 0, clearTimeout() {},
    toast: (msg, opts = {}) => toasts.push({ msg, ...opts }),
    store: { get: (k, d) => (k === "ui.systemSec" ? section : d), set() {} },
    request: async (url, body) => {
      calls.push([url, body && plain(body)]);
      const out = await answer(url, body && plain(body));
      if (out instanceof Error) throw out;
      return out || {};
    },
  });
  for (const code of scripts) runInContext(code, ctx);
  const fire = (id, type) => get(id).dispatchEvent(Object.assign(new Event(type), { preventDefault() {} }));
  const open = () => { get("past-chat").open = true; fire("past-chat", "toggle"); };
  const history = () => calls.map(([u]) => u).filter((u) => u.startsWith("/api/chat/history"));
  const posts = () => calls.filter(([, b]) => b).map(([, b]) => b.items);
  return { get, calls, toasts, fire, open, history, posts };
}

const line = (date, message, over = {}) => ({ date, time: date + "T10:00:00Z", type: "chat", sender: "Ana", message, ...over });
const rows = (s) => s.get("past-list").children.map((li) => [li.className, li.children.at(-1)?.textContent ?? li.textContent]);

test("Past chat is read only when opened, grouped by day, and pages older", async () => {
  const s = load("sec-chat", (url) => {
    if (url === "/api/chat/days") return { days: [{ date: "2026-01-02" }, { date: "2026-01-01" }] };
    if (url === "/api/chat/history") return { lines: [line("2026-01-02", "newest", { muted: true }), line("2026-01-02", "hand written", { sender: "", time: "0001-01-01T00:00:00Z" })], older: "2026-01-02:40" };
    if (url.startsWith("/api/chat/history")) return { lines: [line("2026-01-02", "earlier"), line("2026-01-01", "oldest")] };
    return { active: false };
  });
  await settle();
  assert.deepEqual(s.history(), []);
  s.open();
  await settle();
  assert.deepEqual(s.get("past-day").children.map((o) => o.value), ["", "2026-01-02", "2026-01-01"]);
  assert.deepEqual(rows(s).map((r) => r[0]), ["day", "muted", ""]);
  assert.equal(rows(s)[2][1], "hand written");
  assert.equal(s.get("past-list").children[2].children[0].textContent, "", "no stamp, no made-up time");
  assert.equal(s.get("past-older").hidden, false);

  s.get("past-older").click();
  await settle();
  assert.equal(s.history().at(-1), "/api/chat/history?before=2026-01-02%3A40");
  assert.deepEqual(rows(s).map((r) => r[0]), ["day", "muted", "", "", "day", ""], "one heading per day, across pages");
  assert.equal(s.get("past-older").hidden, true);
});

test("Past chat sends words and day, says when there is nothing, and shows errors", async () => {
  let fail = false;
  const s = load("sec-chat", (url) => {
    if (url.startsWith("/api/chat/history")) return fail ? new Error("The chat log could not be read.") : { lines: [] };
    return { days: [] };
  });
  s.open();
  await settle();
  assert.equal(s.get("past-msg").textContent, "No chat saved yet.");
  s.get("past-q").value = "  nether & portal ";
  s.get("past-day").value = "2026-01-01";
  s.fire("past-form", "submit");
  await settle();
  assert.equal(s.history().at(-1), "/api/chat/history?q=nether%20%26%20portal&day=2026-01-01");
  assert.match(s.get("past-msg").textContent, /Nothing found/);
  fail = true;
  s.fire("past-form", "submit");
  await settle();
  assert.equal(s.get("past-msg").textContent, "The chat log could not be read.");
});

test("a slow older answer never replaces a newer search", async () => {
  const waiting = [];
  const s = load("sec-chat", (url) => (url.startsWith("/api/chat/history") ? new Promise((done) => waiting.push(done)) : { days: [] }));
  s.open();
  s.get("past-q").value = "new";
  s.fire("past-form", "submit");
  await settle();
  waiting[1]({ lines: [line("2026-01-02", "new result")] });
  await settle();
  waiting[0]({ lines: [line("2026-01-01", "stale")] });
  await settle();
  assert.deepEqual(rows(s).map((r) => r[0]), ["day", ""]);
  assert.match(s.get("past-list").textContent, /new result/);
});

const home = { name: "home", realm: "Made Up Realm", default: true };
const lan = { name: "lan", remote_addr: "lan.example.net:19132" };
function settings(start = [home, lan], refuse = () => null) {
  let items = start;
  const s = load("sec-settings", (url, body) => {
    if (url === "/api/targets") return { active: "home", items: [] };
    if (url !== "/api/config/targets") return {};
    if (body) {
      const no = refuse(body);
      if (no) return no;
      items = body.items;
    }
    return { items, restart_needed: items !== start };
  });
  const row = (i) => s.get("settings-targets").children[i];
  const press = async (i, label) => { row(i).all().find((n) => n.tag === "button" && n.textContent === label).click(); await settle(); };
  return Object.assign(s, { row, press });
}

test("Servers lists the file, adds with a restart note, and keeps a refused entry in the form", async () => {
  const s = settings([home, lan], (b) => b.items.some((t) => t.name === "bad name") && new Error("Not saved: entry 3, name: no spaces"));
  await settle();
  assert.match(s.row(0).textContent, /^homeRealm Made Up Realm✓ defaultin use/);
  assert.equal(s.get("tg-restart").hidden, true);

  s.fire("target-form", "submit");
  await settle();
  assert.deepEqual([s.posts(), s.get("tg-msg").textContent], [[], "Give it a name and an address."]);

  s.get("tg-name").value = "bad name";
  s.get("tg-where").value = "x.example.net:1";
  s.fire("target-form", "submit");
  await settle();
  assert.equal(s.get("tg-msg").textContent, "Not saved: entry 3, name: no spaces");
  assert.equal(s.get("tg-name").value, "bad name");

  s.get("tg-name").value = "pvp";
  s.get("tg-transport").value = "nethernet";
  s.fire("target-form", "submit");
  await settle();
  assert.deepEqual(s.posts().at(-1), [home, lan, { name: "pvp", remote_addr: "x.example.net:1", remote_transport: "nethernet" }]);
  assert.equal(s.get("tg-restart").hidden, false);
  assert.equal(s.get("tg-name").value, "", "the form is ready for the next one");
});

test("Servers edits in place, keeping the default, and can switch a server to a Realm", async () => {
  const s = settings();
  await settle();
  await s.press(0, "Edit");
  assert.deepEqual([s.get("tg-kind").value, s.get("tg-where").value, s.get("tg-save").textContent, s.get("tg-transport-label").hidden], ["realm", "Made Up Realm", "Save", true]);
  s.get("tg-where").value = "Other Realm";
  s.fire("target-form", "submit");
  await settle();
  assert.deepEqual(s.posts().at(-1), [{ name: "home", realm: "Other Realm", default: true }, lan]);
  await s.press(1, "Edit");
  s.get("tg-kind").value = "realm";
  s.fire("tg-kind", "change");
  assert.equal(s.get("tg-where-name").textContent, "Realm name");
  s.get("tg-where").value = "Third";
  s.fire("target-form", "submit");
  await settle();
  assert.deepEqual(s.posts().at(-1)[1], { name: "lan", realm: "Third" });
  assert.equal(s.get("tg-cancel").hidden, true);
});

test("Removing a server or changing the default can be undone, and the last one stays", async () => {
  const s = settings();
  await settle();
  await s.press(1, "Make default");
  assert.deepEqual(s.posts().at(-1).map((t) => t.default), [false, true]);
  s.toasts.at(-1).action.run();
  await settle();
  assert.deepEqual(s.posts().at(-1), [home, lan]);
  assert.equal(s.toasts.at(-1).action, undefined);

  const before = s.posts().length;
  const remove = s.row(1).all().find((n) => n.textContent === "Remove");
  remove.click();
  remove.click(); // a double click
  await settle();
  assert.equal(s.posts().length, before + 1);
  assert.deepEqual(s.posts().at(-1), [home]);
  const rm = s.row(0).all().find((n) => n.textContent === "Remove");
  assert.deepEqual([rm.disabled, rm.title], [true, "Keep at least one server or Realm."]);
  assert.equal(s.toasts.at(-1).msg, "Removed lan");
  s.toasts.at(-1).action.run();
  await settle();
  assert.deepEqual(s.posts().at(-1), [home, lan]);
});

test("Servers says why the list cannot be edited", async () => {
  const s = load("sec-settings", (url) => (url === "/api/config/targets" ? new Error("config.json could not be read: parse") : {}));
  await settle();
  assert.equal(s.get("settings-targets").textContent, "config.json could not be read: parse");
  assert.equal(s.get("tg-save").disabled, true);
});
