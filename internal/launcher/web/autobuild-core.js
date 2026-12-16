// Pure form and projection helpers for the AutoBuild view.
(() => {
  const axes = ["x", "y", "z"];
  const position = (text) => {
    const values = String(text).trim().split(/\s+/);
    if (values.length !== 3 || values.some((v) => !/^-?\d+$/.test(v) || Math.abs(Number(v)) > 30_000_000)) {
      throw new Error("Enter each position as three integers in X Y Z order.");
    }
    return Object.fromEntries(axes.map((key, i) => [key, Number(values[i])]));
  };
  function buildConfig(defaults, fields, structure, scope = {}) {
    const getPos = (name) => position(axes.map((axis) => fields[name + "_" + axis]).join(" "));
    const config = { ...defaults, structure_id: structure, anchor: getPos("anchor"), local_anchor: getPos("local_anchor") };
    for (const key of ["rotation", "dimension", "interval", "reach", "blocks_per_tick", "max_attempts", "min_health", "min_hunger", "max_travel", "min_tool", "max_scaffold", "step_pause"]) {
      if (fields[key] !== undefined) config[key] = Number(fields[key]);
    }
    for (const key of ["mirror", "mode", "material", "algorithm", "scaffold", "filter_block"]) {
      if (fields[key] !== undefined) config[key] = fields[key];
    }
    for (const key of ["avoid_mobs", "allow_night", "hologram", "labels", "auto_select", "realm_safe", "air_place", "line_of_sight", "auto_eat", "auto_recover", "auto_resume", "replace", "terrain", "allow_water", "crafting", "defend", "return_unused"]) {
      if (fields[key] !== undefined) config[key] = fields[key];
    }
    config.region = fields.region_enabled ? { min: getPos("region_min"), max: getPos("region_max") } : null;
    config.layer = scope.layer ?? null;
    config.storage = String(fields.storage || "").split(/\r?\n/).filter((line) => line.trim()).map(position);
    const gather = config.material === "gather" || (config.material === "full" && (fields.gather_min || fields.gather_max));
    config.gather = gather ? { min: position(fields.gather_min), max: position(fields.gather_max) } : null;
    config.furnace = config.material === "full" && String(fields.furnace || "").trim() ? position(fields.furnace) : null;
    config.workbench = config.material === "full" && String(fields.workbench || "").trim() ? position(fields.workbench) : null;
    config.foods = String(fields.foods || "").split(/[,\s]+/).filter(Boolean);
    config.deposit = String(fields.deposit || "").split(/[,\s]+/).filter(Boolean);
    if (fields.substitutions !== undefined) {
      config.substitutions = Object.fromEntries(String(fields.substitutions).split(/\r?\n/).filter((line) => line.trim()).map((line) => {
        const pair = line.split("=").map((part) => part.trim());
        if (pair.length !== 2 || pair.some((name) => !/^minecraft:[a-z0-9_]+$/.test(name))) {
          throw new Error("Use minecraft:block=minecraft:replacement for each substitution.");
        }
        return pair;
      }));
    }
    return config;
  }

  const faces = [
    { axis: 0, sign: 1, shade: 0.78, corners: [[1,0,0], [1,1,0], [1,1,1], [1,0,1]] },
    { axis: 0, sign: -1, shade: 0.78, corners: [[0,0,0], [0,1,0], [0,1,1], [0,0,1]] },
    { axis: 1, sign: 1, shade: 1, corners: [[0,1,0], [1,1,0], [1,1,1], [0,1,1]] },
    { axis: 2, sign: 1, shade: 0.9, corners: [[0,0,1], [1,0,1], [1,1,1], [0,1,1]] },
    { axis: 2, sign: -1, shade: 0.9, corners: [[0,0,0], [1,0,0], [1,1,0], [0,1,0]] },
  ];
  const blockKey = (x, y, z) => [x, y, z].join(",");
  function buildProjection(cells, yaw, pitch) {
    const sy = Math.sin(yaw), cy = Math.cos(yaw), sp = Math.sin(pitch), cp = Math.cos(pitch);
    const depth = [sy * cp, sp, cy * cp];
    const occupied = new Set(cells.map(({ x, y, z }) => blockKey(x, y, z)));
    const polygons = [];
    for (const cell of cells) {
      for (const f of faces) {
        if (depth[f.axis] * f.sign <= 0.001) continue;
        const adjacent = [cell.x, cell.y, cell.z];
        adjacent[f.axis] += f.sign;
        if (occupied.has(blockKey(...adjacent))) continue;
        let d = 0;
        const points = f.corners.map(([x, y, z]) => {
          x += cell.x;
          y += cell.y;
          z += cell.z;
          const toward = x * sy + z * cy;
          d += toward * cp + y * sp;
          return [x * cy - z * sy, toward * sp - y * cp];
        });
        polygons.push({ points, depth: d, name: cell.name, item: cell.item || cell.name, shade: f.shade });
      }
    }
    return polygons.sort((a, b) => a.depth - b.depth);
  }

  function fitProjection(faces, width, height, zoom = 1, padding = 42) {
    if (!faces.length || width <= 0 || height <= 0) return null;
    let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
    for (const { points } of faces) for (const [x, y] of points) {
      x0 = Math.min(x0, x); y0 = Math.min(y0, y); x1 = Math.max(x1, x); y1 = Math.max(y1, y);
    }
    const scale = zoom * Math.min((width - padding) / Math.max(1, x1 - x0), (height - padding) / Math.max(1, y1 - y0));
    return { scale, ox: (width - (x0 + x1) * scale) / 2, oy: (height - (y0 + y1) * scale) / 2 };
  }

  function buildActionPayload(view, action, params = {}) {
    if (!view?.target_id || !view?.session) throw new Error("Join a Bedrock world through the proxy first.");
    return { ...params, action, target_id: view.target_id, session: view.session };
  }

  function nudgeAnchor(anchor, axis, delta) {
    if (!axes.includes(axis)) throw new Error("Unsupported axis: " + axis);
    const step = Number(delta);
    if (!Number.isInteger(step)) throw new Error("Nudge step must be an integer.");
    const current = Number(anchor?.[axis] ?? 0);
    const base = Number.isFinite(current) ? Math.trunc(current) : 0;
    const min = axis === "y" ? -64 : -29_999_984;
    const max = axis === "y" ? 319 : 29_999_984;
    return Math.max(min, Math.min(max, base + step));
  }

  function stepRotation(current, delta = 90) {
    const base = Number(current) || 0;
    return (((base + delta) % 360) + 360) % 360;
  }

  const mirrors = ["none", "x", "z"];
  function nextMirror(current) {
    const idx = mirrors.indexOf(String(current || "none"));
    return mirrors[(idx + 1) % mirrors.length];
  }

  function placeAheadOfPlayer(player, distance = 5) {
    if (!player) throw new Error("Player position is unavailable.");
    const rad = (Number(player.yaw) || 0) * (Math.PI / 180);
    const x = Math.floor(Number(player.x) || 0) + Math.round(-Math.sin(rad) * distance);
    const y = Math.floor(Number(player.y) || 0);
    const z = Math.floor(Number(player.z) || 0) + Math.round(Math.cos(rad) * distance);
    return {
      x: nudgeAnchor({ x }, "x", 0),
      y: nudgeAnchor({ y }, "y", 0),
      z: nudgeAnchor({ z }, "z", 0),
      dimension: Number(player.dimension) || 0,
    };
  }

  function buildActionStates({ state = "idle", connected = false, alive = false, hasLibrary = false, buildExists = false, busy = false } = {}) {
    const activeBuild = state === "running" || state === "cleanup";
    const previewing = state === "preview";
    const canConfigure = connected && hasLibrary && !activeBuild && !busy;
    return {
      activeBuild,
      previewing,
      start: !alive || !hasLibrary || activeBuild || busy,
      preview: !canConfigure,
      peek_solid: !canConfigure,
      pause: !connected || !buildExists || !activeBuild || busy,
      takeover: !connected || !buildExists || !activeBuild || busy,
      stop: !connected || !buildExists || (!activeBuild && !previewing) || busy,
      emergency: !connected || !buildExists || (!activeBuild && !previewing),
      resume: !alive || !buildExists || activeBuild || previewing || busy,
      restart: !alive || !buildExists || activeBuild || busy,
      repair: !alive || !buildExists || activeBuild || busy,
      verify: !connected || !buildExists || busy,
      recalculate: !connected || !buildExists || busy,
      skip_layer: !connected || !buildExists || busy,
      apply: !canConfigure,
      nudge: !hasLibrary || activeBuild || busy,
    };
  }

  // "2×64 + 20" style counts for the materials list; size is the item's max stack (64, 16 or 1).
  function stackLabel(count, size = 64) {
    const n = Math.max(0, Math.floor(Number(count) || 0));
    const per = Math.max(1, Math.floor(Number(size) || 64));
    if (per === 1 || n < per) return String(n);
    const stacks = Math.floor(n / per), rest = n % per;
    return stacks + "×" + per + (rest ? "+" + rest : "");
  }

  // Gathering checklist: a row is ready when the player ticked it or the live inventory covers it.
  // live=true uses the inventory's "missing"; a preview has no inventory, so everything needed is to-get.
  function materialPlan(rows, gathered = [], live = false, title = "") {
    const ticked = new Set(gathered);
    const items = (rows || []).map((row) => {
      const size = row.stack_size || 64;
      const toGet = live ? Math.max(0, row.missing || 0) : Math.max(0, row.needed || 0);
      const auto = live && toGet === 0;
      return { ...row, size, toGet, auto, ready: auto || ticked.has(row.item_name) };
    });
    items.sort((a, b) => Number(a.ready) - Number(b.ready));
    const open = items.filter((row) => !row.ready);
    const slots = open.reduce((sum, row) => sum + Math.ceil(row.toGet / row.size), 0);
    const name = (value) => String(value || "").replace(/^minecraft:/, "").replaceAll("_", " ");
    const lines = open.map((row) => "[ ] " + name(row.item_name) + ": " + stackLabel(row.toGet, row.size) +
      (row.toGet >= row.size && row.size > 1 ? " (" + row.toGet + ")" : ""));
    const text = (title ? "Materials for " + title + "\n" : "") + (lines.length ? lines.join("\n") : "Everything is gathered.");
    return { items, ready: items.length - open.length, total: items.length, slots, shulkers: Math.ceil(slots / 27), text };
  }

  // Health and hunger arrive as floats (15.354061); show whole points out of 20.
  function outOf20(value) {
    return value === undefined || value === null ? "—" : Math.round(Number(value) || 0) + " / 20";
  }

  // Settings the proxy applies to a running build (action set_options). The rest wait for a pause,
  // except the mode, which has its own "Switch mode during build" button.
  const liveOptions = ["air_place", "auto_select", "realm_safe", "avoid_mobs", "allow_night", "reach", "blocks_per_tick", "line_of_sight"];
  const settingLocked = (name, activeBuild) => Boolean(activeBuild) && name !== "mode" && !liveOptions.includes(name);

  // The importer's skip counts in plain words. "entities" and "block entity data" are mcstructure.Parse labels.
  function unsupportedNote(name, count, displayName = (value) => value) {
    const n = Number(count) || 0;
    if (name === "entities") return n + (n === 1 ? " entity" : " entities") + " (mobs, item frames, armor stands) won't be placed";
    if (name === "block entity data") return n + (n === 1 ? " block has" : " blocks have") + " extra data (chest contents, sign text, colors) that won't be copied";
    return displayName(name) + " × " + n + " · AutoBuild can't place this block";
  }

  // AutoBuild step strip: Structure → Place → Mode → Materials → Start. `current` is the first
  // step that is not done yet; ids are the headings the strip scrolls to.
  function buildSteps({ structure, placed, mode, ready = 0, total = 0, state = "idle" } = {}) {
    const steps = [
      { id: "build-library-title", label: "Structure", done: Boolean(structure) },
      { id: "build-place-h", label: "Place", done: Boolean(structure) && Boolean(placed) },
      { id: "build-mode-h", label: "Mode", done: Boolean(structure) && Boolean(mode) },
      { id: "build-materials-title", label: "Materials", done: total > 0 && ready >= total },
      { id: "build-progress-title", label: "Start", done: ["running", "paused", "cleanup", "complete"].includes(state) },
    ];
    const current = steps.findIndex((s) => !s.done);
    return steps.map((s, i) => ({ ...s, current: i === current }));
  }

  function orientLabel(rotation, mirror) {
    const m = String(mirror || "none");
    return `Rotation ${Number(rotation) || 0}° · mirror ${m === "none" ? "off" : m.toUpperCase()}`;
  }

  Object.assign(globalThis, { buildSteps, orientLabel, liveOptions, settingLocked, unsupportedNote, outOf20,buildConfig, buildProjection, fitProjection, buildActionPayload, nudgeAnchor, stepRotation, nextMirror, placeAheadOfPlayer, buildActionStates, stackLabel, materialPlan });
})();
