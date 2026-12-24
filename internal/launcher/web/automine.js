// Auto Mine panel (Jobs): choose blocks from a layer view, a list of nearby kinds or X Y Z, and see
// what each chosen block is waiting for. Fetches only while its panel is on screen.
(() => {
  const canvas = byId("am-layer");
  const cellPx = 20;
  let view = null, colors = [], up = 0, busy = false;
  let cursor = null; // the cell the keyboard is on, {col, row}

  const act = async (line) => { await runCommand(line); refresh(); };

  async function refresh() {
    if (busy || !window.isJobVisible?.("automine") || document.hidden) return;
    busy = true;
    const asked = up;
    try {
      const d = await request("/api/automine?up=" + asked);
      if (asked === up) { view = d.in_game ? d.view : null; colors = d.colors || []; render(); }
    } catch { /* the page already shows when the proxy is gone */ }
    finally { busy = false; }
    if (asked !== up) refresh();
  }

  function render() {
    byId("am-pick").hidden = !view;
    byId("am-tap").setAttribute("aria-pressed", String(Boolean(view?.tapping)));
    byId("am-start").textContent = view?.enabled ? "Waiting for blocks" : "Start mining";
    if (!view) return;
    byId("am-level").textContent = "Y " + view.layer.y + (up ? ` (${up > 0 ? "+" : ""}${up})` : ", your feet");
    draw();
    renderTypes();
    renderNearby();
    renderMarks();
  }

  function chip(text, title, count, onClick) {
    const b = el("button", "chip", text);
    b.type = "button";
    b.title = title;
    if (count !== undefined) b.append(el("span", "n", String(count)));
    b.addEventListener("click", onClick);
    return b;
  }
  // Rebuilds a list only when it changed, so a button never disappears under the pointer.
  function fill(node, data, build) {
    const sig = JSON.stringify(data);
    if (node.dataset.sig === sig) return;
    node.dataset.sig = sig;
    node.replaceChildren(...build());
  }
  function renderTypes() {
    fill(byId("am-types"), view.types, () => (view.types.length
      ? view.types.map((t) => {
        const span = el("span", "chip on", itemLabel(t)), x = el("button", "ib ic-x");
        x.type = "button";
        x.setAttribute("aria-label", "Stop mining every " + itemLabel(t));
        x.addEventListener("click", () => act(".mark type remove " + t));
        span.append(x);
        return span;
      })
      : [el("span", "muted small", "None. Pick one below to mine every block of that kind you come near.")]));
  }
  function renderNearby() {
    const list = view.nearby.filter((n) => !view.types.includes(n.block));
    fill(byId("am-nearby"), list, () => list.map((n) => chip(itemLabel(n.block), "Mine every " + itemLabel(n.block), n.count, () => act(".mark type add " + n.block))));
  }
  function renderMarks() {
    const marks = view.marks.map((m) => ({ ...m, distance: Math.round(m.distance) }));
    byId("am-other").textContent = view.other ? `${view.other} more in another dimension` : "";
    byId("am-undo").disabled = byId("am-clear").disabled = !marks.length && !view.other;
    fill(byId("am-marks"), marks, () => (marks.length ? marks.map((m) => {
      const li = el("li"), end = el("span", "end"), x = el("button", "btn sm", "Remove");
      const state = m.state === "held" ? m.why : m.state === "digging" ? "being mined" : m.distance > 4 ? "out of reach" : "next";
      li.append(el("span", "name", itemLabel(m.block)), el("span", "num-text", `${m.x} ${m.y} ${m.z}`), el("span", "muted small", m.distance + " blocks away"), el("span", "small" + (m.state === "held" ? " err" : " muted"), state));
      x.type = "button";
      x.addEventListener("click", () => act(`.mark remove ${m.x} ${m.y} ${m.z}`));
      end.append(x);
      li.append(end);
      return li;
    }) : [el("li", "muted", "No blocks marked yet.")]));
  }

  // ---------- layer view ----------
  function draw() {
    const { size, x, y, z, cells, names } = view.layer, g = canvas.getContext("2d");
    canvas.width = canvas.height = size * cellPx;
    const open = (n) => /^minecraft:(cave_|void_)?air$/.test(n);
    for (let i = 0; i < cells.length; i++) {
      const name = names[cells[i]];
      g.fillStyle = name === undefined ? "#d3dade" : open(name) ? "#ffffff" : colors[cells[i]];
      g.fillRect((i % size) * cellPx, Math.floor(i / size) * cellPx, cellPx - 1, cellPx - 1);
    }
    for (const m of view.marks) {
      const col = m.x - x, row = m.z - z;
      if (m.y !== y || col < 0 || row < 0 || col >= size || row >= size) continue;
      g.strokeStyle = "#2b2d34"; g.lineWidth = 5; g.strokeRect(col * cellPx + 3, row * cellPx + 3, cellPx - 7, cellPx - 7);
      g.strokeStyle = m.state === "held" ? "#ff5a4a" : "#ffc83d"; g.lineWidth = 3; g.strokeRect(col * cellPx + 3, row * cellPx + 3, cellPx - 7, cellPx - 7);
    }
    const mid = (Math.floor(size / 2) + 0.5) * cellPx; // the player is always in the middle
    g.fillStyle = "#2149a6"; g.beginPath(); g.arc(mid, mid, 5, 0, 7); g.fill();
    g.strokeStyle = "#ffffff"; g.lineWidth = 2; g.stroke();
    if (cursor) { g.strokeStyle = "#2149a6"; g.lineWidth = 3; g.strokeRect(cursor.col * cellPx + 1, cursor.row * cellPx + 1, cellPx - 3, cellPx - 3); }
  }
  function describe(cell) {
    const at = view && autoMineCell(view.layer, cell.col, cell.row);
    byId("am-hover").textContent = !at ? "" : `${at.name ? itemLabel(at.name) : "not loaded"}, ${at.x} ${at.y} ${at.z}`;
  }
  function toggle(cell) {
    const line = view && autoMineToggle(view, cell.col, cell.row);
    if (line) act(line);
  }
  const cellOf = (e) => {
    const r = canvas.getBoundingClientRect(), size = view?.layer.size || 1;
    return { col: Math.floor(((e.clientX - r.left) / r.width) * size), row: Math.floor(((e.clientY - r.top) / r.height) * size) };
  };
  canvas.addEventListener("mousemove", (e) => describe(cellOf(e)));
  canvas.addEventListener("mouseleave", () => { byId("am-hover").textContent = ""; });
  canvas.addEventListener("click", (e) => { cursor = null; toggle(cellOf(e)); });
  canvas.addEventListener("blur", () => { cursor = null; if (view) draw(); });
  canvas.addEventListener("keydown", (e) => {
    if (!view) return;
    const move = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }[e.key];
    const last = view.layer.size - 1, at = cursor || { col: last / 2, row: last / 2 };
    if (move) cursor = { col: Math.max(0, Math.min(last, at.col + move[0])), row: Math.max(0, Math.min(last, at.row + move[1])) };
    else if (e.key === "PageUp" || e.key === "PageDown") level(e.key === "PageUp" ? 1 : -1);
    else if (e.key === "Enter" || e.key === " ") { cursor = at; toggle(at); }
    else return;
    e.preventDefault();
    if (cursor) describe(cursor);
    draw();
  });
  function level(step) {
    up = step === 0 ? 0 : Math.max(-64, Math.min(64, up + step));
    refresh();
  }
  byId("am-up").addEventListener("click", () => level(1));
  byId("am-down").addEventListener("click", () => level(-1));
  byId("am-feet").addEventListener("click", () => level(0));

  // ---------- buttons ----------
  byId("am-start").addEventListener("click", () => act(".mark start"));
  byId("am-stop").addEventListener("click", () => act(".mark stop"));
  byId("am-tap").addEventListener("click", () => act(".mark tap " + (view?.tapping ? "off" : "on")));
  byId("am-undo").addEventListener("click", () => act(".mark undo"));
  byId("am-clear").addEventListener("click", () => act(".mark clear"));
  for (const b of document.querySelectorAll("#job-automine [data-am]")) b.addEventListener("click", () => act(b.dataset.am));
  for (const b of document.querySelectorAll("#job-automine [data-am-key]")) b.addEventListener("click", () => window.captureKey(b.dataset.amKey, b, b.dataset.amName));
  byId("am-form").addEventListener("submit", (e) => {
    e.preventDefault();
    const c = ["am-x", "am-y", "am-z"].map((id) => intOr(byId(id).value.trim(), null));
    if (c.includes(null)) { toast("Enter X, Y and Z.", { error: true }); return; }
    act(".mark at " + c.join(" "));
  });
  byId("am-here").addEventListener("click", () => {
    const s = window.liveState();
    if (!s) { toast("Waiting for your position: join a game first.", { error: true }); return; }
    byId("am-x").value = Math.floor(s.x);
    byId("am-y").value = standY(s.y);
    byId("am-z").value = Math.floor(s.z);
  });

  setInterval(refresh, 1000);
  window.addEventListener("launcher:job", refresh);
  window.addEventListener("launcher:view", refresh);
})();
