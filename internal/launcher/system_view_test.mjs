import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";
import { makeDom } from "./testdata/fake-dom.mjs";

const src = (name) => readFile(new URL("./web/" + name, import.meta.url), "utf8");
const [coreSrc, partsSrc, systemSrc, bindsSrc] = await Promise.all(["core.js", "parts.js", "system.js", "binds.js"].map(src));
const settle = async () => { for (let i = 0; i < 4; i++) await new Promise((r) => setImmediate(r)); };

function load({ section = "sec-settings", routes = {} } = {}) {
  const { document, get } = makeDom();
  document.hidden = false;
  document.querySelectorAll = () => [];
  const posts = [], toasts = [], moduleListeners = [];
  const window = Object.assign(new EventTarget(), {});
  const ctx = createContext({
    document, window, byId: get, Event, EventTarget, CustomEvent, navigator: {},
    onChat() {}, onModules: (fn) => moduleListeners.push(fn), hacksCache: [{ id: "hack_fly", hack_id: "fly", name: "Fly", state: "Off" }],
    isViewVisible: (v) => v === "system", showView() {}, runCommand() {}, setInterval() {}, setTimeout: () => 0, clearTimeout() {},
    toast: (msg, opts) => toasts.push([msg, Boolean(opts?.error)]),
    store: { get: (k, d) => (k === "ui.systemSec" ? section : d), set() {} },
    request: async (url, body) => {
      if (body) posts.push([url, JSON.parse(JSON.stringify(body))]);
      const r = routes[url];
      if (r instanceof Error) throw r;
      const out = typeof r === "function" ? r(body) : r || {};
      if (out instanceof Error) throw out;
      return out;
    },
  });
  for (const code of [coreSrc, partsSrc, systemSrc, bindsSrc]) runInContext(code, ctx);
  return { ctx, get, posts, toasts, submit: (id) => get(id).dispatchEvent(Object.assign(new Event("submit"), { preventDefault() {} })) };
}

const settingsRoutes = (over) => ({
  "/api/config/settings": (body) => ({ auto_presets: body?.auto_presets || { "realm:7": "mining" } }),
  "/api/targets": { active: "main", items: [{ name: "main", remote_addr: "play.example.net:19132" }], current: { id: "realm:7", name: "Realm Home" } },
  "/api/realms": { items: [{ id: 7, name: "Home" }] },
  ...over,
});

test("Settings offers known worlds and presets by name and saves the choice", async () => {
  const s = load({ routes: settingsRoutes() });
  s.ctx.window.dispatchEvent(new CustomEvent("launcher:presets", { detail: [{ name: "mining" }, { name: "pvp" }] }));
  await settle();
  const options = (id) => s.get(id).children.map((o) => [o.value, o.textContent]);
  assert.deepEqual(options("ap-target"), [["", "a world"], ["realm:7", "Home"], ["server:play.example.net:19132", "main"]]);
  assert.deepEqual(options("ap-preset"), [["", "a preset"], ["mining", "mining"], ["pvp", "pvp"]]);
  assert.match(s.get("settings-autopresets").textContent, /^Homeloads mining/, "a saved world reads by its name, not its id");

  s.submit("autopreset-form");
  assert.deepEqual([s.posts, s.toasts], [[], [["Choose a world and a preset first.", true]]]);
  s.get("ap-target").value = "server:play.example.net:19132";
  s.get("ap-preset").value = "pvp";
  s.submit("autopreset-form");
  await settle();
  assert.deepEqual(s.posts, [["/api/config/settings", { auto_presets: { "realm:7": "mining", "server:play.example.net:19132": "pvp" } }]]);
  assert.deepEqual(s.toasts.at(-1), ["pvp now loads when you join main", false]);
});

test("Settings still lists servers when signed out, and says why it could not load or save", async () => {
  const out = load({ routes: settingsRoutes({ "/api/realms": new Error("Sign in again.") }) });
  await settle();
  assert.deepEqual(out.get("ap-target").children.map((o) => o.textContent), ["a world", "Home", "main"]);
  assert.equal(out.get("settings-msg").textContent, "");
  assert.equal(out.get("ap-add").disabled, true);
  assert.equal(out.get("ap-add").title, "Save a preset in Modules first.");

  const down = load({ routes: settingsRoutes({ "/api/config/settings": new Error("Proxy offline.") }) });
  await settle();
  assert.equal(down.get("settings-msg").textContent, "Proxy offline.", "a failed load must not look like empty settings");
});

test("chat and friend buttons say why they are off outside a game", async () => {
  const s = load({ section: "sec-chat", routes: { "/api/players": { active: false } } });
  s.get("social-mute-btn").title = "Hide this player's chat on your side only";
  await settle();
  for (const id of ["chat-send", "social-friend-btn", "social-mute-btn"]) assert.deepEqual([s.get(id).disabled, s.get(id).title], [true, "Join a game first."], id);
  s.ctx.request = async () => ({ active: true });
  s.get("refresh-players").click();
  await settle();
  assert.deepEqual([s.get("social-mute-btn").disabled, s.get("social-mute-btn").title], [false, "Hide this player's chat on your side only"]);
});

test("setting a key for a picked action clears the choice, a refused one keeps it", async () => {
  let refuse = "";
  const s = load({ section: "sec-binds", routes: { "/api/binds": (body) => (refuse && body ? new Error(refuse) : { keys: body ? { [body.key]: body.action } : {}, supported: true }) } });
  await settle();
  const press = async (code) => {
    s.get("bind-overlay-combo").focus();
    s.ctx.document.dispatchEvent(Object.assign(new Event("keydown"), { key: code, code, stopPropagation() {}, preventDefault() {} }));
    await settle();
  };
  s.get("bind-action").value = ".pos";
  s.submit("bind-form");
  await press("F4");
  assert.deepEqual(s.posts.at(-1), ["/api/binds", { action: ".pos", key: "F4" }]);
  assert.deepEqual([s.get("bind-overlay").hidden, s.get("bind-action").value], [true, ""]);
  refuse = "That key is taken by the game.";
  s.get("bind-action").value = ".death";
  s.submit("bind-form");
  await press("F5");
  assert.deepEqual([s.get("bind-overlay").hidden, s.get("bind-action").value], [false, ".death"]);
});

test("Keys names every action, never the line behind it", async () => {
  const s = load({ section: "binds-section", routes: {
    "/api/binds": { keys: { F12: ".panic", F6: "fly", F8: ".wp select home" }, sneak_double_tap: ".rescue", supported: true },
    "/api/macros": { macros: [{ name: "dig" }] },
  } });
  s.ctx.window.dispatchEvent(new CustomEvent("launcher:presets", { detail: [{ name: "pvp" }] }));
  await settle();
  const names = s.get("binds-list").all().filter((n) => n.classList.contains("name")).map((n) => n.textContent);
  assert.deepEqual(names, ["Fly", "Panic", "Wp select home"]);
  for (const id of ["bind-sneak", "bind-action"]) {
    const options = s.get(id).all().filter((n) => n.tag === "option");
    assert.equal(new Set(options.map((o) => o.value)).size, options.length, "nothing is listed twice");
    assert.ok(options.every((o) => !o.textContent.startsWith(".")), id);
    for (const line of ["fly", ".macro run dig", ".preset load pvp", ".mark look"]) assert.ok(options.some((o) => o.value === line), `${id} offers ${line}`);
  }
  assert.equal(s.get("bind-sneak").value, ".rescue");
  assert.equal(s.get("bind-action").value, "");
});

test("a sneak action that has no button stays chosen", async () => {
  const s = load({ section: "binds-section", routes: { "/api/binds": { keys: {}, sneak_double_tap: ".wp select home", supported: true } } });
  await settle();
  const chosen = s.get("bind-sneak").all().filter((o) => o.selected);
  assert.deepEqual(chosen.map((o) => [o.value, o.textContent]), [[".wp select home", "Wp select home"]]);
});

test("Chat says why its controls are off without a game, and names the player on every button", async () => {
  const players = (active) => ({
    active, online: active ? [{ name: "Ana", online: true }] : [], friends: ["Cy"], muted: ["Bob"],
    players: [{ name: "Dee", last_seen: new Date(Date.now() - 3 * 3600e3).toISOString() }],
  });
  const buttons = (s) => ["online-list", "friends-mutes-bar", "seen-list"].flatMap((id) => s.get(id).all().filter((n) => n.tag === "button"));

  const off = load({ section: "sec-chat", routes: { "/api/players": players(false) } });
  await settle();
  assert.equal(buttons(off).length, 4);
  for (const b of [...buttons(off), off.get("chat-input"), off.get("chat-send")]) {
    assert.deepEqual([b.disabled, b.title], [true, "Join a game first."], b.getAttribute("aria-label"));
  }
  assert.match(off.get("seen-list").textContent, /Dee3 h ago/);

  const on = load({ section: "sec-chat", routes: { "/api/players": players(true) } });
  await settle();
  assert.deepEqual(buttons(on).map((b) => [b.disabled, b.getAttribute("aria-label")]), [
    [false, "Add friend Ana"], [false, "Mute Ana"], [false, "Remove friend Cy"], [false, "Unmute Bob"], [false, "Friend Dee"], [false, "Mute Dee"],
  ]);
  assert.equal(on.get("chat-input").title, "");

  // The player is never in the list, so a count of 0 would read as if they were not there themselves.
  for (const [names, want] of [[[], "No one else online"], [["Ana"], "1 other online"], [["Ana", "Ed", "Flo"], "3 others online"]]) {
    const s = load({ section: "sec-chat", routes: { "/api/players": { ...players(true), online: names.map((name) => ({ name, online: true })) } } });
    await settle();
    assert.equal(s.get("players-line").textContent, want);
  }
  assert.equal(off.get("players-line").textContent, "not in game");
});

const profiles = (over = {}) => ({ current: "realm:7", items: [{ id: "realm:7" }, { id: "server:play.example.net:19132" }], ...over });

test("World tools copy is hidden until there is another world to copy from", async () => {
  for (const answer of [profiles({ items: [{ id: "realm:7" }] }), { current: "realm:7", items: [] }, new Error("not found")]) {
    const s = load({ routes: settingsRoutes({ "/api/world-profiles": answer }) });
    await settle();
    assert.equal(s.get("world-copy").hidden, true);
  }
  const s = load({ routes: settingsRoutes({ "/api/world-profiles": profiles() }) });
  await settle();
  assert.equal(s.get("world-copy").hidden, false);
  assert.deepEqual(s.get("world-copy-from").children.map((o) => o.value), ["", "server:play.example.net:19132"]);
  assert.equal(s.get("world-copy-btn").disabled, false);

  const nowhere = load({ routes: settingsRoutes({ "/api/world-profiles": profiles({ current: "" }) }) });
  await settle();
  assert.deepEqual([nowhere.get("world-copy-btn").disabled, nowhere.get("world-copy-btn").title], [true, "Pick a world on Home first."]);
});

test("copying world tools needs two presses and says when it applies later", async () => {
  let applied = false;
  const s = load({ routes: settingsRoutes({ "/api/world-profiles": (body) => (body ? { applied } : profiles()) }) });
  await settle();
  s.submit("world-copy-form");
  await settle();
  assert.equal(s.get("world-copy-msg").textContent, "Choose a world to copy from.");
  s.get("world-copy-from").value = "server:play.example.net:19132";
  s.submit("world-copy-form");
  await settle();
  assert.deepEqual(s.posts, [], "the first press only arms it");
  assert.match(s.get("world-copy-btn").textContent, /Click again to replace/);
  s.submit("world-copy-form");
  await settle();
  assert.deepEqual(s.posts, [["/api/world-profiles", { action: "copy", from: "server:play.example.net:19132" }]]);
  assert.equal(s.get("world-copy-msg").textContent, "They are used the next time you join.");
  assert.deepEqual(s.toasts.at(-1), ["Copied the world tools", false]);
});

test("Logs start over when the proxy restarted and counts from one again", async () => {
  let run = [{ level: "INFO", message: "old run" }], seq = 90;
  const asked = [];
  const answer = (since) => { asked.push(since); return { entries: since < seq ? run : [], last_seq: seq }; };
  const s = load({ section: "sec-logs", routes: { "/api/logs?since=0": () => answer(0), "/api/logs?since=90": () => answer(90) } });
  const show = async () => { s.ctx.window.dispatchEvent(new CustomEvent("launcher:view", { detail: "system" })); await settle(); };
  await show();
  assert.match(s.get("log-viewport").textContent, /old run/);
  run = [{ level: "ERROR", message: "new failure" }]; seq = 2;
  asked.length = 0;
  await show();
  assert.deepEqual(asked, [90, 0]);
  assert.match(s.get("log-viewport").textContent, /new failure/);
});
