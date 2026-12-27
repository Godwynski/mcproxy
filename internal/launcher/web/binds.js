// Keybinds: PC hotkeys handled by the proxy while MuMu is focused.
// Exposes bindKeyFor(action) and captureKey(action, returnFocus, label); renders System → Keys.
(() => {
  let state = { keys: {}, sneak: "", supported: true };
  let target = null;          // { action, label, returnFocus, pendingCombo }
  let busy = false;
  let macros = [], presets = []; // names, for the action lists
  const overlay = byId("bind-overlay");
  const comboBox = byId("bind-overlay-combo");
  const conflictEl = byId("bind-overlay-conflict");
  const replaceBtn = byId("bind-overlay-replace");
  const feedback = byId("binds-feedback");

  function keyFor(action) {
    const a = String(action || "").toLowerCase();
    if (!a) return "";
    return Object.entries(state.keys).filter(([, v]) => String(v).toLowerCase() === a).map(([k]) => k).sort()[0] || "";
  }
  window.bindKeyFor = keyFor;

  function comboFromEvent(event) {
    const code = event.code || "";
    if (/^(Shift|Control|Alt|Meta|OS)(Left|Right)?$/.test(code) || ["Shift", "Control", "Alt", "Meta"].includes(event.key)) return null;
    let key = code.replace(/^Key([A-Z])$/, "$1").replace(/^Digit([0-9])$/, "$1").replace(/^Arrow(Up|Down|Left|Right)$/, "$1");
    if (!key) key = event.key.length === 1 ? event.key.toUpperCase() : event.key;
    const mods = [];
    if (event.ctrlKey) mods.push("Ctrl");
    if (event.altKey) mods.push("Alt");
    if (event.shiftKey) mods.push("Shift");
    if (event.metaKey) mods.push("Win");
    return [...mods, key].join("+");
  }

  const label = (action) => actionLabel(action, hacksCache);

  function apply(data) {
    state = { keys: data.keys || {}, sneak: data.sneak_double_tap || "", supported: data.supported !== false };
    render();
    window.dispatchEvent(new CustomEvent("launcher:binds"));
  }

  async function send(payload, okMsg) {
    if (busy) return false;
    busy = true;
    try {
      apply(await request("/api/binds", payload));
      if (okMsg) toast(okMsg);
      feedback.textContent = "";
      return true;
    } catch (e) {
      feedback.textContent = e.message;
      if (target) { conflictEl.hidden = false; conflictEl.textContent = e.message; }
      else toast(e.message, { error: true });
      return false;
    } finally {
      busy = false;
    }
  }

  function close() {
    if (!target) return;
    document.removeEventListener("keydown", onKey, true);
    const back = target.returnFocus;
    target = null;
    overlay.hidden = true;
    if (back?.isConnected) back.focus();
  }

  // The key is set: the action you picked for it is done too.
  function bound() {
    const picked = byId("bind-action");
    if (picked.value === target?.action) picked.value = "";
    close();
  }

  async function onKey(e) {
    if (!target) return;
    e.stopPropagation();
    if (e.key === "Escape") { e.preventDefault(); close(); return; }
    if (e.key === "Tab") return;
    if (document.activeElement !== comboBox) return;
    e.preventDefault();
    if (busy || e.repeat) return;
    const combo = comboFromEvent(e);
    if (!combo) return;
    comboBox.textContent = combo;
    const conflict = bindConflict(state.keys, combo, target.action);
    if (conflict) {
      target.pendingCombo = combo;
      conflictEl.hidden = false;
      conflictEl.textContent = `${combo} is bound to ${label(conflict)}. Replace it?`;
      replaceBtn.hidden = false;
      replaceBtn.focus();
      return;
    }
    if (await send({ action: target.action, key: combo }, `${combo} now runs ${target.label}`)) bound();
  }

  function captureKey(action, returnFocus, name) {
    if (!state.supported) { toast("Keybinds are not available on this proxy.", { error: true }); return; }
    target = { action, label: name || label(action), returnFocus: returnFocus || document.activeElement, pendingCombo: "" };
    byId("bind-overlay-title").textContent = "Key for " + target.label;
    comboBox.textContent = keyFor(action) ? "Now: " + keyFor(action) + " (press a new key)" : "Press a key…";
    conflictEl.hidden = true;
    replaceBtn.hidden = true;
    byId("bind-overlay-clear").hidden = !keyFor(action);
    overlay.hidden = false;
    document.addEventListener("keydown", onKey, true);
    comboBox.focus();
  }
  window.captureKey = captureKey;

  replaceBtn.addEventListener("click", async () => {
    if (!target?.pendingCombo) return;
    if (await send({ action: target.action, key: target.pendingCombo }, `${target.pendingCombo} now runs ${target.label}`)) bound();
  });
  byId("bind-overlay-clear").addEventListener("click", async () => {
    if (!target) return;
    if (await send({ action: target.action, key: "" }, "Cleared key for " + target.label)) close();
  });
  byId("bind-overlay-cancel").addEventListener("click", close);
  overlay.addEventListener("mousedown", (e) => { if (e.target === overlay) close(); });

  function render() {
    const list = byId("binds-list");
    const groups = groupBinds(state.keys, hacksCache);
    if (!state.supported) {
      list.replaceChildren(el("div", "muted", "Keybinds are not supported by this proxy build."));
    } else if (!groups.length) {
      list.replaceChildren(el("div", "muted", "No keys bound. Open a module's settings and choose Set key, or pick an action below."));
    } else {
      list.replaceChildren(...groups.map((g) => {
        const row = el("div");
        const isCommand = String(g.action).startsWith(".");
        const name = el("span", "name", g.label || g.action);
        row.append(iconWell(isCommand ? "script" : moduleLook({ hack_id: g.action }).icon), name);
        const end = el("span", "end");
        for (const k of g.keys) {
          const chip = el("span", "chip");
          chip.append(document.createTextNode(k));
          const x = el("button", "ib ic-x");
          x.type = "button";
          x.setAttribute("aria-label", "Unbind " + k);
          x.addEventListener("click", () => send({ unbind: k }, "Unbound " + k));
          chip.append(x);
          end.append(chip);
        }
        const change = el("button", "btn sm", "Change");
        change.type = "button";
        change.addEventListener("click", () => captureKey(g.action, change, g.label || g.action));
        end.append(change);
        row.append(end);
        return row;
      }));
    }
    const choices = actionGroups({ hacks: hacksCache, macros, presets });
    const sneak = byId("bind-sneak"), pick = byId("bind-action");
    if (document.activeElement !== sneak) fillActions(sneak, choices, state.sneak, "nothing");
    if (document.activeElement !== pick) fillActions(pick, choices, pick.value, "Choose an action");
  }

  byId("bind-sneak").addEventListener("change", (e) => send({ sneak: e.target.value }, e.target.value ? "Double-tap sneak now runs " + label(e.target.value) : "Double-tap sneak off"));
  byId("bind-form").addEventListener("submit", (e) => {
    e.preventDefault();
    const action = byId("bind-action").value;
    if (!action) { feedback.textContent = "Choose an action first."; return; }
    captureKey(action, byId("bind-set"));
  });

  // Your macros and presets can have a key too.
  async function loadMacroNames() {
    try { macros = ((await request("/api/macros")).macros || []).map((m) => m.name); render(); } catch { /* the list just lacks them */ }
  }
  window.addEventListener("launcher:presets", (e) => { presets = (e.detail || []).map((p) => p.name); render(); });
  window.addEventListener("launcher:macros", loadMacroNames);
  loadMacroNames();

  let lastHackCount = -1;
  onModules(() => { if (hacksCache.length !== lastHackCount) { lastHackCount = hacksCache.length; render(); } });
  const loadBinds = () => request("/api/binds").then(apply).catch((e) => { feedback.textContent = e.message; });
  window.addEventListener("launcher:restored", loadBinds);
  loadBinds();
})();
