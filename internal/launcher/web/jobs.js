// Jobs: every long-running task, one panel at a time. Each panel has the same skeleton:
// target, options, one Start or Stop, the job log, then all module settings.
// Exposes: showJob, isJobVisible.
(() => {
  const strip = byId("job-strip");
  const panels = new Map(JOB_PANELS.map((id) => [id, byId("job-" + id)]));
  let current = JOB_PANELS.includes(store.get("ui.job")) ? store.get("ui.job") : "miner";
  let tunnelMode = ["debris", "regular", "3x3"].includes(store.get("ui.tunnelMode")) ? store.get("ui.tunnelMode") : "debris";
  let health = null;
  let inGame = false;
  let running = [];
  let live = null;

  // Settings already promoted to the main job panel so "More settings" never duplicates them.
  const JOB_SETTINGS_FILTER = {
    miner: { hide: ["move", "unsafe", "areaMode", "areaFillFloor", "areaPlugFluids", "areaUnsafe"] },
    area: { only: ["move", "minHealth", "minHunger", "pickReserve", "allowStepUp", "retreatOnMob", "plugLava"] },
    place: { hide: ["mode"] },
    automine: { hide: ["types"] },
    tunnel: { hide: ["mode", "direction", "length", "walk_mode", "pace", "slope", "dig_interior", "build_floor", "build_walls", "build_ceiling", "clear_lava", "mend_pick", "quit_on_stop", "food_reserve"] },
  };

  function setTunnelMode(mode) {
    if (!["debris", "regular", "3x3"].includes(mode)) mode = "debris";
    tunnelMode = mode;
    store.set("ui.tunnelMode", mode);
    for (const b of document.querySelectorAll("[data-tunnel-mode]")) {
      b.setAttribute("aria-pressed", String(b.dataset.tunnelMode === mode));
    }
    for (const node of document.querySelectorAll("#job-tunnel [data-tmode]")) {
      node.hidden = node.dataset.tmode !== mode;
    }
  }
  for (const b of document.querySelectorAll("[data-tunnel-mode]")) {
    b.addEventListener("click", () => setTunnelMode(b.dataset.tunnelMode));
  }

  function jobPins() {
    const saved = store.get("launcher.jobPins", null);
    return Array.isArray(saved) ? saved : DEFAULT_JOB_PINS;
  }
  function togglePin(id) {
    const pins = jobPins().filter((x) => x !== id);
    if (pins.length === jobPins().length) pins.push(id);
    store.set("launcher.jobPins", pins);
    window.dispatchEvent(new CustomEvent("launcher:jobpins"));
    renderStrip();
  }

  // Each panel's header carries its own pin, so the strip stays a plain list of jobs.
  const pinButtons = new Map();
  for (const [id, node] of panels) {
    const head = node?.querySelector(".job-head, .build-header > div");
    if (!head) continue;
    const pin = el("button", "btn sm pin pin-job", "Pin to Home");
    pin.type = "button";
    pin.addEventListener("click", () => togglePin(id));
    head.append(pin);
    pinButtons.set(id, pin);
  }

  // ---------- grouped pill strip ----------
  function renderStrip() {
    const pins = jobPins();
    const sig = JSON.stringify([current, running, pins]);
    if (strip.dataset.sig === sig) return;
    strip.dataset.sig = sig;
    const nodes = [];
    let lastGroup = "";
    for (const id of JOB_PANELS) {
      const j = jobById(id);
      if (j.group && j.group !== lastGroup) {
        lastGroup = j.group;
        nodes.push(el("span", "job-group-h muted small", j.group));
      }
      const on = running.includes(id);
      const b = el("button", "job-tab" + (on ? " on" : ""));
      b.type = "button";
      b.setAttribute("aria-pressed", String(id === current));
      b.append(iconWell(j.icon), el("span", "job-tab-name", j.label));
      if (on) b.append(el("span", "sr-only", ", running"));
      b.addEventListener("click", () => showJob(id));
      nodes.push(b);
    }
    strip.replaceChildren(...nodes);
    for (const [id, pin] of pinButtons) {
      pin.setAttribute("aria-pressed", String(pins.includes(id)));
      pin.textContent = pins.includes(id) ? "Pinned to Home" : "Pin to Home";
    }
  }

  function showJob(id) {
    if (id === "tunnel3x3") { setTunnelMode("3x3"); id = "tunnel"; }
    if (!JOB_PANELS.includes(id)) return;
    current = id;
    store.set("ui.job", id);
    for (const [jid, node] of panels) if (node) node.hidden = jid !== id;
    renderStrip();
    if (!isViewVisible("jobs")) showView("jobs");
    window.dispatchEvent(new CustomEvent("launcher:job", { detail: id }));
    renderSettings();
  }
  window.showJob = showJob;
  window.isJobVisible = (id) => current === id && isViewVisible("jobs");

  // ---------- status: running flags from /api/health, text from /api/live ----------
  function applyRunning() {
    for (const [id, node] of panels) node?.classList.toggle("running", running.includes(id));
    const note = byId("jobs-note");
    note.hidden = inGame;
    if (!inGame) note.textContent = health ? "Join a game to run jobs. Options you change now are kept." : "The proxy is not running. Start proxy.exe to run jobs.";
    for (const b of document.querySelectorAll("#view-jobs .job-panel :is(.job-go button, button[data-cmd], .area-picker .together button, button[type=submit], .nudge-pad button, #place-block-btn, #cut-arm, #cut-idle, #t3-here, #goto-here, #am-tap, #am-here, #miner-yaw-test, [data-am])")) {
      if (b.closest("#job-build") || b.closest("#job-macros")) continue;
      if (b.dataset.title0 === undefined) b.dataset.title0 = b.title || "";
      b.disabled = !inGame;
      b.title = inGame ? b.dataset.title0 : "Join a game first.";
    }
    if (!inGame) return;
    for (const [btn, id, mode] of [["area-start", "area"], ["place-start", "place", byId("place-mode").value]]) {
      const why = areaBlocker(id, live, mode);
      if (why) { byId(btn).disabled = true; byId(btn).title = why; }
    }
  }
  onHealth((h) => {
    health = h;
    inGame = inGameFromHealth(h);
    if (!inGame) live = null;
    running = (Array.isArray(h?.running_jobs) ? h.running_jobs : []).map((id) => (id === "tunnel3x3" ? "tunnel" : id));
    renderStrip();
    applyRunning();
    byId("surface-line").textContent = running.includes("surface") ? "Digging up" : "";
    byId("macros-line").textContent = running.includes("macros") ? "Running" : "";
  });

  function line(id, text, fallback) {
    byId(id).textContent = String(text || "").trim() || fallback;
  }
  onLive((d) => {
    if (!isViewVisible("jobs") || !d?.state) return;
    const s = d.state;
    live = s;
    applyRunning();
    line("miner-line", s.miner, "");
    line("area-line", s.area, "No area selected. Choose one below.");
    line("automine-line", s.automine, "Nothing chosen yet. Pick blocks below.");
    line("place-line", s.placer, "No area selected. Choose one below.");
    line("tunnel-line", s.tunnel || s.tunnel3x3, "");
    line("move-line", s.moving, "");
    line("elytra-line", s.elytra, "");
    line("cut-line", s.cut, "");
  });

  // ---------- job logs: proxy messages routed by job ----------
  onFeed((lines) => {
    for (const l of lines) {
      for (const id of JOB_PANELS) {
        if (!jobLogMatch(id, l.text)) continue;
        const log = document.querySelector(`.job-log[data-log="${id}"]`);
        if (!log) continue;
        addLine(log, { text: l.text, time: l.time, cls: feedLevel(l.text) === "err" ? "bad" : "", max: 30 });
      }
    }
  });

  // ---------- Advanced: extra module settings not already promoted above ----------
  function renderSettings() {
    const j = jobById(current);
    const panel = panels.get(current);
    const box = j?.module && (panel || document).querySelector(`.job-settings[data-settings-for="${j.module}"]`);
    if (!box || !box.closest("details")?.open) return;
    window.renderModuleSettings?.(j.module, box, JOB_SETTINGS_FILTER[current] || {});
  }
  for (const d of document.querySelectorAll("#view-jobs details.job-adv")) d.addEventListener("toggle", renderSettings);
  onModules(() => { if (isViewVisible("jobs")) renderSettings(); });

  // ---------- keep option controls in sync with module settings ----------
  function syncSelect(id, value) {
    const n = byId(id);
    if (n && value !== undefined && value !== "" && document.activeElement !== n) n.value = value;
  }
  function syncCheck(id, value) {
    const n = byId(id);
    if (n && value !== undefined && document.activeElement !== n) n.checked = value === true || value === "true";
  }
  onModules((data) => {
    const hacks = (data.items || []).filter((m) => m.hack_id);
    const set = (id) => hacks.find((m) => m.hack_id === id)?.settings || {};
    const miner = set("diamondminer");
    syncSelect("miner-move", miner.move);
    syncCheck("miner-unsafe", miner.unsafe);
    syncSelect("area-mode", miner.areaMode);
    syncCheck("area-fill-floor", miner.areaFillFloor);
    syncCheck("area-plug-fluids", miner.areaPlugFluids);
    if (miner.lookAtMining !== undefined) syncCheck("area-free-look", !(miner.lookAtMining === true || miner.lookAtMining === "true"));
    syncCheck("area-unsafe", miner.areaUnsafe);
    const t = set("autotunnel");
    syncSelect("tunnel-dir", t.direction);
    if (t.length !== undefined && document.activeElement !== byId("tunnel-len")) byId("tunnel-len").value = t.length === "0" ? "" : t.length;
    syncCheck("tunnel-quit", t.quit_on_stop);
    syncSelect("tunnel-food", t.food_reserve);
    syncSelect("t3-dir", t.direction);
    syncSelect("t3-walk", t.walk_mode);
    syncSelect("t3-pace", t.pace);
    syncSelect("t3-slope", t.slope);
    syncCheck("t3-dig", t.dig_interior);
    syncCheck("t3-floor", t.build_floor);
    syncCheck("t3-walls", t.build_walls);
    syncCheck("t3-ceiling", t.build_ceiling);
    syncCheck("t3-lava", t.clear_lava);
    syncCheck("t3-mend", t.mend_pick);
    syncSelect("place-mode", set("autoplacer").mode);
  });

  // ---------- panel actions ----------
  const clampInt = (id, lo, hi, def) => Math.max(lo, Math.min(hi, Math.floor(Number(byId(id).value) || def)));
  // An option is a module setting, saved at once, in game or not. For these four an action
  // tells a job already running about the change.
  const LIVE_OPTIONS = { "diamondminer unsafe": ".miner unsafe", "diamondminer areaMode": ".miner area mode", "diamondminer areaUnsafe": ".miner area unsafe", "autoplacer mode": ".place mode" };
  function option(controlId, module, setting, read = (n) => (n.type === "checkbox" ? n.checked : n.value)) {
    byId(controlId).addEventListener("change", (e) => {
      const value = read(e.target), cmd = LIVE_OPTIONS[module + " " + setting];
      if (cmd && inGame) runCommand(cmd + " " + (value === true ? "on" : value === false ? "off" : value));
      else window.setOption(module, setting, value);
    });
  }
  option("miner-move", "diamondminer", "move");
  option("miner-unsafe", "diamondminer", "unsafe");
  option("area-mode", "diamondminer", "areaMode");
  option("area-fill-floor", "diamondminer", "areaFillFloor");
  option("area-plug-fluids", "diamondminer", "areaPlugFluids");
  option("area-free-look", "diamondminer", "lookAtMining", (n) => !n.checked);
  option("area-unsafe", "diamondminer", "areaUnsafe");
  byId("area-start").addEventListener("click", () => runCommand(".miner area start " + (byId("area-mode").value || "top")));
  byId("area-down-1").addEventListener("click", () => runCommand(".miner area down 1"));
  byId("area-down-2").addEventListener("click", () => runCommand(".miner area down 2"));
  byId("area-chunk").addEventListener("click", () => runCommand(".miner area chunk " + clampInt("area-chunk-depth", 1, 384, 15)));
  byId("place-chunk").addEventListener("click", () => {
    const y = intOr(byId("place-chunk-y").value.trim(), null);
    runCommand(".place chunk" + (y === null ? "" : " " + y));
  });
  byId("miner-yaw-test").addEventListener("click", () => runCommand(`.miner yawtest ${byId("miner-yaw-mode").value} ${clampInt("miner-yaw", -180, 180, 0)}`));
  // "nether wart" and "Nether_Wart" are both the item nether_wart.
  const itemId = (id) => byId(id).value.trim().toLowerCase().replace(/\s+/g, "_");
  byId("tunnel-drop-form").addEventListener("submit", (e) => {
    e.preventDefault();
    if (itemId("tunnel-drop")) runCommand(".autotunnel drop " + itemId("tunnel-drop"));
  });
  byId("t3-block-form").addEventListener("submit", (e) => { e.preventDefault(); runCommand(".autotunnel block " + (itemId("t3-block") || "auto")); });
  option("place-mode", "autoplacer", "mode");
  byId("place-mode").addEventListener("change", applyRunning);
  byId("place-wall-btn").addEventListener("click", () => runCommand(`.place wall ${clampInt("place-wall-len", 1, 500, 16)} ${clampInt("place-wall-h", 1, 256, 4)}`));
  byId("place-floor-btn").addEventListener("click", () => runCommand(`.place floor ${clampInt("place-floor-w", 1, 256, 16)} ${clampInt("place-floor-len", 1, 256, 16)}`));
  function applyPlaceBlock() { runCommand(".place block " + (byId("place-block").value.trim() || "held")); }
  byId("place-block-btn").addEventListener("click", applyPlaceBlock);
  byId("place-block").addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); applyPlaceBlock(); } });
  byId("place-start").addEventListener("click", () => runCommand(".place start " + (byId("place-mode").value || "bottom")));
  // One button per job: Ancient Debris goes to the nearest safe debris anywhere (no direction), a
  // regular tunnel digs straight the chosen way. Each start also remembers its mode for the job chip.
  const tunnelLen = (id = "tunnel-len") => Math.max(0, Math.floor(Number(byId(id).value) || 0));
  byId("tunnel-debris-start").addEventListener("click", () => runCommand(`.autotunnel start debris ${tunnelLen()}`));
  byId("tunnel-start").addEventListener("click", () => runCommand(`.autotunnel start regular ${byId("tunnel-dir").value || "facing"} ${tunnelLen()}`));
  option("tunnel-dir", "autotunnel", "direction");
  option("tunnel-quit", "autotunnel", "quit_on_stop");
  option("tunnel-food", "autotunnel", "food_reserve", (n) => (n.value = String(clampInt("tunnel-food", 0, 64, 0))));
  option("tunnel-len", "autotunnel", "length", () => tunnelLen());

  byId("tunnel3x3-start").addEventListener("click", () => runCommand(`.autotunnel start 3x3 ${byId("t3-dir").value || "facing"} ${tunnelLen("tunnel-len")}`));
  byId("t3-to-form").addEventListener("submit", (e) => {
    e.preventDefault();
    const cmd = tunnel3x3ToCommand(byId("t3-x").value.trim(), byId("t3-y").value.trim(), byId("t3-z").value.trim());
    if (!cmd) { toast("Enter X and Z target coordinates.", { error: true }); return; }
    runCommand(cmd);
  });
  byId("t3-here").addEventListener("click", () => {
    const s = window.liveState();
    if (!s) { toast("Waiting for your position: join a game first.", { error: true }); return; }
    byId("t3-x").value = Math.floor(s.x);
    byId("t3-y").value = standY(s.y);
    byId("t3-z").value = Math.floor(s.z);
  });
  window.setTunnel3x3Target = (x, y, z) => {
    byId("t3-x").value = String(Math.floor(Number(x) || 0));
    byId("t3-y").value = y === "" || y === null || y === undefined ? "" : String(Math.floor(Number(y) || 0));
    byId("t3-z").value = String(Math.floor(Number(z) || 0));
    setTunnelMode("3x3");
    showJob("tunnel");
    toast("Target set. Press Tunnel to when ready.");
  };
  option("t3-dir", "autotunnel", "direction");
  option("t3-walk", "autotunnel", "walk_mode");
  option("t3-pace", "autotunnel", "pace");
  option("t3-slope", "autotunnel", "slope");
  for (const [id, key] of [
    ["t3-dig", "dig_interior"],
    ["t3-floor", "build_floor"],
    ["t3-walls", "build_walls"],
    ["t3-ceiling", "build_ceiling"],
    ["t3-lava", "clear_lava"],
    ["t3-mend", "mend_pick"],
  ]) {
    option(id, "autotunnel", key);
  }
  byId("surface-start").addEventListener("click", () => {
    const y = byId("surface-y").value.trim();
    runCommand(y ? ".surface " + Math.floor(Number(y)) : ".surface");
  });
  byId("cut-arm").addEventListener("click", () => runCommand(".cut " + clampInt("cut-ms", 0, 5000, 0)));
  byId("cut-idle").addEventListener("click", () => runCommand(".cut idle " + clampInt("cut-idle-sec", 1, 60, 12)));
  byId("goto-form").addEventListener("submit", (e) => {
    e.preventDefault();
    window.goTo(byId("goto-x").value.trim(), byId("goto-y").value.trim(), byId("goto-z").value.trim());
  });
  byId("goto-here").addEventListener("click", () => {
    const s = window.liveState();
    if (!s) { toast("Waiting for your position: join a game first.", { error: true }); return; }
    byId("goto-x").value = Math.floor(s.x);
    byId("goto-y").value = standY(s.y);
    byId("goto-z").value = Math.floor(s.z);
  });
  byId("efly-form").addEventListener("submit", (e) => {
    e.preventDefault();
    window.flyTo(byId("efly-x").value.trim(), byId("efly-z").value.trim());
  });
  byId("efly-settings").addEventListener("click", () => window.focusModule?.("elytra"));
  byId("job-move").addEventListener("click", (e) => {
    const b = e.target.closest("button[data-nudge]");
    if (b) runCommand(`.nudge ${b.dataset.nudge} ${clampInt("nudge-blocks", 1, 64, 1)}`);
  });

  window.addEventListener("launcher:view", (e) => { if (e.detail === "jobs") showJob(current); });
  setTunnelMode(tunnelMode);
  for (const [id, node] of panels) if (node) node.hidden = id !== current;
  renderStrip();
})();
