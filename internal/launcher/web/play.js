// Play: the in-game cockpit (vitals, quick toggles, X-ray, tasks, minimap, proxy messages)
// and, when not in game, the Join card (Realms, failing checks only, Play / Repair).
(() => {
  const connect = byId("connect");
  const cockpit = byId("cockpit");
  const quickPlay = byId("quick-play");
  const DIM = { 0: "overworld", 1: "nether", 2: "end" };
  let inGame = null;
  let lastLive = null;
  let lastHp = null;

  // ================= Join card =================
  let realmData = { items: [], active_id: 0, loaded: false };
  let launching = "";

  function joinState(health, realm) {
    return playButtonState({ health, realm, busy: Boolean(launching), action: launching });
  }

  function updatePlayButton(button, state) {
    button.textContent = state.label;
    button.disabled = state.disabled;
    button.dataset.action = state.action;
    button.classList.toggle("is-busy", state.pulse);
  }

  function renderQuickPlay(health) {
    const realm = quickPlayRealm(realmData);
    const state = joinState(health, realm);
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
    b.addEventListener("click", () => joinRealm(realm));
    end.append(b);
    li.append(end);
    return li;
  }

  function renderJoin(health) {
    const realm = quickPlayRealm(realmData) || realmData.items.find((r) => r.id === realmData.active_id);
    const st = joinState(health, realm);
    updatePlayButton(byId("current-play"), st);
    renderQuickPlay(health);
    const failing = failingChecks(health);
    const bridgeBad = failing.some((c) => ["adb", "tcp", "udp"].includes(c.id));
    // The primary button already says "Fix bridge first" in that case; don't show the same action twice.
    byId("repair-bridge").hidden = !bridgeBad || st.action === "repair";
    const doctor = connect.querySelector(".doctor");
    if (!health) {
      doctor.hidden = true;
      byId("realm-list").replaceChildren(el("li", "muted", "The proxy is not running. Start proxy.exe (or scripts\\start.ps1); this page reconnects by itself."));
      return;
    }
    doctor.hidden = false;
    byId("realm-list").replaceChildren(...(realmData.items.length ? realmData.items.map(realmRow) : [el("li", "muted", realmData.error || (realmData.loaded ? "No Realms on this account. Local worlds are below." : "Loading Realms…"))]));
    // Sign-in and Realm checks are only "unknown" because nobody joined yet: that is not a fault.
    const checks = (Array.isArray(health.checks) ? health.checks : []).filter((c) => !((c.id === "signin" || c.id === "upstream") && c.state === "unknown"));
    if (typeof renderConnectionDoctor === "function") renderConnectionDoctor({ ...health, checks });
    const empty = byId("doctor-empty");
    if (checks.length && !failingChecks({ checks }).length) {
      empty.hidden = false;
      empty.textContent = `All ${checks.length} checks OK. Sign-in and Realm are checked when you join.`;
    }
  }

  async function loadRealms() {
    try { realmData = await request("/api/realms"); realmData.error = ""; realmData.loaded = true; }
    catch (e) { realmData = { items: [], active_id: 0, error: e.message, loaded: true }; }
    renderJoin(window.lastHealthForPlay);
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
    renderJoin(window.lastHealthForPlay);
    toast(pending);
    request(path, payload)
      .then((r) => toast(r.message || "Done."))
      .catch((e) => toast(e.message, { error: true }))
      .finally(() => { launching = ""; loadRealms(); });
  }

  function handlePlayClick(e) {
    const a = e.currentTarget.dataset.action;
    if (a === "play") joinRealm(quickPlayRealm(realmData));
    else if (a === "repair") window.repairBridge(e.currentTarget);
    else if (a === "open-hacks") showView("mods");
  }
  byId("current-play").addEventListener("click", handlePlayClick);
  quickPlay.addEventListener("click", handlePlayClick);
  byId("repair-bridge").addEventListener("click", (e) => window.repairBridge(e.currentTarget));
  byId("open-game").addEventListener("click", () => launch("/api/minecraft/open", {}, "open", "Opening Minecraft…"));
  byId("refresh-realms").addEventListener("click", () => { loadRealms(); loadWorlds(); });
  byId("worlds-fold").addEventListener("toggle", (e) => { if (e.target.open) loadWorlds(); });

  // ================= Cockpit =================
  function vital(k, value, cls) {
    const s = el("span", "vital" + (cls ? " " + cls : ""));
    s.append(el("span", "k", k), el("b", "", value));
    return s;
  }

  function renderLive(data) {
    const vitals = byId("vitals");
    if (!data || !data.in_game || !data.state) {
      vitals.replaceChildren(el("span", "muted", data?.reason || "Waiting for player state…"));
      byId("hotbar").replaceChildren();
      return;
    }
    const s = data.state;
    lastLive = s;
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
    const pos = vital("XYZ", `${Math.floor(s.x)} ${Math.floor(s.y)} ${Math.floor(s.z)}`, "pos");
    pos.title = "Click to copy";
    pos.style.cursor = "copy";
    pos.addEventListener("click", () => navigator.clipboard?.writeText(`${Math.floor(s.x)} ${Math.floor(s.y)} ${Math.floor(s.z)}`).then(() => toast("Copied position")));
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
      byId("inv-list").replaceChildren(...items.map((it) => {
        const li = el("li", it.slot === s.held_slot ? "held" : "", `${it.slot < 9 ? "H" + (it.slot + 1) : "#" + it.slot} ${itemLabel(it.name)} ×${it.count}`);
        return li;
      }));
    }

    setTask("task-miner", "miner-line", s.miner);
    byId("area-line").textContent = String(s.area || "").trim() || "None selected";
    byId("task-area").classList.toggle("running", Boolean(s.area_active));
    byId("place-line").textContent = String(s.placer || "").trim() || "None selected";
    byId("task-place").classList.toggle("running", Boolean(s.placer_active));
    setTask("task-tunnel", "tunnel-line", s.tunnel);
    setTask("task-move", "move-line", s.moving);
    setTask("task-cut", "cut-line", s.cut);
  }

  function setTask(rowId, lineId, text) {
    const t = String(text || "").trim();
    byId(lineId).textContent = t || (rowId === "task-move" ? "" : rowId === "task-cut" ? "Off" : "Idle");
    byId(rowId).classList.toggle("running", Boolean(t) && !/^(idle|off)\b/i.test(t));
  }

  // ---- proxy messages + alerts ----
  let feedSeq = 0;
  const alerts = [];
  function addFeedLine(text, cls, time) {
    const list = byId("feed");
    const li = el("li", cls || "");
    li.append(el("span", "t", (time ? new Date(time) : new Date()).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" })), el("span", "", text));
    const atBottom = list.scrollHeight - list.scrollTop - list.clientHeight < 30;
    list.append(li);
    while (list.children.length > 200) list.firstElementChild.remove();
    if (atBottom) list.scrollTop = list.scrollHeight;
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
  async function pollFeed() {
    try {
      const data = await request("/api/feed?after=" + feedSeq);
      for (const line of data.lines || []) {
        const first = feedSeq === 0;
        feedSeq = Math.max(feedSeq, line.seq || 0);
        const level = feedLevel(line.text);
        addFeedLine(line.text, level === "err" ? "bad" : level, line.time);
        const t = new Date(line.time).getTime();
        if (level && !first && Date.now() - t < 60000) alerts.push({ text: line.text, level, at: t || Date.now() });
      }
      renderAlerts();
    } catch { /* outage shown by top bar */ }
  }
  window.addEventListener("launcher:sent", (e) => addFeedLine("> " + e.detail, "me"));
  byId("feed-clear").addEventListener("click", () => byId("feed").replaceChildren());

  // ---- quick chips, X-ray, HUD, presets ----
  function renderQuick(data) {
    const items = data.items || [];
    const hacks = items.filter((m) => m.hack_id);
    const savedPins = store.get("launcher.pins", null);
    const pins = Array.isArray(savedPins) ? savedPins : (typeof DEFAULT_STARTER_PINS !== "undefined" ? DEFAULT_STARTER_PINS : []);
    const chips = quickChips(hacks, pins);
    const box = byId("quick-chips");
    if (!chips.length) {
      box.replaceChildren(el("span", "muted small", "Nothing on. Star modules in Mods to keep them here."));
    } else {
      box.replaceChildren(...chips.map((m) => {
        const on = m.state === "On";
        const b = el("button", "chip" + (on ? " on" : ""));
        b.type = "button";
        b.setAttribute("aria-pressed", String(on));
        b.title = (on ? "Turn off " : "Turn on ") + m.name;
        b.append(document.createTextNode(m.name));
        const key = window.bindKeyFor?.(m.hack_id);
        if (key) b.append(el("span", "k", key));
        b.disabled = !(m.state === "On" || m.state === "Off") || (m.transient && !inGame);
        b.addEventListener("click", () => window.toggleModule?.(m.hack_id, !on));
        return b;
      }));
    }
    const xray = items.find((m) => m.id === "xray");
    const mode = xrayMode(xray?.state);
    for (const b of document.querySelectorAll("[data-xray]")) {
      b.setAttribute("aria-pressed", String(b.dataset.xray === mode));
      b.disabled = !inGame;
    }
    const xrayPreset = byId("xray-preset");
    if (xrayPreset) {
      xrayPreset.disabled = !inGame;
      const st = String(xray?.state || "").toLowerCase();
      if (document.activeElement !== xrayPreset) {
        if (st.includes("overworld")) xrayPreset.value = "overworld";
        else if (st.includes("nether")) xrayPreset.value = "nether";
        else if (st.includes("all")) xrayPreset.value = "all";
      }
    }
    const xraySearch = byId("xray-search");
    const xraySearchClear = byId("xray-search-clear");
    if (xraySearch) {
      xraySearch.disabled = !inGame;
      const mSearch = String(xray?.state || "").match(/Search:\s*([^,)]+)/i);
      if (document.activeElement !== xraySearch) xraySearch.value = mSearch ? mSearch[1].trim() : "";
      if (xraySearchClear) xraySearchClear.hidden = !mSearch;
    }
    const hud = items.find((m) => m.id === "hud");
    byId("hud-btn").setAttribute("aria-pressed", String(hud?.state === "On"));
    byId("hud-btn").disabled = !inGame || hud?.available === false;
    const miner = hacks.find((m) => m.hack_id === "diamondminer");
    const move = miner?.settings?.move;
    const sel = byId("miner-move");
    if (move && document.activeElement !== sel) sel.value = move;
    const minerUnsafe = byId("miner-unsafe");
    if (minerUnsafe && miner?.settings?.unsafe !== undefined && document.activeElement !== minerUnsafe) {
      minerUnsafe.checked = miner.settings.unsafe === "true";
    }
    const areaMode = miner?.settings?.areaMode;
    const areaSel = byId("area-mode");
    if (areaMode && document.activeElement !== areaSel) areaSel.value = areaMode;
    const areaUnsafe = byId("area-unsafe");
    if (areaUnsafe && miner?.settings?.areaUnsafe !== undefined && document.activeElement !== areaUnsafe) {
      areaUnsafe.checked = miner.settings.areaUnsafe === "true";
    }
    const tunnelMod = hacks.find((m) => m.hack_id === "autotunnel");
    const tunnelMode = byId("tunnel-mode");
    const tMode = tunnelMod?.settings?.mode;
    if (tunnelMode && tMode && document.activeElement !== tunnelMode) tunnelMode.value = tMode;
    const tunnelDir = byId("tunnel-dir");
    const tDir = tunnelMod?.settings?.direction;
    if (tunnelDir && tDir && document.activeElement !== tunnelDir) tunnelDir.value = tDir;
    const tunnelLen = byId("tunnel-len");
    const tLen = tunnelMod?.settings?.length;
    if (tunnelLen && tLen !== undefined && document.activeElement !== tunnelLen) tunnelLen.value = tLen === "0" ? "" : tLen;
    const tunnelQuit = byId("tunnel-quit");
    const quitOnStop = tunnelMod?.settings?.quit_on_stop;
    if (tunnelQuit && quitOnStop !== undefined && document.activeElement !== tunnelQuit) tunnelQuit.checked = quitOnStop === "true";
    const tunnelFood = byId("tunnel-food");
    const foodReserve = tunnelMod?.settings?.food_reserve;
    if (tunnelFood && foodReserve !== undefined && document.activeElement !== tunnelFood) tunnelFood.value = foodReserve;
    const placer = hacks.find((m) => m.hack_id === "autoplacer");
    const placeMode = placer?.settings?.mode;
    const placeSel = byId("place-mode");
    if (placeMode && document.activeElement !== placeSel) placeSel.value = placeMode;
  }

  let presets = [];
  async function loadPresets() {
    try { presets = (await request("/api/presets")).details || []; } catch { presets = []; }
    renderPresetQuick();
  }
  function renderPresetQuick() {
    const box = byId("preset-quick");
    byId("preset-group").hidden = !presets.length;
    if (!presets.length) { box.replaceChildren(); return; }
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

  // ---- tasks ----
  byId("xray-preset")?.addEventListener("change", (e) => runCommand(".xray " + e.target.value));
  byId("xray-search-form")?.addEventListener("submit", (e) => {
    e.preventDefault();
    const q = byId("xray-search").value.trim();
    runCommand(q ? ".xray search " + q : ".xray search");
  });
  byId("xray-search-clear")?.addEventListener("click", () => {
    byId("xray-search").value = "";
    runCommand(".xray search");
  });
  byId("miner-move").addEventListener("change", (e) => runCommand(".set diamondminer move " + e.target.value));
  byId("miner-unsafe")?.addEventListener("change", (e) => runCommand(".miner unsafe " + (e.target.checked ? "on" : "off")));
  byId("area-mode").addEventListener("change", (e) => runCommand(".miner area mode " + e.target.value));
  byId("area-unsafe").addEventListener("change", (e) => runCommand(".miner area unsafe " + (e.target.checked ? "on" : "off")));
  byId("area-start").addEventListener("click", () => runCommand(".miner area start " + (byId("area-mode").value || "top")));
  byId("place-mode").addEventListener("change", (e) => runCommand(".place mode " + e.target.value));
  byId("place-wall-btn")?.addEventListener("click", () => {
    const l = Math.max(1, Math.min(500, Math.floor(Number(byId("place-wall-len").value) || 16)));
    const h = Math.max(1, Math.min(256, Math.floor(Number(byId("place-wall-h").value) || 4)));
    runCommand(`.place wall ${l} ${h}`);
  });
  byId("place-floor-btn")?.addEventListener("click", () => {
    const w = Math.max(1, Math.min(256, Math.floor(Number(byId("place-floor-w").value) || 16)));
    const l = Math.max(1, Math.min(256, Math.floor(Number(byId("place-floor-len").value) || 16)));
    runCommand(`.place floor ${w} ${l}`);
  });
  function applyPlaceBlock() {
    const b = byId("place-block").value.trim() || "held";
    runCommand(".place block " + b);
  }
  byId("place-block-btn")?.addEventListener("click", applyPlaceBlock);
  byId("place-block")?.addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); applyPlaceBlock(); } });
  byId("place-start").addEventListener("click", () => runCommand(".place start " + (byId("place-mode").value || "bottom")));
  byId("tunnel-mode")?.addEventListener("change", (e) => runCommand(".set autotunnel mode " + e.target.value));
  byId("tunnel-dir")?.addEventListener("change", (e) => runCommand(".set autotunnel direction " + e.target.value));
  byId("tunnel-quit").addEventListener("change", (e) => runCommand(".set autotunnel quit_on_stop " + (e.target.checked ? "on" : "off")));
  byId("tunnel-food").addEventListener("change", (e) => {
    const v = Math.max(0, Math.min(64, Math.floor(Number(e.target.value) || 0)));
    e.target.value = String(v);
    runCommand(".set autotunnel food_reserve " + v);
  });
  byId("tunnel-start").addEventListener("click", () => {
    const dir = byId("tunnel-dir").value || "facing";
    const len = Math.max(0, Math.floor(Number(byId("tunnel-len").value) || 0));
    const mode = byId("tunnel-mode").value === "debris" ? "debris" : "regular";
    runCommand(`.autotunnel start ${mode} ${dir} ${len}`);
  });
  byId("cut-arm")?.addEventListener("click", () => {
    const ms = Math.max(0, Math.min(5000, Math.floor(Number(byId("cut-ms").value) || 0)));
    runCommand(".cut " + ms);
  });
  byId("cut-idle")?.addEventListener("click", () => {
    const sec = Math.max(1, Math.min(60, Math.floor(Number(byId("cut-idle-sec").value) || 12)));
    runCommand(".cut idle " + sec);
  });
  byId("goto-form").addEventListener("submit", (e) => {
    e.preventDefault();
    const [x, y, z] = ["goto-x", "goto-y", "goto-z"].map((id) => byId(id).value.trim());
    if (!x || !z) { toast("Enter at least X and Z.", { error: true }); return; }
    runCommand(`.goto ${x} ${y || Math.floor(lastLive?.y ?? 64)} ${z}`);
  });
  byId("goto-here").addEventListener("click", () => {
    if (!lastLive) return;
    byId("goto-x").value = Math.floor(lastLive.x);
    byId("goto-y").value = Math.floor(lastLive.y + 0.001);
    byId("goto-z").value = Math.floor(lastLive.z);
  });
  cockpit.addEventListener("click", (e) => {
    const b = e.target.closest("button[data-nudge]");
    if (b) runCommand(`.nudge ${b.dataset.nudge} ${Math.max(1, Math.floor(Number(byId("nudge-blocks").value) || 1))}`);
  });
  byId("inv-fold").addEventListener("toggle", () => { if (lastLive) renderLive({ in_game: true, state: lastLive }); });

  // ================= mode switching + polling =================
  function setMode(game) {
    if (game === inGame) return;
    inGame = game;
    connect.hidden = game;
    cockpit.hidden = !game;
    if (!game) { loadRealms(); lastHp = null; }
    if (modulesCacheSafe()) renderQuick(modulesCacheSafe());
    window.dispatchEvent(new CustomEvent("launcher:map-dock"));
  }
  function modulesCacheSafe() { try { return modulesCache; } catch { return null; } }

  onHealth((health) => {
    window.lastHealthForPlay = health;
    setMode(inGameFromHealth(health));
    if (inGame) renderQuickPlay(health);
    else renderJoin(health);
  });
  onModules(renderQuick);
  window.addEventListener("launcher:binds", () => { const d = modulesCacheSafe(); if (d) renderQuick(d); });
  window.addEventListener("launcher:pins", () => { const d = modulesCacheSafe(); if (d) renderQuick(d); });

  async function tick() {
    if (!inGame || document.hidden || !isViewVisible("play")) return;
    try { renderLive(await request("/api/live")); } catch { /* top bar shows outage */ }
  }
  setInterval(tick, 1000);
  setInterval(pollFeed, 1500);
  setInterval(() => { if (isViewVisible("play")) loadPresets(); }, 15000);
  window.addEventListener("launcher:view", () => { tick(); });
  pollFeed();
  loadPresets();
})();
