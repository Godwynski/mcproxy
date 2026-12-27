// The HUD: the strip at the bottom that every view shares, laid out like the game's own. Hearts and
// food, one line of news, the XP bar for the job that is running, and the hotbar: 1 to 5 open a view,
// 6 to 9 flip your first four pinned switches. The ground behind it is where you stand.
// Exposes: pressHotbar(n).
(() => {
  const LAST = "launcher.lastSession";
  const NEWS_MS = 30000;               // how long a warning holds the line
  const line = byId("hud-line");
  const bar = byId("xp");
  const pinsBox = byId("hot-pins");
  let open = new Map();                // running jobs: id -> { at, status }
  let health = null;
  let live = null;
  let news = null;                     // { text, level, at }
  let session = null;                  // { at, world, runs }
  let title0 = document.title;
  const prefs = () => normalizePrefs(store.get("launcher.prefs"));

  // ---------- hearts and food ----------
  let lastHp = null;
  function renderVitals() {
    const s = live;
    const hp = s ? Math.round(Number(s.health) || 0) : null;
    byId("hud-hp").replaceChildren(...(s ? [pipRow("heart", "Health", hp)] : []));
    byId("hud-food").replaceChildren(...(s ? [pipRow("food", "Food", Math.round(Number(s.hunger) || 0))] : []));
    byId("hud").classList.toggle("is-hurt", hp !== null && lastHp !== null && hp < lastHp);
    lastHp = hp;
  }

  // ---------- one line: a fresh warning first, then the job, else nothing ----------
  function renderLine() {
    const jobs = runningJobs(health);
    const job = jobs[0];
    const fresh = news && Date.now() - news.at < NEWS_MS ? news : null;
    const status = job ? jobStatus(job.id, live) : "";
    const p = job ? jobProgress(status) : null;
    line.textContent = fresh ? fresh.text : job ? `${job.label}${p ? ` ${p.percent}%` : ""}${jobs.length > 1 ? `, and ${jobs.length - 1} more` : ""}` : "";
    line.dataset.level = fresh ? fresh.level : "";
    line.title = fresh ? fresh.text : status;
    line.disabled = !fresh && !job;
    bar.hidden = !job;
    bar.classList.toggle("is-open-ended", Boolean(job) && !p);
    byId("xp-fill").style.width = p ? p.percent + "%" : job ? "100%" : "0";
    if (p) bar.setAttribute("aria-valuenow", String(p.percent)); else bar.removeAttribute("aria-valuenow");
    bar.setAttribute("aria-valuetext", p ? `${job.label}, ${p.done} of ${p.total}` : job ? job.label + " is running" : "Nothing is running");
    document.title = (fresh ? "(!) " : "") + (p ? `${p.percent}% ${job.label}` : job ? job.label : title0);
  }
  line.addEventListener("click", () => {
    const fresh = news && Date.now() - news.at < NEWS_MS;
    news = null;
    if (fresh) showView("home"); else { const job = runningJobs(health)[0]; if (job?.panel) window.showJob?.(job.id); else showView("home"); }
    renderLine();
  });
  onFeed((lines, first) => {
    if (first) return;                 // history, not news
    for (const l of lines) {
      const level = feedLevel(l.text);
      if (level) { news = { text: l.text, level, at: Date.now() }; window.announce?.(l.text, level); }
    }
    renderLine();
  });

  // ---------- a job that ends says so; the proxy keeps the history ----------
  function follow(h) {
    const r = trackRuns(open, h, live, Date.now());
    open = r.open;
    for (const run of r.ended) {
      const job = jobById(run.id);
      const label = job?.label || run.id;
      if (run.ms < 2000) continue;
      if (session) session.runs++;
      const p = jobProgress(run.status);
      toast(`${label} ended after ${spanText(run.ms)}${p ? `, ${p.done} of ${p.total} blocks` : ""}.`, {
        icon: job?.icon, timeout: 9000, action: job?.panel ? { label: "Open", run: () => window.showJob?.(run.id) } : undefined,
      });
      window.announce?.(label + " ended.", "done");
      window.dispatchEvent(new CustomEvent("launcher:runs"));
    }
  }

  // ---------- a session that ends leaves a summary for the join screen ----------
  function followSession(h) {
    const game = inGameFromHealth(h);
    if (game && !session) session = { at: Date.now() - (Number(h.session_seconds) || 0) * 1000, world: h.target_name || "", runs: 0 };
    if (!game && h && session) { // no health answer is an outage, not an ending
      store.set(LAST, { ended: Date.now(), ms: Date.now() - session.at, world: session.world, runs: session.runs });
      session = null;
      window.dispatchEvent(new CustomEvent("launcher:session"));
    }
  }

  // ---------- slots 6 to 9 ----------
  let pinned = [];
  const isOn = (m) => (m.hack_id ? m.state === "On" : Boolean(worldToggle(m)?.on));
  function flip(m) { window.toggleModule?.(m.hack_id || m.id, !isOn(m)); }
  function renderPins() {
    const items = (modulesCache && modulesCache.items) || [];
    pinned = hotbarPins(items, store.get("launcher.pins", null));
    const game = inGameFromHealth(health);
    const sig = JSON.stringify([game, pinned.map((m) => [m.id, isOn(m), m.available])]);
    if (pinsBox.dataset.sig === sig) return; // never swap a button out from under the mouse
    pinsBox.dataset.sig = sig;
    pinsBox.replaceChildren(...pinned.map((m, i) => {
      const look = moduleLook(m), on = isOn(m), n = i + 6;
      const b = el("button", "hot-slot" + (on ? " on" : ""));
      b.type = "button";
      b.setAttribute("aria-pressed", String(on));
      b.disabled = m.available === false || (m.transient && !game);
      b.title = b.disabled ? look.name + " needs an active game." : `${on ? "Turn off" : "Turn on"} ${look.name} (${n})`;
      b.append(el("span", "hot-n", n), el("i", "ic ic-" + look.icon), el("span", "hot-name", look.name));
      b.addEventListener("click", () => flip(m));
      return b;
    }));
  }
  window.pressHotbar = (n) => {
    if (n >= 1 && n <= 5) { showView(PANE_VIEWS[n - 1]); return true; }
    const b = pinsBox.children[n - 6];
    if (!b || b.disabled) return false;
    flip(pinned[n - 6]);
    return true;
  };

  // ---------- the ground you stand on ----------
  const CELL = 12;
  const canvas = byId("ground");
  let drawn = "";
  function drawGround() {
    const dim = STRATA[live?.dimension] ? live.dimension : 0;
    const y = live ? Math.floor(live.y) : 64;
    document.body.dataset.sky = skyTone(dim, y);
    const show = prefs().scenery;
    document.body.dataset.scenery = String(show);
    canvas.hidden = !show;
    if (!show) return;
    const cols = Math.ceil((canvas.clientWidth || 0) / CELL), rows = Math.ceil((canvas.clientHeight || 0) / CELL);
    const sig = [dim, y, cols, rows].join();
    if (sig === drawn || !cols || !rows) return;
    drawn = sig;
    canvas.width = cols;
    canvas.height = rows;
    const ctx = canvas.getContext("2d");
    ctx.clearRect(0, 0, cols, rows);
    for (let row = 0; row < rows; row++) for (let col = 0; col < cols; col++) {
      const color = groundBlock(dim, y, col, row);
      if (color) { ctx.fillStyle = color; ctx.fillRect(col, row, 1, 1); }
    }
  }
  window.addEventListener("resize", drawGround);
  window.addEventListener("launcher:prefs", () => { drawn = ""; drawGround(); });

  // ---------- wiring ----------
  onHealth((h, stale) => {
    health = h;
    const game = inGameFromHealth(h);
    document.body.dataset.game = String(game);
    if (!game && live) { live = null; lastHp = null; renderVitals(); drawGround(); }
    if (h && !stale) { follow(h); followSession(h); } // an outage ends nothing
    renderLine();
    renderPins();
  });
  onLive((d) => {
    live = d?.in_game && d.state ? d.state : null;
    renderVitals();
    renderLine();
    drawGround();
  });
  onModules(renderPins);
  window.addEventListener("launcher:pins", renderPins);
  drawGround();
})();
