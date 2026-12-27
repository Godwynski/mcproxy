// Home: state at a glance. Not in game: the Join card (one primary button, the steps to a connection,
// Realms, the last session). In game: where you are, Jobs (pinned and running, one list), Switches
// (pinned modules), X-ray, Activity, minimap and inventory. Hearts and food are in the HUD (hud.js).
// No configuration forms live here.
(() => {
  const connect = byId("connect");
  const cockpit = byId("cockpit");
  const quickPlay = byId("quick-play");
  const DIM = { 0: "overworld", 1: "nether", 2: "end" };
  let inGame = null;
  let health = null;

  // ================= Join card =================
  let realmData = { items: [], active_id: 0, loaded: false };
  let launching = "";

  function joinState(h, realm) {
    return playButtonState({ health: h, realm, busy: Boolean(launching), action: launching });
  }

  function updatePlayButton(button, state) {
    button.textContent = state.label;
    button.disabled = state.disabled;
    button.title = state.disabled ? state.why || "One moment." : "";
    button.dataset.action = state.action;
    button.classList.toggle("is-busy", state.pulse);
  }

  function renderQuickPlay(h) {
    const realm = quickPlayRealm(realmData);
    const state = joinState(h, realm);
    quickPlay.hidden = !realm || inGame || isViewVisible("home") || state.action === "open-hacks";
    updatePlayButton(quickPlay, state);
    quickPlay.title ||= state.label;
  }

  function joinRealm(realm) {
    if (realm) launch("/api/realm/play", { id: realm.id }, "play", "Opening Minecraft for " + realm.name + "…");
  }

  function realmRow(realm) {
    const li = el("li");
    const state = realm.expired ? "EXPIRED" : realm.state || "";
    const tag = el("span", "realm-state", state[0] ? state[0] + state.slice(1).toLowerCase() : "");
    tag.dataset.open = String(state === "OPEN");
    li.append(el("span", "name", realm.name), tag);
    const end = el("span", "end");
    const b = el("button", "btn sm", "Play");
    b.type = "button";
    b.disabled = Boolean(launching) || realm.expired || realm.state === "CLOSED";
    if (b.disabled) b.title = realm.expired ? "This Realm subscription has expired." : realm.state === "CLOSED" ? "The Realm owner has closed this Realm." : "Already joining…";
    b.addEventListener("click", () => joinRealm(realm));
    end.append(b);
    li.append(end);
    return li;
  }

  function renderJoin(h) {
    const realm = quickPlayRealm(realmData) || realmData.items.find((r) => r.id === realmData.active_id);
    updatePlayButton(byId("current-play"), joinState(h, realm));
    renderQuickPlay(h);
    renderChecks(byId("join-faults"), h, true);
    renderRoute(h);
    const fold = byId("worlds-fold"); // what it says is out of date without the proxy
    if (h && fold.hidden && fold.open) loadWorlds();
    fold.hidden = !h;
    if (!h) {
      rebuild(byId("realm-list"), "offline", () => [el("li", "muted", "The proxy is not running. Start proxy.exe (or scripts\\start.ps1); this page reconnects by itself.")]);
      return;
    }
    rebuild(byId("realm-list"), [realmData, launching], () => (realmData.items.length ? realmData.items.map(realmRow) : [el("li", "muted", realmData.error || (realmData.loaded ? "No Realms on this account. Local worlds are below." : "Loading Realms…"))]));
  }

  // The steps between this PC and the world, joined by a line that is filled as far as it works.
  function renderRoute(h) {
    const route = byId("join-route");
    route.hidden = !h;
    if (!h) return;
    const steps = routeSteps(h);
    rebuild(route, steps, () => steps.map((s) => {
      const li = el("li", "stop s-" + s.state);
      li.title = s.detail;
      li.append(el("i", "ic sm ic-" + s.icon), el("span", "", s.label), el("span", "sr-only", s.word));
      return li;
    }));
  }

  // How the last session went, until the next one starts.
  function renderLastSession() {
    const s = store.get("launcher.lastSession", null);
    const box = byId("last-session");
    box.hidden = !s || !(s.ms > 60000);
    if (!box.hidden) box.textContent = `Last time you played ${spanText(s.ms)}${s.world ? " on " + s.world : ""}${s.runs ? ` and finished ${s.runs} job${s.runs === 1 ? "" : "s"}` : ""}.`;
  }
  window.addEventListener("launcher:session", renderLastSession);
  renderLastSession();

  async function loadRealms() {
    try { realmData = await request("/api/realms"); realmData.error = ""; realmData.loaded = true; }
    catch (e) { realmData = { items: [], active_id: 0, error: e.message, loaded: true }; }
    renderJoin(health);
  }
  async function loadWorlds() {
    const wl = byId("world-list");
    const tl = byId("target-list");
    try {
      const worlds = await request("/api/worlds");
      wl.replaceChildren(...(worlds.length ? worlds.map((w) => {
        const li = el("li");
        li.append(el("span", "name", w.name));
        const b = el("button", "btn sm", "Play");
        b.type = "button";
        b.addEventListener("click", () => launch("/api/world/play", { id: w.id }, "play", "Opening " + w.name + "…"));
        const end = el("span", "end"); end.append(b); li.append(end);
        return li;
      }) : [el("li", "muted", "No shared local saves. Open a world in Minecraft first, then it shows up here.")]));
    } catch (e) { wl.replaceChildren(el("li", "muted", "Local worlds: " + e.message)); }
    try {
      const t = await request("/api/targets");
      tl.replaceChildren(...(t.items || []).map((x) => {
        const li = el("li");
        li.append(el("span", "name", x.name), el("span", "muted small", x.realm || ""));
        if (x.name === t.active) li.append(el("span", "muted small", "in use"));
        return li;
      }));
    } catch { tl.replaceChildren(); }
  }

  function launch(path, payload, kind, pending) {
    if (launching) return;
    launching = kind;
    renderJoin(health);
    toast(pending);
    request(path, payload)
      .then((r) => toast(r.message || "Done."))
      .catch((e) => toast(e.message, { error: true }))
      .finally(() => { launching = ""; loadRealms(); });
  }

  // The primary button is the only Repair on this card: it reads "Start MuMu" when that comes first.
  function handlePlayClick(e) {
    const a = e.currentTarget.dataset.action;
    if (a === "play") joinRealm(quickPlayRealm(realmData));
    else if (a === "repair") window.repairBridge(e.currentTarget);
    else if (a === "open-hacks") showView("modules");
  }
  byId("current-play").addEventListener("click", handlePlayClick);
  quickPlay.addEventListener("click", handlePlayClick);
  byId("open-game").addEventListener("click", () => launch("/api/minecraft/open", {}, "open", "Opening Minecraft…"));
  byId("refresh-realms").addEventListener("click", () => { loadRealms(); loadWorlds(); });
  byId("worlds-fold").addEventListener("toggle", (e) => { if (e.target.open) loadWorlds(); });

  // ================= vitals, hotbar, inventory =================
  // One item as a slot: name, count, and how worn it is once that matters.
  function itemSlot(it, cls, corner, title) {
    const slot = el("span", "slot" + cls + (it ? "" : " empty"));
    slot.append(el("small", "", corner), el("span", "", it ? itemLabel(it.name) : ""));
    if (it?.count > 1) slot.append(el("b", "", it.count));
    const left = wearLeft(it);
    if (left !== null && left < 100) {
      const wear = el("i", "wear" + (left <= 10 ? " low" : ""));
      wear.style.width = left + "%";
      slot.append(wear);
    }
    slot.title = title + (left === null ? "" : `, ${left}% left`);
    return slot;
  }

  function renderLive(data) {
    if (!isViewVisible("home")) return;
    const vitals = byId("vitals");
    if (!data || !data.in_game || !data.state) {
      vitals.replaceChildren(el("span", "muted", data?.reason || "Waiting for player state…"));
      byId("hotbar").replaceChildren();
      return;
    }
    const s = data.state;
    const dim = DIM[s.dimension] || "overworld";
    const dimTag = el("span", "dim-tag", dim[0].toUpperCase() + dim.slice(1));
    dimTag.dataset.dim = dim;
    const at = [["x", s.x], ["y", standY(s.y)], ["z", s.z]].map(([axis, v]) => [axis, Math.floor(v)]);
    // Keep the button itself between polls, so a click or keyboard focus is never lost.
    let pos = vitals.querySelector(".pos");
    if (!pos) {
      pos = el("button", "pos");
      pos.type = "button";
      pos.title = "Copy position";
      pos.addEventListener("click", () => navigator.clipboard?.writeText(pos.dataset.xyz).then(() => toast("Copied " + pos.dataset.xyz), () => toast("Copy failed", { error: true })));
      const loc = el("div", "loc");
      loc.append(pos, el("div", "where"));
      vitals.replaceChildren(loc);
    }
    pos.dataset.xyz = at.map(([, v]) => v).join(" ");
    pos.replaceChildren(...at.map(([axis, v]) => {
      const part = el("span", "axis");
      part.append(el("small", "", axis), el("b", "", v));
      return part;
    }));
    vitals.querySelector(".where").replaceChildren(
      dimTag,
      el("span", "", "Facing " + compass(s.yaw)),
      ...(s.on_ground === false ? [el("span", "muted", "In the air")] : []),
      ...(s.dead ? [el("span", "err", "You died")] : []),
    );

    const items = Array.isArray(s.items) ? s.items : [];
    const bySlot = new Map(items.map((it) => [it.slot, it]));
    const bar = [];
    for (let i = 0; i < 9; i++) {
      const it = bySlot.get(i);
      bar.push(itemSlot(it, i === s.held_slot ? " held" : "", i + 1, it ? `Slot ${i + 1}: ${itemLabel(it.name)}, ${it.count}` : `Slot ${i + 1} is empty`));
    }
    byId("hotbar").replaceChildren(...bar);
    const gear = [...(bySlot.has(s.held_slot) ? [["Hand", bySlot.get(s.held_slot)]] : []), ...wornItems(s)];
    byId("worn").replaceChildren(...gear.map(([where, it]) => itemSlot(it, "", where, where + ": " + itemLabel(it.name))));
    const held = bySlot.get(s.held_slot);
    byId("inv-count").textContent = `${items.length} ${items.length === 1 ? "stack" : "stacks"}` + (held ? `, holding ${itemLabel(held.name)}` : "");
    renderRunStatus(s);
    if (byId("inv-fold").open) {
      byId("inv-list").replaceChildren(...items.map((it) => el("li", it.slot === s.held_slot ? "held" : "", `${itemLabel(it.name)} ×${it.count}`)));
    }
  }
  byId("inv-fold").addEventListener("toggle", () => { const s = window.liveState(); if (s) renderLive({ in_game: true, state: s }); });

  // Polls land every couple of seconds. Replacing a button between mouse down and mouse up swallows
  // the click, so a box is rebuilt only when what it shows changed, and keeps keyboard focus.
  function rebuild(box, state, build) {
    const sig = JSON.stringify(state);
    if (box.dataset.sig === sig) return;
    box.dataset.sig = sig;
    const key = box.contains?.(document.activeElement) ? document.activeElement.dataset.key : "";
    box.replaceChildren(...build());
    if (key) box.querySelector(`[data-key="${CSS.escape(key)}"]`)?.focus();
  }

  // ================= Jobs: pinned first in a fixed order, then anything else that is running =================
  function jobPins() {
    const saved = store.get("launcher.jobPins", null);
    return Array.isArray(saved) ? saved : DEFAULT_JOB_PINS;
  }

  function rowButton(j, label, line, title, cls = "") {
    const b = el("button", "btn sm" + cls, label);
    b.type = "button";
    b.dataset.key = j.id + " " + line;
    b.title = title;
    b.disabled = !inGame;
    b.addEventListener("click", () => runCommand(line));
    return b;
  }

  // Extra buttons for the two jobs you steer by hand.
  function jobPad(j) {
    if (j.id === "move" && !j.running) {
      return ["left", "forward", "back", "right"].map((dir) => {
        const b = rowButton(j, "", `.nudge ${dir} 3`, `Nudge ${dir} 3 blocks`, " icon-btn");
        b.setAttribute("aria-label", "Nudge " + dir);
        b.append(el("i", "ic sm ic-" + dir));
        return b;
      });
    }
    if (j.id === "cut") return [rowButton(j, "Cut now", ".cut now", "Cut upstream immediately"), rowButton(j, "Drop and cut", ".dropcut", "Drop the held stack and cut")];
    return [];
  }

  function jobRow(j, start) {
    const row = el("li", "job-row" + (j.running ? " on" : ""));
    row.dataset.job = j.id;
    const open = el("button", "job-open");
    open.type = "button";
    open.dataset.key = "open-" + j.id;
    open.title = j.panel ? "Open " + j.label + " in Jobs" : j.label + " is running";
    open.disabled = !j.panel;
    open.addEventListener("click", () => window.showJob?.(j.id));
    const text = el("span", "job-text");
    text.append(el("span", "job-name", j.label), el("span", "run-status"));
    open.append(iconWell(j.icon), text);
    const act = el("span", "job-act");
    act.append(...jobPad(j));
    const stop = j.running;
    const line = stop ? j.stop : start;
    if (line) {
      const verb = j.id === "cut" ? (stop ? "Disarm" : "Arm") : stop ? "Stop" : "Start";
      const b = el("button", "btn sm" + (j.running ? " danger" : ""), verb);
      b.type = "button";
      b.dataset.key = "act-" + j.id;
      b.setAttribute("aria-label", verb + " " + j.label);
      b.title = stop ? verb + " " + j.label : !inGame ? "Join a game first." : j.id === "cut" ? "Cut after the next inventory move" : "Start " + j.label + " with its last settings";
      b.disabled = !inGame;
      b.addEventListener("click", () => runCommand(line, { toast: (stop ? "Stopping " : "Starting ") + j.label }));
      act.append(b);
    }
    row.append(open, act);
    return row;
  }

  function renderJobs(hacks) {
    const jobs = homeJobs(jobPins(), health).map((j) => [j, j.id === "cut" ? ".cut 0" : jobStartCommand(j.id, hacks)]);
    byId("home-jobs").hidden = !jobs.length;
    rebuild(byId("running"), [inGame, jobs.map(([j, start]) => [j.id, j.running, start])], () => jobs.map(([j, start]) => jobRow(j, start)));
    renderRunStatus(window.liveState?.());
  }
  function renderRunStatus(state) {
    const running = runningJobs(health).map((j) => j.id);
    for (const row of byId("running").children) {
      const id = row.dataset.job;
      row.querySelector(".run-status").textContent = running.includes(id) ? jobStatus(id, state) || "Running" : "";
    }
  }

  // ================= Switches: pinned modules, then whatever else is on =================
  function tile(m, on, usable, click) {
    const look = moduleLook(m);
    const b = el("button", "tile" + (on ? " on" : ""));
    b.type = "button";
    b.setAttribute("aria-pressed", String(on));
    b.dataset.key = m.hack_id || m.id;
    b.title = usable ? (on ? "Turn off " : "Turn on ") + look.name : m.transient && !inGame ? look.name + " needs an active game." : look.name + " can't be changed right now.";
    b.disabled = !usable;
    b.append(iconWell(look.icon), el("span", "tile-name", look.name));
    const key = window.bindKeyFor?.(m.hack_id || m.command);
    if (key) b.append(el("kbd", "", key));
    b.addEventListener("click", click);
    return b;
  }
  function moduleTile(m) {
    const on = m.state === "On";
    return tile(m, on, (on || m.state === "Off") && (inGame || !m.transient), () => window.toggleModule?.(m.hack_id, !on));
  }
  function worldTile(m) {
    const { on } = worldToggle(m);
    return tile(m, on, m.available !== false, () => window.toggleModule?.(m.id, !on));
  }

  function renderQuick(data) {
    const items = (Array.isArray(data?.items) ? data.items : modulesCacheSafe()?.items) || [];
    const hacks = items.filter((m) => m.hack_id);
    const savedPins = store.get("launcher.pins", null);
    const pins = Array.isArray(savedPins) ? savedPins : DEFAULT_STARTER_PINS;
    const mods = quickChips(hacks, pins).filter((m) => moduleKind(m) === "switch");
    const world = pins.filter((p) => String(p).startsWith("w:")).map((p) => items.find((m) => m.id === p.slice(2))).filter((m) => worldToggle(m));
    const shown = [...mods, ...world].map((m) => [m.id, m.state, m.available, window.bindKeyFor?.(m.hack_id || m.command)]);
    rebuild(byId("quick-chips"), [inGame, shown],
      () => (shown.length ? [...mods.map(moduleTile), ...world.map(worldTile)] : [el("p", "muted small", "Nothing pinned yet. Open a module's settings and choose Pin to Home.")]));
    renderJobs(hacks);
    renderVisibility(items);
  }

  // ================= X-ray =================
  function renderVisibility(items) {
    const xray = items.find((m) => m.id === "xray");
    const mode = xrayMode(xray);
    for (const b of document.querySelectorAll("[data-xray]")) {
      b.setAttribute("aria-pressed", String(b.dataset.xray === mode));
      b.disabled = !inGame;
    }
    const xraySearch = byId("xray-search");
    xraySearch.disabled = !inGame;
    const block = xray?.controls?.find((c) => c.id === "search")?.value || "";
    if (document.activeElement !== xraySearch) xraySearch.value = block;
    byId("xray-search-clear").hidden = !block;
  }
  byId("xray-custom").addEventListener("click", () => window.focusModule?.("xray"));
  byId("xray-search-form").addEventListener("submit", (e) => {
    e.preventDefault();
    const q = byId("xray-search").value.trim();
    runCommand(q ? ".xray search " + q : ".xray search");
  });
  byId("xray-search-clear").addEventListener("click", () => {
    byId("xray-search").value = "";
    runCommand(".xray search");
  });

  // Presets: Modules owns the one /api/presets fetch and broadcasts the list.
  let presets = [];
  function renderPresetQuick() {
    const box = byId("preset-quick");
    byId("preset-group").hidden = !presets.length;
    box.replaceChildren(...presets.slice(0, 6).map((p) => {
      const diff = presetDiff(p, hacksCache, modulesCacheSafe()?.items);
      const b = el("button", "btn sm", p.name);
      b.type = "button";
      b.title = `Load ${p.name}: turns on ${diff.turnOn.length}, off ${diff.turnOff.length}` +
        (diff.turnOn.length ? "\nOn: " + diff.turnOn.join(", ") : "") + (diff.turnOff.length ? "\nOff: " + diff.turnOff.join(", ") : "");
      b.addEventListener("click", () => window.loadPreset?.(p.name));
      return b;
    }));
  }
  window.addEventListener("launcher:presets", (e) => { presets = e.detail || []; renderPresetQuick(); });

  // ================= Activity: proxy messages, job events, chat; urgent alerts pinned on top =================
  const feed = byId("feed");
  const chatChip = byId("feed-chat");
  let showChat = store.get("ui.feedChat", true) !== false;
  const alerts = [];
  function renderAlerts() {
    const now = Date.now();
    for (let i = alerts.length - 1; i >= 0; i--) if (now - alerts[i].at > 90000) alerts.splice(i, 1);
    byId("alerts").replaceChildren(...alerts.slice(-3).map((a) => {
      const d = el("div", "alert" + (now - a.at < 1500 ? " is-new" : ""));
      d.dataset.level = a.level;
      d.append(el("span", "a-time", new Date(a.at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })), el("span", "a-text", a.text));
      const x = el("button", "ib ic-x");
      x.type = "button";
      x.setAttribute("aria-label", "Dismiss alert");
      x.addEventListener("click", () => { alerts.splice(alerts.indexOf(a), 1); renderAlerts(); });
      d.append(x);
      return d;
    }));
  }
  onFeed((lines, first) => {
    for (const line of lines) {
      const level = feedLevel(line.text);
      addLine(feed, { text: line.text, cls: level === "err" ? "bad" : level, time: line.time });
      const t = new Date(line.time).getTime();
      if (level && !first && Date.now() - t < 60000) alerts.push({ text: line.text, level, at: t || Date.now() });
    }
    renderAlerts();
  });
  onChat((entries) => {
    if (!showChat) return;
    for (const e of entries) addLine(feed, { ...chatLine(e), cls: "chat" + (e.muted ? " muted" : "") });
    if (isViewVisible("home")) window.markChatRead?.();
  });
  setInterval(renderAlerts, 15000);
  byId("feed-clear").addEventListener("click", () => feed.replaceChildren());
  function syncChatChip() {
    chatChip.setAttribute("aria-pressed", String(showChat));
    chatChip.classList.toggle("on", showChat);
    const form = byId("home-chat-form");
    if (form) form.hidden = !showChat;
  }
  byId("home-chat-form")?.addEventListener("submit", async (e) => {
    e.preventDefault();
    const input = byId("home-chat-input");
    const btn = byId("home-chat-send");
    const message = input?.value.trim();
    if (!message || !inGame) return;
    if (btn) btn.disabled = true;
    try {
      await request("/api/chat/send", { message });
      input.value = "";
      window.pullChat?.(true);
    } catch (err) {
      toast(err.message, { error: true });
    } finally {
      if (btn) btn.disabled = !inGame;
    }
  });
  chatChip.addEventListener("click", () => {
    showChat = !showChat;
    store.set("ui.feedChat", showChat);
    syncChatChip();
    if (showChat) window.pullChat?.(true);
  });
  syncChatChip();
  const prevWanted = window.chatWanted;
  window.chatWanted = () => (showChat && inGame && isViewVisible("home")) || prevWanted();

  // ================= mode switching =================
  function setMode(game) {
    if (game === inGame) return;
    inGame = game;
    byId("home-wait").hidden = true;
    connect.hidden = game;
    cockpit.hidden = !game;
    if (!game) loadRealms();
    renderQuick();
    window.dispatchEvent(new CustomEvent("launcher:map-dock"));
  }
  function modulesCacheSafe() { try { return modulesCache; } catch { return null; } }

  onHealth((h) => {
    if (h && !health && realmData.error) loadRealms(); // the proxy is back
    health = h;
    setMode(inGameFromHealth(h));
    if (inGame) { renderQuickPlay(h); renderQuick(); }
    else renderJoin(h);
  });
  onModules(renderQuick);
  onLive(renderLive);
  for (const ev of ["launcher:binds", "launcher:pins", "launcher:jobpins"]) window.addEventListener(ev, renderQuick);
  window.addEventListener("launcher:map-dock", () => renderQuickPlay(health));
  window.addEventListener("launcher:view", (e) => { if (e.detail === "home") { window.pullChat?.(true); if (showChat && inGame) window.markChatRead?.(); } });
})();
