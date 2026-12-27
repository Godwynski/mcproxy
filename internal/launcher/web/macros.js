// Macros panel (Jobs): the list, and a form that builds a macro from triggers and steps.
// The form edits a copy; Save writes the whole file back, so macros you did not open stay as they are.
(() => {
  const msg = byId("macros-msg"), form = byId("macro-form"), stepsBox = byId("macro-steps");
  let file = { macros: [] };  // macros.json as last loaded
  let broken = "";            // why it could not be read
  let draft = null;           // the macro being edited
  let editing = "";           // its name in the file, "" for a new one
  let presets = [];
  let loaded = false;         // nothing may be written over a file that was never read
  let listed = [], drawn = ""; // what the list shows, and its last drawing

  const names = () => file.macros.map((m) => String(m.name || ""));

  // ---------- list ----------
  async function load() {
    let d;
    try { d = await request("/api/macros"); } catch (e) { msg.textContent = e.message; return; }
    try {
      const parsed = String(d.raw || "").trim() ? JSON.parse(d.raw) : {};
      const macros = Array.isArray(parsed.macros) ? parsed.macros : [];
      if (d.error && !macros.length) throw new Error(d.error); // the empty list stands in for a file that could not be opened
      file = { ...parsed, macros };
      loaded = true;
      if (broken) msg.textContent = "";
      broken = "";
    } catch { broken = "The saved macros can't be read, so they can't be edited here. The file is " + (d.path || "macros.json") + "."; }
    byId("macro-new").disabled = Boolean(broken);
    if (broken) msg.textContent = broken;
    else if (d.error) msg.textContent = "Macros are off until this is fixed: " + d.error;
    // A file with one wrong macro runs none of them; list what it holds so you can put it right.
    listed = d.macros?.length || broken ? d.macros || [] : file.macros.map((m) => ({ name: m.name, trigger: m.trigger?.type, steps: (m.steps || []).length }));
    showList();
  }
  // Drawn only when it changed, so a button keeps the focus and an armed Delete stays armed.
  function showList() {
    const now = JSON.stringify([listed, broken, Boolean(draft)]);
    if (now === drawn) return;
    drawn = now;
    byId("macro-list").replaceChildren(...(listed.length ? listed.map(row) : broken ? [] : [el("li", "muted", "No macros yet. A macro does several things in a row, by itself or when you press Run.")]));
  }
  function button(text, cls, onClick, title = "") {
    const b = el("button", "btn sm" + cls, text);
    b.type = "button";
    b.title = title;
    b.addEventListener("click", onClick);
    return b;
  }
  function row(m) {
    const li = el("li"), end = el("span", "end");
    const trigger = TRIGGER_KINDS.find(([id]) => id === m.trigger)?.[1] || TRIGGER_KINDS[0][1];
    const parts = [trigger, `${m.steps} step${m.steps === 1 ? "" : "s"}`];
    if (m.running) parts.push("running");
    if (m.last_error) parts.push("error: " + m.last_error);
    li.append(el("span", "name", m.name), el("span", "muted small" + (m.last_error ? " err" : ""), parts.join(", ")));
    const del = button("Delete", "", () => {
      if (del.dataset.armed) { remove(m.name); return; }
      del.dataset.armed = "1";
      del.textContent = "Click again to delete";
      setTimeout(() => { delete del.dataset.armed; del.textContent = "Delete"; }, 4000);
    });
    const edit = button("Edit", "", () => open(file.macros.find((x) => x.name === m.name), m.name));
    edit.disabled = del.disabled = Boolean(broken || draft);
    if (draft) edit.title = del.title = "Save or cancel the macro you have open first";
    end.append(button(m.running ? "Stop" : "Run", m.running ? " danger" : " primary", () => action(m.running ? "stop" : "run", m.name)), edit, del);
    li.append(end);
    return li;
  }
  async function action(what, name) {
    try { await request("/api/macros", { action: what, name: name || "" }); msg.textContent = ""; }
    catch (e) { msg.textContent = e.message; }
    load();
  }
  async function write(macros, said) {
    try {
      if (!loaded) throw new Error("The saved macros have not loaded yet.");
      const res = await fetch("/api/macros/file", { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ ...file, macros }, null, 2) + "\n" });
      const d = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(d.error || "Save failed.");
      msg.textContent = said;
      window.dispatchEvent(new CustomEvent("launcher:macros"));
      await load();
      return true;
    } catch (e) { msg.textContent = e.message; return false; }
  }
  const remove = (name) => write(file.macros.filter((m) => m.name !== name), "Deleted " + name + ".");

  // ---------- editor ----------
  function open(macro, name) {
    if (!macro) return;
    draft = JSON.parse(JSON.stringify(macro));
    draft.trigger = { type: "manual", ...draft.trigger };
    draft.steps = draft.steps || [];
    editing = name || "";
    byId("macro-form-h").textContent = editing ? "Edit " + editing : "New macro";
    byId("macro-name").value = draft.name || "";
    msg.textContent = "";
    form.hidden = false;
    byId("macro-new").hidden = true;
    showList();
    render();
    byId("macro-name").focus();
  }
  function close() {
    draft = null;
    form.hidden = true;
    byId("macro-new").hidden = false;
    showList();
  }
  function pick(options, value, onChange, label) {
    const s = el("select", "sel sm");
    s.setAttribute("aria-label", label);
    const all = value && !options.some(([v]) => v === value) ? [[value, value], ...options] : options;
    s.append(...all.map(([v, t]) => { const o = el("option", "", t); o.value = v; o.selected = v === value; return o; }));
    s.value = value;
    s.addEventListener("change", () => { const at = [...form.elements].indexOf(s); onChange(s.value); render(); form.elements[at]?.focus(); });
    return s;
  }
  function box(value, onChange, label, number) {
    const fl = el("label", "fl", label + " "), n = el("input", number ? "num sm" : "txt sm");
    if (number) { n.type = "number"; n.step = "any"; }
    n.value = value ?? "";
    n.addEventListener("input", () => onChange(number ? Number(n.value) : n.value));
    fl.append(n);
    return fl;
  }
  const modules = () => hacksCache.filter((m) => m.hack_id).map((m) => [m.hack_id, m.name || m.hack_id]);

  function render() {
    const t = draft.trigger, parts = [el("span", "fl", "Runs")];
    parts.push(pick(TRIGGER_KINDS, t.type || "manual", (type) => {
      draft.trigger = { type, ...(type === "on_health_below" ? { value: 8 } : type === "interval" ? { seconds: 60 } : type === "on_chat_match" ? { pattern: "" } : type === "on_job_done" ? { job: "" } : {}) };
    }, "When this macro runs"));
    if (t.type === "on_health_below") parts.push(box(t.value, (v) => { t.value = v; }, "Health", true));
    if (t.type === "interval") parts.push(box(t.seconds, (v) => { t.seconds = v; }, "Seconds", true));
    if (t.type === "on_chat_match") parts.push(box(t.pattern, (v) => { t.pattern = v; }, "Text"));
    if (t.type === "on_job_done") parts.push(pick(MACRO_JOBS, t.job || "", (v) => { t.job = v; }, "Job"));
    byId("macro-trigger").replaceChildren(...parts);
    stepsBox.replaceChildren(...stepRows(draft.steps));
  }
  function stepRows(steps) {
    const rows = steps.map((step, i) => {
      const li = el("li"), line = el("div", "macro-row");
      const kind = stepKind(step);
      line.append(pick(STEP_KINDS, kind, (k) => { steps[i] = newStep(k, modules()[0]?.[0]); }, "What step " + (i + 1) + " does"), ...fields(step, kind));
      const end = el("span", "end");
      const icon = (name, label, off, run) => {
        const b = el("button", "ib ic-" + name);
        b.type = "button"; b.title = label; b.setAttribute("aria-label", `${label}, step ${i + 1}`); b.disabled = off;
        b.addEventListener("click", () => { const at = [...form.elements].indexOf(b); run(); render(); form.elements[at]?.focus(); });
        return b;
      };
      end.append(
        icon("forward", "Move up", i === 0, () => steps.splice(i - 1, 0, ...steps.splice(i, 1))),
        icon("back", "Move down", i === steps.length - 1, () => steps.splice(i + 1, 0, ...steps.splice(i, 1))),
        icon("x", "Remove", steps.length === 1, () => steps.splice(i, 1)),
      );
      line.append(end);
      li.append(line);
      if (kind === "repeat" || kind === "if") {
        const inner = el("ol", "macro-steps");
        inner.append(...stepRows(step.steps = step.steps || []));
        li.append(inner);
      }
      return li;
    });
    const add = el("li", "macro-add");
    add.append(button("Add a step", "", () => { steps.push(newStep("action")); render(); }));
    return [...rows, add];
  }
  function fields(step, kind) {
    if (kind === "action") {
      const s = el("select", "sel sm");
      s.setAttribute("aria-label", "Action");
      fillActions(s, actionGroups({ hacks: [], macros: names().filter((n) => n !== editing), presets }), step.cmd, "Choose an action");
      s.required = true;
      s.addEventListener("change", () => { step.cmd = s.value; });
      return [s];
    }
    if (kind === "form") {
      const { form: f, values } = actionForm(step.cmd);
      const write = () => { step.cmd = f.prefix + " " + values.join(" "); };
      return [
        pick(ACTION_FORMS.map((x) => [x.prefix, x.label]), f.prefix, (prefix) => {
          const next = ACTION_FORMS.find((x) => x.prefix === prefix);
          step.cmd = prefix + " " + next.fields.map((_, i) => values[i] ?? "0").join(" ");
        }, "Action"),
        ...f.fields.map((name, i) => box(values[i], (v) => { values[i] = String(Math.floor(v) || 0); write(); }, name, true)),
      ];
    }
    if (kind === "setting") {
      const [, id, setting, ...rest] = step.cmd.split(" ");
      const controls = hacksCache.find((m) => m.hack_id === id)?.controls || [];
      const c = controls.find((x) => x.id === setting);
      const set = (mod, key, value) => { step.cmd = `.set ${mod} ${key} ${value}`; };
      const first = (mod) => { const x = hacksCache.find((m) => m.hack_id === mod)?.controls?.[0]; return [x?.id || "setting", x?.value || "value"]; };
      if (!controls.length || !c) { if (controls.length) set(id, ...first(id)); }
      const value = c ? rest.join(" ") : first(id)[1], cur = c || controls[0];
      const choices = cur?.type === "bool" ? [["true", "On"], ["false", "Off"]] : cur?.type === "enum" ? (cur.options || []).map((o) => [o, optionLabel(o)]) : null;
      return [
        pick(modules().filter(([m]) => hacksCache.find((x) => x.hack_id === m)?.controls?.length), id, (m) => set(m, ...first(m)), "Module"),
        pick(controls.map((x) => [x.id, x.name]), cur?.id || setting, (k) => set(id, k, controls.find((x) => x.id === k)?.value || "0"), "Setting"),
        choices ? pick(choices, value, (v) => set(id, cur.id, v), "Value") : box(value, (v) => set(id, cur?.id || setting, v), "to"),
      ];
    }
    if (kind === "chat") return [box(step.message, (v) => { step.message = v; }, "Message")];
    if (kind === "wait") return [box((step.ms || 0) / 1000, (v) => { step.ms = Math.round(v * 1000); }, "Seconds", true)];
    if (["enable", "disable", "toggle"].includes(kind)) return [pick(modules(), step.module, (v) => { step.module = v; }, "Module")];
    if (kind === "repeat") {
      const forever = !step.count;
      return [
        pick([["times", "a number of times"], ["forever", "until I stop it"]], forever ? "forever" : "times", (v) => {
          if (v === "forever") { delete step.count; step.until_stopped = true; } else { delete step.until_stopped; step.count = 3; }
        }, "How often"),
        ...(forever ? [] : [box(step.count, (v) => { step.count = Math.max(1, Math.floor(v) || 1); }, "Times", true)]),
      ];
    }
    const c = step.condition = step.condition || { type: "health_below", value: 10 };
    const out = [pick(CONDITION_KINDS, c.type, (type) => {
      step.condition = { type, ...(type.endsWith("_below") ? { value: 10 } : type === "has_item" ? { item: "" } : type === "within_radius" ? { waypoint: "", radius: 10 } : type === "job_running" ? { job: "" } : { module: modules()[0]?.[0] || "" }) };
    }, "Condition")];
    if (c.type.endsWith("_below")) out.push(box(c.value, (v) => { c.value = v; }, "", true));
    else if (c.type === "job_running") out.push(pick(MACRO_JOBS, c.job || "", (v) => { c.job = v; }, "Job"));
    else if (c.type === "has_item") out.push(box(c.item, (v) => { c.item = v; }, "Item"));
    else if (c.type === "within_radius") {
      if (c.x === undefined) out.push(box(c.waypoint, (v) => { c.waypoint = v; }, "Waypoint"));
      else for (const k of ["x", "y", "z"]) out.push(box(c[k], (v) => { c[k] = v; }, k.toUpperCase(), true));
      out.push(box(c.radius, (v) => { c.radius = v; }, "Blocks", true));
    } else out.push(pick(modules(), c.module, (v) => { c.module = v; }, "Module"));
    return out;
  }

  byId("macro-new").disabled = true; // until the file is read
  byId("macro-new").addEventListener("click", () => open(newMacro(names()), ""));
  byId("macro-cancel").addEventListener("click", close);
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    draft.name = byId("macro-name").value.trim();
    const at = file.macros.findIndex((m) => editing && m.name === editing);
    const macros = file.macros.slice();
    if (at >= 0) macros[at] = draft; else macros.push(draft);
    if (await write(macros, "Saved.")) close(); // a refused macro stays open with the reason
  });
  byId("reload-btn").addEventListener("click", () => action("reload"));
  byId("stop-all-btn").addEventListener("click", () => action("stop", ""));
  window.addEventListener("launcher:presets", (e) => { presets = (e.detail || []).map((p) => p.name); });
  window.addEventListener("launcher:restored", load);
  // The open macro is a copy, so it has to follow a renamed preset by itself.
  window.addEventListener("launcher:preset-renamed", (e) => {
    if (!draft) return;
    const follow = (steps) => { for (const s of steps || []) { if (s.cmd === ".preset load " + e.detail.from) s.cmd = ".preset load " + e.detail.to; follow(s.steps); } };
    follow(draft.steps);
    presets = presets.map((p) => (p === e.detail.from ? e.detail.to : p));
    render();
  });
  window.addEventListener("launcher:job", (e) => { if (e.detail === "macros") load(); });
  setInterval(() => { if (window.isJobVisible?.("macros") && !document.hidden) load(); }, 5000);
  if (window.isJobVisible?.("macros")) load();
})();
