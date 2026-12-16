// Home: state at a glance. Not in game: the Join card (Realms, failing checks only, one primary
// button). In game: vitals, hotbar, Running strip, Quick row (pinned modules and jobs, control
// pads), Visibility bar, minimap, Activity feed and inventory. No configuration forms live here.
(() => {
  const connect = byId("connect");
  const cockpit = byId("cockpit");
  const quickPlay = byId("quick-play");
  const DIM = { 0: "overworld", 1: "nether", 2: "end" };
  let inGame = null;
  let lastHp = null;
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
    button.dataset.action = state.action;
    button.classList.toggle("is-busy", state.pulse);
  }

  function renderQuickPlay(h) {
    const realm = quickPlayRealm(realmData);
    const state = joinState(h, realm);
    quickPlay.hidden = !realm || inGame || state.action === "open-hacks";
    updatePlayButton(quickPlay, state);
    quickPlay.title = state.label;
  }

  function joinRealm(realm) {
    if (realm) launch("/api/realm/play", { id: realm.id }, "play", "Opening Minecraft for " + realm.name + "…");
  }

  function realmRow(realm) {
    const li = el("li");
    li.append(el("span", "name", realm.name));
    li.append(el("span", "muted small", realm.expired ? "expired" : (realm.state || "").toLowerCase()));
    if (realm.id === realmData.active_id) li.append(el("span", "muted small", "· selected"));
    const end = el("span", "end");
    const b = el("button", "btn sm" + (realm.id === realmData.active_id ? " primary" : ""), "Play");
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
    const doctor = connect.querySelector(".doctor");
    if (!h) {
      doctor.hidden = true;
      byId("realm-list").replaceChildren(el("li", "muted", "The proxy is not running. Start proxy.exe (or scripts\\start.ps1); this page reconnects by itself."));
      return;
    }
    doctor.hidden = false;
    byId("realm-list").replaceChildren(...(realmData.items.length ? realmData.items.map(realmRow) : [el("li", "muted", realmData.error || (realmData.loaded ? "No Realms on this account. Local worlds are below." : "Loading Realms…"))]));
    // Sign-in and Realm checks are only "unknown" because nobody joined yet: that is not a fault.
    const checks = (Array.isArray(h.checks) ? h.checks : []).filter((c) => !((c.id === "signin" || c.id === "upstream") && c.state === "unknown"));
    if (typeof renderConnectionDoctor === "function") renderConnectionDoctor({ ...h, checks });
    const empty = byId("doctor-empty");
    if (checks.length && !failingChecks({ checks }).length) {
      empty.hidden = false;
      empty.textContent = `All ${checks.length} checks OK. Sign-in and Realm are checked when you join.`;
    }
  }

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
      }) : [el("li", "muted", "No shared local saves. In Minecraft choose Play → Worlds first.")]));
    } catch (e) { wl.replaceChildren(el("li", "muted", "Local worlds: " + e.message)); }
    try {
      const t = await request("/api/targets");
      tl.replaceChildren(...(t.items || []).map((x) => {
        const li = el("li");
        li.append(el("span", "name", x.name), el("span", "muted small", x.realm || ""));
        if (x.name === t.active) li.append(el("span", "muted small", "· active target"));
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

  // The primary button is the only Repair on this card: it reads "Fix bridge first" when needed.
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
  function vital(k, value, cls) {
    const s = el("span", "vital" + (cls ? " " + cls : ""));
    s.append(el("span", "k", k), el("b", "", value));
    return s;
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
    const hp = Math.round(Number(s.health) || 0);
    if (lastHp !== null && hp < lastHp) {
      vitals.classList.remove("flash-hurt");
      void vitals.offsetWidth;
      vitals.classList.add("flash-hurt");
    }
    lastHp = hp;
    const dim = DIM[s.dimension] || "overworld";
    const dimTag = el("span", "dim-tag", dim[0].toUpperCase() + dim.slice(1));
    dimTag.dataset.dim = dim;
    const xyz = `${Math.floor(s.x)} ${Math.floor(s.y)} ${Math.floor(s.z)}`;
    const pos = vital("XYZ", xyz, "pos");
    pos.title = "Click to copy";
    pos.style.cursor = "copy";
    pos.addEventListener("click", () => navigator.clipboard?.writeText(xyz).then(() => toast("Copied position")));
    vitals.replaceChildren(
      vital("HP", hp + "/20", vitalLevel(hp)),
      vital("Food", Math.round(Number(s.hunger) || 0) + "/20", vitalLevel(s.hunger)),
      pos,
      dimTag,
      vital("Facing", compass(s.yaw)),
      ...(s.dead ? [el("span", "err", "DEAD")] : []),
      ...(s.on_ground === false ? [el("span", "muted small", "airborne")] : []),
    );

    const items = Array.isArray(s.items) ? s.items : [];
    const bySlot = new Map(items.map((it) => [it.slot, it]));
    const bar = [];
    for (let i = 0; i < 9; i++) {
      const it = bySlot.get(i);
      const span = el("span", (i === s.held_slot ? "held" : "") + (it ? "" : " empty"), it ? `${i + 1} ${itemLabel(it.name)}${it.count > 1 ? " ×" + it.count : ""}` : String(i + 1));
      if (!it) span.title = "Slot " + (i + 1) + " is empty";
      bar.push(span);
    }
    byId("hotbar").replaceChildren(...bar);
    byId("inv-count").textContent = `(${items.length} stacks)`;
    if (byId("inv-fold").open) {
      byId("inv-list").replaceChildren(...items.map((it) => el("li", it.slot === s.held_slot ? "held" : "", `${it.slot < 9 ? "H" + (it.slot + 1) : "#" + it.slot} ${itemLabel(it.name)} ×${it.count}`)));
    }
  }
  byId("inv-fold").addEventListener("toggle", () => { const s = window.liveState(); if (s) renderLive({ in_game: true, state: s }); });

  // ================= Running strip =================
  function renderRunning() {
    const jobs = runningJobs(health);
    byId("running-line").hidden = !jobs.length;
    byId("running").replaceChildren(...jobs.map((j) => {
      const chip = el("span", "chip on run-chip");
      const open = el("button", "ib", "● " + j.label);
      open.type = "button";
      open.style.width = "auto";
      open.title = jobById(j.id)?.panel ? "Open " + j.label + " in Jobs" : j.label + " is running";
      open.disabled = !jobById(j.id)?.panel;
      open.addEventListener("click", () => window.showJob?.(j.id));
      chip.append(open);
      if (j.stop) {
        const stop = el("button", "btn sm danger", "Stop");
        stop.type = "button";
        stop.setAttribute("aria-label", "Stop " + j.label);
        stop.addEventListener("click", () => runCommand(j.stop, { toast: "Stopping " + j.label }));
        chip.append(stop);
      }
      return chip;
    }));
  }

  // ================= Quick row: pinned modules + pinned jobs, then control pads =================
  function jobPins() {
    const saved = store.get("launcher.jobPins", null);
    return Array.isArray(saved) ? saved : DEFAULT_JOB_PINS;
  }

  function moduleChip(m) {
    const on = m.state === "On";
    const b = el("button", "chip" + (on ? " on" : ""));
    b.type = "button";
    b.setAttribute("aria-pressed", String(on));
    b.title = (on ? "Turn off " : "Turn on ") + m.name;
    b.append(document.createTextNode(m.name));
    const key = window.bindKeyFor?.(m.hack_id);
    if (key) b.append(el("span", "k", key));
    b.disabled = !(m.state === "On" || m.state === "Off") || (m.transient && !inGame);
    if (b.disabled) b.title = m.transient && !inGame ? m.name + " needs an active game." : m.name + " can't be changed right now.";
    b.addEventListener("click", () => window.toggleModule?.(m.hack_id, !on));
    return b;
  }

  function worldChip(m) {
    const t = worldToggle(m);
    const b = el("button", "chip" + (t.on ? " on" : ""), m.name);
    b.type = "button";
    b.setAttribute("aria-pressed", String(t.on));
    b.title = (t.on ? "Turn off " : "Turn on ") + m.name;
    b.disabled = !inGame || m.available === false;
    b.addEventListener("click", () => runCommand(t.command));
    return b;
  }

  function jobChip(j, hacks) {
    const chip = el("span", "chip job-chip" + (j.running ? " on" : ""));
    chip.append(el("span", "", (j.running ? "● " : "") + j.label));
    const start = jobStartCommand(j.id, hacks);
    if (j.running) {
      const stop = el("button", "ib", "■");
      stop.type = "button";
      stop.title = "Stop " + j.label;
      stop.setAttribute("aria-label", "Stop " + j.label);
      stop.addEventListener("click", () => runCommand(j.stop, { toast: "Stopping " + j.label }));
      chip.append(stop);
    } else if (start) {
      const go = el("button", "ib", "▶");
      go.type = "button";
      go.title = "Start " + j.label + " with its last settings";
      go.setAttribute("aria-label", "Start " + j.label);
      go.disabled = !inGame;
      go.addEventListener("click", () => runCommand(start, { toast: "Starting " + j.label }));
      chip.append(go);
    }
    const open = el("button", "ib", "⚙");
    open.type = "button";
    open.title = "Open " + j.label + " in Jobs";
    open.setAttribute("aria-label", "Open " + j.label + " in Jobs");
    open.addEventListener("click", () => window.showJob?.(j.id));
    chip.append(open);
    return chip;
  }

  function nudgeButtons() {
    return ["left:◀", "forward:▲", "back:▼", "right:▶"].map((pair) => {
      const [dir, label] = pair.split(":");
      const b = el("button", "btn sm", label);
      b.type = "button";
      b.title = "Nudge " + dir + " 3 blocks";
      b.setAttribute("aria-label", "Nudge " + dir);
      b.addEventListener("click", () => runCommand(`.nudge ${dir} 3`));
      return b;
    });
  }

  function cmdButton(label, line, title, cls = "btn sm") {
    const b = el("button", cls, label);
    b.type = "button";
    b.dataset.cmd = line;
    if (title) b.title = title;
    return b;
  }

  function pad(label, buttons) {
    const row = el("div", "line pad");
    for (const b of buttons) b.disabled = !inGame;
    row.append(el("span", "lbl", label), ...buttons);
    return row;
  }
  function renderPads(pins, running) {
    const pads = [];
    if (pins.includes("move")) pads.push(pad("Move", [...nudgeButtons(), cmdButton("Stop", ".goto stop", "Stop walking", "btn sm danger")]));
    if (pins.includes("cut") || running.includes("cut")) {
      pads.push(pad("Packet Cut", [
        cmdButton("Arm", ".cut 0", "Drop upstream after the next inventory move"),
        cmdButton("Now", ".cut now", "Cut upstream immediately"),
        cmdButton("DropCut", ".dropcut", "Drop held stack and cut"),
        cmdButton("Disarm", ".cut off", "Disarm packet cut", "btn sm danger"),
      ]));
    }
    byId("quick-pads").replaceChildren(...pads);
  }

  function renderQuick(data) {
    const items = (Array.isArray(data?.items) ? data.items : modulesCacheSafe()?.items) || [];
    const hacks = items.filter((m) => m.hack_id);
    const savedPins = store.get("launcher.pins", null);
    const pins = Array.isArray(savedPins) ? savedPins : DEFAULT_STARTER_PINS;
    const running = Array.isArray(health?.running_jobs) ? health.running_jobs : [];
    const jp = jobPins();
    const mods = quickChips(hacks, pins).filter((m) => moduleKind(m) === "switch");
    const world = pins.filter((p) => String(p).startsWith("w:")).map((p) => items.find((m) => m.id === p.slice(2))).filter((m) => worldToggle(m));
    const jobs = jobChips(jp, running).filter((j) => j.id !== "move" && j.id !== "cut");
    const box = byId("quick-chips");
    if (!mods.length && !world.length && !jobs.length) box.replaceChildren(el("span", "muted small", "Nothing pinned. Use ☆ in Modules or Jobs to keep things here."));
    else box.replaceChildren(...mods.map(moduleChip), ...world.map(worldChip), ...jobs.map((j) => jobChip(j, hacks)));
    renderPads(jp, running);
    renderVisibility(items);
  }

  // ================= Visibility bar =================
  function renderVisibility(items) {
    const xray = items.find((m) => m.id === "xray");
    const mode = xrayMode(xray?.state);
    for (const b of document.querySelectorAll("[data-xray]")) {
      b.setAttribute("aria-pressed", String(b.dataset.xray === mode));
      b.disabled = !inGame;
    }
    const xrayPreset = byId("xray-preset");
    xrayPreset.disabled = !inGame;
    const st = String(xray?.state || "").toLowerCase();
    if (document.activeElement !== xrayPreset) {
      if (st.includes("overworld")) xrayPreset.value = "overworld";
      else if (st.includes("nether")) xrayPreset.value = "nether";
      else if (st.includes("all")) xrayPreset.value = "all";
    }
    const xraySearch = byId("xray-search");
    xraySearch.disabled = !inGame;
    const mSearch = String(xray?.state || "").match(/Search:\s*([^,)]+)/i);
    if (document.activeElement !== xraySearch) xraySearch.value = mSearch ? mSearch[1].trim() : "";
    byId("xray-search-clear").hidden = !mSearch;
    const hud = items.find((m) => m.id === "hud");
    byId("hud-btn").setAttribute("aria-pressed", String(hud?.state === "On"));
    byId("hud-btn").disabled = !inGame || hud?.available === false;
    for (const id of ["profile-save", "profile-apply"]) byId(id).disabled = !inGame;
  }
  byId("xray-preset").addEventListener("change", (e) => runCommand(".xray " + e.target.value));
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
      const diff = presetDiff(p, hacksCache);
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
  const clock = (t) => (t ? new Date(t) : new Date()).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
  function addFeedLine(text, cls, time, extra) {
    const li = el("li", cls || "");
    li.append(el("span", "t", clock(time)));
    if (extra) li.append(extra);
    li.append(el("span", "", text));
    const atBottom = feed.scrollHeight - feed.scrollTop - feed.clientHeight < 30;
    feed.append(li);
    while (feed.children.length > 200) feed.firstElementChild.remove();
    if (atBottom) feed.scrollTop = feed.scrollHeight;
  }
  function renderAlerts() {
    const now = Date.now();
    for (let i = alerts.length - 1; i >= 0; i--) if (now - alerts[i].at > 90000) alerts.splice(i, 1);
    byId("alerts").replaceChildren(...alerts.slice(-3).map((a) => {
      const d = el("div", "alert" + (now - a.at < 1500 ? " is-new" : ""));
      d.dataset.level = a.level;
      d.append(el("span", "a-time", new Date(a.at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })), el("span", "a-text", a.text));
      const x = el("button", "ib", "×");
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
      addFeedLine(line.text, level === "err" ? "bad" : level, line.time);
      const t = new Date(line.time).getTime();
      if (level && !first && Date.now() - t < 60000) alerts.push({ text: line.text, level, at: t || Date.now() });
    }
    renderAlerts();
  });
  onChat((entries) => {
    if (!showChat) return;
    for (const e of entries) addFeedLine((e.muted ? "[muted] " : "") + (e.message || ""), "chat" + (e.muted ? " muted" : ""), e.time, e.sender ? el("span", "who", (e.friend ? "★ " : "") + e.sender + ":") : null);
    if (isViewVisible("home")) window.markChatRead?.();
  });
  setInterval(renderAlerts, 15000);
  window.addEventListener("launcher:sent", (e) => addFeedLine("> " + e.detail, "me"));
  byId("feed-clear").addEventListener("click", () => feed.replaceChildren());
  function syncChatChip() {
    chatChip.setAttribute("aria-pressed", String(showChat));
    chatChip.classList.toggle("on", showChat);
  }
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
    connect.hidden = game;
    cockpit.hidden = !game;
    if (!game) { loadRealms(); lastHp = null; }
    renderQuick();
    window.dispatchEvent(new CustomEvent("launcher:map-dock"));
  }
  function modulesCacheSafe() { try { return modulesCache; } catch { return null; } }

  onHealth((h) => {
    health = h;
    setMode(inGameFromHealth(h));
    if (inGame) { renderQuickPlay(h); renderRunning(); renderQuick(); }
    else renderJoin(h);
  });
  onModules(renderQuick);
  onLive(renderLive);
  for (const ev of ["launcher:binds", "launcher:pins", "launcher:jobpins"]) window.addEventListener(ev, renderQuick);
  window.addEventListener("launcher:view", (e) => { if (e.detail === "home") { window.pullChat?.(true); if (showChat && inGame) window.markChatRead?.(); } });
})();
