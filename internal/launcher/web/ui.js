// Shared shell: requests, storage, toasts, panes, the top bar (connection, Find anything), Panic, palette, shortcuts.
// Globals other scripts use: byId, el, request, store, toast, runCommand, showView, currentView,
// isViewVisible, hacksCache, onHealth, onModules, onLive, onFeed, onChat, goTo, pickOnMap.

const byId = (id) => document.getElementById(id);
const POLLS = ["/api/health", "/api/live", "/api/modules"]; // asked again soon anyway, so a hung one is given up early
async function request(path, payload) {
  const signal = typeof AbortSignal === "undefined" ? undefined : AbortSignal.timeout(POLLS.includes(path) ? 5000 : 60000);
  const response = await fetch(path, payload === undefined ? { cache: "no-store", signal } : {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
    signal,
  }).catch(() => { throw new Error("The proxy is not answering."); });
  const data = await response.json().catch(() => null);
  if (!response.ok) {
    const err = new Error((data && data.error) || "The launcher could not complete that request.");
    err.status = response.status;
    throw err;
  }
  if (data === null) throw new Error("The launcher returned an invalid response.");
  return data;
}

const store = {
  get(key, fallback = null) {
    try { const v = localStorage.getItem(key); return v === null ? fallback : JSON.parse(v); } catch { return fallback; }
  },
  set(key, value) { try { localStorage.setItem(key, JSON.stringify(value)); } catch { /* storage blocked */ } },
  clear(prefix) {
    try { for (const k of Object.keys(localStorage)) if (k.startsWith(prefix)) localStorage.removeItem(k); } catch { /* ignore */ }
  },
};

// ---------- toasts (with optional action, e.g. Undo) ----------
function toast(message, opts = {}) {
  const box = byId("toasts");
  if (!box || !message) return;
  const t = el("div", "toast");
  t.dataset.error = opts.error ? "true" : "false";
  if (opts.icon) t.append(iconWell(opts.icon));
  t.append(el("span", "msg", message));
  if (opts.action) {
    const b = el("button", "btn sm" + (opts.action.primary ? " primary" : ""), opts.action.label);
    b.type = "button";
    b.addEventListener("click", () => { t.remove(); opts.action.run(); });
    t.append(b);
  }
  const x = el("button", "ib ic-x");
  x.type = "button";
  x.setAttribute("aria-label", "Dismiss");
  x.addEventListener("click", () => t.remove());
  t.append(x);
  box.append(t);
  while (box.children.length > 4) box.firstElementChild.remove();
  setTimeout(() => t.remove(), opts.timeout ?? (opts.action ? 8000 : opts.error ? 6000 : 3000));
}
window.toast = toast;

// ---------- shared state ----------
let hacksCache = [];          // latest /api/modules items with hack_id
let modulesCache = null;      // latest full /api/modules payload
let lastHealth = null;
let healthFails = 0;
const healthListeners = [];
const moduleListeners = [];
function onHealth(fn) { healthListeners.push(fn); if (lastHealth) fn(lastHealth, healthFails >= 2); }
function onModules(fn) { moduleListeners.push(fn); if (modulesCache) fn(modulesCache); }
function publishModules(data) {
  modulesCache = data;
  hacksCache = (data.items || []).filter((m) => m.hack_id);
  for (const fn of moduleListeners) { try { fn(data); } catch (e) { console.error(e); } }
}
window.hasGameSession = () => inGameFromHealth(lastHealth);

// ---------- workspace panes ----------
// Views (sections #view-*) are moved into up to three panes; the layout lives in core.js helpers.
const VIEWS = PANE_VIEWS;
// Old URLs keep working: they open the view that now holds the feature.
const LEGACY = {
  "/": "home", "/home": "home", "/play": "home", "/control": "home",
  "/modules": "modules", "/mods": "modules", "/hacks": "modules",
  "/jobs": "jobs", "/autobuild": "jobs", "/macros": "jobs", "/macros.html": "jobs",
  "/map": "map", "/map.html": "map",
  "/system": "system", "/more": "system", "/social": "system", "/social.html": "system", "/settings": "system",
};
const LEGACY_ANCHOR = { "/social": "sec-chat", "/social.html": "sec-chat", "/settings": "sec-settings", "/autobuild": "job:build", "/macros": "job:macros", "/macros.html": "job:macros" };
const PATHS = { home: "/", modules: "/modules", jobs: "/jobs", map: "/map", system: "/system" };
// Direct references: a view is briefly detached while two panes swap, and byId cannot see it then.
const viewNodes = Object.fromEntries(PANE_VIEWS.map((v) => [v, byId("view-" + v)]));
const paneEls = [...document.querySelectorAll(".pane[data-slot]")];
const navLinks = [...document.querySelectorAll("#hot-nav a[data-view]")];
const dividerEls = [...document.querySelectorAll(".divider[data-after]")];
let layout = normalizeLayout(store.get("ui.layout"));
let shownViews = [];
const viewScroll = new Map();

function focusedView() { return layout.views[layout.focus]; }
function currentView() { return focusedView(); }
function isViewVisible(name) {
  const node = viewNodes[name] || byId("view-" + name);
  return Boolean(node) && node.isConnected && node.offsetParent !== null;
}

function renderLayout() {
  const slots = visibleSlots(layout, window.innerWidth);
  const before = new Set(shownViews);
  // Panes share one scroll box between views, so remember where each view was.
  for (const pane of paneEls) { const body = pane.querySelector(".pane-body"); if (body.firstElementChild) viewScroll.set(body.firstElementChild, body.scrollTop); }
  shownViews = slots.map((i) => layout.views[i]);
  paneEls.forEach((pane, i) => {
    const on = slots.includes(i);
    pane.hidden = !on;
    pane.classList.toggle("is-focus", on && slots.length > 1 && i === layout.focus);
    pane.style.flexGrow = String(layout.sizes[i]);
    const node = viewNodes[layout.views[i]];
    const body = pane.querySelector(".pane-body");
    const moved = Boolean(on && node && node.parentElement !== body);
    if (moved) body.replaceChildren(node);
    if (node) node.hidden = !on;
    if (moved) body.scrollTop = layout.views[i] === "home" ? 0 : viewScroll.get(node) || 0;
    pane.querySelector(".pane-view").value = layout.views[i];
  });
  // One hotbar for every pane: the held slot is the pane you last used, a mark shows what else is open.
  for (const a of navLinks) {
    const v = a.dataset.view;
    if (v === focusedView()) a.setAttribute("aria-current", "true"); else a.removeAttribute("aria-current");
    a.classList.toggle("elsewhere", v !== focusedView() && shownViews.includes(v));
  }
  // Views no pane shows go back to the workspace, hidden.
  for (const v of VIEWS) {
    if (shownViews.includes(v)) continue;
    const node = viewNodes[v];
    if (node) { node.hidden = true; if (node.parentElement !== byId("main")) byId("main").append(node); }
  }
  dividerEls.forEach((d, i) => { d.hidden = !(slots.length > 1 && i < slots.length - 1); });
  for (const b of document.querySelectorAll(".panes-pick [data-panes]")) b.setAttribute("aria-pressed", String(Number(b.dataset.panes) === layout.count));
  document.body.classList.toggle("map-open", shownViews.includes("map"));
  document.body.classList.toggle("is-split", slots.length > 1);
  document.body.dataset.tab = focusedView();
  store.set("ui.layout", layout);
  for (const v of shownViews) if (!before.has(v)) window.dispatchEvent(new CustomEvent("launcher:view", { detail: v }));
  window.dispatchEvent(new CustomEvent("launcher:map-dock"));
}

function syncURL(push) {
  const path = PATHS[focusedView()];
  if (location.pathname !== path) history[push ? "pushState" : "replaceState"]({ view: focusedView() }, "", path);
}

function showView(name, opts = {}) {
  name = viewName(name);
  if (!VIEWS.includes(name)) name = "home";
  layout = openView(layout, name, window.innerWidth);
  renderLayout();
  syncURL(opts.push !== false);
  if (opts.focus) opts.focus();
}
window.showView = showView;
window.currentView = currentView;
window.isViewVisible = isViewVisible;
window.resetLayout = () => {
  store.clear("ui.");
  layout = normalizeLayout(null);
  renderLayout();
  syncURL(false);
};

paneEls.forEach((pane, slot) => {
  // The name of a pane is a list: picking a view another pane holds swaps the two.
  pane.querySelector(".pane-view").addEventListener("change", (e) => {
    layout = placeView(layout, slot, e.target.value);
    renderLayout();
    syncURL(true);
  });
  pane.addEventListener("pointerdown", () => {
    if (layout.focus === slot) return;
    layout = { ...layout, focus: slot };
    renderLayout();
    syncURL(false);
  }, true);
});
for (const a of navLinks) {
  a.addEventListener("click", (e) => {
    if (e.ctrlKey || e.metaKey || e.shiftKey) return; // a new tab is still yours to open
    e.preventDefault();
    showView(a.dataset.view);
  });
}
for (const b of document.querySelectorAll(".panes-pick [data-panes]")) {
  b.addEventListener("click", () => { layout = setPaneCount(layout, Number(b.dataset.panes)); renderLayout(); syncURL(false); });
}
dividerEls.forEach((d) => {
  const slot = Number(d.dataset.after);
  const nudge = (px) => {
    const total = paneEls.slice(0, layout.count).reduce((n, p) => n + p.getBoundingClientRect().width, 0);
    const units = layout.sizes.slice(0, layout.count).reduce((n, v) => n + v, 0);
    if (!total) return;
    layout = { ...layout, sizes: dragSizes(layout.sizes, slot, (px / total) * units) };
    renderLayout();
  };
  d.addEventListener("pointerdown", (e) => {
    e.preventDefault();
    d.setPointerCapture(e.pointerId);
    d.classList.add("dragging");
    document.body.classList.add("dragging");
    let last = e.clientX;
    const move = (ev) => { nudge(ev.clientX - last); last = ev.clientX; };
    const up = () => {
      d.classList.remove("dragging");
      document.body.classList.remove("dragging");
      d.removeEventListener("pointermove", move);
      d.removeEventListener("pointerup", up);
      d.removeEventListener("pointercancel", up);
    };
    d.addEventListener("pointermove", move);
    d.addEventListener("pointerup", up);
    d.addEventListener("pointercancel", up);
  });
  d.addEventListener("keydown", (e) => {
    if (e.key === "ArrowLeft" || e.key === "ArrowRight") { e.preventDefault(); nudge(e.key === "ArrowLeft" ? -40 : 40); }
  });
  d.addEventListener("dblclick", () => { layout = { ...layout, sizes: [1, 1, 1] }; renderLayout(); });
});
let resizeTimer = 0;
window.addEventListener("resize", () => { clearTimeout(resizeTimer); resizeTimer = setTimeout(renderLayout, 100); });
window.addEventListener("popstate", () => showView(LEGACY[location.pathname] || "home", { push: false }));

// ---------- top bar: connection ----------
const connBtn = byId("conn");
const connText = byId("conn-text");
const stale = byId("stale");

function renderChecks(list, health, faultsOnly) {
  list.replaceChildren(...checkRows(health, faultsOnly).map((c) => {
    const row = el("div", "check s-" + c.state);
    const name = el("dt", "");
    name.append(el("i", "ic sm ic-" + c.icon), document.createTextNode(c.label));
    if (c.note) name.append(el("span", "sr-only", " (" + c.note + ")"));
    row.append(name, el("dd", "", c.detail));
    return row;
  }));
}

function connMeta(health) {
  if (!health) return "";
  const parts = [];
  const rc = reconnectSummary(health);
  if (rc) parts.push(rc);
  if (health.last_error) parts.push("Last error: " + health.last_error.replace(/\.$/, ""));
  const at = health.bridge?.checked_at;
  if (at && !Number.isNaN(new Date(at).getTime())) parts.push("MuMu checked at " + new Date(at).toLocaleTimeString());
  return parts.length ? parts.join(". ") + "." : "";
}

function renderConn() {
  const isStale = healthFails >= 2;
  const s = connSummary(lastHealth, { stale: isStale || (!lastHealth && healthFails > 0) });
  connBtn.dataset.state = s.state;
  connText.textContent = s.text;
  connBtn.title = "Connection details" + (lastHealth?.bridge?.detail ? ". " + lastHealth.bridge.detail : "");
  stale.hidden = !(isStale || (!lastHealth && healthFails > 0));
  byId("panic").disabled = !lastHealth || isStale;
  const cutBtn = byId("quick-cut");
  if (cutBtn) cutBtn.disabled = !inGameFromHealth(lastHealth);
  const pop = byId("conn-pop");
  if (!pop.hidden) {
    renderChecks(byId("conn-pop-checks"), lastHealth, false);
    byId("conn-pop-meta").textContent = connMeta(lastHealth);
  }
}

let healthBusy = false;
async function pollHealth() {
  // Notifications and sounds are for when you are not on this page, so they keep this one poll going.
  if (healthBusy || (document.hidden && !window.announcing?.())) return;
  healthBusy = true;
  try {
    let data;
    try { data = await request("/api/health"); }
    catch (e) { if (e.status === 404) data = await request("/api/status"); else throw e; }
    lastHealth = data;
    healthFails = 0;
  } catch {
    healthFails++;
    if (healthFails >= 2) lastHealth = null;
  } finally {
    healthBusy = false;
  }
  renderConn();
  for (const fn of healthListeners) { try { fn(lastHealth, healthFails >= 2); } catch (e) { console.error(e); } }
}

connBtn.addEventListener("click", () => {
  const pop = byId("conn-pop");
  pop.hidden = !pop.hidden;
  if (!pop.hidden) { renderConn(); byId("pop-close").focus(); }
});
byId("pop-close").addEventListener("click", () => { byId("conn-pop").hidden = true; connBtn.focus(); });
byId("stale-retry").addEventListener("click", pollHealth);

async function repairBridge(button) {
  if (window.hasGameSession()) { toast("Leave the game before reconnecting MuMu.", { error: true }); return; }
  if (button) { button.disabled = true; button.classList.add("is-busy"); }
  toast("Reconnecting MuMu…");
  try {
    const r = await request("/api/bridge/recover", {});
    toast(r.message || "MuMu is connected.");
  } catch (e) {
    toast(e.message, { error: true });
  } finally {
    if (button) { button.disabled = false; button.classList.remove("is-busy"); }
    pollHealth();
  }
}
window.repairBridge = repairBridge;
byId("pop-repair").addEventListener("click", (e) => repairBridge(e.currentTarget));

// ---------- modules poll (shared by Home, Modules and Jobs) ----------
let modulesBusy = 0;               // >0 while a toggle/setting write is in flight
let modulesPollBusy = false;
window.holdModules = (fn) => { modulesBusy++; return Promise.resolve().then(fn).finally(() => { modulesBusy--; }); };
async function pollModules(force = false) {
  if (modulesPollBusy || (document.hidden && !force) || (modulesBusy && !force)) return;
  modulesPollBusy = true;
  try { publishModules(await request("/api/modules")); }
  catch { /* health poll shows the outage */ }
  finally { modulesPollBusy = false; }
}
window.refreshModules = () => pollModules(true);

// ---------- nav badges: modules on, jobs running, unread chat ----------
function setBadge(selector, n) {
  for (const b of document.querySelectorAll(selector)) b.textContent = n ? String(n) : "";
}
onModules((d) => setBadge(".mods-n", onCount(d.items)));
onHealth((h) => setBadge(".jobs-n", runningJobs(h).length));

// Chat unread: the badge rides on /api/health chat_seq; reading chat (System, Chat, or Home's
// Activity with Chat on) marks it read.
let chatRead = null;
function markChatRead() {
  chatRead = Number(lastHealth?.chat_seq) || 0;
  setBadge(".chat-n", 0);
}
window.markChatRead = markChatRead;
onHealth((h) => {
  if (!h) return; // an outage is not a restart
  const latest = Number(h.chat_seq) || 0;
  if (chatRead === null || latest < chatRead) chatRead = chatRead === null ? latest : 0;
  setBadge(".chat-n", unreadCount(latest, chatRead));
});

// ---------- shared feeds: proxy messages and chat are fetched only when their counters move ----------
const feedListeners = [];
const chatListeners = [];
const liveListeners = [];
function onFeed(fn) { feedListeners.push(fn); }
function onChat(fn) { chatListeners.push(fn); }
function onLive(fn) { liveListeners.push(fn); if (lastLive) fn({ in_game: true, state: lastLive }); }
let feedAfter = 0;
let feedBusy = false;
let feedLoaded = false; // the lines from before this page opened are in
async function pullFeed(force = false) {
  if (!lastHealth || feedBusy) return;
  const latest = Number(lastHealth.feed_seq) || 0;
  if (latest < feedAfter) feedAfter = 0; // proxy restarted
  if (!force && latest <= feedAfter) { feedLoaded = true; return; }
  feedBusy = true;
  try {
    const lines = (await request("/api/feed?after=" + feedAfter)).lines || [];
    const first = !feedLoaded;
    feedLoaded = true;
    for (const l of lines) feedAfter = Math.max(feedAfter, l.seq || 0);
    if (lines.length) for (const fn of feedListeners) { try { fn(lines, first); } catch (e) { console.error(e); } }
  } catch { /* top bar shows outage */ } finally { feedBusy = false; }
}
let chatAfter = 0;
let chatBusy = false;
window.chatWanted = () => false; // Home and System replace this with "is chat on screen"
async function pullChat(force = false) {
  if (!lastHealth) return;
  const latest = Number(lastHealth.chat_seq) || 0;
  if (latest < chatAfter) chatAfter = 0;
  if (chatBusy || !window.chatWanted() || (!force && latest <= chatAfter)) return;
  chatBusy = true;
  try {
    const d = await request("/api/chat?since=" + chatAfter);
    const entries = d.entries || [];
    if (typeof d.next === "number" && d.next > chatAfter) chatAfter = d.next;
    if (entries.length) for (const fn of chatListeners) { try { fn(entries); } catch (e) { console.error(e); } }
  } catch { /* retry on the next counter change */ } finally { chatBusy = false; }
}
window.pullChat = pullChat;
onHealth(() => { pullFeed(); pullChat(); });

// Live player state: polled once a second in game; the HUD shows it in every view.
let lastLive = null;
let liveBusy = false;
async function pollLive() {
  if (liveBusy || document.hidden || !inGameFromHealth(lastHealth)) return;
  liveBusy = true;
  try {
    const d = await request("/api/live");
    if (d && d.in_game && d.state) lastLive = d.state;
    for (const fn of liveListeners) { try { fn(d); } catch (e) { console.error(e); } }
  } catch { /* top bar shows outage */ }
  finally { liveBusy = false; }
}
window.addEventListener("launcher:view", pollLive);
window.liveState = () => lastLive;

// Walk somewhere with packet movement; y defaults to the player's height.
function goTo(x, y, z) {
  const line = gotoCommand(x, y, z, lastLive ? lastLive.y + 0.001 : undefined);
  if (!line) { toast("Enter at least X and Z.", { error: true }); return; }
  runCommand(line, { toast: "Walking to " + line.slice(6) });
}
window.goTo = goTo;

// Fly somewhere with the elytra autopilot, and show the target in Jobs → Elytra flight.
function flyTo(x, z) {
  const line = eflyCommand(x, z);
  if (!line) { toast("Enter X and Z as whole numbers.", { error: true }); return; }
  const [, fx, fz] = line.split(" ");
  if (byId("efly-x")) { byId("efly-x").value = fx; byId("efly-z").value = fz; }
  runCommand(line, { toast: `Flying to ${fx} ${fz}` });
}
window.flyTo = flyTo;

// "Pick on map": remember what the next map click is for, then open the Map.
function pickOnMap(target) {
  store.set("ui.cornerTarget", target);
  showView("map");
  toast(target === "go" ? "Click the map, then choose Walk here." : target === "fly" ? "Click the map, then choose Fly here." : "Click the map, then choose Set.");
  window.dispatchEvent(new CustomEvent("launcher:pick", { detail: target }));
}
window.pickOnMap = pickOnMap;
document.addEventListener("click", (e) => {
  const b = e.target.closest("button[data-pick-map]");
  if (b) pickOnMap(b.dataset.pickMap);
});

// ---------- actions ----------
// Sends one action to the proxy. The lines come from the page's own buttons, never from typing.
async function runCommand(line, opts = {}) {
  line = String(line || "").trim();
  if (!line) return false;
  try {
    const r = await request("/api/command", { line });
    const said = replyLine(r.replies) || opts.toast; // what really happened beats what was asked for
    if (said && !opts.quiet) toast(said, { error: feedLevel(said) === "err" });
    setTimeout(() => pollModules(true), 250);
    return r;
  } catch (e) {
    toast(e.message, { error: true });
    return false;
  }
}
window.runCommand = runCommand;

// Saves one module setting. Unlike an action it also works before joining a game.
async function setOption(id, setting, value) {
  try { await request("/api/hack/set", { id, setting, value: String(value) }); }
  catch (e) { toast(e.message, { error: true }); }
  pollModules(true); // shows the stored value, or puts the old one back
}
window.setOption = setOption;

// Any button with data-cmd sends that action (Home pads, job panels, X-ray).
document.addEventListener("click", (e) => {
  const b = e.target.closest("button[data-cmd]");
  if (b && !b.disabled) { runCommand(b.dataset.cmd); return; }
  const copy = e.target.closest("[data-copy]");
  if (copy) {
    navigator.clipboard?.writeText(copy.dataset.copy).then(() => toast("Copied"), () => toast("Copy failed", { error: true }));
  }
});

// ---------- Panic: one click, then Undo ----------
byId("panic").addEventListener("click", async (e) => {
  const btn = e.currentTarget;
  if (btn.disabled) return;
  const wereOn = switchedOn(modulesCache?.items);
  const undoable = wereOn.filter((m) => !m.job); // an emergency stop must not start a job again
  btn.disabled = true;
  try {
    await request("/api/command", { line: ".panic" });
    const msg = wereOn.length ? `Panic: ${wereOn.length} module${wereOn.length === 1 ? "" : "s"} and all macros off.` : "Panic: everything off.";
    toast(msg, undoable.length ? { action: { label: "Undo", primary: true, run: () => undoPanic(undoable) }, timeout: 12000 } : {});
  } catch (err) {
    toast("Panic failed: " + err.message, { error: true });
  } finally {
    btn.disabled = false;
    pollModules(true);
  }
});
async function undoPanic(mods) {
  const failed = [];
  for (const m of mods) {
    try { await request("/api/hack/toggle", { id: m.id, on: true }); } catch { failed.push(m.name); }
  }
  toast(failed.length ? "Still off: " + failed.join(", ") : `Restored ${mods.length} module${mods.length === 1 ? "" : "s"}. Jobs and macros stay stopped.`, { error: failed.length > 0 });
  pollModules(true);
}

const quickCut = byId("quick-cut");
onHealth((h) => {
  quickCut.disabled = !inGameFromHealth(h);
  quickCut.title = quickCut.disabled ? "Join a game first." : "Drop the connection to the server now";
});

// ---------- palette ----------
const palette = byId("palette");
const palInput = byId("palette-input");
const palList = byId("palette-list");
let palItems = [];
let palIdx = 0;
const VIEW_ICONS = { home: "house", modules: "cube", jobs: "pickaxe", map: "flag", system: "gear" };
// Pasted or typed coordinates become things to do there.
function placeItems(query) {
  const p = coordsIn(query);
  if (!p) return [];
  const game = inGameFromHealth(lastHealth), at = [p.x, p.y, p.z].filter((v) => v !== null).join(" ");
  const items = [{ kind: "place", icon: "flag", label: "Save a waypoint at " + at, hint: "Enter: name it", run: () => window.newWaypointAt?.(p) }];
  if (game) items.unshift(
    { kind: "place", icon: "steps", label: "Walk to " + at, hint: "Enter: go", run: () => goTo(p.x, p.y ?? "", p.z) },
    ...(lastLive?.dimension === 1 ? [] : [{ kind: "place", icon: "elytra", label: `Fly to ${p.x} ${p.z}`, hint: "Enter: fly", run: () => flyTo(p.x, p.z) }]),
  );
  return items;
}
function paletteSource() {
  const items = [];
  for (const v of VIEWS) items.push({ kind: "view", icon: VIEW_ICONS[v], label: v[0].toUpperCase() + v.slice(1), run: () => showView(v) });
  for (const id of JOB_PANELS) items.push({ kind: "job", icon: jobById(id).icon, label: jobById(id).label, keywords: "job task " + id, run: () => window.showJob?.(id) });
  for (const m of (modulesCache?.items || [])) {
    if (moduleKind(m) !== "switch") continue;
    const on = m.hack_id ? m.state === "On" : worldToggle(m).on;
    items.push({
      kind: "module", icon: moduleLook(m).icon, on, label: m.name, keywords: [m.hack_id || m.id, m.description].join(" "),
      hint: on ? "Enter: turn off" : "Enter: turn on",
      run: () => window.toggleModule?.(m.hack_id || m.id, !on),
    });
  }
  for (const a of ACTIONS) items.push({ kind: "action", icon: "script", label: a.label, keywords: a.group, hint: "Enter: do it", run: () => runCommand(a.line) });
  return items;
}
function renderPalette() {
  const q = palInput.value;
  const all = paletteSource();
  // Before you type, what you used last comes first: you came back for it more often than not.
  const recent = q.trim() ? [] : store.get("launcher.recent", []).map((label) => all.find((it) => it.label === label)).filter(Boolean);
  palItems = [...placeItems(q), ...recent, ...paletteMatches(q, all, 30).filter((it) => !recent.includes(it))];
  if (palIdx >= palItems.length) palIdx = 0;
  palList.replaceChildren(...palItems.map((it, i) => {
    const li = el("li", it.on ? "on" : "");
    li.setAttribute("role", "option");
    li.setAttribute("aria-selected", String(i === palIdx));
    li.append(iconWell(it.icon), el("span", "sr-only", it.kind), el("span", "p-label", it.label), el("span", "p-hint", it.hint || ""));
    li.addEventListener("click", () => runPalette(it));
    return li;
  }));
  if (!palItems.length) palList.append(el("li", "muted p-none", "Nothing by that name. Try one word, like mine or eat, or paste coordinates."));
  palList.children[palIdx]?.scrollIntoView({ block: "nearest" });
}
function runPalette(it) {
  closePalette();
  if (!it) return;
  if (it.kind !== "place") store.set("launcher.recent", [it.label, ...store.get("launcher.recent", []).filter((l) => l !== it.label)].slice(0, 5));
  it.run();
}
let palReturn = null;
function openPalette() {
  palReturn = document.activeElement;
  palette.hidden = false;
  palInput.value = "";
  palIdx = 0;
  renderPalette();
  palInput.focus();
}
byId("open-palette").addEventListener("click", openPalette);
function closePalette() { palette.hidden = true; palReturn?.focus?.(); }
palInput.addEventListener("input", () => { palIdx = 0; renderPalette(); });
palInput.addEventListener("keydown", (e) => {
  if (e.key === "ArrowDown") { e.preventDefault(); palIdx = Math.min(palItems.length - 1, palIdx + 1); renderPalette(); }
  else if (e.key === "ArrowUp") { e.preventDefault(); palIdx = Math.max(0, palIdx - 1); renderPalette(); }
  else if (e.key === "Enter") { e.preventDefault(); runPalette(palItems[palIdx]); }
  else if (e.key === "Escape") { e.preventDefault(); closePalette(); }
});
palette.addEventListener("mousedown", (e) => { if (e.target === palette) closePalette(); });

// ---------- global shortcuts ----------
document.addEventListener("keydown", (e) => {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") { e.preventDefault(); palette.hidden ? openPalette() : closePalette(); return; }
  if (e.altKey && /^[1-5]$/.test(e.key)) { e.preventDefault(); showView(VIEWS[Number(e.key) - 1]); return; }
  if (e.altKey && /^[1-3]$/.test(e.code.replace(/^(Digit|Numpad)/, "")) && e.shiftKey) { e.preventDefault(); layout = setPaneCount(layout, Number(e.code.slice(-1))); renderLayout(); return; }
  if (e.key === "Escape") {
    const pop = byId("conn-pop");
    if (!pop.hidden) { pop.hidden = true; connBtn.focus(); }
    return;
  }
  const t = e.target;
  const typing = t && (t.tagName === "INPUT" || t.tagName === "TEXTAREA" || t.tagName === "SELECT" || t.isContentEditable);
  if (typing || e.ctrlKey || e.altKey || e.metaKey) return;
  if (e.key === "/") { e.preventDefault(); showView("modules"); byId("mod-search").focus(); return; }
  // The page's hotbar works like the game's. Held keys must not flicker a module on and off.
  if (/^[1-9]$/.test(e.key) && !e.shiftKey && !e.repeat && palette.hidden && byId("bind-overlay").hidden && window.pressHotbar?.(Number(e.key))) e.preventDefault();
});

// Pasting "120 64 -300" into any coordinate box fills the whole group (data-xyz names its boxes: X Y Z or X Z).
document.addEventListener("paste", (e) => {
  const group = e.target?.closest?.("[data-xyz]");
  const p = group && coordsIn(e.clipboardData?.getData("text"));
  if (!p) return;
  const boxes = group.dataset.xyz.split(" ").map((id) => byId(id) || group.querySelector(`[name="${id}"]`));
  if (!boxes.includes(e.target)) return;
  e.preventDefault();
  const values = boxes.length === 2 ? [p.x, p.z] : [p.x, p.y ?? "", p.z];
  boxes.forEach((box, i) => { box.value = values[i]; box.dispatchEvent(new Event("input", { bubbles: true })); box.dispatchEvent(new Event("change", { bubbles: true })); });
});
document.addEventListener("mousedown", (e) => {
  const pop = byId("conn-pop");
  if (!pop.hidden && !pop.contains(e.target) && !connBtn.contains(e.target)) pop.hidden = true;
});

// ---------- boot ----------
(() => {
  const path = location.pathname.replace(/\/$/, "") || "/";
  // "/" restores the saved layout; any other URL opens its view.
  if (path !== "/" && LEGACY[path]) layout = openView(layout, LEGACY[path], window.innerWidth);
  // Old deep links pick a Jobs panel or System tab; those scripts load after this one and read the choice.
  const anchor = LEGACY_ANCHOR[path];
  if (anchor && anchor.startsWith("job:")) store.set("ui.job", anchor.slice(4));
  else if (anchor) store.set("ui.systemSec", anchor);
  renderLayout();
  syncURL(false);
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) return;
    pollHealth();
    pollModules(false);
    pollLive();
  });
  pollHealth();
  pollModules(true);
  setInterval(pollHealth, 2000);
  setInterval(() => pollModules(false), 2500);
  setInterval(pollLive, 1000);
})();
