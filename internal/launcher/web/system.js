// System: Chat (with players), Keys, Logs, Settings and Help. One sub-tab at a time; only the
// open sub-tab polls. The chat unread badge rides on /api/health (see ui.js).
// Exposes: showSystemSection.
(() => {
  const SECTIONS = ["sec-chat", "binds-section", "sec-logs", "sec-settings", "sec-help"];
  let section = SECTIONS.includes(store.get("ui.systemSec")) ? store.get("ui.systemSec") : "sec-chat";
  const visible = (id) => section === id && isViewVisible("system") && !document.hidden;

  // ---------- chat + players ----------
  const chatLog = byId("chat-log");
  const clock = (iso) => { const d = new Date(iso); return Number.isNaN(d.getTime()) ? "" : d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }); };
  onChat((entries) => {
    const atBottom = chatLog.scrollHeight - chatLog.scrollTop - chatLog.clientHeight < 30;
    for (const e of entries) {
      const li = el("li", e.muted ? "muted" : "");
      li.append(el("span", "t", clock(e.time)));
      if (e.sender) li.append(el("span", "who", (e.friend ? "★ " : "") + e.sender + ":"));
      li.append(el("span", "", (e.muted ? "[muted] " : "") + (e.message || "")));
      chatLog.append(li);
    }
    while (chatLog.children.length > 300) chatLog.firstElementChild.remove();
    if (atBottom) chatLog.scrollTop = chatLog.scrollHeight;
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
      chatBox.placeholder = d.active ? "Message the Realm (Enter sends)" : "Join a game to chat";
      byId("chat-send").disabled = !d.active;
      byId("online-list").replaceChildren(...online.map((p) => {
        const isFr = p.friend || friendSet.has(p.name.toLowerCase());
        const isMu = mutedSet.has(p.name.toLowerCase());
        const c = el("span", "chip" + (isFr ? " on" : ""));
        c.append(document.createTextNode((isFr ? "★ " : "") + p.name));
        if (p.in_range) c.append(el("span", "k", "near"));
        const fb = el("button", "ib", isFr ? "★" : "☆");
        fb.type = "button"; fb.title = isFr ? "Remove friend" : "Add friend";
        fb.disabled = !d.active;
        fb.addEventListener("click", () => socialCmd((isFr ? ".friend remove " : ".friend add ") + p.name));
        const mb = el("button", "ib", isMu ? "🔊" : "🔇");
        mb.type = "button"; mb.title = isMu ? "Unmute player" : "Mute player";
        mb.disabled = !d.active;
        mb.addEventListener("click", () => socialCmd((isMu ? ".unmute " : ".mute ") + p.name));
        c.append(fb, mb);
        return c;
      }));
      const fmBar = byId("friends-mutes-bar");
      if (fmBar) {
        const pills = [];
        for (const f of friends) {
          const chip = el("span", "chip on");
          chip.append(document.createTextNode("★ " + f));
          const x = el("button", "ib", "×");
          x.type = "button"; x.title = "Remove friend " + f; x.disabled = !d.active;
          x.addEventListener("click", () => socialCmd(".friend remove " + f));
          chip.append(x);
          pills.push(chip);
        }
        for (const m of muted) {
          const chip = el("span", "chip");
          chip.append(document.createTextNode("🔇 " + m));
          const x = el("button", "ib", "×");
          x.type = "button"; x.title = "Unmute " + m; x.disabled = !d.active;
          x.addEventListener("click", () => socialCmd(".unmute " + m));
          chip.append(x);
          pills.push(chip);
        }
        fmBar.replaceChildren(...pills);
      }
      const seen = (d.players || []).filter((p) => !p.online).sort((a, b) => String(b.last_seen).localeCompare(String(a.last_seen))).slice(0, 30);
      byId("seen-list").replaceChildren(...(seen.length ? seen.map((p) => {
        const isFr = p.friend || friendSet.has(p.name.toLowerCase());
        const isMu = mutedSet.has(p.name.toLowerCase());
        const li = el("li");
        li.append(el("span", "name", (isFr ? "★ " : "") + p.name), el("span", "muted small", new Date(p.last_seen).toLocaleString()));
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
  chatInput.addEventListener("input", () => { byId("chat-count").textContent = Array.from(chatInput.value).length + "/256"; });
  byId("chat-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const message = chatInput.value.trim();
    if (!message) return;
    const btn = byId("chat-send");
    btn.disabled = true;
    try { await request("/api/chat/send", { message }); chatInput.value = ""; byId("chat-count").textContent = "0/256"; window.pullChat?.(true); }
    catch (err) { toast(err.message, { error: true }); }
    finally { btn.disabled = chatInput.disabled; }
  });
  byId("refresh-players").addEventListener("click", pollPlayers);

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

  // ---------- settings ----------
  byId("reset-ui").addEventListener("click", () => {
    store.clear("ui.");
    toast("Layout memory cleared (pins kept). Reload to start fresh.");
  });

  // ---------- help: generated from COMMANDS so it never drifts ----------
  function renderHelp() {
    const box = byId("help-commands");
    const dl = el("dl");
    for (const sec of helpSections(COMMANDS)) {
      const dd = el("dd");
      sec.items.forEach((c, i) => {
        if (i) dd.append(document.createTextNode(" · "));
        const code = el("code", "cmd", c.cmd);
        code.title = (c.args ? c.cmd + " " + c.args + " — " : "") + c.hint;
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
    if (visible("sec-chat")) { window.pullChat?.(true); pollPlayers(); window.markChatRead?.(); }
    if (visible("sec-logs")) pollLogs();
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
