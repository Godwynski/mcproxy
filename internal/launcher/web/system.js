// System: Chat (with players), Keys, Logs, Settings and Help. One sub-tab at a time; only the
// open sub-tab polls. The chat unread badge rides on /api/health (see ui.js).
// Exposes: showSystemSection.
(() => {
  const SECTIONS = ["sec-chat", "binds-section", "sec-logs", "sec-settings", "sec-help"];
  let section = SECTIONS.includes(store.get("ui.systemSec")) ? store.get("ui.systemSec") : "sec-chat";
  const visible = (id) => section === id && isViewVisible("system") && !document.hidden;

  // ---------- chat + players ----------
  const chatLog = byId("chat-log");
  onChat((entries) => {
    for (const e of entries) addLine(chatLog, { ...chatLine(e), cls: e.muted ? "muted" : "", max: 300 });
    if (visible("sec-chat")) window.markChatRead?.();
  });
  const prevWanted = window.chatWanted;
  window.chatWanted = () => visible("sec-chat") || prevWanted();
  async function socialCmd(line) {
    await runCommand(line);
    setTimeout(pollPlayers, 250);
  }
  async function pollPlayers() {
    try {
      const d = await request("/api/players");
      const online = d.online || [];
      const friends = d.friends || [];
      const muted = d.muted || [];
      const mutedSet = new Set(muted.map((n) => n.toLowerCase()));
      const friendSet = new Set(friends.map((n) => n.toLowerCase()));
      byId("players-line").textContent = d.active ? `${online.length} online` : "not in game";
      // Chat only reaches a Realm during a session: say so instead of offering a Send that cannot work.
      const chatBox = byId("chat-input");
      chatBox.disabled = !d.active;
      chatBox.placeholder = d.active ? "Message the Realm" : "Join a game to chat";
      byId("chat-send").disabled = !d.active;
      byId("online-list").replaceChildren(...online.map((p) => {
        const isFr = p.friend || friendSet.has(p.name.toLowerCase());
        const isMu = mutedSet.has(p.name.toLowerCase());
        const c = el("span", "chip");
        c.append(document.createTextNode(p.name));
        if (p.in_range) c.append(el("span", "n", "nearby"));
        const fb = el("button", "ib ic-star");
        fb.type = "button"; fb.title = isFr ? "Remove friend" : "Add friend";
        fb.setAttribute("aria-label", fb.title + " " + p.name);
        fb.setAttribute("aria-pressed", String(isFr));
        fb.disabled = !d.active;
        fb.addEventListener("click", () => socialCmd((isFr ? ".friend remove " : ".friend add ") + p.name));
        const mb = el("button", "ib " + (isMu ? "ic-mute" : "ic-sound"));
        mb.type = "button"; mb.title = isMu ? "Unmute" : "Mute";
        mb.setAttribute("aria-label", mb.title + " " + p.name);
        mb.disabled = !d.active;
        mb.addEventListener("click", () => socialCmd((isMu ? ".unmute " : ".mute ") + p.name));
        c.append(fb, mb);
        return c;
      }));
      const fmBar = byId("friends-mutes-bar");
      if (fmBar) {
        const pills = [];
        for (const f of friends) {
          const chip = el("span", "chip");
          chip.append(document.createTextNode(f + " (friend)"));
          const x = el("button", "ib ic-x");
          x.type = "button"; x.title = "Remove friend " + f; x.setAttribute("aria-label", x.title); x.disabled = !d.active;
          x.addEventListener("click", () => socialCmd(".friend remove " + f));
          chip.append(x);
          pills.push(chip);
        }
        for (const m of muted) {
          const chip = el("span", "chip");
          chip.append(document.createTextNode(m + " (muted)"));
          const x = el("button", "ib ic-x");
          x.type = "button"; x.title = "Unmute " + m; x.setAttribute("aria-label", x.title); x.disabled = !d.active;
          x.addEventListener("click", () => socialCmd(".unmute " + m));
          chip.append(x);
          pills.push(chip);
        }
        fmBar.replaceChildren(...(pills.length ? pills : [el("span", "muted small", "Nobody yet. Add a player by name below.")]));
      }
      const seen = (d.players || []).filter((p) => !p.online).sort((a, b) => String(b.last_seen).localeCompare(String(a.last_seen))).slice(0, 30);
      byId("seen-list").replaceChildren(...(seen.length ? seen.map((p) => {
        const isFr = p.friend || friendSet.has(p.name.toLowerCase());
        const isMu = mutedSet.has(p.name.toLowerCase());
        const li = el("li");
        li.append(el("span", "name", p.name + (isFr ? " (friend)" : "")), el("span", "muted small", new Date(p.last_seen).toLocaleString()));
        const end = el("span", "end");
        const fb = el("button", "btn sm", isFr ? "Unfriend" : "Friend");
        fb.type = "button"; fb.disabled = !d.active;
        fb.addEventListener("click", () => socialCmd((isFr ? ".friend remove " : ".friend add ") + p.name));
        const mb = el("button", "btn sm", isMu ? "Unmute" : "Mute");
        mb.type = "button"; mb.disabled = !d.active;
        mb.addEventListener("click", () => socialCmd((isMu ? ".unmute " : ".mute ") + p.name));
        end.append(fb, mb);
        li.append(end);
        return li;
      }) : [el("li", "muted", "Nobody seen yet.")]));
    } catch { /* retry */ }
  }
  byId("social-friend-btn")?.addEventListener("click", () => {
    const name = byId("social-player-input")?.value.trim();
    if (!name) return;
    byId("social-player-input").value = "";
    socialCmd(".friend add " + name);
  });
  byId("social-mute-btn")?.addEventListener("click", () => {
    const name = byId("social-player-input")?.value.trim();
    if (!name) return;
    byId("social-player-input").value = "";
    socialCmd(".mute " + name);
  });
  const chatInput = byId("chat-input");
  chatInput.addEventListener("input", () => {
    const n = Array.from(chatInput.value).length;
    byId("chat-count").textContent = n > 200 ? `${256 - n} left` : "";
  });
  byId("chat-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const message = chatInput.value.trim();
    if (!message) return;
    const btn = byId("chat-send");
    btn.disabled = true;
    try { await request("/api/chat/send", { message }); chatInput.value = ""; byId("chat-count").textContent = ""; window.pullChat?.(true); }
    catch (err) { toast(err.message, { error: true }); }
    finally { btn.disabled = chatInput.disabled; }
  });
  byId("refresh-players").addEventListener("click", pollPlayers);

  // ---------- background service settings (ChatLog + Social) inside System → Chat ----------
  function renderChatServiceSettings() {
    const fold = byId("chat-service-fold");
    const box = byId("chat-service-settings");
    if (!fold?.open || !box) return;
    const parts = [];
    for (const [id, title] of [["chatlog", "Chat filter"], ["social", "Player alerts"]]) {
      const wrap = el("div", "job-settings");
      window.renderModuleSettings?.(id, wrap);
      parts.push(el("h4", "settings-h", title), wrap);
    }
    box.replaceChildren(...parts);
  }
  byId("chat-service-fold")?.addEventListener("toggle", renderChatServiceSettings);
  onModules(() => { if (visible("sec-chat")) renderChatServiceSettings(); });

  // ---------- logs ----------
  let logs = [];
  let logSeq = 0;
  const viewport = byId("log-viewport");
  function renderLogs() {
    const shown = filterLogs(logs, byId("log-level").value, byId("log-filter").value);
    const atBottom = viewport.scrollHeight - viewport.scrollTop - viewport.clientHeight < 30;
    viewport.replaceChildren(...shown.slice(-400).map((e) => {
      const line = el("div", levelClass(e.level));
      line.append(el("span", "ts", shortTimestamp(e.time) + " "), document.createTextNode(formatLogLine({ ...e, time: "" })));
      return line;
    }));
    if (atBottom) viewport.scrollTop = viewport.scrollHeight;
  }
  async function pollLogs() {
    try {
      const d = await request("/api/logs?since=" + logSeq);
      const incoming = d.entries || [];
      if (typeof d.last_seq === "number" && d.last_seq > logSeq) logSeq = d.last_seq;
      if (incoming.length) { logs.push(...incoming); if (logs.length > 600) logs = logs.slice(-600); renderLogs(); }
    } catch { /* retry */ }
  }
  byId("log-level").addEventListener("change", renderLogs);
  byId("log-filter").addEventListener("input", renderLogs);
  byId("log-clear").addEventListener("click", () => { logs = []; renderLogs(); });
  byId("log-copy").addEventListener("click", () => {
    navigator.clipboard?.writeText(lastLines(logs, 200)).then(() => toast("Copied last 200 log lines"), () => toast("Copy failed", { error: true }));
  });

  // ---------- settings hub ----------
  let cfgSettings = { aliases: {}, auto_presets: {} };
  let knownPresets = [];
  const settingsMsg = byId("settings-msg");

  function renderSettingsHub() {
    const apList = byId("settings-autopresets");
    const alList = byId("settings-aliases");
    const apSel = byId("ap-preset");
    if (apSel && document.activeElement !== apSel) {
      const cur = apSel.value;
      apSel.replaceChildren(
        el("option", "", "Choose preset…"),
        ...knownPresets.map((p) => { const o = el("option", "", p.name); o.value = p.name; return o; }),
      );
      apSel.firstElementChild.value = "";
      apSel.value = cur;
    }
    if (apList) {
      const entries = Object.entries(cfgSettings.auto_presets || {});
      apList.replaceChildren(...(entries.length ? entries.map(([tgt, preset]) => {
        const li = el("li");
        li.append(el("span", "name", tgt), el("span", "muted small", "→ " + preset));
        const end = el("span", "end");
        const rm = el("button", "btn sm", "Remove");
        rm.type = "button";
        rm.addEventListener("click", () => {
          const next = { ...(cfgSettings.auto_presets || {}) };
          delete next[tgt];
          saveConfigSettings({ auto_presets: next }, "Removed auto-preset for " + tgt);
        });
        end.append(rm);
        li.append(end);
        return li;
      }) : [el("li", "muted small", "No auto-presets assigned yet.")]));
    }
    if (alList) {
      const entries = Object.entries(cfgSettings.aliases || {});
      alList.replaceChildren(...(entries.length ? entries.map(([name, cmd]) => {
        const li = el("li");
        li.append(el("span", "name", "." + name), el("span", "muted small", "→ " + cmd));
        const end = el("span", "end");
        const rm = el("button", "btn sm", "Remove");
        rm.type = "button";
        rm.addEventListener("click", () => {
          const next = { ...(cfgSettings.aliases || {}) };
          delete next[name];
          saveConfigSettings({ aliases: next }, "Removed alias ." + name);
        });
        end.append(rm);
        li.append(end);
        return li;
      }) : [el("li", "muted small", "No command aliases yet.")]));
    }
  }

  async function loadSettingsHub() {
    try {
      const [cfg, tgts] = await Promise.all([
        request("/api/config/settings").catch(() => ({ aliases: {}, auto_presets: {} })),
        request("/api/targets").catch(() => ({ items: [], active: "" })),
      ]);
      cfgSettings = cfg || { aliases: {}, auto_presets: {} };
      const tList = byId("settings-targets");
      if (tList) {
        const items = tgts.items || [];
        tList.replaceChildren(...(items.length ? items.map((x) => {
          const li = el("li");
          li.append(el("span", "name", x.name), el("span", "muted small", x.realm || x.remote_addr || ""));
          if (x.name === tgts.active) li.append(el("span", "end muted small", "active"));
          return li;
        }) : [el("li", "muted small", "Single target configured in config.json.")]));
      }
      renderSettingsHub();
    } catch (e) {
      if (settingsMsg) settingsMsg.textContent = e.message;
    }
  }

  async function saveConfigSettings(payload, okMsg) {
    try {
      cfgSettings = await request("/api/config/settings", payload);
      renderSettingsHub();
      if (settingsMsg) settingsMsg.textContent = "";
      if (okMsg) toast(okMsg);
    } catch (e) {
      if (settingsMsg) settingsMsg.textContent = e.message;
      toast(e.message, { error: true });
    }
  }

  byId("autopreset-form")?.addEventListener("submit", (e) => {
    e.preventDefault();
    const tgt = byId("ap-target")?.value.trim();
    const preset = byId("ap-preset")?.value.trim();
    if (!tgt || !preset) { toast("Enter a target ID and choose a preset.", { error: true }); return; }
    const next = { ...(cfgSettings.auto_presets || {}), [tgt]: preset };
    byId("ap-target").value = "";
    saveConfigSettings({ auto_presets: next }, `Auto-preset ${preset} set for ${tgt}`);
  });

  byId("alias-form")?.addEventListener("submit", (e) => {
    e.preventDefault();
    const name = byId("alias-name")?.value.trim().replace(/^\./, "");
    const cmd = byId("alias-cmd")?.value.trim();
    if (!name || !cmd) { toast("Enter an alias name and .command.", { error: true }); return; }
    const next = { ...(cfgSettings.aliases || {}), [name]: cmd };
    byId("alias-name").value = "";
    byId("alias-cmd").value = "";
    saveConfigSettings({ aliases: next }, `Added alias .${name}`);
  });

  // Two-step shutdown confirmation (no blocking confirm dialog).
  const shutBtn = byId("shutdown-proxy");
  if (shutBtn) {
    let armed = false;
    let timer = null;
    shutBtn.addEventListener("click", async () => {
      if (!armed) {
        armed = true;
        shutBtn.textContent = "Click again to stop proxy";
        timer = setTimeout(() => { armed = false; shutBtn.textContent = "Stop proxy"; }, 4000);
        return;
      }
      clearTimeout(timer);
      armed = false;
      shutBtn.disabled = true;
      shutBtn.textContent = "Stopping…";
      try {
        const r = await request("/api/shutdown", {});
        toast(r.message || "Proxy stopping…");
        if (byId("shutdown-msg")) byId("shutdown-msg").textContent = r.message || "Proxy shutting down.";
      } catch (e) {
        shutBtn.disabled = false;
        shutBtn.textContent = "Stop proxy";
        toast(e.message, { error: true });
      }
    });
  }

  window.addEventListener("launcher:presets", (e) => {
    knownPresets = e.detail || [];
    renderSettingsHub();
  });

  byId("reset-ui").addEventListener("click", () => {
    if (window.resetLayout) window.resetLayout();
    else store.clear("ui.");
    toast("Layout reset.");
  });

  // ---------- help: generated from COMMANDS so it never drifts ----------
  function renderHelp() {
    const box = byId("help-commands");
    const dl = el("dl");
    for (const sec of helpSections(COMMANDS)) {
      const dd = el("dd");
      sec.items.forEach((c) => {
        const code = el("button", "cmd-ref", c.cmd);
        code.type = "button";
        code.title = (c.args ? c.cmd + " " + c.args + ": " : "") + c.hint;
        dd.append(code);
      });
      dl.append(el("dt", "", sec.title), dd);
    }
    box.replaceChildren(dl);
  }
  renderHelp();

  // ---------- sub-tabs + polling ----------
  const subLinks = [...document.querySelectorAll("#view-system .subnav a[data-sec]")];
  function refresh() {
    if (visible("sec-chat")) { window.pullChat?.(true); pollPlayers(); window.markChatRead?.(); renderChatServiceSettings(); }
    if (visible("sec-logs")) pollLogs();
    if (visible("sec-settings")) loadSettingsHub();
  }
  function showSystemSection(id) {
    section = SECTIONS.includes(id) ? id : "sec-chat";
    for (const s of SECTIONS) { const n = byId(s); if (n) n.hidden = s !== section; }
    for (const a of subLinks) { if (a.dataset.sec === section) a.setAttribute("aria-current", "true"); else a.removeAttribute("aria-current"); }
    store.set("ui.systemSec", section);
    if (!isViewVisible("system")) showView("system");
    refresh();
  }
  window.showSystemSection = showSystemSection;
  for (const a of subLinks) a.addEventListener("click", (e) => { e.preventDefault(); showSystemSection(a.dataset.sec); });
  let slow = 0;
  setInterval(() => {
    if (visible("sec-logs")) pollLogs();
    if (visible("sec-chat") && ++slow % 5 === 0) pollPlayers();
  }, 2000);
  window.addEventListener("launcher:view", (e) => { if (e.detail === "system") refresh(); });
  for (const s of SECTIONS) { const n = byId(s); if (n) n.hidden = s !== section; }
  for (const a of subLinks) { if (a.dataset.sec === section) a.setAttribute("aria-current", "true"); }
  refresh();
})();
