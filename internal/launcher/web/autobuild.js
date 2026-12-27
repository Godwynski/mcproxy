(() => {
  const root = byId("job-build");
  const form = byId("build-settings");
  const library = byId("build-library");
  const canvas = byId("build-canvas");
  const layer = byId("build-preview-layer");
  const filterSelect = byId("build-filter-preview");
  const fields = Object.fromEntries([...form.elements].filter((node) => node.name).map((node) => [node.name, node]));
  const states = { idle: "Idle", ready: "Ready", running: "Building", paused: "Paused", preview: "Preview", stopped: "Stopped", complete: "Complete", cleanup: "Removing scaffolding" };
  const coords = ["x", "y", "z"];
  let view, preview, requestNumber = 0, lastSession, defaultsLoaded = false, libraryLoaded = false, changed = false, busy = false;
  let yaw = Math.PI / 4, pitch = Math.PI / 6, zoom = 1, frame, drag;
  let polling = false;
  let lastPlan = null;
  // Turns a control on or off; while it is off its tooltip says why.
  const setOff = (button, off, why) => {
    button.dataset.title0 ??= button.title;
    button.disabled = off;
    button.title = off ? why : button.dataset.title0;
  };
  const gatherKey = (structure) => "build.gathered." + structure;

  const displayName = (value) => String(value || "").replace(/^minecraft:/, "").replaceAll("_", " ");
  const posLabel = (p) => p ? coords.map((axis) => Math.floor(p[axis])).join(" ") : "—";
  const set = (key, value) => {
    const node = fields[key];
    if (!node) return;
    if (node.type === "checkbox") node.checked = Boolean(value);
    else node.value = value ?? "";
  };
  function fill(config) {
    for (const [key, value] of Object.entries(config)) {
      if (["anchor", "local_anchor"].includes(key)) {
        for (const axis of coords) set(key + "_" + axis, value?.[axis] ?? 0);
      } else if (key === "region") {
        set("region_enabled", Boolean(value));
        for (const bound of ["min", "max"]) for (const axis of coords) set("region_" + bound + "_" + axis, value?.[bound]?.[axis] ?? 0);
      } else if (key === "storage") {
        set(key, (value || []).map(posLabel).join("\n"));
      } else if (key === "gather") {
        set("gather_min", value ? posLabel(value.min) : "");
        set("gather_max", value ? posLabel(value.max) : "");
      } else if (key === "furnace" || key === "workbench") {
        set(key, value ? posLabel(value) : "");
      } else if (key === "foods" || key === "deposit") {
        set(key, (value || []).join(", "));
      } else if (key === "substitutions") {
        set(key, Object.entries(value || {}).map(([from, to]) => from + "=" + to).join("\n"));
      } else if (value !== null) set(key, value);
    }
    if (filterSelect) filterSelect.value = fields.filter_block?.value ?? "";
    if (!config.structure_id) {
      const player = view?.build?.player;
      if (player) setFromPlayer(player);
      else set("anchor_y", 64);
    }
  }

  function setFromPlayer(player) {
    for (const axis of coords) set("anchor_" + axis, axis === "y" ? standY(player.y) : Math.floor(player[axis]));
    set("dimension", player.dimension);
  }

  function listRows(target, entries, empty) {
    target.replaceChildren(...(entries.length ? entries : [el("li", "muted", empty)]));
  }

  function metrics(target, values) {
    target.replaceChildren(...values.map(([label, value]) => {
      const row = el("div");
      row.append(el("dt", "", label), el("dd", "", value));
      return row;
    }));
  }

  function writeMaterials() {
    const b = view?.build;
    const live = b?.config?.structure_id && (b.config.structure_id === library.value || !library.value) && !changed;
    const rows = live ? b.materials : preview?.materials;
    const activeFilter = fields.filter_block?.value || "";
    if (filterSelect) {
      const current = activeFilter;
      const items = [...new Set((rows ?? []).map((row) => row.item_name).filter(Boolean))];
      filterSelect.replaceChildren(
        new Option("All blocks", ""),
        new Option("Held block in hand", "held"),
        ...items.map((name) => new Option(displayName(name), name))
      );
      if (current && current !== "held" && !items.includes(current)) {
        filterSelect.append(new Option(displayName(current), current));
      }
      filterSelect.value = current;
    }
    const structure = live ? b.config.structure_id : library.value;
    const gathered = structure ? store.get(gatherKey(structure), []) : [];
    const support = fields.mode.value === "manual" ? null
      : { block: fields.scaffold.value, max: Number(fields.max_scaffold.value), have: live ? b.support_have ?? 0 : undefined };
    const plan = materialPlan(rows, gathered, live, library.selectedOptions?.[0]?.textContent || displayName(structure), support);
    byId("build-support-need").textContent = plan.support;
    lastPlan = plan;
    const hideReady = byId("build-hide-ready").checked;
    byId("build-gather-summary").textContent = gatherSummary(plan, live);
    setOff(byId("build-copy-list"), !plan.total, "There are no materials to copy.");
    setOff(byId("build-clear-gathered"), !gathered.length, "Nothing is ticked.");
    const qty = (n, size) => {
      const cell = el("td", "", stackLabel(n, size));
      if (n >= size && size > 1) cell.append(el("small", "muted", n));
      return cell;
    };
    const have = (row) => {
      const cell = el("td", "", live ? row.have : "—");
      if (live && row.boxed) cell.append(el("small", "muted", "+" + row.boxed + " in shulkers"));
      return cell;
    };
    byId("build-materials").replaceChildren(...plan.items.filter((row) => !hideReady || !row.ready).map((row) => {
      const tr = el("tr", row.ready ? "build-row-ready" : "");
      if (activeFilter && activeFilter === row.item_name) tr.classList.add("build-filter-active");
      tr.title = "Click to highlight only " + displayName(row.item_name);
      tr.style.cursor = "pointer";
      tr.addEventListener("click", () => applyBlockFilter(activeFilter === row.item_name ? "" : row.item_name));
      const tick = el("input");
      tick.type = "checkbox";
      tick.checked = row.ready;
      tick.disabled = row.auto || !structure;
      tick.title = row.auto ? "Already in your inventory" : "I already have this";
      tick.setAttribute("aria-label", "Have " + displayName(row.item_name));
      tick.addEventListener("click", (event) => event.stopPropagation());
      tick.addEventListener("change", () => {
        const next = new Set(store.get(gatherKey(structure), []));
        if (tick.checked) next.add(row.item_name); else next.delete(row.item_name);
        store.set(gatherKey(structure), [...next]);
        writeMaterials();
      });
      const box = el("td");
      box.append(tick);
      const name = el("th", "", displayName(row.item_name));
      name.scope = "row";
      tr.append(box, name, qty(row.needed, row.size), have(row),
        live ? qty(row.toGet, row.size) : el("td", "", "—"));
      if (live && row.toGet) tr.lastChild.className = "build-missing";
      return tr;
    }));
  }

  function renderStatus() {
    const b = view?.build;
    const state = b?.state ?? "idle";
    const connected = Boolean(view?.session);
    const alive = connected && !b?.player?.dead;
    const activeBuild = state === "running" || state === "cleanup";
    const previewing = state === "preview";
    const buildExists = Boolean(b?.config?.structure_id);
    const act = buildActionStates({ state, connected, alive, hasLibrary: Boolean(library.value), buildExists, busy });
    // Nothing chosen yet: show only the structure picker; the rest appears once there is something to build.
    root.dataset.empty = String(!library.value && !buildExists);
    // Progress, counters and job controls only mean something once a job is configured.
    const mine = jobShown(b, library.value);
    root.dataset.job = String(mine);
    const started = root.dataset.running === "false" && activeBuild;
    root.dataset.running = String(activeBuild);
    if (started && window.isJobVisible?.("build")) byId("build-progress-title")?.scrollIntoView?.({ block: "nearest", behavior: "smooth" });
    const status = byId("build-session");
    // The note above the job already says when no game is running.
    const sessionText = connected || !byId("jobs-note")?.hidden ? "" : "Join a world through the proxy to configure or run a job.";
    if (status.textContent !== sessionText) status.textContent = sessionText;
    status.title = view?.reason || "";
    const phase = byId("build-phase");
    const tag = mine || !buildExists ? state : "idle";
    phase.textContent = tag === "running" && b?.config.mode === "manual" ? "Guiding" : states[tag] || "AutoBuild";
    phase.dataset.state = tag === "running" || tag === "complete" ? "ok" : "unknown";
    byId("build-activity").textContent = (mine && b.activity) || idleText(tag, changed);
    byId("build-progress-label").textContent = "Verified blocks: " + (b?.done ?? 0) + " of " + (b?.total ?? 0);
    const meter = byId("build-progress-meter");
    meter.max = Math.max(1, b?.total || 0);
    meter.value = b?.done || 0;

    const counts = [
      ["Remaining", b?.remaining ?? "—"], ["Conflicts", b?.wrong ?? "—"], ["Unloaded", b?.unloaded ?? "—"],
      ["Misplaced", b?.misplaced ?? "—"], ["Unloaded air", b?.unloaded_air ?? "—"],
      ["Skipped", b?.skipped ?? "—"], ["Accuracy", b?.total ? (b.accuracy * 100).toFixed(1) + "%" : "—"],
      ["Layer", b?.total ? b.layer : "—"], ["Blocks / min", b?.rate ? b.rate.toFixed(1) : "—"],
      ["Est. remaining", b?.eta_seconds ? Math.max(1, Math.ceil(b.eta_seconds / 60)) + " min" : "—"],
    ];
    if (b?.returned) counts.push(["Returned to storage", b.returned]);
    if (b?.smelting) counts.push(["Furnace batch", b.smelting]);
    metrics(byId("build-metrics"), counts);
    const p = b?.player;
    if (byId("build-player")) metrics(byId("build-player"), [["Position", posLabel(p)], ["Health", outOf20(p?.health)], ["Hunger", outOf20(p?.hunger)]]);
    if (byId("build-events")) listRows(byId("build-events"), (b?.events ?? []).slice(-10).reverse().map((event) => el("li", "", event)), "Activity appears once a job is configured.");

    const issues = leftOut(preview, mine ? b : null).map(([name, n]) => el("li", "build-missing", unsupportedNote(name, n, displayName)));
    if (mine && b.dry) issues.push(el("li", "build-missing", dryNote(b.dry)));
    for (const issue of (mine && b.issues || [])) {
      const row = el("li", "build-issue");
      const text = el("span", "", posLabel(issue.pos) + " " + displayName(issue.block));
      text.append(el("small", "muted", issue.kind + (issue.found ? ", found " + displayName(issue.found) : "")));
      row.append(text);
      if (buildExists && issue.kind !== "unloaded") {
        const skip = el("button", "btn sm", "Skip");
        skip.type = "button";
        skip.setAttribute("aria-label", "Skip block at " + posLabel(issue.pos));
        skip.disabled = busy;
        skip.addEventListener("click", () => perform(() => mutate("skip_block", { cell: issue.pos })));
        row.append(skip);
      }
      issues.push(row);
    }
    listRows(byId("build-checks"), issues, mine && b.total ? "Loaded blocks match the selected build." : "Conflicts and unsupported blocks appear here.");
    writeMaterials();

    const why = (need) => whyBlocked({ connected, alive, hasLibrary: Boolean(library.value), activeBuild }, need);
    for (const button of root.querySelectorAll("[data-build-action]")) {
      const action = button.dataset.buildAction;
      setOff(button, action in act ? act[action] : busy || !connected || !buildExists, why());
      button.hidden = buildActionHidden(action, state);
      if (action === "stop") button.textContent = state === "preview" ? "Hide hologram" : "Stop";
      if (action === "start") button.textContent = startLabel(state, changed || (buildExists && b.config.structure_id !== library.value));
      if (action === "remove_scaffolds") button.hidden = !b?.scaffolds;
      if (action === "release_furnace") {
        button.hidden = !b?.smelting;
        setOff(button, activeBuild || busy || !connected, why());
      }
    }
    for (const button of root.querySelectorAll("[data-build-nudge], #build-rotate-90, #build-flip-mirror")) {
      setOff(button, act.nudge, library.value ? "Stop the build first." : "Choose a structure first.");
    }
    // Start build and Show hologram send the settings too; Apply is for changing a job that exists.
    byId("build-apply").hidden = !buildExists || activeBuild || !changed;
    byId("build-apply").disabled = act.apply;
    byId("build-apply").querySelector(".dirty-dot").hidden = !changed;
    byId("build-orient").textContent = orientLabel(fields.rotation.value, fields.mirror.value);
    renderSteps(b, state);
    // While building, only live options can change; locked fields would otherwise look applied when they are not.
    for (const [name, node] of Object.entries(fields)) node.disabled = settingLocked(name, activeBuild);
    byId("build-live-note").hidden = !activeBuild;
    setOff(byId("build-here"), !connected || activeBuild || busy, why());
    const aheadBtn = byId("build-ahead");
    if (aheadBtn) setOff(aheadBtn, !connected || activeBuild || busy, why());
    const peekBtn = byId("build-peek-solid");
    if (peekBtn) {
      peekBtn.textContent = b?.peeking ? "Exit solid peek" : "Peek solid build";
      peekBtn.classList.toggle("build-toggle-on", Boolean(b?.peeking));
    }
    const modeVal = fields.mode?.value || "semi";
    for (const mBtn of root.querySelectorAll("[data-build-mode]")) {
      mBtn.setAttribute("aria-pressed", String(mBtn.dataset.buildMode === modeVal));
      mBtn.disabled = busy;
    }
    const note = supportNote(modeVal, fields.scaffold?.value);
    byId("build-support").hidden = !note;
    byId("build-support-note").textContent = note;
    const height = b?.size?.[1] || preview?.size?.[1] || 0;
    const pinnedLayer = b?.config?.layer;
    const layerReadout = byId("build-layer-readout");
    if (layerReadout) {
      if (pinnedLayer !== null && pinnedLayer !== undefined) {
        const wy = (b?.origin?.y ?? Number(fields.anchor_y?.value || 0)) + pinnedLayer;
        layerReadout.textContent = "Layer " + pinnedLayer + " (Y " + wy + ")";
      } else {
        layerReadout.textContent = "All layers";
      }
    }
    const canLayer = connected && buildExists && height > 0 && !busy;
    if (byId("build-layer-prev")) setOff(byId("build-layer-prev"), !canLayer || (pinnedLayer !== null && pinnedLayer !== undefined && pinnedLayer <= 0), canLayer ? "This is the lowest layer." : why());
    if (byId("build-layer-next")) setOff(byId("build-layer-next"), !canLayer || (pinnedLayer !== null && pinnedLayer !== undefined && pinnedLayer >= height - 1), canLayer ? "This is the top layer." : why());
    if (byId("build-layer-auto")) setOff(byId("build-layer-auto"), !canLayer || pinnedLayer === null || pinnedLayer === undefined, "All layers are shown already.");
    const onlyHeld = byId("build-only-held");
    if (onlyHeld) {
      const heldOn = (fields.filter_block?.value || "") === "held";
      onlyHeld.classList.toggle("build-toggle-on", heldOn);
      onlyHeld.setAttribute("aria-pressed", String(heldOn));
      onlyHeld.disabled = busy || !library.value;
    }
    setOff(byId("build-start-layer"), !alive || !library.value || layer.value === "-1" || activeBuild || busy, why("Pick one layer under Preview layer first."));
    setOff(byId("build-start-region"), !alive || !library.value || !fields.region_enabled.checked || activeBuild || busy, why("Tick Limit to selected region first."));
    setOff(byId("build-report"), !buildExists, "There is no build to report on yet.");
    const supply = supplyNote(modeVal, fields.material.value, fields.storage.value.split("\n").filter((line) => line.trim()).length);
    byId("build-supply").hidden = !supply;
    byId("build-supply-note").textContent = supply;
    byId("build-storage-fields").hidden = !["storage", "full"].includes(fields.material.value);
    setOff(byId("build-find-storage"), !connected || activeBuild || busy, why());
    byId("build-gather-area").hidden = !["gather", "full"].includes(fields.material.value);
    byId("build-furnace-field").hidden = fields.material.value !== "full";
    byId("build-workbench-field").hidden = fields.material.value !== "full";
    byId("build-crafting-field").hidden = fields.material.value !== "full";
    if (b?.peeking) {
      byId("build-activity").textContent = "Solid ghost blocks active in-game (client-only). Click Exit solid peek before walking through or starting.";
    } else if (previewing && !changed) {
      byId("build-activity").textContent = b?.activity || "In-game hologram active. Move or rotate to adjust, then click Start build.";
    }
  }

  async function fetchView() {
    if (polling || busy || document.hidden || !window.isJobVisible?.("build")) return;
    polling = true;
    try {
      view = await request("/api/autobuild");
      if (!defaultsLoaded || !libraryLoaded || lastSession !== view.session) {
        const prior = library.value;
        const config = view.build?.config || view.defaults;
        if (!changed || !defaultsLoaded) fill(config);
        defaultsLoaded = true;
        lastSession = view.session;
        await fetchLibrary(config.structure_id || prior);
      } else if (!changed && view.build?.config) {
        const remoteFilter = view.build.config.filter_block ?? "";
        if (fields.filter_block && fields.filter_block.value !== remoteFilter) {
          fields.filter_block.value = remoteFilter;
          if (filterSelect) filterSelect.value = remoteFilter;
          scheduleDraw();
        }
      }
      renderStatus();
    } catch (error) {
      byId("build-session").textContent = error.message;
    } finally {
      polling = false;
    }
  }

  async function fetchLibrary(selected) {
    libraryLoaded = false; // stays so when the request fails, and the next poll asks again
    const entries = await request("/api/autobuild/structures");
    libraryLoaded = true;
    library.replaceChildren(new Option("Choose a structure", ""), ...entries.map((entry) => new Option(entry.name, entry.id)));
    library.value = selected || "";
    await fetchPreview();
  }

  async function fetchPreview() {
    const id = library.value;
    const seq = ++requestNumber;
    if (!id) {
      preview = null;
      showPreview();
      return;
    }
    const query = new URLSearchParams({ id, rotation: fields.rotation.value, mirror: fields.mirror.value, layer: layer.value });
    if (fields.allow_water.checked) query.set("fluids", fields.dimension.value === "1" ? "nether" : "all");
    if (fields.region_enabled.checked) {
      for (const bound of ["min", "max"]) {
        query.set(bound, coords.map((axis) => fields["region_" + bound + "_" + axis].value).join(","));
      }
    }
    try {
      const next = await request("/api/autobuild/preview?" + query);
      if (requestNumber !== seq) return;
      preview = next;
      showPreview();
    } catch (error) {
      if (requestNumber !== seq) return;
      preview = null;
      showPreview();
      byId("build-canvas-empty").textContent = error.message;
    }
  }

  function showPreview() {
    const valid = Boolean(preview?.cells?.length);
    const empty = byId("build-canvas-empty");
    empty.hidden = valid;
    empty.textContent = preview ? "This layer has no placeable blocks." : "Choose a structure from the library, or drop a file above.";
    let selected = layer.value;
    const height = preview?.size?.[1] || 0;
    if (layer.options.length !== height + 1) {
      layer.replaceChildren(new Option("All layers", "-1"), ...Array.from({ length: height }, (_, i) => new Option("Layer " + i, i)));
    }
    if (Number(selected) >= height) selected = "-1";
    layer.value = selected;
    layer.disabled = !height;
    const sampled = preview && preview.count > preview.cells.length ? ", " + preview.cells.length.toLocaleString() + " shown" : "";
    byId("build-dimensions").textContent = preview ? preview.size.join(" × ") + " blocks, " + preview.entry.blocks.toLocaleString() + " imported" + sampled : "";
    scheduleDraw();
    renderStatus();
  }

  const paintColor = (name, shade) =>
    "rgb(" + (preview?.colors?.[name] || [136, 136, 136]).map((channel) => Math.round(channel * shade)).join(",") + ")";

  function scheduleDraw() {
    if (document.hidden) {
      if (frame) cancelAnimationFrame(frame);
      frame = 0;
      return;
    }
    if (frame) return;
    frame = requestAnimationFrame(() => {
      frame = 0;
      drawPreview();
    });
  }

  function drawPreview() {
    if (document.hidden) return;
      const box = canvas.getBoundingClientRect(), dpr = window.devicePixelRatio || 1;
      if (!box.width || !box.height) return;
      canvas.width = Math.round(box.width * dpr);
      canvas.height = Math.round(box.height * dpr);
      const ctx = canvas.getContext("2d");
      ctx.scale(dpr, dpr);
      ctx.clearRect(0, 0, box.width, box.height);
      const faces = buildProjection(preview?.cells ?? [], yaw, pitch);
      if (!faces.length) return;
      const fit = fitProjection(faces, box.width, box.height, zoom);
      if (!fit) return;
      const { scale, ox, oy } = fit;
      ctx.lineWidth = Math.min(1.2, scale / 14);
      const paints = new Map();
      const activeFilter = fields.filter_block?.value || "";
      const filteringSpecific = Boolean(activeFilter && activeFilter !== "held");
      for (const face of faces) {
        const key = face.name + "/" + face.shade;
        if (!paints.has(key)) paints.set(key, paintColor(face.name, face.shade));
        const match = !filteringSpecific || face.item === activeFilter || face.name === activeFilter;
        ctx.globalAlpha = match ? 1 : 0.14;
        ctx.fillStyle = paints.get(key);
        ctx.strokeStyle = match && filteringSpecific ? "rgba(33, 73, 166, 0.95)" : "rgba(9, 24, 27, 0.42)";
        ctx.beginPath();
        face.points.forEach(([x, y], i) => ctx[i === 0 ? "moveTo" : "lineTo"](ox + x * scale, oy + y * scale));
        ctx.closePath();
        ctx.fill();
        if (scale > 4 || (filteringSpecific && match)) ctx.stroke();
      }
      ctx.globalAlpha = 1;
  }

  async function upload(file) {
    if (!file) return;
    const status = byId("build-import-status");
    status.textContent = "Importing " + file.name + "…";
    try {
      const response = await fetch("/api/autobuild/import?name=" + encodeURIComponent(file.name), {
        method: "POST", headers: { "Content-Type": "application/octet-stream" }, body: file,
      });
      const data = await response.json();
      if (!response.ok) throw new Error(data.error);
      layer.value = "-1";
      changed = true;
      await fetchLibrary(data.id);
      status.textContent = "Imported " + data.name;
    } catch (error) {
      status.textContent = error.message;
    } finally {
      byId("build-upload").value = "";
    }
  }

  function readConfig(scope) {
    if (!form.reportValidity()) throw new Error("Check the placement settings.");
    const values = Object.fromEntries(Object.entries(fields).map(([key, node]) => [key, node.type === "checkbox" ? node.checked : node.value]));
    return buildConfig(view?.build?.config || view?.defaults, values, library.value, scope);
  }

  async function mutate(action, data) {
    view = await request("/api/autobuild/action", buildActionPayload(view, action, data));
    if (action === "configure") changed = false;
    renderStatus();
  }

  async function perform(callback) {
    if (busy) return;
    busy = true;
    renderStatus();
    try { await callback(); }
    catch (error) { toast(error.message, { error: true }); }
    finally { busy = false; renderStatus(); }
    if (optionsWaiting) { optionsWaiting = false; sendOptions(); }
  }

  // Options changed while something is being sent go out right after it, as they are by then.
  let optionsWaiting = false;
  function sendOptions() {
    if (!["running", "cleanup"].includes(view?.build?.state)) return;
    if (busy) { optionsWaiting = true; return; }
    perform(() => mutate("set_options", { config: readConfig() }));
  }

  root.addEventListener("click", (event) => {
    const action = event.target.closest("[data-build-action]")?.dataset.buildAction;
    if (!action) return;
    if (action === "stop" && busy) {
      mutate(action).catch((err) => toast(err.message, { error: true }));
      return;
    }
    perform(async () => {
      if ((action === "start" || action === "preview" || action === "peek_solid") && (changed || view?.build?.config?.structure_id !== library.value)) {
        await mutate("configure", { config: readConfig() });
      }
      await mutate(action);
      if (action === "verify") toast("Checked against loaded world blocks.");
    });
  });
  const startScope = (scope) => perform(async () => {
    await mutate("configure", { config: readConfig(scope) });
    await mutate("start");
  });
  byId("build-start-layer").addEventListener("click", () => startScope({ layer: Number(layer.value) }));
  byId("build-start-region").addEventListener("click", () => startScope({}));
  form.addEventListener("submit", (event) => {
    event.preventDefault();
    perform(() => mutate("configure", { config: readConfig() }));
  });
  form.addEventListener("input", (event) => {
    const state = view?.build?.state;
    if ((state === "running" || state === "cleanup") && liveOptions.includes(event.target.name)) {
      sendOptions();
      return;
    }
    changed = true;
    if (["rotation", "mirror", "region_enabled", "allow_water", "dimension"].includes(event.target.name)) fetchPreview();
    renderStatus();
  });
  async function syncPreviewIfActive() {
    if (view?.session && view?.build?.state === "preview" && library.value) {
      await perform(() => mutate("configure", { config: readConfig() }));
    }
  }
  root.addEventListener("click", (event) => {
    const nudgeBtn = event.target.closest("[data-build-nudge]");
    if (!nudgeBtn) return;
    const [axis, sign] = nudgeBtn.dataset.buildNudge.split(":");
    const step = Number(byId("build-nudge-step")?.value || 1) * Number(sign);
    const current = { x: fields.anchor_x.value, y: fields.anchor_y.value, z: fields.anchor_z.value };
    set("anchor_" + axis, nudgeAnchor(current, axis, step));
    changed = true;
    renderStatus();
    syncPreviewIfActive();
  });
  byId("build-rotate-90")?.addEventListener("click", () => {
    set("rotation", String(stepRotation(fields.rotation.value, 90)));
    changed = true;
    fetchPreview();
    renderStatus();
    syncPreviewIfActive();
  });
  byId("build-flip-mirror")?.addEventListener("click", () => {
    set("mirror", nextMirror(fields.mirror.value));
    changed = true;
    fetchPreview();
    renderStatus();
    syncPreviewIfActive();
  });
  form.addEventListener("change", (event) => {
    if (/^region_(min|max)_/.test(event.target.name) && fields.region_enabled.checked) fetchPreview();
    if (/^(anchor_|local_anchor_|dimension$|rotation$|mirror$)/.test(event.target.name)) syncPreviewIfActive();
  });
  async function applyBlockFilter(next) {
    if (fields.filter_block) fields.filter_block.value = next || "";
    if (filterSelect) filterSelect.value = next || "";
    scheduleDraw();
    writeMaterials();
    if (view?.session && view?.build?.config?.structure_id) {
      await perform(() => mutate("set_filter", { filter_block: next || "" }));
    }
  }
  if (filterSelect) filterSelect.addEventListener("change", () => applyBlockFilter(filterSelect.value));
  library.addEventListener("change", () => { changed = true; layer.value = "-1"; fetchPreview(); });
  layer.addEventListener("change", () => fetchPreview());
  byId("build-here").addEventListener("click", () => {
    if (view?.build?.player) {
      setFromPlayer(view.build.player);
      changed = true;
      renderStatus();
      syncPreviewIfActive();
    }
  });
  byId("build-ahead")?.addEventListener("click", () => {
    if (view?.build?.player) {
      const pos = placeAheadOfPlayer(view.build.player, 5);
      for (const axis of coords) set("anchor_" + axis, pos[axis]);
      set("dimension", pos.dimension);
      changed = true;
      renderStatus();
      syncPreviewIfActive();
    }
  });
  byId("build-find-storage").addEventListener("click", () => perform(async () => {
    const found = await request("/api/autobuild/storage");
    if (!found.length) throw new Error("There are no chests, barrels or shulker boxes within 16 blocks of you.");
    set("storage", found.map(posLabel).join("\n"));
    if (fields.material.value !== "full") set("material", "storage");
    changed = true;
    toast(found.length === 1 ? "1 chest listed." : found.length + " chests listed. Remove the ones AutoBuild must not touch.");
  }));
  root.addEventListener("click", (event) => {
    const modeBtn = event.target.closest("[data-build-mode]");
    if (!modeBtn) return;
    const nextMode = modeBtn.dataset.buildMode;
    set("mode", nextMode);
    // Autonomous without its own supplies would be Full auto under another name.
    if (nextMode === "full" && !fields.material.disabled && ["inventory", "storage"].includes(fields.material.value)) set("material", "full");
    if (view?.build?.state === "running") {
      perform(() => mutate("set_mode", { mode: nextMode }));
    } else {
      changed = true;
      renderStatus();
      syncPreviewIfActive();
    }
  });
  async function setLiveLayer(nextLayer) {
    await perform(() => mutate("set_layer", nextLayer === null ? {} : { layer: nextLayer }));
    layer.value = nextLayer === null ? "-1" : String(nextLayer);
    fetchPreview();
  }
  byId("build-layer-prev")?.addEventListener("click", () => {
    const cur = view?.build?.config?.layer;
    const next = cur === null || cur === undefined ? Math.max(0, (view?.build?.layer ?? 1) - 1) : Math.max(0, cur - 1);
    setLiveLayer(next);
  });
  byId("build-layer-next")?.addEventListener("click", () => {
    const height = view?.build?.size?.[1] || preview?.size?.[1] || 1;
    const cur = view?.build?.config?.layer;
    const next = cur === null || cur === undefined ? Math.min(height - 1, (view?.build?.layer ?? 0) + 1) : Math.min(height - 1, cur + 1);
    setLiveLayer(next);
  });
  byId("build-layer-auto")?.addEventListener("click", () => setLiveLayer(null));
  byId("build-only-held")?.addEventListener("click", () => {
    const cur = fields.filter_block?.value || "";
    applyBlockFilter(cur === "held" ? "" : "held");
  });
  byId("build-upload").addEventListener("change", (event) => upload(event.target.files[0]));
  const drop = byId("build-drop");
  drop.addEventListener("dragover", (event) => { event.preventDefault(); drop.dataset.drag = "true"; });
  drop.addEventListener("dragleave", () => { delete drop.dataset.drag; });
  drop.addEventListener("drop", (event) => {
    event.preventDefault();
    delete drop.dataset.drag;
    upload(event.dataTransfer.files[0]);
  });
  canvas.addEventListener("pointerdown", (event) => {
    canvas.setPointerCapture(event.pointerId);
    drag = [event.clientX, event.clientY];
  });
  canvas.addEventListener("pointermove", (event) => {
    if (!drag) return;
    yaw += (event.clientX - drag[0]) * 0.012;
    pitch = Math.max(0.14, Math.min(1.38, pitch + (event.clientY - drag[1]) * 0.009));
    drag = [event.clientX, event.clientY];
    scheduleDraw();
  });
  for (const event of ["pointerup", "pointercancel", "lostpointercapture"]) canvas.addEventListener(event, () => { drag = undefined; });
  const zoomBy = (factor) => { zoom = Math.max(0.3, Math.min(4, zoom * factor)); scheduleDraw(); };
  canvas.addEventListener("wheel", (event) => {
    if (!preview || !event.ctrlKey && !event.metaKey) return; // plain scrolling moves the page past the preview
    event.preventDefault();
    zoomBy(event.deltaY < 0 ? 1.12 : 0.89);
  }, { passive: false });
  canvas.addEventListener("keydown", (event) => {
    const actions = {
      ArrowLeft: () => { yaw -= 0.16; }, ArrowRight: () => { yaw += 0.16; },
      ArrowUp: () => { pitch = Math.min(1.38, pitch + 0.1); }, ArrowDown: () => { pitch = Math.max(0.14, pitch - 0.1); },
      "+": () => zoomBy(1.12), "=": () => zoomBy(1.12), "-": () => zoomBy(0.89),
    };
    if (!actions[event.key]) return;
    event.preventDefault();
    actions[event.key]();
    scheduleDraw();
  });
  byId("build-reset-view").addEventListener("click", () => { yaw = Math.PI / 4; pitch = Math.PI / 6; zoom = 1; scheduleDraw(); });
  byId("build-report").addEventListener("click", () => {
    if (!view?.build) return;
    const data = JSON.stringify({ target_id: view.target_id, generated_at: new Date().toISOString(), build: view.build }, null, 2);
    const url = URL.createObjectURL(new Blob([data], { type: "application/json" }));
    const link = el("a");
    link.href = url;
    link.download = "autobuild-report.json";
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  });

  byId("build-hide-ready").addEventListener("change", writeMaterials);
  byId("build-copy-list").addEventListener("click", () => {
    if (!lastPlan) return;
    navigator.clipboard?.writeText(lastPlan.text).then(() => toast("Materials list copied"), () => toast("Copy failed", { error: true }));
  });
  byId("build-clear-gathered").addEventListener("click", () => {
    const b = view?.build;
    const structure = b?.config?.structure_id && !changed && (!library.value || b.config.structure_id === library.value) ? b.config.structure_id : library.value;
    if (structure) store.set(gatherKey(structure), []);
    writeMaterials();
  });

  new ResizeObserver(scheduleDraw).observe(canvas);
  window.addEventListener("launcher:job", (event) => { if (event.detail === "build") { fetchView(); scheduleDraw(); } });

  // Step strip: where you are in Structure → Place → Mode → Materials → Start.
  function renderSteps(b, state) {
    const structure = b?.config?.structure_id || library.value;
    const placed = b?.config?.structure_id || coords.some((axis) => Number(fields["anchor_" + axis].value) !== 0);
    const steps = buildSteps({ structure, placed, mode: fields.mode.value, ready: lastPlan?.ready || 0, total: lastPlan?.total || 0, state });
    const nav = byId("build-steps");
    const sig = JSON.stringify(steps);
    if (nav.dataset.sig === sig) return;
    nav.dataset.sig = sig;
    nav.replaceChildren(...steps.map((s, i) => {
      const a = el("button", "step" + (s.done ? " done" : ""), i + 1 + ". " + s.label);
      a.type = "button";
      a.title = s.done ? "Done" : "To do";
      if (s.current) a.setAttribute("aria-current", "step");
      a.addEventListener("click", () => byId(s.id)?.scrollIntoView({ block: "start", behavior: "smooth" }));
      return a;
    }));
  }

  // The Map's "Use as AutoBuild anchor".
  window.setBuildAnchor = (x, y, z) => {
    set("anchor_x", Math.floor(x)); set("anchor_y", Math.floor(y)); set("anchor_z", Math.floor(z));
    changed = true;
    renderStatus();
    syncPreviewIfActive();
    window.showJob?.("build");
    toast("AutoBuild anchor set to " + [x, y, z].map(Math.floor).join(" ") + ". Show hologram or Start build uses it.");
  };
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) return;
    fetchView();
    if (window.isJobVisible?.("build") && preview?.cells?.length) scheduleDraw();
  });
  setInterval(fetchView, 1500);
  fetchView();
  renderStatus();
})();
