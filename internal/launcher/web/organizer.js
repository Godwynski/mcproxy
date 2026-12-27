// Organizer panel (Jobs): sort the inventory or the open chest, put things away, fetch a kit, and sort
// a whole storage room. Fetches only while its panel is on screen.
(() => {
  const full = (name) => (name.includes(":") ? name : "minecraft:" + name);
  // "Iron Ingot" and "iron_ingot" are both minecraft:iron_ingot.
  const typed = (id) => { const v = byId(id).value.trim().toLowerCase().replace(/\s+/g, "_"); return v && full(v); };
  const BUSY = ["working", "scanning", "running"];
  const MODES = { auto: "Organizer decides", only: "Only chosen things", overflow: "Overflow", take: "Empty it", ignore: "Leave it alone" };
  const SLOTS = [...Array.from({ length: 27 }, (_, i) => i + 9), 0, 1, 2, 3, 4, 5, 6, 7, 8]; // drawn as in the game: hotbar last
  let status = null, connected = null, reason = "", gen = 0, busy = false, again = false;
  let settings = {}, moduleOn = null;
  let queue = Promise.resolve();
  let editing = ""; // the container whose rule is open
  const rows = new Map(); // container id -> its row

  const shown = () => window.isJobVisible?.("organize") && !document.hidden;
  const items = () => window.liveState?.()?.items || [];

  async function refresh() {
    if (!shown()) return;
    if (busy) { again = true; return; }
    busy = true;
    const asked = gen;
    try {
      const d = await request("/api/organizer");
      if (asked === gen) { take(d); render(); } // an answer from before the last press is old
      else again = true;
    } catch (e) { connected = false; status = null; reason = e.message; render(); }
    finally { busy = false; }
    if (again) { again = false; await refresh(); }
  }
  function take(d) {
    connected = Boolean(d.in_game);
    status = connected ? d.status : null;
    reason = d.reason || "";
  }

  // One press at a time, in the order they were made.
  function act(body) {
    return change(() => body);
  }
  // make sees the newest status, so a list is never saved over with an old copy of it.
  function change(make, done) {
    queue = queue.then(async () => {
      try {
        const d = await request("/api/organizer");
        take(d);
        if (!status) throw new Error("Join a game first.");
        const body = make(status);
        if (!body) return;
        gen++;
        await request("/api/organizer/action", body);
        gen++;
        done?.();
      } catch (e) { toast(e.message, { error: true }); }
      await refresh();
    });
    return queue;
  }

  // A second press within five seconds runs it. label says what it will do.
  function twice(id, label, run, needed = () => true) {
    const b = byId(id);
    let timer = 0;
    const calm = () => { clearTimeout(timer); b.dataset.armed = ""; b.textContent = b.dataset.label; };
    b.addEventListener("click", () => {
      if (b.disabled) return;
      if (b.dataset.armed || !needed()) { if (b.dataset.armed) calm(); run(); return; }
      b.dataset.label = b.textContent;
      b.dataset.armed = "1";
      b.textContent = label();
      timer = setTimeout(calm, 5000);
    });
  }

  function gate(id, why) {
    const b = byId(id);
    b.disabled = Boolean(why);
    b.title = why;
  }
  // Rebuilds a list only when it changed, so nothing disappears under the pointer.
  function fill(id, data, build) {
    const node = byId(id), sig = JSON.stringify(data);
    if (node.dataset.sig === sig) return;
    node.dataset.sig = sig;
    node.replaceChildren(...build());
  }
  function button(cls, text, run, label) {
    const b = el("button", cls, text);
    b.type = "button";
    if (label) b.setAttribute("aria-label", label);
    b.addEventListener("click", run);
    return b;
  }
  const li = (...nodes) => { const n = el("li"); n.append(...nodes); return n; };
  // For narrow tiles: initials, or the first letters of a single word, so dirt and diamond differ.
  const short = (name) => (name.includes(" ") ? name.split(" ").map((x) => x[0]).join("") : name).slice(0, 3);

  // ---------- what goes on ----------
  function renderNow() {
    const s = status, state = s?.state;
    const notes = [];
    if (connected === false) notes.push(reason && !/game|connect/i.test(reason) ? reason : "Not connected. Join a game to use the Organizer.");
    if (moduleOn === false) notes.push("The Organizer is switched off. Any button here switches it on; until then chests are not sorted when you open them.");
    if (s?.unsaved) notes.push("The saved Organizer file is damaged and is left as it is, so changes made now are not kept.");
    byId("org-note").textContent = notes.join(" ");
    byId("org-note").hidden = !notes.length;
    const active = BUSY.includes(state) || state === "paused";
    byId("org-now").hidden = !active;
    const progress = byId("org-progress");
    progress.hidden = !(active && s.total > 0);
    if (!progress.hidden) { progress.max = s.total; progress.value = Math.min(s.done, s.total); }
    byId("org-activity").textContent = !active ? "" : (state === "paused" ? "Paused" : s.activity || "Working") +
      (s.total > 0 ? `, ${s.done} of ${s.total}${state === "scanning" ? " chests looked into" : " moves"}` : "");
    byId("organize-line").textContent = { working: "Working", scanning: "Scanning", running: "Sorting", paused: "Paused", done: "Done" }[state] || "";
    byId("org-pause").hidden = state !== "running";
    byId("org-resume").hidden = state !== "paused";
    byId("org-stop").hidden = !active;
    fill("org-notes", (s?.notes || []).slice(-4), () => (s?.notes || []).slice(-4).reverse().map((n) => el("li", "", n)));
  }

  // ---------- buttons that can or cannot be pressed ----------
  function renderButtons() {
    const s = status;
    const off = !s ? "Join a game first." : BUSY.includes(s.state) ? "The Organizer is working. Stop it first." : "";
    const chest = off || (s.chest ? "" : "Open a chest in the game first.");
    for (const id of ["org-sort-inv", "org-save-hotbar"]) gate(id, off);
    gate("org-restore-hotbar", off || (s.hotbar.length ? "" : "Save a hotbar first."));
    for (const id of ["org-sort-open", "org-matching", "org-put-all", "org-take-all"]) gate(id, chest);
    byId("org-chest-why").textContent = chest;
    byId("org-chest-row").hidden = Boolean(chest);
    gate("org-unload", off);
    gate("org-restock", off || (Object.keys(s.kit).length ? "" : "Add something to your kit first."));
    const area = off || (s.area ? "" : "Mark the area first (step 1).");
    gate("org-around", off);
    gate("org-corners", off);
    gate("org-forget", off || (s.area ? "" : "No area is marked."));
    gate("org-scan", area);
    const scanned = s?.containers.some((c) => c.looked);
    gate("org-plan-make", area || (scanned ? "" : "Scan first (step 2)."));
    gate("org-plan-drop", off || (s.plan ? "" : "There is no plan."));
    gate("org-start", area || (s.state === "paused" ? "Paused. Press Resume above." : !s.plan ? "Make a plan first (step 3)." : s.plan.moves ? "" : "Nothing needs to move."));
    byId("org-forget").hidden = !s?.area;
    byId("org-plan-drop").hidden = !s?.plan;
    // One green button: the open chest, else a ready plan, else the inventory.
    const main = !chest ? "org-sort-open" : !byId("org-start").disabled ? "org-start" : "org-sort-inv";
    for (const id of ["org-sort-inv", "org-sort-open", "org-start"]) byId(id).classList.toggle("primary", id === main);
    const drop = junkHere();
    gate("org-drop", off || (!on("junk") ? "Switch on throwing away junk first." : !s.junk.length ? "The junk list is empty." : !drop.length ? "You carry nothing from the junk list." : ""));
    for (const id of ["org-kit-add", "org-junk-add"]) gate(id, s ? "" : "Join a game first.");
  }

  // ---------- 1: inventory ----------
  function renderSlots() {
    const have = new Map(items().map((i) => [i.slot, i])), locked = new Set(status?.locked || []);
    const grid = byId("org-slots");
    if (grid.children.length !== 36) {
      grid.replaceChildren(...SLOTS.map((n) => {
        const b = button("slot org-slot" + (n < 9 ? " hot" : ""), "", () => change((s) => ({
          action: "lock_slots", slots: s.locked.includes(n) ? s.locked.filter((x) => x !== n) : [...s.locked, n],
        })));
        b.dataset.slot = String(n);
        return b;
      }));
    }
    for (const b of grid.children) {
      const n = Number(b.dataset.slot), it = have.get(n), lock = locked.has(n);
      b.disabled = !status;
      const sig = JSON.stringify([it?.name, it?.count, lock]);
      if (b.dataset.sig === sig) continue;
      b.dataset.sig = sig;
      const name = it ? itemLabel(it.name) : "";
      const where = n < 9 ? "Hotbar " + (n + 1) : "Slot " + (n + 1);
      b.setAttribute("aria-pressed", String(lock));
      b.setAttribute("aria-label", `${where}: ${it ? `${it.count} ${name}` : "empty"}${lock ? ", locked" : ""}`);
      b.title = b.getAttribute("aria-label") + (lock ? ". Click to unlock." : ". Click to lock.");
      // Narrow tiles show initials, so no name is cut in half; the full name is in the title.
      b.replaceChildren(el("span", "long", name), el("span", "short", short(name)),
        el("b", "", it && it.count > 1 ? it.count : ""), ...(lock ? [el("i", "ic sm ic-check")] : []));
    }
  }

  // ---------- 3: kit ----------
  function setKit(name, n, done) {
    const had = status?.kit[name];
    return change((s) => {
      const kit = { ...s.kit };
      if (n) kit[name] = n; else delete kit[name];
      return { action: "set_kit", kit };
    }, () => { done?.(); if (!n && had) toast(`Took ${itemLabel(name)} out of your kit`, { action: { label: "Undo", run: () => setKit(name, had) } }); });
  }
  function renderKit() {
    const kit = Object.entries(status?.kit || {}).sort((a, b) => a[0].localeCompare(b[0]));
    byId("org-kit-h").textContent = "My kit" + (kit.length ? ` (${kit.length})` : "");
    fill("org-kit", [kit, Boolean(status)], () => (kit.length
      ? kit.map(([name, n]) => {
        const end = el("span", "end");
        end.append(button("btn sm", "Remove", () => setKit(name, 0), "Remove " + itemLabel(name) + " from the kit"));
        return li(el("span", "name", itemLabel(name)), el("span", "num-text", "×" + n), end);
      })
      : [el("li", "muted small", status ? "Your kit is empty. Add what you always want to carry, then press Restock my kit." : "Join a game to see your kit.")]));
  }

  // ---------- 4: storage ----------
  function renderArea() {
    const a = status?.area;
    byId("org-area").textContent = !status ? "" : !a ? "No area marked yet."
      : `From ${a.min.join(" ")} to ${a.max.join(" ")} (${a.max[0] - a.min[0] + 1} × ${a.max[1] - a.min[1] + 1} × ${a.max[2] - a.min[2] + 1} blocks).`;
    const p = status?.plan;
    byId("org-plan").textContent = !status ? "" : p
      ? (p.moves ? `${p.misplaced} stacks are in the wrong place. The plan takes ${p.moves} moves. Nothing moves before you press Start.` : "Everything is where it belongs.")
      : status.containers.some((c) => c.looked) ? "No plan yet." : "A plan comes after the scan.";
    fill("org-plan-notes", p?.notes || [], () => (p?.notes || []).map((n) => el("li", "", n)));
  }
  const ruleText = (r, names) => (r?.mode === "only" ? "Only " + (r.want || []).map((w) => wantText(w, names)).join(", ") : MODES[r?.mode] || MODES.auto);
  const wantText = (w, names) => (w[0] === "@" ? names.get(w.slice(1)) || w.slice(1) : itemLabel(w));
  const groupNames = () => new Map((status?.categories || []).map((c) => [c.ID, c.Name]));

  function row(id) {
    const node = el("li"), head = el("span", "name"), facts = el("span", "muted small num-text"), holds = el("span", "org-holds"),
      plan = el("span", "org-holds small"), problem = el("span", "err small"), end = el("span", "end");
    const rule = button("btn sm", "", () => openRule(id));
    end.append(rule);
    node.append(head, facts, end, holds, plan, problem);
    return { node, head, facts, holds, plan, problem, rule, sig: "", text: "" };
  }
  function renderList() {
    const list = status?.containers || [], names = groupNames();
    for (const c of list) {
      let r = rows.get(c.id);
      if (!r) rows.set(c.id, (r = row(c.id)));
      const sig = JSON.stringify([c, Math.round(c.distance)]);
      if (r.sig === sig) continue;
      r.sig = sig;
      const holds = c.items.slice(0, 4).map((i) => `${itemLabel(i.name)} ×${i.count}`).join(", ") + (c.items.length > 4 ? ` and ${c.items.length - 4} more` : "");
      r.problemText = c.problem || "";
      r.looked = c.looked;
      r.head.textContent = `${c.pair ? "double " : ""}${c.kind} at ${c.pos.join(" ")}`;
      r.facts.textContent = `${Math.round(c.distance)} blocks away` + (c.looked ? `, ${c.used} of ${c.slots} slots full` : "");
      r.holds.textContent = !c.looked ? "Not looked into yet." : holds || "Empty.";
      r.holds.title = c.items.map((i) => `${itemLabel(i.name)} ×${i.count}`).join(", ");
      r.plan.textContent = c.planned ? "Plan: " + ruleText(c.planned, names) : "";
      r.problem.textContent = r.problemText && "Problem: " + r.problemText;
      r.rule.textContent = "Rule: " + (MODES[c.rule.mode] || MODES.auto);
      r.rule.setAttribute("aria-label", "Rule for the " + r.head.textContent);
      r.text = [r.head.textContent, ...c.items.map((i) => itemLabel(i.name)), r.plan.textContent, ruleText(c.rule, names), r.problemText].join(" ").toLowerCase();
    }
    const ids = list.map((c) => c.id);
    for (const id of rows.keys()) if (!ids.includes(id)) rows.delete(id);
    fill("org-list", ids, () => ids.map((id) => rows.get(id).node));
    filter();
  }
  function filter() {
    const words = byId("org-filter").value.trim().toLowerCase().split(/\s+/).filter(Boolean), show = byId("org-show").value;
    let seen = 0;
    for (const r of rows.values()) {
      const ok = words.every((w) => r.text.includes(w)) && (show !== "problem" || r.problemText) && (show !== "unlooked" || !r.looked);
      r.node.hidden = !ok;
      if (ok) seen++;
    }
    for (const id of ["org-filter", "org-show"]) byId(id).hidden = !rows.size;
    byId("org-count").textContent = !status ? "Join a game to see your containers." : !rows.size
      ? (status.area ? "No containers yet. Press Scan (step 2) to look into the chests of the area." : "Mark the area (step 1), then press Scan.")
      : seen === rows.size ? rows.size + " containers" : `${seen} of ${rows.size} containers`;
  }

  // ---------- the rule of one container ----------
  const ruleOf = (s) => s?.containers.find((c) => c.id === editing);
  function openRule(id) {
    editing = id;
    byId("org-rule").hidden = false;
    byId("org-rule-mode").value = "";
    byId("org-rule-item").value = "";
    renderRule();
    byId("org-rule").focus();
  }
  function closeRule() { editing = ""; byId("org-rule").hidden = true; }
  function renderRule() {
    if (!editing) return;
    const c = ruleOf(status);
    if (!c) { closeRule(); return; }
    const names = groupNames(), mode = byId("org-rule-mode");
    byId("org-rule-name").textContent = `${c.kind} at ${c.pos.join(" ")}`;
    // "Only chosen things" is saved with its first choice, so until then the list shows what you picked.
    if (document.activeElement !== mode && mode.dataset.picked !== editing) mode.value = c.rule.mode;
    const only = mode.value === "only", want = c.rule.mode === "only" ? c.rule.want || [] : [];
    byId("org-rule-only").hidden = !only;
    fill("org-rule-wants", [want, c.id], () => (want.length ? want.map((w) => {
      const chip = el("span", "chip on", wantText(w, names));
      chip.append(button("ib ic-x", "", () => dropWant(w), "Remove " + wantText(w, names)));
      return chip;
    }) : [el("span", "muted small", "Choose at least one group or item.")]));
    fill("org-rule-group", status.categories, () => [["", "Add a group…"], ...status.categories.map((g) => ["@" + g.ID, g.Name])].map(([v, t]) => {
      const o = el("option", "", t);
      o.value = v;
      return o;
    }));
  }
  function sendRule(make, done) {
    const id = editing;
    return change((s) => {
      const c = s.containers.find((x) => x.id === id);
      const rule = c && make(c.rule);
      return rule ? { action: "set_rule", container: id, rule } : null;
    }, () => { done?.(); delete byId("org-rule-mode").dataset.picked; });
  }
  const wants = (r) => (r.mode === "only" ? r.want || [] : []);
  const addWant = (w, done) => sendRule((r) => ({ mode: "only", want: [...wants(r).filter((x) => x !== w), w] }), done);
  const dropWant = (w) => sendRule((r) => {
    const rest = wants(r).filter((x) => x !== w);
    return rest.length ? { mode: "only", want: rest } : { mode: "auto" };
  });

  // ---------- 5: junk ----------
  const on = (id) => settings[id] === true || settings[id] === "true";
  // What "Throw away junk" would take now: locked slots stay, and the hotbar unless it is moved too.
  function junkHere() {
    const list = status?.junk || [], locked = status?.locked || [], total = new Map();
    for (const i of items()) {
      if (i.slot < 36 && (i.slot >= 9 || on("hotbar")) && !locked.includes(i.slot) && list.includes(full(i.name))) total.set(i.name, (total.get(i.name) || 0) + i.count);
    }
    return [...total];
  }
  function setJunk(name, add, done) {
    return change((s) => ({ action: "set_junk", items: add ? [...s.junk.filter((x) => x !== name), name] : s.junk.filter((x) => x !== name) }),
      () => { done?.(); if (!add) toast(`Took ${itemLabel(name)} off the junk list`, { action: { label: "Undo", run: () => setJunk(name, true) } }); });
  }
  function renderJunk() {
    const list = status?.junk || [];
    byId("org-junk-h").textContent = "Junk" + (list.length ? ` (${list.length})` : "");
    fill("org-junk-list", [list, Boolean(status)], () => (list.length ? list.map((name) => {
      const end = el("span", "end");
      end.append(button("btn sm", "Remove", () => setJunk(name, false), "Remove " + itemLabel(name) + " from the junk list"));
      return li(el("span", "name", itemLabel(name)), end);
    }) : [el("li", "muted small", status ? "Nothing is junk. Nothing is ever thrown away unless it is on this list." : "Join a game to see your junk list.")]));
  }

  // Item names to choose from while typing: what you carry and what the scan saw.
  function renderNames() {
    const names = new Set(items().map((i) => itemLabel(i.name)));
    for (const c of status?.containers || []) for (const i of c.items) names.add(itemLabel(i.name));
    const list = [...names].sort();
    fill("org-items", list, () => list.map((n) => { const o = el("option"); o.value = n; return o; }));
  }

  function render() {
    renderNow();
    renderSlots();
    renderKit();
    renderArea();
    renderList();
    renderRule();
    renderJunk();
    renderNames();
    renderButtons();
  }

  // ---------- settings ----------
  const CHECKS = { "org-hotbar": "hotbar", "org-sort-opened": "sort_opened", "org-pack": "pack", "org-keep": "keep_layout", "org-unpack": "unpack", "org-ender": "ender", "org-junk": "junk" };
  const VALUES = { "org-order": "order", "org-distance": "distance" };
  onModules((data) => {
    const m = (data.items || []).find((x) => x.hack_id === "organizer");
    settings = m?.settings || {};
    moduleOn = m ? m.state === "On" : null;
    for (const [id, key] of Object.entries(CHECKS)) if (settings[key] !== undefined && document.activeElement !== byId(id)) byId(id).checked = on(key);
    for (const [id, key] of Object.entries(VALUES)) if (settings[key] !== undefined && document.activeElement !== byId(id)) byId(id).value = settings[key];
    if (shown()) { renderNow(); renderButtons(); }
  });
  for (const [id, key] of Object.entries(CHECKS)) byId(id).addEventListener("change", async (e) => {
    const value = e.target.checked;
    await window.setOption("organizer", key, value);
    // Sorting opened chests only happens while the module is on.
    if (key === "sort_opened" && value && moduleOn === false) {
      try { await request("/api/hack/toggle", { id: "organizer", on: true }); } catch (err) { toast(err.message, { error: true }); }
      window.refreshModules?.();
    }
    refresh();
  });
  for (const [id, key] of Object.entries(VALUES)) byId(id).addEventListener("change", (e) => window.setOption("organizer", key, e.target.value));

  // ---------- buttons ----------
  for (const [id, action] of Object.entries({
    "org-sort-inv": "sort_inventory", "org-restore-hotbar": "restore_hotbar", "org-sort-open": "sort_open", "org-matching": "put_matching",
    "org-put-all": "put_all", "org-take-all": "take_all", "org-unload": "unload", "org-restock": "restock", "org-scan": "scan",
    "org-plan-make": "plan", "org-plan-drop": "undo_plan", "org-start": "start", "org-pause": "pause", "org-resume": "resume", "org-stop": "stop",
  })) byId(id).addEventListener("click", () => act({ action }));
  twice("org-save-hotbar", () => "Click again to replace the saved hotbar", () => act({ action: "save_hotbar" }), () => Boolean(status?.hotbar.length));
  twice("org-drop", () => "Click again: throw away " + junkHere().map(([name, n]) => `${n} ${itemLabel(name)}`).join(", "), () => act({ action: "drop_junk" }));

  // A new area throws away the scan, so that takes a second press once there is one.
  const scanned = () => Boolean(status?.containers.length);
  const LOSES = () => "Click again: the scan is thrown away";
  const setArea = (area) => act({ action: "set_area", area });
  const here = () => {
    const s = window.liveState?.();
    if (!s) toast("Waiting for your position: join a game first.", { error: true });
    return s && { x: Math.floor(s.x), y: standY(s.y), z: Math.floor(s.z), dimension: s.dimension };
  };
  twice("org-around", LOSES, () => {
    const p = here();
    if (!p) return;
    const n = Math.max(1, Math.min(63, intOr(byId("org-size").value.trim(), 8)));
    setArea({ dimension: p.dimension, min: [p.x - n, p.y - 3, p.z - n], max: [p.x + n, p.y + 8, p.z + n] });
  }, scanned);
  let cornerDimension = null; // of the corners in the boxes; null means where you are
  twice("org-corners", LOSES, () => {
    const v = ["org-x1", "org-y1", "org-z1", "org-x2", "org-y2", "org-z2"].map((id) => intOr(byId(id).value.trim(), null));
    const dimension = cornerDimension ?? window.liveState?.()?.dimension;
    if (v.includes(null)) { toast("Enter X, Y and Z of both corners.", { error: true }); return; }
    if (dimension === undefined) { toast("Join a game first.", { error: true }); return; }
    setArea({ dimension, min: v.slice(0, 3), max: v.slice(3) });
    cornerDimension = null; // a map pick counts once; corners typed later are where you are
  }, scanned);
  twice("org-forget", LOSES, () => setArea(null), scanned);
  function corner(n, p) {
    cornerDimension = p.dimension ?? null;
    byId("org-x" + n).value = String(Math.floor(p.x));
    byId("org-y" + n).value = String(Math.floor(p.y));
    byId("org-z" + n).value = String(Math.floor(p.z));
  }
  for (const n of [1, 2]) byId("org-here" + n).addEventListener("click", () => { const p = here(); if (p) corner(n, p); });
  // "Pick on map" on the Map view ends here.
  window.setOrganizerCorner = (target, x, y, z, dimension) => {
    corner(target === "org2" ? 2 : 1, { x, y, z, dimension });
    window.showJob?.("organize");
    toast("Corner set. Press Use these corners when both are filled in.");
  };

  byId("org-kit-form").addEventListener("submit", (e) => {
    e.preventDefault();
    const name = typed("org-kit-item"), n = intOr(byId("org-kit-n").value.trim(), null);
    if (!name || n === null || n < 1) { toast("Choose an item and a number.", { error: true }); return; }
    setKit(name, n, () => { byId("org-kit-item").value = ""; }); // kept when the proxy refuses
  });
  byId("org-junk-form").addEventListener("submit", (e) => {
    e.preventDefault();
    const name = typed("org-junk-item");
    if (!name) { toast("Choose an item.", { error: true }); return; }
    setJunk(name, true, () => { byId("org-junk-item").value = ""; });
  });
  byId("org-filter").addEventListener("input", filter);
  byId("org-show").addEventListener("change", filter);
  byId("org-rule-close").addEventListener("click", closeRule);
  byId("org-rule").addEventListener("keydown", (e) => { if (e.key === "Escape") closeRule(); });
  byId("org-rule-mode").addEventListener("change", (e) => {
    const mode = e.target.value;
    if (mode === "only") { e.target.dataset.picked = editing; renderRule(); return; }
    delete e.target.dataset.picked;
    sendRule(() => ({ mode }));
  });
  byId("org-rule-group").addEventListener("change", (e) => {
    const w = e.target.value;
    e.target.value = "";
    if (w) addWant(w);
  });
  byId("org-rule-form").addEventListener("submit", (e) => {
    e.preventDefault();
    const name = typed("org-rule-item");
    if (name) addWant(name, () => { byId("org-rule-item").value = ""; });
  });

  setInterval(refresh, 1000);
  window.addEventListener("launcher:job", refresh);
  window.addEventListener("launcher:view", refresh);
})();
