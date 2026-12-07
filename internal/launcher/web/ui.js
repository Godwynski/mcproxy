// Shared shell: requests, storage, toasts, tabs, top bar (status, command box, Panic), palette, shortcuts.
// Globals other scripts use: byId, el, request, store, toast, runCommand, showView, currentView,
// isViewVisible, hacksCache, onHealth, onModules.

const byId = (id) => document.getElementById(id);
function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined && text !== null) node.textContent = text;
  return node;
}

async function request(path, payload) {
  const response = await fetch(path, payload === undefined ? { cache: "no-store" } : {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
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
  t.append(el("span", "msg", message));
  if (opts.action) {
    const b = el("button", "btn sm" + (opts.action.primary ? " primary" : ""), opts.action.label);
    b.type = "button";
    b.addEventListener("click", () => { t.remove(); opts.action.run(); });
    t.append(b);
  }
  const x = el("button", "ib", "×");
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
const LEGACY = {
  "/": "play", "/play": "play", "/control": "play",
  "/mods": "mods", "/hacks": "mods",
  "/map": "map", "/map.html": "map",
  "/autobuild": "autobuild",
  "/more": "more", "/social": "more", "/social.html": "more", "/macros": "more", "/macros.html": "more", "/settings": "more",
};
const LEGACY_ANCHOR = { "/social": "sec-chat", "/social.html": "sec-chat", "/macros": "sec-macros", "/macros.html": "sec-macros", "/settings": "sec-settings" };
const PATHS = { play: "/", mods: "/mods", map: "/map", more: "/more", autobuild: "/autobuild" };
// Direct references: a view is briefly detached while two panes swap, and byId cannot see it then.
const viewNodes = Object.fromEntries(PANE_VIEWS.map((v) => [v, byId("view-" + v)]));
const paneEls = [...document.querySelectorAll(".pane[data-slot]")];
const dividerEls = [...document.querySelectorAll(".divider[data-after]")];
let layout = normalizeLayout(store.get("ui.layout"));
let shownViews = [];

function focusedView() { return layout.views[layout.focus]; }
function currentView() { return focusedView(); }
function isViewVisible(name) {
  const node = viewNodes[name] || byId("view-" + name);
  return Boolean(node) && node.isConnected && node.offsetParent !== null;
}

function renderLayout() {
  const slots = visibleSlots(layout, window.innerWidth);
  const before = new Set(shownViews);
  shownViews = slots.map((i) => layout.views[i]);
  paneEls.forEach((pane, i) => {
    const on = slots.includes(i);
    pane.hidden = !on;
    pane.classList.toggle("is-focus", on && slots.length > 1 && i === layout.focus);
    pane.style.flexGrow = String(layout.sizes[i]);
    const node = viewNodes[layout.views[i]];
    const body = pane.querySelector(".pane-body");
    if (on && node && node.parentElement !== body) body.replaceChildren(node);
    if (node) node.hidden = !on;
    for (const a of pane.querySelectorAll(".pane-nav a[data-view]")) {
      const v = a.dataset.view;
      if (v === layout.views[i]) a.setAttribute("aria-current", "true"); else a.removeAttribute("aria-current");
      a.classList.toggle("elsewhere", v !== layout.views[i] && shownViews.includes(v));
    }
  });
  // Views no pane shows go back to the workspace, hidden.
  for (const v of VIEWS) {
    if (shownViews.includes(v)) continue;
    const node = viewNodes[v];
    if (node) { node.hidden = true; if (node.parentElement !== byId("main")) byId("main").append(node); }
  }
  dividerEls.forEach((d, i) => { d.hidden = !(slots.length > 1 && i < slots.length - 1); });
  for (const b of document.querySelectorAll(".panes-pick [data-panes]")) b.setAttribute("aria-pressed", String(Number(b.dataset.panes) === layout.count));
  document.body.classList.toggle("map-open", shownViews.includes("map"));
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
  if (!VIEWS.includes(name)) name = "play";
  layout = openView(layout, name, window.innerWidth);
  renderLayout();
  syncURL(opts.push !== false);
  if (opts.focus) opts.focus();
}
window.showView = showView;
window.currentView = currentView;
window.isViewVisible = isViewVisible;

paneEls.forEach((pane, slot) => {
  pane.querySelector(".pane-nav").addEventListener("click", (e) => {
    const a = e.target.closest("a[data-view]");
    if (!a || e.ctrlKey || e.metaKey || e.shiftKey) return;
    e.preventDefault();
    layout = placeView(layout, slot, a.dataset.view);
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
window.addEventListener("popstate", () => showView(LEGACY[location.pathname] || "play", { push: false }));

// ---------- top bar: connection ----------
const connBtn = byId("conn");
const connText = byId("conn-text");
const stale = byId("stale");

function renderChecks(list, health, onlyFailing) {
  if (!list) return;
  const checks = Array.isArray(health?.checks) && health.checks.length ? health.checks : (health ? fallbackChecksFromStatus(health) : []);
  list.replaceChildren(...checks.filter((c) => !onlyFailing || (c.state !== "ready" && c.state !== "disabled")).map((c) => {
    const row = el("div", "s-" + mapCheckState(c.state).replace("off", "unknown"));
    const label = c.state === "ready" ? "✓ " : c.state === "problem" ? "✗ " : "… ";
    row.append(el("dt", "", label + c.label), el("dd", "", c.detail || ""));
    return row;
  }));
}

function connMeta(health) {
  if (!health) return "";
  const parts = [];
  const rc = reconnectSummary(health);
  if (rc) parts.push(rc);
  if (health.last_error) parts.push("Last error: " + health.last_error);
  const at = health.bridge?.checked_at;
  if (at && !Number.isNaN(new Date(at).getTime())) parts.push("Bridge checked " + new Date(at).toLocaleTimeString());
  return parts.join(" · ");
}

function renderConn() {
  const isStale = healthFails >= 2;
  const s = connSummary(lastHealth, { stale: isStale || (!lastHealth && healthFails > 0) });
  connBtn.dataset.state = s.state;
  connText.textContent = s.text;
  connBtn.title = "Connection details" + (lastHealth ? " · " + (lastHealth.bridge?.detail || "") : "");
  stale.hidden = !(isStale || (!lastHealth && healthFails > 0));
  byId("panic").disabled = !lastHealth || isStale;
  const pop = byId("conn-pop");
  if (!pop.hidden) {
    renderChecks(byId("conn-pop-checks"), lastHealth, false);
    byId("conn-pop-meta").textContent = connMeta(lastHealth);
  }
}

async function pollHealth() {
  try {
    let data;
    try { data = await request("/api/health"); }
    catch (e) { if (e.status === 404) data = await request("/api/status"); else throw e; }
    lastHealth = data;
    healthFails = 0;
  } catch {
    healthFails++;
    if (healthFails >= 2) lastHealth = null;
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
  if (window.hasGameSession()) { toast("Leave the game before repairing the bridge.", { error: true }); return; }
  if (button) { button.disabled = true; button.classList.add("is-busy"); }
  toast("Repairing MuMu bridge…");
  try {
    const r = await request("/api/bridge/recover", {});
    toast(r.message || "Bridge repaired.");
  } catch (e) {
    toast(e.message, { error: true });
  } finally {
    if (button) { button.disabled = false; button.classList.remove("is-busy"); }
    pollHealth();
  }
}
window.repairBridge = repairBridge;
byId("pop-repair").addEventListener("click", (e) => repairBridge(e.currentTarget));

// ---------- modules poll (shared by Play and Mods) ----------
let modulesBusy = 0;               // >0 while a toggle/setting write is in flight
window.holdModules = (fn) => { modulesBusy++; return Promise.resolve().then(fn).finally(() => { modulesBusy--; }); };
async function pollModules(force = false) {
  if (modulesBusy && !force) return;
  try { publishModules(await request("/api/modules")); }
  catch { /* health poll shows the outage */ }
}
window.refreshModules = () => pollModules(true);

onModules((data) => {
  const on = (data.items || []).filter((m) => m.hack_id && m.state === "On").length;
  const pill = byId("on-count");
  pill.textContent = on + " on";
  pill.classList.toggle("has-on", on > 0);
  for (const n of document.querySelectorAll(".pane-nav .n")) n.textContent = on ? String(on) : "";
});
byId("on-count").addEventListener("click", () => window.showModsFilter?.("on"));

// ---------- commands ----------
let cmdHistory = store.get("ui.cmdHistory", []);
if (!Array.isArray(cmdHistory)) cmdHistory = [];
let histIdx = cmdHistory.length;

function pushHistory(line) {
  if (cmdHistory[cmdHistory.length - 1] !== line) cmdHistory.push(line);
  if (cmdHistory.length > 60) cmdHistory = cmdHistory.slice(-60);
  histIdx = cmdHistory.length;
  store.set("ui.cmdHistory", cmdHistory);
}

async function runCommand(line, opts = {}) {
  line = String(line || "").trim();
  if (!line) return false;
  window.dispatchEvent(new CustomEvent("launcher:sent", { detail: line }));
  try {
    const r = await request("/api/command", { line });
    if (opts.history !== false) pushHistory(line);
    if (opts.toast) toast(opts.toast);
    setTimeout(() => pollModules(true), 250);
    return r;
  } catch (e) {
    toast(line + ": " + e.message, { error: true });
    return false;
  }
}
window.runCommand = runCommand;
window.runProxyCommand = runCommand;

// Any button with data-cmd runs that command (Play quick actions, tasks, X-ray).
document.addEventListener("click", (e) => {
  const b = e.target.closest("button[data-cmd]");
  if (b && !b.disabled) { runCommand(b.dataset.cmd); return; }
  const c = e.target.closest("code.cmd");
  if (c) { const input = byId("cmd-input"); input.value = c.textContent.trim(); input.focus(); return; }
  const copy = e.target.closest("[data-copy]");
  if (copy) {
    navigator.clipboard?.writeText(copy.dataset.copy).then(() => toast("Copied"), () => toast("Copy failed", { error: true }));
  }
});

const cmdInput = byId("cmd-input");
const cmdSuggest = byId("cmd-suggest");
let sugg = [];
let suggIdx = -1;
function closeSuggest() { cmdSuggest.hidden = true; sugg = []; suggIdx = -1; cmdInput.setAttribute("aria-expanded", "false"); }
function renderSuggest() {
  const v = cmdInput.value;
  sugg = v.trim() ? suggest(v, hacksCache) : [];
  if (!sugg.length) { closeSuggest(); return; }
  if (suggIdx >= sugg.length) suggIdx = -1;
  cmdSuggest.replaceChildren(...sugg.map((s, i) => {
    const li = el("li");
    li.setAttribute("role", "option");
    li.setAttribute("aria-selected", String(i === suggIdx));
    li.append(el("span", "s-label", s.label), el("span", "s-hint", s.hint || ""));
    li.addEventListener("mousedown", (e) => { e.preventDefault(); cmdInput.value = s.insert; closeSuggest(); cmdInput.focus(); renderSuggest(); });
    return li;
  }));
  cmdSuggest.hidden = false;
  cmdInput.setAttribute("aria-expanded", "true");
}
cmdInput.addEventListener("input", () => { suggIdx = -1; renderSuggest(); });
cmdInput.addEventListener("blur", () => setTimeout(closeSuggest, 120));
cmdInput.addEventListener("keydown", (e) => {
  if (!cmdSuggest.hidden && sugg.length) {
    if (e.key === "ArrowDown") { e.preventDefault(); suggIdx = (suggIdx + 1) % sugg.length; renderSuggest(); return; }
    if (e.key === "ArrowUp" && suggIdx >= 0) { e.preventDefault(); suggIdx--; renderSuggest(); return; }
    if (e.key === "Tab") { e.preventDefault(); cmdInput.value = sugg[Math.max(0, suggIdx)].insert; suggIdx = -1; renderSuggest(); return; }
    if (e.key === "Enter" && suggIdx >= 0) { e.preventDefault(); cmdInput.value = sugg[suggIdx].insert; suggIdx = -1; renderSuggest(); return; }
  }
  if (e.key === "Escape") { closeSuggest(); cmdInput.blur(); return; }
  if (e.key === "ArrowUp" && cmdHistory.length) { e.preventDefault(); histIdx = Math.max(0, histIdx - 1); cmdInput.value = cmdHistory[histIdx] || ""; }
  if (e.key === "ArrowDown" && cmdHistory.length) { e.preventDefault(); histIdx = Math.min(cmdHistory.length, histIdx + 1); cmdInput.value = cmdHistory[histIdx] || ""; }
});
byId("cmd-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const line = cmdInput.value.trim();
  if (!line) return;
  closeSuggest();
  cmdInput.value = "";
  const ok = await runCommand(line);
  if (!ok) cmdInput.value = line;
});

// ---------- Panic: one click, then Undo ----------
byId("panic").addEventListener("click", async (e) => {
  const btn = e.currentTarget;
  if (btn.disabled) return;
  const wereOn = hacksCache.filter((m) => m.state === "On").map((m) => ({ id: m.hack_id, name: m.name }));
  btn.disabled = true;
  try {
    await request("/api/command", { line: ".panic" });
    const msg = wereOn.length ? `Panic: ${wereOn.length} module${wereOn.length === 1 ? "" : "s"} and all macros off.` : "Panic: everything off.";
    toast(msg, wereOn.length ? { action: { label: "Undo", primary: true, run: () => undoPanic(wereOn) }, timeout: 12000 } : {});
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
  toast(failed.length ? "Still off: " + failed.join(", ") : `Restored ${mods.length} modules (macros stay stopped).`, { error: failed.length > 0 });
  pollModules(true);
}

// ---------- palette ----------
const palette = byId("palette");
const palInput = byId("palette-input");
const palList = byId("palette-list");
let palItems = [];
let palIdx = 0;
function paletteSource() {
  const items = [];
  for (const v of VIEWS) items.push({ kind: "view", label: v[0].toUpperCase() + v.slice(1), run: () => showView(v) });
  for (const m of hacksCache) {
    items.push({
      kind: m.state === "On" ? "on" : "module", label: m.name, keywords: m.hack_id + " " + (m.description || ""),
      hint: m.state === "On" ? "Enter: turn off" : "Enter: turn on",
      run: () => window.toggleModule?.(m.hack_id, m.state !== "On"),
    });
  }
  for (const line of [...cmdHistory].reverse().slice(0, 8)) items.push({ kind: "recent", label: line, run: () => runCommand(line) });
  for (const c of COMMANDS) items.push({ kind: "command", label: c.cmd + (c.args ? " " + c.args : ""), hint: c.hint, run: () => { cmdInput.value = c.cmd + (c.args ? " " : ""); cmdInput.focus(); } });
  return items;
}
function renderPalette() {
  const q = palInput.value;
  const direct = paletteCommand(q);
  palItems = paletteMatches(q, paletteSource(), 30);
  if (direct) palItems.unshift({ kind: "run", label: direct, hint: "Enter: run", run: () => runCommand(direct) });
  if (palIdx >= palItems.length) palIdx = 0;
  palList.replaceChildren(...palItems.map((it, i) => {
    const li = el("li");
    li.setAttribute("role", "option");
    li.setAttribute("aria-selected", String(i === palIdx));
    li.append(el("span", "p-kind", it.kind), el("span", "", it.label), el("span", "p-hint", it.hint || ""));
    li.addEventListener("click", () => { closePalette(); it.run(); });
    return li;
  }));
  palList.children[palIdx]?.scrollIntoView({ block: "nearest" });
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
function closePalette() { palette.hidden = true; palReturn?.focus?.(); }
byId("open-palette")?.addEventListener("click", openPalette);
palInput.addEventListener("input", () => { palIdx = 0; renderPalette(); });
palInput.addEventListener("keydown", (e) => {
  if (e.key === "ArrowDown") { e.preventDefault(); palIdx = Math.min(palItems.length - 1, palIdx + 1); renderPalette(); }
  else if (e.key === "ArrowUp") { e.preventDefault(); palIdx = Math.max(0, palIdx - 1); renderPalette(); }
  else if (e.key === "Enter") { e.preventDefault(); const it = palItems[palIdx]; closePalette(); it?.run(); }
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
  if (e.key === "/") { e.preventDefault(); showView("mods"); byId("mod-search").focus(); }
  else if (e.key === ".") { e.preventDefault(); cmdInput.focus(); cmdInput.value = "."; renderSuggest(); }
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
  renderLayout();
  syncURL(false);
  const anchor = LEGACY_ANCHOR[path];
  if (anchor) requestAnimationFrame(() => { window.showMoreSection?.(anchor); byId(anchor)?.scrollIntoView(); });
  pollHealth();
  pollModules(true);
  setInterval(pollHealth, 2000);
  setInterval(() => pollModules(false), 2500);
})();
