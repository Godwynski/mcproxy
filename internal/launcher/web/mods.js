// Modules: switches only. Hack modules and world tools (Render) toggle in place; job-backed modules
// show Running/Idle + Stop + "Open in Jobs" (their settings live in the job panel); Realm add-ons
// are one info line. Exposes: toggleModule, showModsFilter, loadPreset, focusModule, renderModuleSettings.
(() => {
  const list = byId("panel");
  const search = byId("mod-search");
  const chipsBox = byId("mod-chips");
  const pending = new Map();   // hack_id -> wanted boolean
  const errors = new Map();    // hack_id -> message
  let filter = store.get("ui.modsFilter", "all");
  let expanded = new Set(store.get("ui.expanded", []));
  const savedPins = store.get("launcher.pins", null);
  let pins = new Set(Array.isArray(savedPins) ? savedPins : (typeof DEFAULT_STARTER_PINS !== "undefined" ? DEFAULT_STARTER_PINS : []));
  let data = { items: [], defaults: {}, in_game: false };
  const rows = new Map();      // id -> { root, sig, detailSig }
  let settingWrites = 0;

  const groupOf = (m) => categoryOf(m);
  const pinKey = (m) => (m.hack_id ? m.hack_id : "w:" + m.id);
  const isOn = (m) => (m.hack_id ? m.state === "On" : Boolean(worldToggle(m)?.on));
  let running = [];
  const isLive = () => (data.items || []).some((m) => m.hack_id && (m.state === "On" || m.state === "Off"));
  function canToggle(m) {
    const editable = isLive() && (m.state === "On" || m.state === "Off") && m.available !== false;
    return editable && (data.in_game || !m.transient);
  }
  function savePins() {
    store.set("launcher.pins", [...pins]);
    window.dispatchEvent(new CustomEvent("launcher:pins"));
  }

  // ---------- toggling ----------
  function setLocalState(id, on) {
    const m = (modulesCache?.items || []).find((x) => x.hack_id === id);
    if (m) { m.state = on ? "On" : "Off"; publishModules(modulesCache); }
  }
  async function toggleModule(id, on, opts = {}) {
    const m = hacksCache.find((x) => x.hack_id === id);
    if (!m || pending.has(id)) return;
    if (!canToggle(m)) {
      toast(m.transient && !data.in_game ? m.name + " needs an active game session." : m.name + " can't be changed right now.", { error: true });
      return;
    }
    pending.set(id, on);
    errors.delete(id);
    setLocalState(id, on);
    await window.holdModules(async () => {
      try {
        await request("/api/hack/toggle", { id, on });
        if (opts.undo || !on) toast(`${m.name} ${on ? "on" : "off"}`, { action: { label: "Undo", run: () => toggleModule(id, !on) }, timeout: 5000 });
      } catch (e) {
        errors.set(id, e.message);
        setLocalState(id, !on);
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
    if (moduleKind(m) === "addon") return false;
    if (!moduleMatches(m, search.value)) return false;
    if (filter === "on") return moduleKind(m) === "switch" && isOn(m);
    if (filter === "pinned") return pins.has(pinKey(m));
    if (filter !== "all") return groupOf(m) === filter;
    return true;
  }
  function renderChips() {
    const items = (data.items || []).filter((m) => moduleKind(m) !== "addon");
    const counts = categoryCounts(items.map((m) => ({ ...m, state: isOn(m) ? "On" : "Off" })));
    const defs = [
      ["all", "All", items.length],
      ["on", "On", onCount(items)],
      ["pinned", "★ Pinned", items.filter((m) => pins.has(pinKey(m))).length],
      ...Object.entries(counts).map(([cat, c]) => [cat, cat, `${c.on}/${c.total}`]),
    ];
    if (!defs.some((d) => d[0] === filter)) filter = "all";
    const sig = JSON.stringify([defs, filter]);
    if (chipsBox.dataset.sig === sig) return;
    chipsBox.dataset.sig = sig;
    chipsBox.replaceChildren(...defs.map(([id, label, n]) => {
      const b = el("button", "chip");
      b.type = "button";
      b.setAttribute("aria-pressed", String(id === filter));
      b.append(document.createTextNode(label + " "), el("span", "n", String(n)));
      b.addEventListener("click", () => { filter = id; store.set("ui.modsFilter", id); render(); });
      return b;
    }));
  }
  window.showModsFilter = (f) => { filter = f; store.set("ui.modsFilter", f); search.value = ""; showView("modules"); render(); };

  search.addEventListener("input", () => render());
  search.addEventListener("keydown", (e) => {
    if (e.key === "Escape") { search.value = ""; render(); return; }
    if (e.key === "Enter") {
      e.preventDefault();
      const hit = singleMatch(hacksCache, search.value);
      if (hit) toggleModule(hit.hack_id, hit.state !== "On");
      else toast("Enter toggles only when exactly one module matches.");
    }
  });

  // ---------- settings ----------
  function settingControl(m, c) {
    const live = isLive();
    const def = data.defaults?.[m.hack_id]?.[c.id];
    const row = el("div", "setting");
    const name = el("label", "s-name", c.name);
    if (def !== undefined) name.append(el("span", "s-def", "default " + def));
    const ctl = el("div", "s-ctl");
    const out = el("span", "s-out");
    out.setAttribute("role", "status");
    const writer = settingWriter(c.value, (value) => request("/api/hack/set", { id: m.hack_id, setting: c.id, value }));
    let timer = null;
    let apply = () => {};
    let rev = 0;
    const save = (raw, delay = 0) => {
      clearTimeout(timer);
      const mine = ++rev;
      out.textContent = "saving…";
      out.dataset.error = "false";
      const go = () => {
        settingWrites++;
        writer.save(String(raw)).then((v) => {
          c.value = v;
          if (mine === rev) out.textContent = "✓";
          reset.hidden = def === undefined || String(v) === String(def);
        }).catch((e) => {
          if (mine === rev) { apply(writer.value()); out.textContent = e.message; out.dataset.error = "true"; }
        }).finally(() => { settingWrites--; });
      };
      if (delay) timer = setTimeout(go, delay); else go();
    };
    const id = "set-" + m.hack_id + "-" + c.id;
    name.htmlFor = id;
    if (c.type === "bool") {
      const input = el("input");
      input.type = "checkbox"; input.id = id; input.checked = c.value === "true"; input.disabled = !live;
      input.addEventListener("change", () => save(input.checked));
      apply = (v) => { input.checked = String(v) === "true"; };
      ctl.append(input);
    } else if (c.type === "enum") {
      const input = el("select", "sel sm");
      input.id = id; input.disabled = !live;
      for (const o of c.options || []) { const op = el("option", "", o); op.value = o; op.selected = o === c.value; input.append(op); }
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
    const reset = el("button", "btn sm", "Reset");
    reset.type = "button";
    reset.title = "Reset to " + def;
    reset.hidden = def === undefined || String(c.value) === String(def);
    reset.disabled = !live;
    reset.addEventListener("click", () => { apply(def); save(def); });
    const end = el("div", "s-ctl");
    end.append(reset, out);
    row.append(name, ctl, end);
    return row;
  }

  function detailFor(m) {
    const d = el("div", "mod-detail");
    if (m.description) d.append(el("p", "", m.description));
    const risk = m.hack_id ? riskLevel(m.hack_id) : null;
    if (risk) d.append(el("p", "small", "Risk: " + risk.title + "."));
    if (!m.available && m.reason) d.append(el("p", "small err", m.reason));
    if (moduleKind(m) === "job") d.append(el("p", "small muted", "Its settings live in Jobs → " + jobById(jobForModule(m.hack_id)).label + " → Advanced."));
    else for (const c of m.controls || []) d.append(settingControl(m, c));
    const actions = el("div", "detail-actions");
    if (m.hack_id) {
      const key = window.bindKeyFor?.(m.hack_id) || "";
      const kb = el("button", "btn sm", key ? "Key: " + key : "Set key");
      kb.type = "button";
      kb.addEventListener("click", () => window.captureKey?.(m.hack_id, kb, m.name));
      actions.append(kb);
      if (moduleKind(m) === "switch") {
        const pin = el("button", "btn sm", pins.has(m.hack_id) ? "★ Unpin from Home" : "☆ Pin to Home");
        pin.type = "button";
        pin.addEventListener("click", () => togglePin(m.hack_id));
        actions.append(pin);
      }
    } else if (m.id === "coordinates") {
      const defBtn = el("button", "btn sm", "World default");
      defBtn.type = "button";
      defBtn.disabled = !data.in_game;
      defBtn.addEventListener("click", () => runCommand(".coords default"));
      actions.append(defBtn);
    }
    if (m.command) {
      const cmd = el("code", "cmd", m.command);
      cmd.title = "Put in command box";
      actions.append(cmd);
    }
    d.append(actions);
    return d;
  }

  function togglePin(id) {
    if (pins.has(id)) pins.delete(id); else pins.add(id);
    savePins();
    render(true);
  }

  // ---------- rows ----------
  function rowSig(m) {
    return JSON.stringify([m.state, m.available, pending.get(m.hack_id), errors.get(m.hack_id), pins.has(pinKey(m)), expanded.has(m.id),
      window.bindKeyFor?.(m.hack_id || m.command) || "", isLive(), data.in_game, running.includes(jobForModule(m.hack_id))]);
  }
  function buildRow(m) {
    const id = m.id;
    const on = m.state === "On";
    const root = el("div", "mod" + (on ? " is-on" : "") + (pending.has(m.hack_id) ? " pending" : ""));
    root.setAttribute("role", "listitem");
    root.dataset.id = id;
    if (m.hack_id) root.dataset.hackId = m.hack_id;
    const r = el("div", "mod-row");
    const main = el("button", "mod-main");
    main.type = "button";
    main.title = m.description || m.name;
    const kind = moduleKind(m);
    const job = kind === "job" ? jobById(jobForModule(m.hack_id)) : null;
    const jobRunning = Boolean(job) && running.includes(job.id);
    const wt = worldToggle(m);
    if (kind === "switch" && m.hack_id) {
      main.setAttribute("role", "switch");
      main.setAttribute("aria-checked", String(on));
      main.disabled = !canToggle(m) || pending.has(m.hack_id);
      if (main.disabled) main.title = !isLive() ? "Proxy offline." : m.transient && !data.in_game ? m.name + " needs an active game." : (m.reason || m.name + " can't be changed right now.");
      main.append(el("span", "sw"));
      main.addEventListener("click", () => toggleModule(m.hack_id, !on));
    } else if (wt) {
      main.setAttribute("role", "switch");
      main.setAttribute("aria-checked", String(wt.on));
      main.disabled = !data.in_game || m.available === false;
      if (main.disabled) main.title = !data.in_game ? "Join a game to change " + m.name + "." : (m.reason || m.name + " is unavailable here.");
      main.append(el("span", "sw"));
      main.addEventListener("click", () => runCommand(wt.command, { toast: m.name + (wt.on ? " off" : " on") }));
      root.classList.toggle("is-on", wt.on);
    } else if (job) {
      main.addEventListener("click", () => window.showJob?.(job.id));
      main.title = "Open " + job.label + " in Jobs";
      main.append(el("span", "job-dot" + (jobRunning ? " on" : ""), jobRunning ? "●" : "○"));
      root.classList.toggle("is-on", jobRunning);
    } else {
      main.addEventListener("click", () => toggleExpand(id));
    }
    main.append(el("span", "mod-name", m.name));
    if (job) main.append(el("span", "mod-state", jobRunning ? "Running" : "Idle"));
    else if (!m.hack_id) main.append(el("span", "mod-state", m.state || ""));
    const err = errors.get(m.hack_id);
    if (err) main.append(el("span", "mod-err", err));
    else if (m.description) main.append(el("span", "mod-desc", m.description));
    r.append(main);
    const key = window.bindKeyFor?.(m.hack_id || m.command) || "";
    if (key) {
      const k = el("span", "key", key);
      k.title = "Keybind";
      r.append(k);
    }
    const risk = m.hack_id ? riskLevel(m.hack_id) : null;
    if (risk) {
      const rk = el("span", "risk", risk.level === "risk" ? "!" : "?");
      rk.dataset.level = risk.level;
      rk.title = risk.title;
      r.append(rk);
    }
    if (job) {
      if (jobRunning) {
        const stop = el("button", "btn sm danger", "Stop");
        stop.type = "button";
        stop.setAttribute("aria-label", "Stop " + job.label);
        stop.addEventListener("click", () => runCommand(job.stop, { toast: "Stopping " + job.label }));
        r.append(stop);
      }
      const open = el("button", "btn sm", "Open in Jobs →");
      open.type = "button";
      open.addEventListener("click", () => window.showJob?.(job.id));
      r.append(open);
    } else if (kind === "switch") {
      const k = pinKey(m);
      const pin = el("button", "ib", pins.has(k) ? "★" : "☆");
      pin.type = "button";
      pin.setAttribute("aria-pressed", String(pins.has(k)));
      pin.setAttribute("aria-label", (pins.has(k) ? "Unpin " : "Pin ") + m.name);
      pin.title = "Pin to Home's Quick row";
      pin.addEventListener("click", () => togglePin(k));
      r.append(pin);
    } else if (m.id === "waypoints") {
      const open = el("button", "btn sm", "Open Map →");
      open.type = "button";
      open.addEventListener("click", () => showView("map"));
      r.append(open);
    }
    const more = el("button", "ib", "⚙");
    more.type = "button";
    more.setAttribute("aria-expanded", String(expanded.has(id)));
    more.setAttribute("aria-label", "Details for " + m.name);
    more.addEventListener("click", () => toggleExpand(id));
    r.append(more);
    root.append(r);
    if (expanded.has(id)) root.append(detailFor(m));
    return root;
  }
  function toggleExpand(id) {
    if (expanded.has(id)) expanded.delete(id); else expanded.add(id);
    store.set("ui.expanded", [...expanded]);
    render(true);
    list.querySelector(`.mod[data-id="${CSS.escape(id)}"] .ib[aria-expanded]`)?.focus();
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
      h.append(el("span", "", g), el("span", "n", `${on}/${mods.length}`));
      nodes.push(h);
      for (const m of mods) {
        const sig = rowSig(m);
        let entry = rows.get(m.id);
        const focusInside = entry && entry.root.contains(document.activeElement);
        const detailBusy = focusInside && entry.root.querySelector(".mod-detail")?.contains(document.activeElement);
        if (!entry || force || (entry.sig !== sig && !detailBusy)) {
          const fresh = buildRow(m);
          const hadFocus = focusInside ? (document.activeElement.classList.contains("mod-main") ? ".mod-main" : document.activeElement.classList.contains("ib") ? ".ib[aria-expanded]" : null) : null;
          if (!detailBusy || force) {
            entry = { root: fresh, sig };
            rows.set(m.id, entry);
            if (hadFocus) requestAnimationFrame(() => fresh.querySelector(hadFocus)?.focus());
          }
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
    if (!nodes.length) byId("mods-empty").textContent = search.value ? `No module matches “${search.value}”. Clear the search (Esc) to see everything.` : filter === "pinned" ? "Nothing pinned yet. Use ☆ on a row to keep it on Home." : filter === "on" ? "Nothing is on. Flip a switch below or load a preset." : "No modules: start proxy.exe to load them.";
    const addons = (data.items || []).filter((m) => moduleKind(m) === "addon");
    const addonNote = byId("addon-note");
    addonNote.hidden = !addons.length;
    if (addons.length) addonNote.textContent = `Realm add-on abilities (${addons.map((m) => m.name.replace(/ \(.*\)$/, "")).join(", ")}) are managed in game with /example:menu.`;
    const note = byId("mods-note");
    if (!isLive()) { note.hidden = false; note.textContent = "Proxy not reachable: toggles are disabled."; }
    else if (!data.in_game) { note.hidden = false; note.textContent = "Not in game: changes are saved and apply when you join. Movement tasks need a session."; }
    else note.hidden = true;
  }

  onModules((d) => {
    if (settingWrites) return;
    data = d;
    render();
  });
  window.addEventListener("launcher:binds", () => render(true));
  window.addEventListener("launcher:pins", () => {
    pins = new Set(store.get("launcher.pins", []));
  });
  onHealth((h) => {
    const next = Array.isArray(h?.running_jobs) ? h.running_jobs : [];
    if (JSON.stringify(next) !== JSON.stringify(running)) { running = next; render(); }
  });
  window.addEventListener("launcher:view", (e) => { if (e.detail === "modules" && document.activeElement === document.body) search.focus({ preventScroll: true }); });

  // Job panels render a job-backed module's settings with the same controls (Jobs → Advanced).
  window.renderModuleSettings = (hackId, box) => {
    const m = hacksCache.find((x) => x.hack_id === hackId);
    if (!m || !(m.controls || []).length) {
      box.replaceChildren(el("p", "muted small", m ? "This job has no extra settings." : "Start proxy.exe to load these settings."));
      return;
    }
    if (box.contains(document.activeElement) || settingWrites) return;
    box.replaceChildren(...m.controls.map((c) => settingControl(m, c)));
  };
  window.focusModule = (id) => {
    filter = "all"; search.value = ""; showView("modules");
    const m = (data.items || []).find((x) => x.hack_id === id || x.id === id);
    if (m && !expanded.has(m.id)) { expanded.add(m.id); store.set("ui.expanded", [...expanded]); }
    render(true);
    const node = list.querySelector(`.mod[data-hack-id="${CSS.escape(id)}"], .mod[data-id="${CSS.escape(id)}"]`);
    node?.scrollIntoView({ block: "center" });
    node?.querySelector(".mod-main")?.focus();
  };

  // ---------- presets ----------
  let presets = [];
  const presetMsg = byId("presets-msg");
  async function loadPresets() {
    try { presets = (await request("/api/presets")).details || []; } catch (e) { presetMsg.textContent = e.message; }
    renderPresets();
    window.dispatchEvent(new CustomEvent("launcher:presets", { detail: presets }));
  }
  function renderPresets() {
    const box = byId("preset-list");
    if (box.querySelector('[data-armed="true"]')) return; // keep an armed delete on screen
    if (!presets.length) { box.replaceChildren(el("span", "muted small", "No presets yet.")); return; }
    box.replaceChildren(...presets.map((p) => {
      const diff = presetDiff(p, hacksCache);
      const wrap = el("span", "chip");
      const load = el("button", "ib", "");
      load.type = "button";
      load.style.width = "auto";
      load.textContent = p.name;
      load.title = `Load: on ${diff.turnOn.length}, off ${diff.turnOff.length}` + (diff.turnOn.length ? "\nOn: " + diff.turnOn.join(", ") : "") + (diff.turnOff.length ? "\nOff: " + diff.turnOff.join(", ") : "");
      load.addEventListener("click", () => loadPreset(p.name));
      const n = el("span", "n", `+${diff.turnOn.length} −${diff.turnOff.length}`);
      const del = el("button", "ib", "×");
      del.type = "button";
      del.setAttribute("aria-label", "Delete preset " + p.name);
      // Two-step delete: the first click arms it for 3 s, the second deletes (no confirm dialog).
      del.addEventListener("click", async () => {
        if (del.dataset.armed !== "true") {
          del.dataset.armed = "true";
          del.textContent = "Delete?";
          del.style.width = "auto";
          setTimeout(() => { del.dataset.armed = "false"; del.textContent = "×"; del.style.width = ""; }, 3000);
          return;
        }
        try { await request("/api/presets", { action: "delete", name: p.name }); toast("Deleted preset " + p.name); }
        catch (e) { toast(e.message, { error: true }); }
        loadPresets();
      });
      wrap.append(load, n, del);
      return wrap;
    }));
  }
  async function loadPreset(name) {
    const before = hacksCache.filter((m) => m.state === "On").map((m) => m.hack_id);
    try {
      await request("/api/presets", { action: "load", name });
      await window.refreshModules();
      const after = new Set(hacksCache.filter((m) => m.state === "On").map((m) => m.hack_id));
      const was = new Set(before);
      const changes = [...new Set([...before, ...after])].filter((id) => was.has(id) !== after.has(id)).map((id) => ({ id, on: was.has(id) }));
      toast(`Loaded ${name} (${changes.length} change${changes.length === 1 ? "" : "s"})`, changes.length ? {
        action: { label: "Undo", run: async () => {
          for (const c of changes) { try { await request("/api/hack/toggle", c); } catch { /* reported by state */ } }
          window.refreshModules();
        } },
      } : {});
    } catch (e) { toast(e.message, { error: true }); }
    loadPresets();
  }
  window.loadPreset = loadPreset;
  byId("preset-save").addEventListener("submit", async (e) => {
    e.preventDefault();
    const name = byId("preset-name").value.trim();
    if (!name) { presetMsg.textContent = "Name the preset first."; return; }
    try { await request("/api/presets", { action: "save", name }); byId("preset-name").value = ""; presetMsg.textContent = ""; toast("Saved preset " + name); }
    catch (err) { presetMsg.textContent = err.message; }
    loadPresets();
  });
  onModules(() => renderPresets());
  loadPresets();
})();
