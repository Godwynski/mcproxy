// Modules: a wall of tiles, each an icon, a name and a few words. A tile is the switch; lit means on. Job-backed modules
// light up while running and open their job (Stop and settings live there); Realm add-ons are one info line.
// A gear opens that module in the one tray docked under the tiles. Exposes: toggleModule, showModsFilter, loadPreset, focusModule, renderModuleSettings.
(() => {
  const list = byId("panel");
  const search = byId("mod-search");
  const chipsBox = byId("mod-chips");
  const pending = new Map();   // keyOf -> wanted boolean
  const errors = new Map();    // keyOf -> message
  let filter = store.get("ui.modsFilter", "all");
  const sheet = byId("mod-sheet");
  const sheetBody = byId("mod-sheet-body");
  let openId = "";             // the one module whose settings are in the tray
  const savedPins = store.get("launcher.pins", null);
  let pins = new Set(Array.isArray(savedPins) ? savedPins : (typeof DEFAULT_STARTER_PINS !== "undefined" ? DEFAULT_STARTER_PINS : []));
  let data = { items: [], defaults: {}, in_game: false };
  const rows = new Map();      // id -> { root, sig }
  let settingWrites = 0;
  let settingIds = 0;

  const groupOf = (m) => categoryOf(m);
  const keyOf = (m) => m.hack_id || m.id; // what /api/hack/toggle and /api/hack/set call it
  const pinKey = (m) => (m.hack_id ? m.hack_id : "w:" + m.id);
  const isOn = (m) => (m.hack_id ? m.state === "On" : Boolean(worldToggle(m)?.on));
  let running = [];
  const isLive = () => (data.items || []).some((m) => m.hack_id && (m.state === "On" || m.state === "Off"));
  function canToggle(m) {
    const editable = isLive() && (worldToggle(m) || m.state === "On" || m.state === "Off") && m.available !== false;
    return editable && (data.in_game || !m.transient);
  }
  // Another tab may have pinned something since; with storage blocked, what this page holds stands.
  function readPins() { const saved = store.get("launcher.pins", null); if (Array.isArray(saved)) pins = new Set(saved); }
  function savePins() {
    store.set("launcher.pins", [...pins]);
    window.dispatchEvent(new CustomEvent("launcher:pins"));
  }

  // ---------- toggling ----------
  const findModule = (id) => (modulesCache?.items || []).find((x) => keyOf(x) === id);
  function setLocalState(id, state) {
    const m = findModule(id);
    if (m) { m.state = state; publishModules(modulesCache); }
  }
  async function toggleModule(id, on, opts = {}) {
    const m = findModule(id);
    if (!m || pending.has(id)) return;
    const before = m.state;
    if (!canToggle(m)) {
      toast(m.transient && !data.in_game ? m.name + " needs an active game session." : m.name + " can't be changed right now.", { error: true });
      return;
    }
    pending.set(id, on);
    errors.delete(id);
    setLocalState(id, (on ? "On" : "Off") + (/ \(.*\)$/.exec(before)?.[0] || ""));
    await window.holdModules(async () => {
      try {
        await request("/api/hack/toggle", { id, on });
        if (opts.undo || !on) toast(`${m.name} ${on ? "on" : "off"}`, { action: { label: "Undo", run: () => toggleModule(id, !on) }, timeout: 5000 });
      } catch (e) {
        errors.set(id, e.message);
        setTimeout(() => { if (errors.get(id) === e.message) { errors.delete(id); render(); } }, 8000); // it is about that one press
        setLocalState(id, before);
        toast(`${m.name}: ${e.message}`, { error: true });
      } finally {
        pending.delete(id);
      }
    });
    window.refreshModules();
  }
  window.toggleModule = toggleModule;
  window.toggleHackById = (id, on) => toggleModule(id, on);

  // ---------- filters ----------
  function visible(m) {
    const k = moduleKind(m);
    if (k === "addon" || k === "service") return false;
    if (!moduleMatches(m, search.value)) return false;
    if (filter === "on") return k === "switch" && isOn(m);
    if (filter === "pinned") return k === "switch" && pins.has(pinKey(m));
    if (filter !== "all") return groupOf(m) === filter;
    return true;
  }
  function renderChips() {
    const items = (data.items || []).filter((m) => { const k = moduleKind(m); return k !== "addon" && k !== "service"; });
    const counts = categoryCounts(items.map((m) => ({ ...m, state: isOn(m) ? "On" : "Off" })));
    const defs = [
      ["all", "All", 0],
      ["on", "On", onCount(items)],
      ["pinned", "Pinned", items.filter((m) => moduleKind(m) === "switch" && pins.has(pinKey(m))).length],
      ...Object.keys(counts).map((cat) => [cat, cat, 0]),
    ];
    if (!defs.some((d) => d[0] === filter)) filter = "all";
    const sig = JSON.stringify([defs, filter]);
    if (chipsBox.dataset.sig === sig) return;
    chipsBox.dataset.sig = sig;
    const tabs = defs.map(([id, label, n]) => {
      const b = el("button", "tab");
      b.type = "button";
      b.setAttribute("aria-pressed", String(id === filter));
      b.append(document.createTextNode(label));
      if (n) b.append(el("span", "n", String(n)));
      b.addEventListener("click", () => { filter = id; store.set("ui.modsFilter", id); closeIfFiltered(); render(); });
      return b;
    });
    tabs.splice(3, 0, el("span", "tabs-break")); // what state it is in, then what kind it is
    chipsBox.replaceChildren(...tabs);
  }
  window.showModsFilter = (f) => { filter = f; store.set("ui.modsFilter", f); search.value = ""; showView("modules"); render(); };

  search.addEventListener("input", () => { closeIfFiltered(); render(); });
  search.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && search.value) { e.preventDefault(); search.value = ""; render(); return; }
    if (e.key === "Enter") {
      e.preventDefault();
      const hit = singleMatch(hacksCache, search.value);
      if (hit) toggleModule(hit.hack_id, hit.state !== "On");
      else toast("Enter toggles only when exactly one module matches.");
    }
  });

  // ---------- settings ----------
  // A module's controls, under a heading per section (Go's Base.Section) when it has sections.
  function settingRows(m, opts = {}) {
    const hide = opts.hide ? new Set(opts.hide) : null;
    const only = opts.only ? new Set(opts.only) : null;
    const controls = (m.controls || []).filter((c) => {
      if (hide && hide.has(c.id)) return false;
      if (only && !only.has(c.id)) return false;
      return true;
    });
    const rows = [];
    for (const { group, controls: list } of groupControls(controls)) {
      if (group) rows.push(el("h4", "settings-h", group));
      rows.push(...list.map((c) => settingControl(m, c)));
    }
    return rows;
  }
  function settingControl(m, c) {
    const modKey = m.hack_id || m.id;
    const live = isLive() && m.available !== false && (m.id !== "xray" || c.id !== "search" || data.in_game);
    const def = data.defaults?.[modKey]?.[c.id];
    const row = el("div", "setting");
    const name = el("label", "s-name", c.name);
    if (!live) row.title = !isLive() ? "Proxy offline." : m.reason || "Join a game to search for a block.";
    const ctl = el("div", "s-ctl");
    const out = el("span", "s-out");
    out.setAttribute("role", "status");
    const writer = settingWriter(c.value, (value) => request("/api/hack/set", { id: modKey, setting: c.id, value }));
    let timer = null;
    let apply = () => {};
    let rev = 0;
    const save = (raw, delay = 0) => {
      clearTimeout(timer);
      const mine = ++rev;
      out.textContent = "Saving…";
      out.dataset.error = "false";
      const go = () => {
        settingWrites++;
        writer.save(String(raw)).then((v) => {
          c.value = v;
          if (mine === rev) {
            out.textContent = "Saved";
            setTimeout(() => { if (mine === rev) out.textContent = ""; }, 1500); // then the reset takes its place
          }
          reset.hidden = def === undefined || String(v) === String(def);
        }).catch((e) => {
          if (mine === rev) { apply(writer.value()); out.textContent = e.message; out.dataset.error = "true"; }
        }).finally(() => { settingWrites--; });
      };
      if (delay) timer = setTimeout(go, delay); else go();
    };
    const id = "set-" + modKey + "-" + c.id + "-" + ++settingIds; // two jobs can show the same setting
    name.htmlFor = id;
    if (c.type === "bool") {
      const input = el("input");
      row.classList.add("is-switch");
      input.type = "checkbox"; input.id = id; input.checked = c.value === "true"; input.disabled = !live;
      input.addEventListener("change", () => save(input.checked));
      apply = (v) => { input.checked = String(v) === "true"; };
      ctl.append(input);
    } else if (c.type === "enum") {
      const input = el("select", "sel sm");
      input.id = id; input.disabled = !live;
      for (const o of c.options || []) { const op = el("option", "", optionLabel(o)); op.value = o; op.selected = o === c.value; input.append(op); }
      input.addEventListener("change", () => save(input.value));
      apply = (v) => { input.value = String(v); };
      ctl.append(input);
    } else if (c.type === "text") {
      const input = el("input", "txt sm");
      input.id = id; input.value = c.value; input.disabled = !live;
      input.addEventListener("change", () => save(input.value));
      apply = (v) => { input.value = String(v); };
      ctl.append(input);
    } else {
      const step = c.type === "int" ? 1 : (c.step || 0.1);
      const bounded = typeof c.min === "number" && typeof c.max === "number" && c.max > c.min;
      const num = el("input", "num sm");
      num.type = "number"; num.id = id; num.step = step; num.value = c.value; num.disabled = !live;
      if (bounded) {
        num.min = c.min; num.max = c.max;
        const range = el("input");
        range.type = "range"; range.min = c.min; range.max = c.max; range.step = step; range.value = c.value; range.disabled = !live;
        range.setAttribute("aria-label", c.name + " slider");
        range.addEventListener("input", () => { num.value = range.value; save(range.value, 300); });
        ctl.append(range);
        apply = (v) => { num.value = String(v); range.value = String(v); };
        num.addEventListener("change", () => {
          const r = numericSetting(c, num.value);
          if (r.error) { out.textContent = r.error; out.dataset.error = "true"; return; }
          range.value = r.value; save(r.value, 200);
        });
      } else {
        apply = (v) => { num.value = String(v); };
        num.addEventListener("change", () => {
          const r = numericSetting(c, num.value);
          if (r.error) { out.textContent = r.error; out.dataset.error = "true"; return; }
          save(r.value, 200);
        });
      }
      ctl.append(num);
    }
    // The default only matters once a setting differs from it, so only then is it named.
    const plain = def === "" ? "empty" : def === "true" ? "on" : def === "false" ? "off" : def;
    const reset = el("button", "ib ic-undo");
    reset.type = "button";
    reset.title = "Reset to " + plain;
    reset.setAttribute("aria-label", `Reset ${c.name} to ${plain}`);
    reset.hidden = def === undefined || String(c.value) === String(def);
    reset.disabled = !live;
    reset.addEventListener("click", () => { apply(def); save(def); byId(id)?.focus({ preventScroll: true }); });
    row.append(name, ctl, out, reset);
    return row;
  }

  // What a tile does, and the button in its settings: switch the module, or open the view that owns it.
  function primary(m) {
    const kind = moduleKind(m);
    if (kind === "job") {
      const job = jobById(jobForModule(m.hack_id));
      return { opens: true, on: running.includes(job.id), label: "Open in Jobs", title: "Open " + job.label + " in Jobs", run: () => window.showJob?.(job.id) };
    }
    if (m.id === "waypoints") return { opens: true, on: false, label: "Open the map", title: "Open the map", run: () => showView("map") };
    if (kind !== "switch") return null;
    const on = isOn(m);
    const act = { on, label: on ? "Turn off" : "Turn on", title: m.description || m.name };
    act.disabled = !canToggle(m); // a switch still on its way keeps its focus; toggleModule ignores a second press
    if (act.disabled) act.title = !isLive() ? "Proxy offline." : m.transient && !data.in_game ? m.name + " needs an active game." : (m.reason || m.name + " can't be changed right now.");
    act.run = () => toggleModule(keyOf(m), !on);
    return act;
  }

  // ---------- every setting of one module back to its default ----------
  const changedSettings = (m) => {
    const def = data.defaults?.[keyOf(m)] || {};
    return (m.controls || []).filter((c) => def[c.id] !== undefined && String(def[c.id]) !== String(c.value));
  };
  async function writeSettings(m, values) {
    const failed = [];
    settingWrites++;
    try {
      for (const [setting, value] of values) {
        try { await request("/api/hack/set", { id: keyOf(m), setting, value: String(value) }); } catch { failed.push(setting); }
      }
    } finally { settingWrites--; }
    bodySig = "";
    await window.refreshModules();
    return failed;
  }
  async function resetModule(m) {
    const changed = changedSettings(m);
    if (!changed.length) return;
    const def = data.defaults[keyOf(m)], before = changed.map((c) => [c.id, c.value]);
    const failed = await writeSettings(m, changed.map((c) => [c.id, def[c.id]]));
    if (failed.length) toast(`${m.name}: could not reset ${failed.join(", ")}.`, { error: true });
    if (failed.length < changed.length) toast(`${m.name}: ${changed.length - failed.length} setting${changed.length - failed.length === 1 ? "" : "s"} back to default.`, { action: { label: "Undo", run: () => writeSettings(m, before) } });
  }

  // ---------- the settings tray ----------
  const openModule = () => (data.items || []).find((m) => m.id === openId);
  const tileOf = (id) => list.querySelector(`.mod[data-id="${CSS.escape(id)}"]`);
  let bodySig = "";
  function renderSheet() {
    const m = openModule();
    sheet.hidden = !m;
    if (!m) { bodySig = ""; return; }
    const act = primary(m);
    const go = byId("mod-sheet-go");
    const look = moduleLook(m);
    sheet.classList.toggle("is-on", Boolean(act?.on));
    byId("mod-sheet-name").textContent = m.name;
    go.hidden = !act;
    if (act) { go.textContent = act.label; go.disabled = Boolean(act.disabled); go.title = act.disabled ? act.title : ""; }
    const pin = byId("mod-sheet-pin");
    pin.hidden = moduleKind(m) !== "switch";
    pin.textContent = pins.has(pinKey(m)) ? "Pinned to Home" : "Pin to Home";
    pin.setAttribute("aria-pressed", String(pins.has(pinKey(m))));
    const bindAction = m.hack_id || m.command || "";
    const key = bindAction ? window.bindKeyFor?.(bindAction) || "" : "";
    byId("mod-sheet-key").hidden = !bindAction;
    byId("mod-sheet-key").textContent = key ? "Key: " + key : "Set key";
    const changed = moduleKind(m) === "job" ? 0 : changedSettings(m).length;
    byId("mod-sheet-reset").hidden = !changed;
    byId("mod-sheet-reset").textContent = `Reset ${changed} change${changed === 1 ? "" : "s"}`;
    byId("mod-sheet-default").hidden = m.id !== "coordinates";
    byId("mod-sheet-default").disabled = !data.in_game;

    // The settings are rebuilt only when they changed, and never while one of them is in use.
    const sig = JSON.stringify([m.id, isLive(), m.available, m.reason, (m.controls || []).map((c) => [c.id, c.value]), data.defaults?.[m.hack_id], data.in_game]);
    const sameModule = sheet.dataset.id === m.id;
    if (sig === bodySig || (sameModule && (settingWrites || sheetBody.contains(document.activeElement)))) return;
    bodySig = sig;
    sheet.dataset.id = m.id;
    byId("mod-sheet-icon").replaceChildren(iconWell(look.icon));
    const parts = [];
    if (m.description) parts.push(el("p", "", m.description));
    const risk = m.hack_id ? riskLevel(m.hack_id) : null;
    if (risk) {
      const line = el("p", "tray-risk");
      line.append(el("i", "ic sm ic-warn"), document.createTextNode(risk.title));
      parts.push(line);
    }
    if (m.reason) parts.push(el("p", "err", m.reason));
    const once = MODULE_ACTIONS[m.hack_id];
    if (once) parts.push(actionButtons(once));
    if (moduleKind(m) === "job") parts.push(el("p", "muted", "Its settings are in Jobs, under " + jobById(jobForModule(m.hack_id)).label + "."));
    else if ((m.controls || []).length) {
      const grid = el("div", "settings");
      grid.append(...settingRows(m));
      parts.push(grid);
    }
    if (m.hack_id === "gamelook") parts.push(packDownload());
    sheetBody.replaceChildren(...parts);
    if (!sameModule) sheetBody.scrollTop = 0;
  }
  // Game Look as a file, for a game that does not join through the proxy.
  function packDownload() {
    const row = el("div", "btn-row");
    const b = el("button", "btn sm", "Download the pack");
    b.type = "button";
    b.addEventListener("click", async () => {
      b.disabled = true;
      try {
        const response = await fetch("/api/gamelook/pack", { cache: "no-store" });
        if (!response.ok) throw new Error((await response.json().catch(() => null))?.error || "The pack could not be downloaded.");
        const a = el("a");
        a.href = URL.createObjectURL(await response.blob());
        a.download = "mcproxy-game-look.mcpack";
        a.click();
        setTimeout(() => URL.revokeObjectURL(a.href), 10000);
      } catch (e) { toast(e.message, { error: true }); } finally { b.disabled = false; }
    });
    row.append(b, el("span", "muted small", "To play without the proxy: open the file with Minecraft, then turn the pack on under Settings, Global resources. It has no info panel."));
    return row;
  }
  // The module's one-off actions, such as "Mine this vein".
  function actionButtons(actions) {
    const row = el("div", "btn-row");
    for (const a of actions) {
      const b = el("button", "btn sm", a.label);
      let n = null;
      b.type = "button";
      b.disabled = !data.in_game;
      b.title = data.in_game ? a.title || "" : "Join a game first.";
      if (a.number) {
        const fl = el("label", "fl", a.number.label + " ");
        n = el("input", "num sm");
        Object.assign(n, { type: "number", min: a.number.min, max: a.number.max, value: a.number.value });
        fl.append(n);
        row.append(fl);
      }
      b.addEventListener("click", () => runCommand(n ? `${a.line} ${Math.max(a.number.min, Math.min(a.number.max, Math.floor(Number(n.value)) || a.number.value))}` : a.line));
      row.append(b);
    }
    return row;
  }
  function openSheet(id) {
    openId = id;
    bodySig = "";
    render();
    sheet.focus({ preventScroll: true });
    const tile = tileOf(id);
    if (tile) showAbove(tile, sheet);
  }
  function closeSheet(refocus = true) {
    if (!openId) return;
    const id = openId;
    openId = "";
    render();
    if (refocus) tileOf(id)?.querySelector(".ib")?.focus({ preventScroll: true });
  }
  // Picking another filter or searching puts the open module away once its tile is gone.
  function closeIfFiltered() {
    const m = openModule();
    if (m && !visible(m)) closeSheet(false);
  }
  byId("mod-sheet-close").addEventListener("click", () => closeSheet());
  byId("mod-sheet-go").addEventListener("click", () => primary(openModule())?.run());
  byId("mod-sheet-pin").addEventListener("click", () => togglePin(pinKey(openModule())));
  byId("mod-sheet-key").addEventListener("click", () => { const m = openModule(); if (m) window.captureKey?.(m.hack_id || m.command, byId("mod-sheet-key"), m.name); });
  byId("mod-sheet-reset").addEventListener("click", () => { const m = openModule(); if (m) resetModule(m); });
  byId("mod-sheet-default").addEventListener("click", () => runCommand(".coords default"));
  document.addEventListener("keydown", (e) => {
    const here = e.target === document.body || byId("view-modules").contains(e.target);
    if (e.key === "Escape" && !e.defaultPrevented && openId && here && isViewVisible("modules")) { e.preventDefault(); closeSheet(); }
  });

  function togglePin(id) {
    const pinned = pins.has(id); // what the button said when it was pressed
    readPins();
    if (pinned) pins.delete(id); else pins.add(id);
    savePins(); // its event draws the change
  }

  // ---------- rows ----------
  function rowSig(m) {
    return JSON.stringify([m.state, m.available, m.reason, pending.get(keyOf(m)), errors.get(keyOf(m)), openId === m.id,
      window.bindKeyFor?.(m.hack_id || m.command) || "", isLive(), data.in_game, running.includes(jobForModule(m.hack_id))]);
  }
  function buildRow(m) {
    const id = m.id;
    const act = primary(m);
    const open = openId === id;
    const root = el("div", "mod" + (act?.on ? " is-on" : "") + (open ? " open" : "") + (pending.has(keyOf(m)) ? " pending" : ""));
    root.setAttribute("role", "listitem");
    root.dataset.id = id;
    if (m.hack_id) root.dataset.hackId = m.hack_id;
    const r = el("div", "mod-row");
    const main = el("button", "mod-main");
    main.type = "button";
    const look = moduleLook(m);
    main.append(iconWell(look.icon));
    main.title = act?.title || m.description || m.name;
    main.disabled = Boolean(act?.disabled);
    if (act && !act.opens) {
      main.setAttribute("role", "switch");
      main.setAttribute("aria-checked", String(act.on));
    }
    main.addEventListener("click", () => (act ? act.run() : openSheet(id)));
    main.append(el("span", "mod-name" + (act?.opens ? " opens" : ""), look.name));
    // The name always gets the first line; everything that qualifies it shares the second.
    const err = errors.get(keyOf(m)) || (m.available !== false && m.reason); // a reason on a module you can use is a problem it met
    if (err) main.append(el("span", "mod-err", err));
    else {
      const desc = el("span", "mod-desc");
      const risk = m.hack_id ? riskLevel(m.hack_id) : null;
      if (risk?.level === "risk") {
        const tag = el("i", "ic sm ic-warn");
        tag.title = risk.title;
        desc.append(tag, el("span", "sr-only", "Risky. "));
      }
      const note = moduleKind(m) === "job" ? (act.on ? "Running now" : "") : m.hack_id ? "" : worldStateNote(m.state);
      desc.append(el("span", note ? "mod-state" : "", note || look.hint));
      main.append(desc);
    }
    r.append(main);
    const key = window.bindKeyFor?.(m.hack_id || m.command) || "";
    if (key) main.append(el("kbd", "", key));
    if (act && !act.opens) main.append(el("i", "tog")); // looks like the switch it is
    const more = el("button", "ib ic-gear");
    more.type = "button";
    more.setAttribute("aria-expanded", String(open));
    more.setAttribute("aria-controls", "mod-sheet");
    more.setAttribute("aria-label", "Settings for " + m.name);
    more.addEventListener("click", () => (openId === id ? closeSheet() : openSheet(id)));
    r.append(more);
    root.append(r);
    return root;
  }

  function render(force = false) {
    renderChips();
    const items = data.items || [];
    const groups = new Map();
    for (const m of items) {
      if (!visible(m)) continue;
      const g = groupOf(m);
      if (!groups.has(g)) groups.set(g, []);
      groups.get(g).push(m);
    }
    const nodes = [];
    for (const [g, mods] of groups) {
      const on = mods.filter(isOn).length;
      const h = el("div", "group-h");
      h.append(el("h3", "", g), el("span", "n", on ? `${on} on` : ""));
      nodes.push(h);
      for (const m of mods) {
        const sig = rowSig(m);
        let entry = rows.get(m.id);
        const focusInside = entry && entry.root.contains(document.activeElement);
        if (!entry || force || entry.sig !== sig) {
          const fresh = buildRow(m);
          const hadFocus = focusInside ? (document.activeElement.classList.contains("ib") ? ".ib" : ".mod-main") : null;
          entry = { root: fresh, sig };
          rows.set(m.id, entry);
          if (hadFocus) requestAnimationFrame(() => { if (document.activeElement === document.body) fresh.querySelector(hadFocus)?.focus({ preventScroll: true }); });
        }
        nodes.push(entry.root);
      }
    }
    // Group headers are rebuilt each time; swap them in place so focused rows are never detached.
    const same = list.children.length === nodes.length && nodes.every((n, i) => {
      const cur = list.children[i];
      return cur === n || (n.classList.contains("group-h") && cur.classList.contains("group-h")) || (n.dataset.id && cur.dataset.id === n.dataset.id);
    });
    if (same) {
      nodes.forEach((n, i) => {
        const cur = list.children[i];
        if (cur !== n && !(n.classList.contains("group-h") && cur.textContent === n.textContent)) cur.replaceWith(n);
      });
    } else {
      const active = document.activeElement;
      list.replaceChildren(...nodes);
      if (active && list.contains(active) === false && nodes.some((n) => n.contains(active))) active.focus();
    }
    list.removeAttribute("aria-busy");
    byId("mods-empty").hidden = nodes.length > 0;
    if (!nodes.length) byId("mods-empty").textContent = search.value ? `No module matches “${search.value}”. Clear the search (Esc) to see everything.` : filter === "pinned" ? "Nothing pinned yet. Open a module's settings and choose Pin to Home." : filter === "on" ? "Nothing is on. Choose All to see every module, or load a preset." : "No modules: start proxy.exe to load them.";
    const addons = (data.items || []).filter((m) => moduleKind(m) === "addon");
    const addonNote = byId("addon-note");
    addonNote.hidden = !addons.length;
    if (addons.length) addonNote.textContent = `Realm add-on abilities (${addons.map((m) => m.name.replace(/ \(.*\)$/, "")).join(", ")}) are managed in game with /example:menu.`;
    const note = byId("mods-note");
    if (!isLive()) { note.hidden = false; note.textContent = "The proxy is not answering, so nothing can be switched."; }
    else if (!data.in_game) { note.hidden = false; note.textContent = "Not in game. What you switch now applies when you join."; }
    else note.hidden = true;
    renderSheet();
  }

  onModules((d) => {
    if (settingWrites) return;
    data = d;
    render();
  });
  window.addEventListener("launcher:binds", () => render(true));
  window.addEventListener("launcher:pins", () => {
    readPins();
    render();
  });
  onHealth((h) => {
    const next = Array.isArray(h?.running_jobs) ? h.running_jobs : [];
    if (JSON.stringify(next) !== JSON.stringify(running)) { running = next; render(); }
  });
  window.addEventListener("launcher:view", (e) => { if (e.detail === "modules" && document.activeElement === document.body) search.focus({ preventScroll: true }); });

  // Job panels render a job-backed module's settings with the same controls (Jobs, More settings).
  window.renderModuleSettings = (hackId, box, opts = {}) => {
    const m = (data.items || []).find((x) => x.hack_id === hackId || x.id === hackId);
    const built = m ? settingRows(m, opts) : [];
    if (!m || !built.length) {
      box.replaceChildren(el("p", "muted small", m ? "This job has no extra settings." : "Start proxy.exe to load these settings."));
      return;
    }
    if (box.contains(document.activeElement) || settingWrites) return;
    box.replaceChildren(...built);
  };
  window.focusModule = (id) => {
    filter = "all"; search.value = ""; showView("modules");
    const m = (data.items || []).find((x) => x.hack_id === id || x.id === id);
    if (m) openSheet(m.id); else render();
  };

  // ---------- presets ----------
  let presets = [];
  const presetMsg = byId("presets-msg");
  async function loadPresets() {
    try { presets = (await request("/api/presets")).details || []; } catch (e) { presetMsg.textContent = e.message; }
    presetsDrawn = "";
    renderPresets();
    window.dispatchEvent(new CustomEvent("launcher:presets", { detail: presets }));
  }
  let presetsDrawn = ""; // drawn again only when something changed, so a chip keeps the focus
  function renderPresets() {
    const box = byId("preset-list");
    if (box.querySelector('[data-armed="true"], input')) return; // keep an armed delete or a half-typed name on screen
    const now = JSON.stringify(presets.map((p) => [p.name, presetDiff(p, hacksCache, data.items)]));
    if (now === presetsDrawn) return;
    presetsDrawn = now;
    if (!presets.length) { box.replaceChildren(el("span", "muted small", "None yet. Turn on what you want, then save it.")); return; }
    box.replaceChildren(...presets.map((p) => {
      const diff = presetDiff(p, hacksCache, data.items);
      const wrap = el("span", "chip");
      const load = el("button", "chip-main");
      load.type = "button";
      load.textContent = p.name;
      load.title = `Load: on ${diff.turnOn.length}, off ${diff.turnOff.length}` + (diff.turnOn.length ? "\nOn: " + diff.turnOn.join(", ") : "") + (diff.turnOff.length ? "\nOff: " + diff.turnOff.join(", ") : "");
      load.addEventListener("click", () => loadPreset(p.name));
      const n = el("span", "n", `+${diff.turnOn.length} −${diff.turnOff.length}`);
      const del = el("button", "ib ic-x");
      del.type = "button";
      del.setAttribute("aria-label", "Delete preset " + p.name);
      // Two-step delete: the first click arms it for 3 s, the second deletes (no confirm dialog).
      del.addEventListener("click", async () => {
        if (del.dataset.armed !== "true") {
          del.dataset.armed = "true";
          del.textContent = "Delete?";
          del.className = "chip-main err";
          setTimeout(() => { del.dataset.armed = "false"; del.textContent = ""; del.className = "ib ic-x"; }, 3000);
          return;
        }
        del.dataset.armed = "false";
        del.disabled = true;
        try { await request("/api/presets", { action: "delete", name: p.name }); toast("Deleted preset " + p.name); }
        catch (e) { toast(e.message, { error: true }); }
        loadPresets();
      });
      const pen = el("button", "ib ic-pencil");
      pen.type = "button";
      pen.title = "Rename";
      pen.setAttribute("aria-label", "Rename preset " + p.name);
      pen.addEventListener("click", () => renamePreset(p.name, wrap));
      const out = el("a", "ib ic-open");
      out.href = "/api/presets/export?name=" + encodeURIComponent(p.name);
      out.download = "";
      out.title = "Export to a file";
      out.setAttribute("aria-label", "Export preset " + p.name);
      wrap.append(load, n, pen, out, del);
      return wrap;
    }));
  }
  // The name turns into a field in place: Enter saves, Esc or leaving it puts the chip back.
  function renamePreset(name, chip) {
    const field = el("input", "txt sm");
    field.value = name;
    field.maxLength = 32;
    field.setAttribute("aria-label", "New name for " + name);
    let ended = false;
    let sending = false;
    const end = () => { if (ended) return; ended = true; field.remove(); loadPresets(); };
    field.addEventListener("blur", end);
    field.addEventListener("keydown", async (e) => {
      if (e.key === "Escape") { e.preventDefault(); end(); return; }
      if (e.key !== "Enter") return;
      e.preventDefault();
      const to = field.value.trim();
      if (!to || to === name) { end(); return; }
      if (sending) return;
      sending = true;
      try {
        await request("/api/presets", { action: "rename", name, new_name: to });
        toast(`Renamed ${name} to ${to}`);
        presetMsg.textContent = "";
        ended = true;
        field.remove();
        window.dispatchEvent(new CustomEvent("launcher:preset-renamed", { detail: { from: name, to } }));
        window.dispatchEvent(new CustomEvent("launcher:restored")); // keys, macros and worlds follow the new name: read all again
      } catch (err) { presetMsg.textContent = err.message; }
      finally { sending = false; }
    });
    chip.replaceChildren(field);
    field.focus();
    field.select();
  }
  const settingValues = () => (modulesCache?.items || []).flatMap((m) => (m.hack_id ? (m.controls || []).map((c) => [m.hack_id, c.id, c.value]) : []));
  async function loadPreset(name) {
    const before = switchedOn(modulesCache?.items).map((m) => m.id);
    const values = settingValues();
    try {
      const res = await request("/api/presets", { action: "load", name });
      await window.refreshModules();
      const after = new Set(switchedOn(modulesCache?.items).map((m) => m.id));
      const was = new Set(before);
      const changes = [...new Set([...before, ...after])].filter((id) => was.has(id) !== after.has(id)).map((id) => ({ id, on: was.has(id) }));
      const newValues = new Map(settingValues().map(([id, setting, value]) => [id + " " + setting, value]));
      const settings = values.filter(([id, setting, value]) => newValues.has(id + " " + setting) && newValues.get(id + " " + setting) !== value);
      const count = changes.length + settings.length;
      const warnings = res.warnings || [];
      toast(`Loaded ${name} (${count} change${count === 1 ? "" : "s"})` + (warnings.length ? ". " + warnings.join("; ") : ""), count ? {
        action: { label: "Undo", run: async () => {
          for (const [id, setting, value] of settings) { try { await request("/api/hack/set", { id, setting, value }); } catch { /* reported by state */ } }
          for (const c of changes) { try { await request("/api/hack/toggle", c); } catch { /* reported by state */ } }
          window.refreshModules();
        } },
      } : {});
    } catch (e) { toast(e.message, { error: true }); }
    loadPresets();
  }
  window.loadPreset = loadPreset;
  // Saving over a preset takes a second press: the old one cannot be brought back.
  const saveBtn = byId("preset-save-btn");
  let overwrite = "";
  function disarmSave() { overwrite = ""; saveBtn.textContent = "Save what is on now"; saveBtn.classList.remove("danger"); }
  byId("preset-name").addEventListener("input", disarmSave);
  byId("preset-save").addEventListener("submit", async (e) => {
    e.preventDefault();
    const name = byId("preset-name").value.trim();
    if (!name) { presetMsg.textContent = "Name the preset first."; return; }
    const sure = overwrite === name;
    try {
      await request("/api/presets", sure ? { action: "save", name } : { action: "save", name, if_new: true });
      byId("preset-name").value = "";
      presetMsg.textContent = "";
      disarmSave();
      toast("Saved preset " + name);
    } catch (err) {
      if (err.status === 409 && !sure && presets.some((p) => p.name.toLowerCase() === name.toLowerCase())) {
        overwrite = name;
        saveBtn.textContent = "Replace " + name;
        saveBtn.classList.add("danger");
        presetMsg.textContent = "You already have a preset with that name.";
      } else presetMsg.textContent = err.message;
    }
    loadPresets();
  });
  // Import: one preset from a file. A name you already have takes a second press to replace.
  const importBtn = byId("preset-import-btn"), importFile = byId("preset-file");
  let clash = null; // the file waiting for that second press
  function disarmImport() { clash = null; importBtn.textContent = "Import"; importBtn.classList.remove("danger"); }
  async function importPreset(file, replace) {
    try {
      const res = await request("/api/presets/import", { file, replace });
      const left = res.skipped || [];
      disarmImport();
      presetMsg.textContent = left.length ? "Left out, not in this version: " + left.join(", ") : "";
      toast(`Imported preset ${res.name}` + (left.length ? `, ${left.length} left out` : ""));
    } catch (err) {
      disarmImport();
      if (err.status === 409 && !replace) {
        clash = file;
        importBtn.textContent = "Replace " + file.name;
        importBtn.classList.add("danger");
        presetMsg.textContent = "You already have a preset with that name.";
        setTimeout(() => { if (clash === file) { disarmImport(); presetMsg.textContent = ""; } }, 6000); // not wanted after all
        return;
      }
      presetMsg.textContent = err.message;
    }
    loadPresets();
  }
  importBtn.addEventListener("click", () => {
    if (clash) return importPreset(clash, true);
    importFile.value = ""; // so the same file can be picked again
    importFile.click();
  });
  importFile.addEventListener("change", async () => {
    disarmImport();
    const picked = importFile.files?.[0];
    if (!picked) return;
    let file = null;
    try { if (picked.size <= 60000) file = JSON.parse(await picked.text()); } catch { /* reported below */ }
    if (!file || typeof file !== "object") { presetMsg.textContent = "That is not a preset file."; return; }
    importPreset(file, false);
  });
  onModules(() => renderPresets());
  window.addEventListener("launcher:restored", loadPresets);
  loadPresets();
})();
