// Builder panel (Jobs): pick a tool, two points and changes, see the plan, build it. The proxy holds all
// of it, so this page shows what it says and sends single actions. Fetches only while on screen.
(() => {
  const TOOLS = [
    ["line", "Line", "tool-line"], ["wall", "Wall", "wall"], ["floor", "Floor", "tool-floor"], ["box", "Box", "cube"],
    ["circle", "Circle", "tool-circle"], ["cylinder", "Cylinder", "tool-cylinder"], ["sphere", "Sphere", "tool-sphere"], ["dome", "Dome", "tool-dome"],
    ["pyramid", "Pyramid", "tool-pyramid"], ["stairs", "Stairs", "tool-stairs"], ["roof", "Roof", "tool-roof"],
    ["extend", "Extend", "forward"], ["copy", "Copy", "tool-copy"], ["paste", "Paste", "tool-paste"], ["replace", "Replace", "tool-replace"], ["level", "Level", "tool-level"],
  ];
  const SHAPES = TOOLS.slice(0, 11).map((t) => t[0]);
  const ROUND = ["circle", "cylinder", "sphere", "dome"];
  const HOLLOW = ["floor", "box", "circle", "cylinder", "sphere", "dome", "pyramid"];
  const MOVES = [...SHAPES, "paste"]; // the tools whose plan turns, mirrors and repeats
  const onePoint = (tool) => tool === "extend" || tool === "paste";

  let status = null, reason = "", walk = false;
  let version = 0, waiting = 0, chain = Promise.resolve(), fetching = false, lastMix = [];
  const tools = new Map();

  // ---------- talking to the proxy ----------
  function take(d) {
    status = d.in_game ? d.status : null;
    reason = d.reason || "";
  }
  async function refresh() {
    if (fetching || waiting || !window.isJobVisible?.("builder") || document.hidden) return;
    fetching = true;
    const asked = version;
    try {
      const d = await request("/api/builder");
      if (asked === version) { take(d); render(); } // an action sent meanwhile has the newer answer
    } catch (e) {
      if (asked === version) { status = null; reason = e.message; render(); }
    } finally { fetching = false; }
  }
  // Actions go one after another. make() builds the command just before it is sent.
  function send(make) {
    version++;
    waiting++;
    chain = chain.then(async () => {
      try {
        const cmd = typeof make === "function" ? await make() : make;
        take(await request("/api/builder/action", cmd));
        if (status?.message) toast(status.message);
      } catch (e) {
        toast(e.message, { error: true });
        delete byId("bt-mix").dataset.sig; // draw the refused value over with the real one
      }
      finally { waiting--; version++; render(); }
    });
    return chain;
  }
  // The proxy takes all options at once, so change the newest ones: the game or another tab may have
  // changed them since this page last looked.
  function change(patch) {
    return send(async () => {
      take(await request("/api/builder"));
      if (!status) throw new Error(reason || "Join a game first.");
      const options = JSON.parse(JSON.stringify(status.options));
      patch(options, status);
      return { action: "options", options };
    });
  }

  // ---------- drawing ----------
  const where = (p) => `${p.x}, ${p.y}, ${p.z}`;
  const sizeOf = (s) => s.join(" × ");
  const blockLabel = (name) => itemLabel(String(name).replace(/^minecraft:/, ""));
  const sentence = (text) => text.charAt(0).toUpperCase() + text.slice(1).replace(/\.?$/, ".");
  // Never writes into the field the player is in.
  function put(id, value) {
    const n = byId(id);
    if (document.activeElement !== n && n.value !== String(value)) n.value = String(value);
  }
  const show = (id, on) => { byId(id).hidden = !on; };
  const buttons = (attr) => [...byId("job-builder").querySelectorAll("button")].filter((b) => b.dataset[attr] !== undefined);
  const press = (attr, value) => { for (const b of buttons(attr)) b.setAttribute("aria-pressed", String(b.dataset[attr] === value)); };
  // Rebuilds a list only when it changed, and not while the player is in one of its fields.
  function fill(node, data, build) {
    const sig = JSON.stringify(data);
    if (node.dataset.sig === sig || node !== document.activeElement && node.contains(document.activeElement)) return;
    node.dataset.sig = sig;
    node.replaceChildren(...build());
  }
  // The blocks the player carries. Tools and armour wear out, so they are left out.
  function carried() {
    const names = (window.liveState?.()?.items || []).filter((i) => !i.max_durability).map((i) => i.name);
    if (status?.held) names.push(status.held);
    return [...new Set(names)].sort();
  }
  function option(value, text) {
    const o = el("option", "", text);
    o.value = value;
    return o;
  }
  function blockSelect(id, first, value) {
    const names = carried();
    if (value && !names.includes(value)) names.push(value);
    fill(byId(id), [first, names], () => [option("", first), ...names.map((n) => option(n, blockLabel(n)))]);
    put(id, value || "");
  }

  function pointHint(s) {
    const round = ROUND.includes(s.tool);
    if (!s.a) {
      if (s.tool === "extend") return "Tap the side of a wall or floor that should grow";
      if (s.tool === "paste") return s.clipboard ? "Tap where the copy should go" : "Nothing is copied yet. Choose Copy first";
      return round ? "Tap a block in the game to set the middle" : "Tap a block in the game to set the first corner";
    }
    if (!s.b && !onePoint(s.tool)) return round ? "Now tap the edge" : "Now tap the second corner";
    return onePoint(s.tool) ? "The place is set" : "Both points are set";
  }

  function renderTools() {
    for (const [id, b] of tools) {
      b.hidden = Boolean(status?.tools) && !status.tools.includes(id);
      b.disabled = !status;
      b.title = status ? "" : "Join a game first.";
      b.setAttribute("aria-pressed", String(status?.tool === id));
    }
  }

  function renderMix(o) {
    const mix = o.mix || [], names = carried();
    if (mix.length) lastMix = mix;
    press("btBlocks", !mix.length ? "held" : o.gradient ? "gradient" : "mix");
    byId("bt-held").textContent = mix.length ? (o.gradient ? "The first block is at the bottom." : "Each block gets its share.")
      : status.held ? "In your hand: " + blockLabel(status.held) : "Hold a block in the game.";
    show("bt-mix-add", mix.length > 0 && mix.length < 16);
    fill(byId("bt-mix"), [mix, names], () => mix.map((part, i) => {
      const li = el("li"), pick = el("select", "sel sm"), share = el("input", "num sm"), x = el("button", "btn sm", "Remove");
      pick.setAttribute("aria-label", "Block " + (i + 1));
      pick.append(...(names.includes(part.name) ? names : [...names, part.name]).map((n) => option(n, blockLabel(n))));
      pick.value = part.name;
      pick.addEventListener("change", () => { const name = pick.value; pick.blur?.(); change((n) => { if (n.mix?.[i]) n.mix[i] = { name, weight: n.mix[i].weight }; }); });
      share.type = "number"; share.min = "1"; share.max = "1000"; share.value = String(part.weight);
      share.setAttribute("aria-label", "Share of block " + (i + 1));
      share.addEventListener("change", () => { const w = intOr(share.value.trim(), null); if (w !== null) change((n) => { if (n.mix?.[i]) n.mix[i].weight = w; }); });
      x.type = "button";
      x.addEventListener("click", () => { x.blur?.(); change((n) => { n.mix?.splice(i, 1); }); });
      const label = el("label", "fl", "Share");
      label.append(share);
      li.append(pick, label, x);
      return li;
    }));
  }

  function renderChanges() {
    const s = status, o = s.options, tool = s.tool, shape = SHAPES.includes(tool), moves = MOVES.includes(tool);
    const nudge = tool !== "extend" && Boolean(s.a);
    show("bt-turns", moves);
    show("bt-repeat", moves);
    show("bt-nudge", nudge);
    show("bt-inside-row", moves);
    show("bt-more", moves || nudge);
    // Folded away, so say when something in it changes the plan.
    const changed = moves && (o.rotation || o.mirror !== "none" || o.symmetry !== "none" || o.repeat_times > 1 || o.inside);
    byId("bt-more-h").textContent = "Turn, copy, move" + (changed ? " (changed)" : "");
    show("bt-fill", HOLLOW.includes(tool));
    show("bt-thick-row", o.hollow);
    show("bt-sizes", ["wall", "box", "cylinder", "level", "extend"].includes(tool));
    show("bt-height-row", ["wall", "box", "cylinder", "level"].includes(tool));
    show("bt-limit-row", tool === "extend");
    show("bt-replace", tool === "replace");
    show("bt-target", tool === "replace" || tool === "level");
    show("bt-level-row", tool === "level");
    show("bt-blocks", shape);
    show("bt-checks", moves);
    show("bt-copy", tool === "copy" && Boolean(s.a && s.b));
    show("bt-none", tool === "copy");
    byId("bt-none").textContent = "Set two corners and the box between them is copied. Then Paste puts it down.";

    put("bt-rotation", o.rotation);
    put("bt-mirror", o.mirror);
    put("bt-symmetry", o.symmetry);
    const times = Math.max(1, o.repeat_times);
    put("bt-times", times);
    show("bt-steps", times > 1);
    for (const axis of ["x", "y", "z"]) put("bt-step-" + axis, o.repeat_step[axis]);
    press("btHollow", String(o.hollow));
    put("bt-thickness", o.thickness);
    byId("bt-height-label").textContent = tool === "level" ? "Clear above the floor" : "Height";
    byId("bt-height").placeholder = tool === "level" ? "5" : "as tapped";
    put("bt-height", o.height || "");
    put("bt-limit", o.limit);
    put("bt-level", o.level ?? "");
    blockSelect("bt-from", "The block at the first point", o.from);
    blockSelect("bt-to", "The block in my hand", o.to);
    if (shape) renderMix(o);
    byId("bt-inside").checked = o.inside;
    byId("bt-clear").checked = o.clear;
  }

  function renderPlan() {
    const s = status, p = s?.plan, parts = [];
    if (p?.error) parts.push(sentence(p.error));
    else if (p) {
      parts.push(`Size ${sizeOf(p.size)}.`);
      if (p.rough) parts.push("The blocks are counted when the last point is set.");
      else {
        parts.push(`${p.blocks} to place.`);
        if (p.done) parts.push(`${p.done} already right.`);
        if (p.breaks) parts.push(`${p.breaks} to break.`);
      }
      if (p.following) parts.push("It follows where you look.");
    } else if (s) parts.push("No plan yet. Set the points first.");
    if (s?.clipboard && (s.tool === "copy" || s.tool === "paste")) parts.push(`Copied: ${sizeOf(s.clipboard.size)}, ${s.clipboard.blocks} blocks.`);
    byId("bt-plan").textContent = parts.join(" ");
    const materials = p?.materials || [], warnings = p?.warnings || [];
    fill(byId("bt-materials"), materials, () => materials.map((m) => {
      const li = el("li");
      li.append(el("b", "", blockLabel(m.item_name)), el("span", "", `need ${m.needed}, have ${m.have}`),
        el("span", m.missing ? "err" : "muted", m.missing ? `missing ${m.missing}` + (m.boxed ? ` (${m.boxed} in shulker boxes)` : "") : "enough"));
      return li;
    }));
    fill(byId("bt-warnings"), warnings, () => warnings.map((w) => el("li", "", "Warning: " + w)));
  }

  function renderGo() {
    const s = status, state = s?.job?.state;
    const working = state === "running" || state === "cleanup", unfinished = state === "paused" || state === "stopped";
    show("bt-job", working || unfinished);
    if (working || unfinished) {
      byId("bt-job-text").textContent = working ? `Building ${s.job.name}: ${s.job.placed} placed.` : `Unfinished build: ${s.job.name}.`;
      show("bt-job-stop", working);
    }
    press("btWalk", String(walk));
    const undo = s?.undo.find((r) => !r.undone), redo = s?.undo.findLast((r) => r.undone);
    const set = (id, text, why) => {
      const b = byId(id);
      b.textContent = text;
      b.disabled = Boolean(why);
      b.title = why || "";
    };
    const offline = !s && "Join a game first.";
    const busy = working && "Stop the running build first.";
    const need = s && (s.tool === "copy" ? "Copy builds nothing. Choose Paste." : !s.a ? "Set a point first." : !s.b && !onePoint(s.tool) ? "Set the second point first." : "");
    const name = (verb, run) => (s?.confirm === verb.toLowerCase() ? "Press again to " + verb.toLowerCase() : verb + (run ? " " + run.name : ""));
    set("bt-build", name("Build"), offline || busy || need);
    set("bt-undo", name("Undo", undo), offline || busy || (!undo && "Nothing to undo yet."));
    set("bt-redo", name("Redo", redo), offline || busy || (!redo && "Nothing to redo."));
    const savable = s && (s.tool === "copy" || s.tool === "paste" ? s.clipboard : s.plan && !s.plan.error);
    set("bt-save-btn", "Save to library", offline || (!savable && "Plan or copy something first."));
    byId("bt-say").textContent = s?.message || "";
  }

  function render() {
    const s = status, off = byId("bt-off");
    off.hidden = Boolean(s?.enabled);
    for (const id of ["bt-plan-sec", "bt-go-sec"]) show(id, Boolean(s)); // nothing to say until a game is there
    off.textContent = s ? "The Builder is off. Choose a tool or set a point to switch it on." : "Not connected. " + sentence(reason || "Join a game first");
    show("bt-on", Boolean(s && !s.enabled));
    renderTools();
    byId("bt-line").textContent = s?.enabled ? (TOOLS.find((t) => t[0] === s.tool)?.[1] || "") + (s.plan && !s.plan.error ? " " + sizeOf(s.plan.size) : "") : "";
    byId("bt-hint").textContent = s ? pointHint(s) : "Join a game, then tap blocks to set the points.";
    byId("bt-points").textContent = !s ? "" : [s.a && "First: " + where(s.a), s.b && "Second: " + where(s.b)].filter(Boolean).join(". ");
    for (const id of ["bt-aim", "bt-feet", "bt-set", "bt-here"]) {
      byId(id).disabled = !s;
      byId(id).title = s ? "" : "Join a game first.";
    }
    show("bt-cancel", Boolean(s?.a));
    show("bt-changes", Boolean(s));
    if (s) renderChanges();
    renderPlan();
    renderGo();
  }

  // ---------- controls ----------
  const toolBox = byId("bt-tools");
  for (const [id, label, icon] of TOOLS) {
    const b = el("button");
    b.type = "button";
    b.append(el("i", "ic ic-" + icon), el("span", "", label));
    b.addEventListener("click", () => send({ action: "tool", tool: id }));
    tools.set(id, b);
    toolBox.append(b);
  }
  const click = (id, fn) => byId(id).addEventListener("click", fn);
  click("bt-on", () => send({ action: "on" }));
  click("bt-aim", () => send({ action: "point", from: "aim" }));
  click("bt-feet", () => send({ action: "point", from: "feet" }));
  click("bt-cancel", () => send({ action: "cancel" }));
  click("bt-copy", () => send({ action: "copy" }));
  click("bt-job-stop", () => send({ action: "stop" }));
  click("bt-job-open", () => window.showJob?.("build"));
  // The proxy remembers the first press for a few seconds, so the same action again goes on.
  for (const action of ["build", "undo", "redo"]) click("bt-" + action, () => send({ action }));

  byId("bt-at").addEventListener("submit", (e) => {
    e.preventDefault();
    const [x, y, z] = ["bt-x", "bt-y", "bt-z"].map((id) => intOr(byId(id).value.trim(), null));
    if (x === null || y === null || z === null) { toast("Enter X, Y and Z.", { error: true }); return; }
    send({ action: "point", point: Number(byId("bt-at-point").value) || 0, from: "at", pos: { x, y, z } });
  });
  click("bt-here", () => {
    const s = window.liveState();
    if (!s) { toast("Waiting for your position: join a game first.", { error: true }); return; }
    byId("bt-x").value = String(Math.floor(s.x));
    byId("bt-y").value = String(standY(s.y));
    byId("bt-z").value = String(Math.floor(s.z));
  });
  byId("bt-save").addEventListener("submit", (e) => {
    e.preventDefault();
    const name = byId("bt-name").value.trim();
    if (!name) { toast("Give the plan a name.", { error: true }); return; }
    send({ action: "save", name });
  });
  for (const b of buttons("btNudge")) b.addEventListener("click", () => send({ action: "nudge", direction: b.dataset.btNudge, count: Math.max(1, Math.min(64, intOr(byId("bt-count").value.trim(), 1))) }));
  for (const b of buttons("btHollow")) b.addEventListener("click", () => change((o) => { o.hollow = b.dataset.btHollow === "true"; }));
  for (const b of buttons("btWalk")) {
    b.addEventListener("click", () => {
      walk = b.dataset.btWalk === "true";
      press("btWalk", String(walk));
      window.setOption("buildtool", "walk", walk);
    });
  }
  for (const b of buttons("btBlocks")) {
    b.addEventListener("click", () => {
      const kind = b.dataset.btBlocks;
      change((o, s) => {
        o.gradient = kind === "gradient";
        if (kind === "held") { delete o.mix; return; }
        if (o.mix?.length) return;
        const first = s.held || carried()[0];
        if (!lastMix.length && !first) throw new Error("Pick up or hold a block first.");
        o.mix = lastMix.length ? lastMix : [{ name: first, weight: 1 }];
      });
    });
  }
  click("bt-mix-add", () => change((o, s) => {
    const used = (o.mix || []).map((p) => p.name);
    const next = carried().find((n) => !used.includes(n)) || s.held;
    if (!next) throw new Error("Pick up or hold a block first.");
    o.mix = [...(o.mix || []), { name: next, weight: 1 }];
  }));

  const onChange = (id, fn) => byId(id).addEventListener("change", (e) => fn(e.target));
  // A number field: what is not a number changes nothing. empty is what a cleared field means.
  function number(id, set, empty = null) {
    onChange(id, (n) => {
      const text = n.value.trim(), v = text === "" ? empty : intOr(text, null);
      if (v !== null) change((o, s) => set(o, v, s));
    });
  }
  onChange("bt-rotation", (n) => { const v = Number(n.value); change((o) => { o.rotation = v; }); });
  for (const [id, key] of [["bt-mirror", "mirror"], ["bt-symmetry", "symmetry"], ["bt-from", "from"], ["bt-to", "to"]]) {
    onChange(id, (n) => { const v = n.value; change((o) => { o[key] = v; }); });
  }
  for (const [id, key] of [["bt-inside", "inside"], ["bt-clear", "clear"]]) onChange(id, (n) => { const v = n.checked; change((o) => { o[key] = v; }); });
  number("bt-thickness", (o, v) => { o.thickness = v; });
  number("bt-height", (o, v) => { o.height = v; }, 0);
  number("bt-limit", (o, v) => { o.limit = v; });
  number("bt-level", (o, v) => { if (v === "none") delete o.level; else o.level = v; }, "none");
  number("bt-times", (o, v, s) => {
    o.repeat_times = v;
    const step = o.repeat_step;
    // Copies need a distance: at first they stand side by side, going east.
    if (v > 1 && !step.x && !step.y && !step.z) step.x = s.plan?.size[0] || 1;
  });
  for (const axis of ["x", "y", "z"]) number("bt-step-" + axis, (o, v) => { o.repeat_step[axis] = v; }, 0);

  onModules((data) => {
    const settings = (data.items || []).find((m) => m.hack_id === "buildtool")?.settings;
    if (settings) walk = settings.walk === true || settings.walk === "true";
    press("btWalk", String(walk));
  });
  setInterval(refresh, 1000);
  window.addEventListener("launcher:job", refresh);
  window.addEventListener("launcher:view", refresh);
  render();
})();
