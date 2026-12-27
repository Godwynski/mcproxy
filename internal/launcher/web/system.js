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
      byId("players-line").textContent = d.active ? (["No one else", "1 other"][online.length] || online.length + " others") + " online" : "not in game";
      const lock = (control) => {
        control.disabled = !d.active;
        if (!d.active) control.title = "Join a game first.";
      };
      // Chat only reaches a Realm during a session: say so instead of offering a Send that cannot work.
      const chatBox = byId("chat-input");
      chatBox.title = "";
      lock(chatBox);
      chatBox.placeholder = d.active ? "Say something in the game chat" : "Join a game to chat";
      for (const id of ["chat-send", "social-friend-btn", "social-mute-btn"]) {
        const b = byId(id);
        b.disabled = !d.active;
        b.dataset.title0 ??= b.title;
        b.title = d.active ? b.dataset.title0 : "Join a game first.";
      }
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
        lock(fb);
        fb.addEventListener("click", () => socialCmd((isFr ? ".friend remove " : ".friend add ") + p.name));
        const mb = el("button", "ib " + (isMu ? "ic-mute" : "ic-sound"));
        mb.type = "button"; mb.title = isMu ? "Unmute" : "Mute";
        mb.setAttribute("aria-label", mb.title + " " + p.name);
        lock(mb);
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
          x.type = "button"; x.title = "Remove friend " + f; x.setAttribute("aria-label", x.title); lock(x);
          x.addEventListener("click", () => socialCmd(".friend remove " + f));
          chip.append(x);
          pills.push(chip);
        }
        for (const m of muted) {
          const chip = el("span", "chip");
          chip.append(document.createTextNode(m + " (muted)"));
          const x = el("button", "ib ic-x");
          x.type = "button"; x.title = "Unmute " + m; x.setAttribute("aria-label", x.title); lock(x);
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
        const when = el("span", "muted small", agoText(p.last_seen));
        when.title = new Date(p.last_seen).toLocaleString();
        li.append(el("span", "name", p.name + (isFr ? " (friend)" : "")), when);
        const end = el("span", "end");
        const fb = el("button", "btn sm", isFr ? "Unfriend" : "Friend");
        fb.type = "button"; fb.setAttribute("aria-label", fb.textContent + " " + p.name); lock(fb);
        fb.addEventListener("click", () => socialCmd((isFr ? ".friend remove " : ".friend add ") + p.name));
        const mb = el("button", "btn sm", isMu ? "Unmute" : "Mute");
        mb.type = "button"; mb.setAttribute("aria-label", mb.textContent + " " + p.name); lock(mb);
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

  // ---------- past chat: the daily files, newest first. Read when asked, never polled ----------
  const pastList = byId("past-list"), pastMsg = byId("past-msg"), pastOlder = byId("past-older"), pastDay = byId("past-day");
  let pastAsk = 0, older = "", pastQuery = null, lastDay = "";
  const dayName = (date) => new Date(date + "T12:00:00").toLocaleDateString([], { weekday: "short", day: "numeric", month: "short", year: "numeric" });
  function pastRow(l) {
    const at = new Date(l.time);
    const li = el("li", l.muted ? "muted" : "");
    const line = el("span", "");
    if (l.sender) line.append(el("b", "", l.sender + ":"), document.createTextNode(" "));
    line.append(document.createTextNode(l.message));
    // A line without a stamp reads back as year 1.
    li.append(el("time", "t", at.getFullYear() > 1 ? at.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" }) : ""), line);
    return li;
  }
  async function showPast(more) {
    const ask = ++pastAsk;
    if (!more) {
      pastQuery = { q: byId("past-q").value.trim(), day: pastDay.value || "" };
      older = ""; lastDay = "";
      pastList.replaceChildren();
    }
    pastOlder.hidden = true;
    pastMsg.textContent = "Looking…";
    const params = Object.entries({ ...pastQuery, before: more ? older : "" }).filter(([, v]) => v)
      .map(([k, v]) => k + "=" + encodeURIComponent(v)).join("&");
    try {
      const page = await request("/api/chat/history" + (params ? "?" + params : ""));
      if (ask !== pastAsk) return; // a newer search took over
      for (const l of page.lines || []) {
        if (l.date !== lastDay) pastList.append(el("li", "day", dayName(l.date)));
        lastDay = l.date;
        pastList.append(pastRow(l));
      }
      older = page.older || "";
      pastOlder.hidden = !older;
      pastMsg.textContent = pastList.children.length ? ""
        : older ? "Nothing in the newest days. Show older to look further back."
        : pastQuery.q || pastQuery.day ? "Nothing found. Try fewer words or another day." : "No chat saved yet.";
    } catch (e) {
      if (ask !== pastAsk) return;
      pastMsg.textContent = e.message;
      pastOlder.hidden = !older;
    }
  }
  async function loadPastDays() {
    try {
      const d = await request("/api/chat/days");
      fillSelect(pastDay, "Every day", (d.days || []).map((x) => [x.date, dayName(x.date)]));
    } catch { /* the search below says what is wrong */ }
  }
  byId("past-chat").addEventListener("toggle", () => {
    if (!byId("past-chat").open) return;
    loadPastDays();
    showPast(false);
  });
  byId("past-form").addEventListener("submit", (e) => { e.preventDefault(); showPast(false); });
  pastDay.addEventListener("change", () => showPast(false));
  pastOlder.addEventListener("click", () => showPast(true));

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
      if (d.last_seq < logSeq) { logSeq = 0; return pollLogs(); } // the proxy restarted and counts from 1 again
      if (typeof d.last_seq === "number") logSeq = d.last_seq;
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
  let cfgSettings = { auto_presets: {} };
  let knownPresets = [];
  let worlds = [];
  const worldName = (id) => worlds.find((w) => w.id === id || w.id === "server:" + id.toLowerCase())?.name || id;
  function fillSelect(sel, first, items) {
    if (document.activeElement === sel) return;
    const cur = sel.value;
    sel.replaceChildren(...[["", first], ...items].map(([v, t]) => { const o = el("option", "", t); o.value = v; return o; }));
    sel.value = items.some(([v]) => v === cur) ? cur : "";
  }
  const settingsMsg = byId("settings-msg");

  function renderSettingsHub() {
    const apList = byId("settings-autopresets");
    fillSelect(byId("ap-target"), "a world", worlds.map((w) => [w.id, w.name]));
    fillSelect(byId("ap-preset"), "a preset", knownPresets.map((p) => [p.name, p.name]));
    byId("ap-add").disabled = !knownPresets.length;
    byId("ap-add").title = knownPresets.length ? "" : "Save a preset in Modules first.";
    if (apList) {
      const entries = Object.entries(cfgSettings.auto_presets || {});
      apList.replaceChildren(...(entries.length ? entries.map(([tgt, preset]) => {
        const li = el("li");
        li.append(el("span", "name", worldName(tgt)), el("span", "muted", "loads " + preset));
        const end = el("span", "end");
        const rm = el("button", "btn sm", "Remove");
        rm.type = "button";
        rm.addEventListener("click", () => {
          const next = { ...(cfgSettings.auto_presets || {}) };
          delete next[tgt];
          saveConfigSettings({ auto_presets: next }, "No preset loads on " + worldName(tgt) + " any more");
        });
        end.append(rm);
        li.append(end);
        return li;
      }) : [el("li", "muted small", "None. Pick a world and a preset to switch your modules by themselves.")]));
    }
  }

  async function loadSettingsHub() {
    try {
      const [cfg, tgts, realms, file] = await Promise.all([
        request("/api/config/settings"),
        request("/api/targets"),
        request("/api/realms").catch(() => ({ items: [] })), // signed out: the servers still work
        request("/api/config/targets").catch((e) => ({ error: e.message })),
      ]);
      cfgSettings = cfg || { auto_presets: {} };
      worlds = worldChoices(tgts, realms);
      settingsMsg.textContent = "";
      inUse = tgts.active || "";
      showTargets(file);
      renderSettingsHub();
      loadWorldTools();
    } catch (e) {
      if (settingsMsg) settingsMsg.textContent = e.message;
    }
  }

  // ---------- servers and Realms in config.json: every change sends the whole list, so Undo sends the old one ----------
  let targets = [], inUse = "", editing = "", removing = false;
  const tgMsg = byId("tg-msg"), tgKind = byId("tg-kind"), tgWhere = byId("tg-where"), tgName = byId("tg-name"), tgTransport = byId("tg-transport");
  function showTargets(file) {
    targets = file.items || [];
    const list = byId("settings-targets");
    byId("tg-restart").hidden = !file.restart_needed;
    byId("tg-save").disabled = Boolean(file.error);
    byId("tg-save").title = file.error || "";
    if (file.error) { list.replaceChildren(el("li", "muted small", file.error)); return; }
    list.replaceChildren(...(targets.length ? targets.map((t) => {
      const li = el("li");
      li.append(el("span", "name", t.name), el("span", "muted small", t.realm ? "Realm " + t.realm : "Server " + t.remote_addr));
      if (t.default) li.append(el("span", "muted small", "✓ default"));
      if (t.name === inUse) li.append(el("span", "muted small", "in use"));
      const end = el("span", "end");
      const button = (label, run) => {
        const b = el("button", "btn sm", label);
        b.type = "button";
        b.setAttribute("aria-label", label + " " + t.name);
        b.addEventListener("click", run);
        end.append(b);
        return b;
      };
      button("Edit", () => editTarget(t));
      if (!t.default) button("Make default", () => saveTargets(targets.map((x) => ({ ...x, default: x.name === t.name })), t.name + " is now the default"));
      const rm = button("Remove", async () => {
        if (removing) return; // the next row slides under the pointer: a double click must not take that one too
        removing = true;
        if (editing === t.name) editTarget(null);
        await saveTargets(targets.filter((x) => x.name !== t.name), "Removed " + t.name);
        setTimeout(() => { removing = false; }, 600);
      });
      rm.disabled = targets.length < 2;
      rm.title = rm.disabled ? "Keep at least one server or Realm." : "";
      li.append(end);
      return li;
    }) : [el("li", "muted small", "None listed yet. Add one below.")]));
  }
  function showKind() {
    const realm = tgKind.value === "realm";
    byId("tg-where-name").textContent = realm ? "Realm name" : "Address";
    tgWhere.placeholder = realm ? "As the game shows it" : "host:19132";
    byId("tg-transport-label").hidden = realm;
  }
  function editTarget(t) {
    editing = t?.name || "";
    tgName.value = t?.name || "";
    tgKind.value = t?.realm ? "realm" : "server";
    tgWhere.value = t?.realm || t?.remote_addr || "";
    tgTransport.value = t?.remote_transport || "";
    byId("tg-save").textContent = t ? "Save" : "Add";
    byId("tg-cancel").hidden = !t;
    tgMsg.textContent = "";
    showKind();
    if (t) tgName.focus();
  }
  async function saveTargets(next, done, undoing = false) {
    const before = targets;
    try {
      showTargets(await request("/api/config/targets", { items: next }));
      tgMsg.textContent = "";
      toast(done, undoing ? {} : { action: { label: "Undo", run: () => saveTargets(before, "Put back", true) } });
      return true;
    } catch (e) {
      tgMsg.textContent = e.message;
      toast(e.message, { error: true });
      return false;
    }
  }
  tgKind.addEventListener("change", showKind);
  byId("tg-cancel").addEventListener("click", () => editTarget(null));
  byId("target-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const name = tgName.value.trim(), where = tgWhere.value.trim();
    if (!name || !where) { tgMsg.textContent = "Give it a name and " + (tgKind.value === "realm" ? "the Realm name." : "an address."); return; }
    const old = targets.find((t) => t.name === editing);
    const entry = tgKind.value === "realm" ? { name, realm: where } : { name, remote_addr: where };
    if (entry.remote_addr && tgTransport.value) entry.remote_transport = tgTransport.value;
    if (old?.default) entry.default = true;
    const next = old ? targets.map((t) => (t === old ? entry : t)) : [...targets, entry];
    if (await saveTargets(next, (old ? "Saved " : "Added ") + name)) editTarget(null);
  });

  // ---------- world tools: take over what another world uses ----------
  const copyFrom = byId("world-copy-from"), copyMsg = byId("world-copy-msg");
  async function loadWorldTools() {
    let d;
    try { d = await request("/api/world-profiles"); } catch { byId("world-copy").hidden = true; return; } // an older proxy
    const others = (d.items || []).filter((x) => x.id !== d.current);
    const name = (x) => { const known = worldName(x.id); return x.name || (known !== x.id ? known : x.id.startsWith("realm:") ? "A Realm you left" : x.id.replace(/^server:/, "")); };
    byId("world-copy").hidden = !others.length;
    fillSelect(copyFrom, "another world", others.map((x) => [x.id, name(x)]));
    byId("world-copy-btn").disabled = !d.current;
    byId("world-copy-btn").title = d.current ? "" : "Pick a world on Home first.";
  }
  byId("world-copy-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const from = copyFrom.value;
    if (!from) { copyMsg.textContent = "Choose a world to copy from."; return; }
    const btn = byId("world-copy-btn");
    // It replaces what this world had, so it takes a second press.
    if (btn.dataset.armed !== from) {
      btn.dataset.armed = from;
      btn.textContent = "Click again to replace this world's tools";
      setTimeout(() => { delete btn.dataset.armed; btn.textContent = "Copy to this world"; }, 4000);
      return;
    }
    try {
      const r = await request("/api/world-profiles", { action: "copy", from });
      copyMsg.textContent = r.applied ? "" : "They are used the next time you join.";
      copyFrom.value = "";
      toast("Copied the world tools");
      window.refreshModules?.();
    } catch (err) { copyMsg.textContent = err.message; }
  });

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
    if (!tgt || !preset) { toast("Choose a world and a preset first.", { error: true }); return; }
    const next = { ...(cfgSettings.auto_presets || {}), [tgt]: preset };
    byId("ap-target").value = "";
    saveConfigSettings({ auto_presets: next }, `${preset} now loads when you join ${worldName(tgt)}`);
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
        setTimeout(() => { shutBtn.disabled = false; shutBtn.textContent = "Stop proxy"; byId("shutdown-msg")?.replaceChildren(); }, 15000); // it may be running again by then
      } catch (e) {
        shutBtn.disabled = false;
        shutBtn.textContent = "Stop proxy";
        toast(e.message, { error: true });
      }
    });
  }

  window.addEventListener("launcher:restored", () => { if (visible("sec-settings")) loadSettingsHub(); });
  window.addEventListener("launcher:presets", (e) => {
    knownPresets = e.detail || [];
    renderSettingsHub();
  });

  byId("reset-ui").addEventListener("click", () => {
    if (window.resetLayout) window.resetLayout();
    else store.clear("ui.");
    toast("Layout reset.");
  });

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
