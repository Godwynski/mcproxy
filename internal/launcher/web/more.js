// More: chat + players, logs, macros, full connection checks, settings, module reference.
// Polls only while the More view is on screen.
(() => {
  const active = () => isViewVisible("more") && !document.hidden;

  // ---------- chat + players ----------
  let chatSeq = 0;
  const chatLog = byId("chat-log");
  const clock = (iso) => { const d = new Date(iso); return Number.isNaN(d.getTime()) ? "" : d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }); };
  async function pollChat() {
    try {
      const data = await request("/api/chat?since=" + chatSeq);
      if (typeof data.next === "number" && data.next > chatSeq) chatSeq = data.next;
      const atBottom = chatLog.scrollHeight - chatLog.scrollTop - chatLog.clientHeight < 30;
      for (const e of data.entries || []) {
        const li = el("li", e.muted ? "muted" : "");
        li.append(el("span", "t", clock(e.time)));
        if (e.sender) li.append(el("span", "who", (e.friend ? "★ " : "") + e.sender + ":"));
        li.append(el("span", "", (e.muted ? "[muted] " : "") + (e.message || "")));
        chatLog.append(li);
      }
      while (chatLog.children.length > 300) chatLog.firstElementChild.remove();
      if (atBottom) chatLog.scrollTop = chatLog.scrollHeight;
    } catch { /* retry next tick */ }
  }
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
    try { await request("/api/chat/send", { message }); chatInput.value = ""; byId("chat-count").textContent = "0/256"; pollChat(); }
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

  // ---------- macros ----------
  const macroMsg = byId("macros-msg");
  const editor = byId("macros-editor");
  async function loadMacros(updateEditor) {
    try {
      const d = await request("/api/macros");
      byId("macros-path").textContent = d.path || "";
      const macros = d.macros || [];
      byId("macro-list").replaceChildren(...(macros.length ? macros.map((m) => {
        const li = el("li");
        li.append(el("span", "name", m.name));
        const parts = [m.trigger || "manual", `${m.steps} steps`];
        if (m.running) parts.push("RUNNING");
        if (m.last_error) parts.push("error: " + m.last_error);
        li.append(el("span", "muted small" + (m.last_error ? " err" : ""), parts.join(" · ")));
        const b = el("button", "btn sm" + (m.running ? " danger" : " primary"), m.running ? "Stop" : "Run");
        b.type = "button";
        b.addEventListener("click", () => macroAction(m.running ? "stop" : "run", m.name));
        const end = el("span", "end"); end.append(b); li.append(end);
        return li;
      }) : [el("li", "muted", "No macros. Add some in macros.json below.")]));
      if (updateEditor && document.activeElement !== editor) editor.value = d.raw || "";
    } catch (e) { macroMsg.textContent = e.message; }
  }
  async function macroAction(action, name) {
    try { await request("/api/macros", { action, name: name || "" }); macroMsg.textContent = ""; }
    catch (e) { macroMsg.textContent = e.message; }
    loadMacros(false);
  }
  byId("reload-btn").addEventListener("click", () => macroAction("reload"));
  byId("stop-all-btn").addEventListener("click", () => macroAction("stop", ""));
  byId("save-btn").addEventListener("click", async () => {
    try {
      const res = await fetch("/api/macros/file", { method: "PUT", headers: { "Content-Type": "application/json" }, body: editor.value });
      const d = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(d.error || "Save failed.");
      macroMsg.textContent = "Saved.";
      loadMacros(true);
    } catch (e) { macroMsg.textContent = e.message; }
  });

  // ---------- connection (full list lives here; Play shows failures only) ----------
  onHealth((h) => {
    if (!active()) return;
    renderChecks(byId("conn-all"), h, false);
    byId("conn-meta").textContent = connMeta(h) || (h ? h.bridge?.detail || "" : "Proxy offline.");
    byId("more-repair").disabled = window.hasGameSession();
  });
  byId("more-repair").addEventListener("click", (e) => window.repairBridge(e.currentTarget));

  // ---------- settings ----------
  byId("reset-ui").addEventListener("click", () => {
    store.clear("ui.");
    toast("Layout memory cleared (pins kept).");
  });

  // ---------- module reference ----------
  function renderReference(d) {
    const list = byId("modules");
    const items = (d.items || []).filter((m) => !m.hack_id);
    list.replaceChildren(...items.map((m) => {
      const li = el("li");
      li.append(el("span", "name", m.name), el("span", "muted small", m.state || ""));
      if (m.command) li.append(el("code", "cmd", m.command));
      li.title = m.available ? m.description : (m.reason || m.description);
      return li;
    }));
  }
  onModules(renderReference);

  // ---------- polling ----------
  function tick() {
    if (!active()) return;
    pollChat();
    pollLogs();
  }
  let slow = 0;
  setInterval(() => { tick(); if (active() && ++slow % 5 === 0) { pollPlayers(); loadMacros(false); } }, 2000);
  window.addEventListener("launcher:view", (e) => {
    if (e.detail === "more") { tick(); pollPlayers(); loadMacros(true); renderChecks(byId("conn-all"), lastHealth, false); }
  });
  // One section at a time: the sub-nav works as tabs. Help also holds Settings.
  const SECTIONS = ["sec-chat", "sec-logs", "binds-section", "sec-macros", "sec-conn", "sec-help", "sec-settings"];
  const subLinks = [...document.querySelectorAll("#view-more .subnav a[data-sec]")];
  function showMoreSection(id) {
    const show = moreSectionsFor(subLinks.map((a) => a.dataset.sec.split(" ")), id);
    const link = subLinks.find((a) => a.dataset.sec.split(" ")[0] === show[0]);
    for (const s of SECTIONS) { const n = byId(s); if (n) n.hidden = !show.includes(s); }
    for (const a of subLinks) { if (a === link) a.setAttribute("aria-current", "true"); else a.removeAttribute("aria-current"); }
    store.set("ui.moreSec", show[0]);
  }
  window.showMoreSection = showMoreSection;
  for (const a of subLinks) a.addEventListener("click", (e) => { e.preventDefault(); showMoreSection(a.dataset.sec.split(" ")[0]); });
  showMoreSection(store.get("ui.moreSec", "sec-chat"));
  if (isViewVisible("more")) { tick(); pollPlayers(); loadMacros(true); }
})();
