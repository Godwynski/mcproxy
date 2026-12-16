// Explored Map & Waypoints + Hacks Companion Minimap:
// Shared canvas renderer, tile fetcher, interaction handlers, and visibility-aware poller
// powering both #map-canvas (Map view) and #mini-map-canvas (Hacks view companion dock).
(() => {
  const fullCanvas = document.getElementById("map-canvas");
  const miniCanvas = document.getElementById("mini-map-canvas");
  if (!fullCanvas && !miniCanvas) return;

  const wpListEl = document.getElementById("wp-list");
  const frameSelect = document.getElementById("coord-frame");
  const miniFrameSelect = document.getElementById("mini-coord-frame");

  // Shared state across full map and companion minimap
  let lastMeta = null;
  let coordFrame = "native"; // "native" | "overworld" | "nether"
  let selectedWaypoint = "";
  let trail = null;
  let editingWaypoint = false;
  let waypointSignature = "";
  let pollTimer = null;
  let pollVersion = 0;
  let mapMutation = false;

  const addPopover = document.getElementById("wp-add-popover");
  const addForm = document.getElementById("wp-add-form");
  const addNameInput = document.getElementById("wp-add-name");
  const addCoordsEl = document.getElementById("wp-add-coords");
  const addCancelBtn = document.getElementById("wp-add-cancel");
  const addCenterBtn = document.getElementById("wp-add-center");
  const chunkbaseOpenBtn = document.getElementById("chunkbase-open");
  const chunkbaseSettingsBtn = document.getElementById("chunkbase-settings");
  const chunkbaseForm = document.getElementById("chunkbase-form");
  const chunkbaseInput = document.getElementById("chunkbase-link");
  const chunkbaseError = document.getElementById("chunkbase-error");
  let chunkbaseSetup = null;
  const coordinateBtn = document.getElementById("wp-paste");
  const coordinateForm = document.getElementById("wp-coord-form");
  const coordinateName = document.getElementById("wp-coord-name");
  const coordinateValues = document.getElementById("wp-coord-values");
  const coordinateDimension = document.getElementById("wp-coord-dimension");
  const coordinateError = document.getElementById("wp-coord-error");
  let coordinateSetup = null;

  const miniAddPopover = document.getElementById("mini-wp-popover");
  const miniAddForm = document.getElementById("mini-wp-form");
  const miniAddNameInput = document.getElementById("mini-wp-name");
  const miniAddCoordsEl = document.getElementById("mini-wp-coords");
  const miniAddCancelBtn = document.getElementById("mini-wp-cancel");
  const miniWpHereBtn = document.getElementById("mini-wp-here");
  const miniDimEl = document.getElementById("mini-map-dim");
  const miniFullBtn = document.getElementById("mini-map-full");

  function dimName(dim) {
    if (typeof dimensionBadge === "function") return dimensionBadge(dim).label;
    if (dim === 1) return "Nether";
    if (dim === 2) return "End";
    return "Overworld";
  }

  function formatDisplay(x, y, z, dim) {
    const d = typeof displayCoords === "function"
      ? displayCoords(x, z, dim, coordFrame)
      : { x: Math.floor(x), z: Math.floor(z) };
    const suffix = coordFrame === "native" || dim === 2
      ? dimName(dim)
      : (coordFrame === "nether" ? "Nether" : "Overworld");
    return `${d.x}, ${Math.floor(y)}, ${d.z} (${suffix})`;
  }

  function formatDistLabel(wx, wz, refX, refZ) {
    return typeof formatMapDistance === "function"
      ? formatMapDistance(wx, wz, refX, refZ)
      : `${Math.round(Math.hypot(wx - refX, wz - refZ))}m`;
  }

  function createMapSurface(opts) {
    if (!opts.canvas) return null;
    const ctx = opts.canvas.getContext("2d");
    if (!ctx) return null;
    return {
      id: opts.id,
      canvas: opts.canvas,
      ctx,
      size: opts.canvas.width,
      scale: opts.initialScale || 2,
      center: { x: 0, z: 0 },
      followPlayer: true,
      tile: null,
      dragState: null,
      hitTargets: [],
      zoomTimer: null,
      tileVersion: 0,
      coordsEl: opts.coordsEl || null,
      hoverEl: opts.hoverEl || null,
      statusEl: opts.statusEl || null,
      popover: opts.popover || null,
      addForm: opts.addForm || null,
      addNameInput: opts.addNameInput || null,
      addCoordsEl: opts.addCoordsEl || null,
      addCancelBtn: opts.addCancelBtn || null,
      pendingAddCoords: null,
      compact: Boolean(opts.compact),
    };
  }

  const fullSurface = createMapSurface({
    id: "full",
    canvas: fullCanvas,
    initialScale: 2,
    coordsEl: document.getElementById("map-coords"),
    hoverEl: document.getElementById("map-hover"),
    statusEl: document.getElementById("map-status"),
    popover: addPopover,
    addForm,
    addNameInput,
    addCoordsEl,
    addCancelBtn,
    compact: false,
  });

  const miniSurface = createMapSurface({
    id: "mini",
    canvas: miniCanvas,
    initialScale: 2,
    coordsEl: document.getElementById("mini-map-coords"),
    statusEl: document.getElementById("mini-map-status"),
    popover: miniAddPopover,
    addForm: miniAddForm,
    addNameInput: miniAddNameInput,
    addCoordsEl: miniAddCoordsEl,
    addCancelBtn: miniAddCancelBtn,
    compact: true,
  });

  const surfaces = [fullSurface, miniSurface].filter(Boolean);
  const endCities = fullSurface && typeof createEndCityLayer === "function" ? createEndCityLayer({
    document,
    storage: () => localStorage,
    load: (url) => request(url),
    redraw: () => drawScene(fullSurface),
    focus: (city) => panSurfaceTo(fullSurface, city.x, city.z),
    waypoint: (city) => openAddAtWorld(fullSurface, city.x, city.z, city.y, `End City ${city.x}, ${city.z}`),
    go: (city) => window.goTo?.(city.x, city.y, city.z),
    reportError: (message) => window.toast?.(message, { error: true }),
  }) : null;

  function toScreen(surface, wx, wz) {
    return typeof worldToScreen === "function"
      ? worldToScreen(wx, wz, surface.center, surface.scale, surface.size)
      : { px: surface.size / 2 + (wx - surface.center.x) * surface.scale, py: surface.size / 2 + (wz - surface.center.z) * surface.scale };
  }

  function toWorld(surface, px, py) {
    return typeof screenToWorld === "function"
      ? screenToWorld(px, py, surface.center, surface.scale, surface.size)
      : { wx: surface.center.x + (px - surface.size / 2) / surface.scale, wz: surface.center.z + (py - surface.size / 2) / surface.scale };
  }

  function spreadAlongEdge(size, list, rawCoord, step = 24) {
    const min = 22;
    const max = size - 22;
    let coord = Math.max(min, Math.min(max, rawCoord));
    for (let i = 0; i < 8; i++) {
      const clash = list.find((prev) => Math.abs(prev - coord) < step);
      if (clash === undefined) break;
      const up = clash + step;
      const down = clash - step;
      if (coord >= clash && up <= max) coord = up;
      else if (down >= min) coord = down;
      else if (up <= max) coord = up;
      else break;
    }
    list.push(coord);
    return coord;
  }

  function drawEdgeIndicator(surface, item, placedByEdge) {
    const { ctx, size } = surface;
    const { clamped, label, distText, color, textColor } = item;
    let ax = clamped.px;
    let ay = clamped.py;
    if (clamped.edge === "left" || clamped.edge === "right") {
      ay = spreadAlongEdge(size, placedByEdge[clamped.edge], ay);
    } else if (clamped.edge === "top" || clamped.edge === "bottom") {
      ax = spreadAlongEdge(size, placedByEdge[clamped.edge], ax);
    }

    ctx.save();
    ctx.translate(ax, ay);
    ctx.rotate(clamped.angle);
    ctx.fillStyle = color;
    ctx.strokeStyle = "#0d1117";
    ctx.lineWidth = 2;
    ctx.beginPath();
    ctx.moveTo(7, 0);
    ctx.lineTo(-5, -5);
    ctx.lineTo(-3, 0);
    ctx.lineTo(-5, 5);
    ctx.closePath();
    ctx.fill();
    ctx.stroke();
    ctx.restore();

    const text = distText ? `${label} · ${distText}` : label;
    ctx.save();
    ctx.font = surface.compact ? "600 10px sans-serif" : "600 11px sans-serif";
    const bw = Math.ceil(ctx.measureText(text).width + 10);
    const bh = surface.compact ? 18 : 20;
    let bx = ax - bw / 2;
    let by = ay - bh / 2;
    if (clamped.edge === "right") bx = ax - bw - 10;
    else if (clamped.edge === "left") bx = ax + 10;
    else if (clamped.edge === "top") by = ay + 10;
    else if (clamped.edge === "bottom") by = ay - bh - 10;
    bx = Math.max(6, Math.min(size - bw - 6, bx));
    by = Math.max(6, Math.min(size - bh - 6, by));

    ctx.fillStyle = "rgba(13, 17, 23, 0.90)";
    ctx.strokeStyle = color;
    ctx.lineWidth = 1.5;
    ctx.beginPath();
    if (typeof ctx.roundRect === "function") ctx.roundRect(bx, by, bw, bh, 5);
    else ctx.rect(bx, by, bw, bh);
    ctx.fill();
    ctx.stroke();

    ctx.fillStyle = textColor || "#ffffff";
    ctx.fillText(text, bx + 5, by + (bh - 5));
    ctx.restore();

    surface.hitTargets.push({
      kind: item.kind,
      wp: item.wp,
      death: item.death,
      px: ax,
      py: ay,
      offscreen: true,
      targetX: item.targetX,
      targetZ: item.targetZ,
      box: { x: bx, y: by, w: bw, h: bh },
    });
  }

  function drawOverlay(surface, meta) {
    const { ctx, size } = surface;
    surface.hitTargets = [];
    if (!meta) return;
    const dim = meta.player ? meta.player.dimension : 0;
    if (surface === fullSurface && dim === 2) endCities?.draw(surface, toScreen);
    const refX = meta.player?.has_position ? meta.player.x : surface.center.x;
    const refZ = meta.player?.has_position ? meta.player.z : surface.center.z;
    const placedByEdge = { left: [], right: [], top: [], bottom: [] };
    const edgeMargin = surface.compact ? 18 : 22;
    const edgeOf = (px, py) => typeof clampMarkerToEdge === "function"
      ? clampMarkerToEdge(px, py, size, edgeMargin)
      : { clamped: px < 14 || px > size - 14 || py < 14 || py > size - 14, px, py, angle: 0, edge: null };

    // Client-side breadcrumb trail
    if (trail?.points.length > 1) {
      ctx.save();
      ctx.strokeStyle = "rgba(79, 216, 232, 0.78)";
      ctx.lineWidth = 2;
      ctx.beginPath();
      trail.points.forEach((pt, idx) => {
        const { px, py } = toScreen(surface, pt.x, pt.z);
        if (idx === 0) ctx.moveTo(px, py); else ctx.lineTo(px, py);
      });
      ctx.stroke();
      ctx.restore();
    }

    // Waypoints
    const wps = Array.isArray(meta.waypoints) ? meta.waypoints : [];
    for (const wp of wps) {
      if (wp.dimension !== dim) continue;
      const { px, py } = toScreen(surface, wp.x, wp.z);
      const isSelected = selectedWaypoint === (wp.id || wp.name);
      const color = isSelected ? "#3ddc5c" : "#f5b638";
      const clamped = edgeOf(px, py);
      if (clamped.clamped) {
        drawEdgeIndicator(surface, {
          kind: "wp",
          wp,
          label: wp.name,
          distText: formatDistLabel(wp.x, wp.z, refX, refZ),
          color,
          textColor: "#ffffff",
          clamped,
          targetX: wp.x,
          targetZ: wp.z,
        }, placedByEdge);
        continue;
      }

      ctx.fillStyle = color;
      ctx.strokeStyle = "#0d1117";
      ctx.lineWidth = 2;
      ctx.beginPath();
      ctx.arc(px, py, isSelected ? 6.5 : 5, 0, Math.PI * 2);
      ctx.fill();
      ctx.stroke();

      ctx.font = surface.compact ? "600 11px sans-serif" : "600 12px sans-serif";
      ctx.strokeStyle = "#0d1117";
      ctx.lineWidth = 3;
      ctx.strokeText(wp.name, px + 8, py + 4);
      ctx.fillStyle = "#ffffff";
      ctx.fillText(wp.name, px + 8, py + 4);
      surface.hitTargets.push({ kind: "wp", wp, px, py });
    }

    // Last Death marker
    if (meta.last_death && meta.last_death.dimension === dim) {
      const { px, py } = toScreen(surface, meta.last_death.x, meta.last_death.z);
      const deathColor = selectedWaypoint === "death" ? "#3ddc5c" : "#ff5a52";
      const clamped = edgeOf(px, py);
      if (clamped.clamped) {
        drawEdgeIndicator(surface, {
          kind: "death",
          death: meta.last_death,
          label: "Death",
          distText: formatDistLabel(meta.last_death.x, meta.last_death.z, refX, refZ),
          color: deathColor,
          textColor: "#ffd2cf",
          clamped,
          targetX: meta.last_death.x,
          targetZ: meta.last_death.z,
        }, placedByEdge);
      } else {
        ctx.save();
        ctx.strokeStyle = deathColor;
        ctx.lineWidth = 3;
        ctx.beginPath();
        ctx.moveTo(px - 6, py - 6);
        ctx.lineTo(px + 6, py + 6);
        ctx.moveTo(px + 6, py - 6);
        ctx.lineTo(px - 6, py + 6);
        ctx.stroke();
        ctx.font = surface.compact ? "700 11px sans-serif" : "700 12px sans-serif";
        ctx.fillStyle = "#ff857f";
        ctx.fillText("Death", px + 8, py + 4);
        ctx.restore();
        surface.hitTargets.push({ kind: "death", death: meta.last_death, px, py });
      }
    }

    // Player position + facing arrow (or off-screen edge indicator when panned away)
    if (meta.player && meta.player.has_position) {
      const { px, py } = toScreen(surface, meta.player.x, meta.player.z);
      const clamped = edgeOf(px, py);
      if (clamped.clamped) {
        drawEdgeIndicator(surface, {
          kind: "player",
          label: "You",
          distText: formatDistLabel(meta.player.x, meta.player.z, surface.center.x, surface.center.z),
          color: "#4fd8e8",
          textColor: "#b8f6ff",
          clamped,
          targetX: meta.player.x,
          targetZ: meta.player.z,
        }, placedByEdge);
      } else {
        const vec = typeof facingVector === "function" ? facingVector(meta.player.yaw) : { dx: 0, dz: 1 };
        const angle = Math.atan2(vec.dz, vec.dx);
        ctx.save();
        ctx.translate(px, py);
        ctx.rotate(angle);
        ctx.fillStyle = "#4fd8e8";
        ctx.strokeStyle = "#091016";
        ctx.lineWidth = 2;
        ctx.beginPath();
        ctx.moveTo(10, 0);
        ctx.lineTo(-7, -6);
        ctx.lineTo(-4, 0);
        ctx.lineTo(-7, 6);
        ctx.closePath();
        ctx.fill();
        ctx.stroke();
        ctx.restore();
      }
    }
  }

  function drawScene(surface) {
    if (!surface) return;
    const { ctx, size, tile } = surface;
    ctx.clearRect(0, 0, size, size);
    if (tile && tile.target === lastMeta?.target_id && tile.dim === (lastMeta?.player?.dimension ?? 0)) {
      const { px, py } = toScreen(surface, tile.x, tile.z);
      const width = size * surface.scale / tile.scale;
      ctx.drawImage(tile.image, px - width / 2, py - width / 2, width, width);
    }
    drawOverlay(surface, lastMeta);
  }

  function fetchTile(surface, meta) {
    if (!surface || !meta || surface.dragState) return;
    if (surface === fullSurface) endCities?.update(meta, surface.center);
    const p = meta.player || {};
    const version = ++surface.tileVersion;
    const nextTile = {
      target: meta.target_id,
      x: Math.round(surface.center.x),
      z: Math.round(surface.center.z),
      dim: p.dimension ?? 0,
      scale: surface.scale,
    };
    const url = `/api/map.png?x=${nextTile.x}&z=${nextTile.z}&dim=${nextTile.dim}&w=${surface.size}&h=${surface.size}&scale=${surface.scale}&t=${Date.now()}`;
    const img = new Image();
    img.onload = () => {
      if (version !== surface.tileVersion || surface.dragState) return;
      surface.tile = { ...nextTile, image: img };
      drawScene(surface);
      if (surface.statusEl) {
        surface.statusEl.textContent = `Zoom ${surface.scale}× · Center ${nextTile.x}, ${nextTile.z}`
          + (trail ? ` · Trail ${trail.points.length} pts` : "");
      }
    };
    img.onerror = () => {
      if (version === surface.tileVersion && surface.statusEl) {
        surface.statusEl.textContent = "Map tiles are unavailable for this target.";
      }
    };
    img.src = url;
  }

  function panSurfaceTo(surface, wx, wz) {
    if (!surface) return;
    surface.followPlayer = false;
    surface.center = { x: wx, z: wz };
    drawScene(surface);
    if (lastMeta) fetchTile(surface, lastMeta);
    else refreshActiveMaps();
  }

  async function mutateWaypoint(payload) {
    if (mapMutation) throw new Error("A waypoint update is already in progress.");
    mapMutation = true;
    try { return await request("/api/waypoints", payload); }
    finally { mapMutation = false; }
  }

  async function restoreWaypoint(target, wp) {
    try {
      await mutateWaypoint({ action: "add", target_id: target, name: wp.name, x: wp.x, y: wp.y, z: wp.z, dimension: wp.dimension });
      window.toast?.("Restored waypoint " + wp.name);
      refreshActiveMaps();
    } catch (err) {
      window.toast?.(err.message, { error: true });
    }
  }

  async function selectWaypoint(target, wp) {
    if (mapMutation) return;
    try {
      const id = wp && (wp.id || wp.name);
      await mutateWaypoint({ action: wp ? "select" : "select-death", target_id: target, id });
      if (lastMeta?.target_id === target) {
        selectedWaypoint = id || "death";
        renderWaypointList(lastMeta);
        for (const s of activeSurfaces()) drawScene(s);
      }
      window.toast?.("HUD target: " + (wp?.name || "Last death"));
    } catch (error) {
      window.toast?.(error.message, { error: true });
    }
  }

  function renderWaypointList(meta, force = false) {
    if (!wpListEl || editingWaypoint) return;
    const wps = meta && Array.isArray(meta.waypoints) ? meta.waypoints : [];
    const death = meta?.last_death;
    const target = meta?.target_id;
    const player = meta?.player;
    const dim = player?.dimension ?? 0;
    const distBucket = player?.has_position ? [dim, Math.round(player.x / 4), Math.round(player.z / 4)] : [dim, null];
    const signature = JSON.stringify([target, coordFrame, selectedWaypoint, death, wps, distBucket]);
    if (!force && signature === waypointSignature) return;
    waypointSignature = signature;
    const focused = wpListEl.contains(document.activeElement) ? document.activeElement : null;
    const focusKey = focused?.dataset.focusKey;
    wpListEl.replaceChildren();
    if (!wps.length && !death) {
      const li = document.createElement("li");
      li.className = "empty";
      li.textContent = "No waypoints saved. Click anywhere on the map to add one.";
      wpListEl.appendChild(li);
      return;
    }

    const rowDetail = (pt) => {
      let text = formatDisplay(pt.x, pt.y, pt.z, pt.dimension);
      if (player?.has_position && pt.dimension === dim) {
        text += " · " + formatDistLabel(pt.x, pt.z, player.x, player.z);
      }
      return text;
    };

    if (death) {
      const li = el("li", "wp-row");
      const info = el("div");
      const active = selectedWaypoint === "death";
      li.classList.toggle("is-selected", active);
      info.append(el("strong", "", "Last death"), el("span", "entry-detail", rowDetail(death)));
      const actions = el("div", "preset-actions");
      if (death.dimension === dim && fullSurface) {
        const locBtn = el("button", "button small", "Locate");
        locBtn.type = "button";
        locBtn.dataset.focusKey = "death-locate";
        locBtn.addEventListener("click", () => panSurfaceTo(fullSurface, death.x, death.z));
        actions.append(locBtn);
      }
      const button = el("button", "button small", active ? "Active" : "Select for HUD");
      button.type = "button";
      button.dataset.focusKey = "death-select";
      button.setAttribute("aria-pressed", String(active));
      button.addEventListener("click", () => selectWaypoint(target));
      actions.append(button);
      li.append(info, actions);
      wpListEl.append(li);
    }

    for (const wp of wps) {
      const li = document.createElement("li");
      const id = wp.id || wp.name;
      const isSelected = selectedWaypoint === id;
      li.className = isSelected ? "wp-row is-selected" : "wp-row";

      const info = document.createElement("div");
      const title = document.createElement("strong");
      title.textContent = wp.name;
      const sub = document.createElement("span");
      sub.className = "entry-detail";
      sub.textContent = rowDetail(wp);
      info.append(title, sub);

      const actions = document.createElement("div");
      actions.className = "preset-actions";

      if (wp.dimension === dim && fullSurface) {
        const locBtn = document.createElement("button");
        locBtn.type = "button";
        locBtn.className = "button small";
        locBtn.textContent = "Locate";
        locBtn.dataset.focusKey = id + "-locate";
        locBtn.setAttribute("aria-label", "Locate " + wp.name);
        locBtn.addEventListener("click", () => panSurfaceTo(fullSurface, wp.x, wp.z));
        actions.append(locBtn);
      }

      const goBtn = document.createElement("button");
      goBtn.type = "button";
      goBtn.className = "button small";
      goBtn.textContent = "Go";
      goBtn.dataset.focusKey = id + "-go";
      goBtn.setAttribute("aria-label", "Walk to " + wp.name);
      goBtn.disabled = wp.dimension !== dim;
      goBtn.title = wp.dimension !== dim ? "In another dimension" : "Walk there with packet movement";
      goBtn.addEventListener("click", () => window.goTo?.(wp.x, wp.y, wp.z));
      actions.append(goBtn);

      const selBtn = document.createElement("button");
      selBtn.type = "button";
      selBtn.className = "button small";
      selBtn.textContent = isSelected ? "Active" : "Select";
      selBtn.dataset.focusKey = id + "-select";
      selBtn.setAttribute("aria-label", "Select " + wp.name + " for HUD");
      selBtn.setAttribute("aria-pressed", String(isSelected));
      selBtn.addEventListener("click", () => selectWaypoint(target, wp));

      const renBtn = document.createElement("button");
      renBtn.type = "button";
      renBtn.className = "button small";
      renBtn.textContent = "Rename";
      renBtn.dataset.focusKey = id + "-rename";
      renBtn.setAttribute("aria-label", "Rename " + wp.name);
      renBtn.addEventListener("click", () => {
        if (editingWaypoint) return;
        editingWaypoint = true;
        const form = document.createElement("form");
        form.className = "row-form";
        const inp = document.createElement("input");
        inp.type = "text";
        inp.className = "text-input";
        inp.value = wp.name;
        inp.required = true;
        inp.setAttribute("aria-label", "New name for " + wp.name);
        const ok = document.createElement("button");
        ok.type = "submit";
        ok.className = "button small primary";
        ok.textContent = "Save";
        const cancel = document.createElement("button");
        cancel.type = "button";
        cancel.className = "button small";
        cancel.textContent = "Cancel";
        const finish = () => {
          editingWaypoint = false;
          renderWaypointList(lastMeta, true);
          wpListEl.querySelector(`[data-focus-key="${CSS.escape(renBtn.dataset.focusKey)}"]`)?.focus();
        };
        cancel.addEventListener("click", finish);
        form.addEventListener("submit", async (ev) => {
          ev.preventDefault();
          const newName = inp.value.trim();
          if (!newName) return;
          if (newName === wp.name) { finish(); return; }
          try {
            const { waypoint } = await mutateWaypoint({ action: "rename", id, name: newName, target_id: target });
            if (lastMeta?.target_id === target && waypoint) {
              lastMeta.waypoints = lastMeta.waypoints.map((item) => item.id === waypoint.id ? waypoint : item);
            }
            finish();
            window.toast?.(`Renamed ${wp.name} → ${newName}`);
            refreshActiveMaps();
          } catch (err) {
            window.toast?.(err.message, { error: true });
          }
        });
        form.append(inp, ok, cancel);
        li.replaceChildren(form);
        inp.focus();
      });

      const delBtn = document.createElement("button");
      delBtn.type = "button";
      delBtn.className = "button small danger-btn";
      delBtn.textContent = "Delete";
      delBtn.dataset.focusKey = id + "-delete";
      delBtn.setAttribute("aria-label", "Delete " + wp.name);
      delBtn.addEventListener("click", async () => {
        try {
          await mutateWaypoint({ action: "remove", id, target_id: target });
          if (selectedWaypoint === id) selectedWaypoint = "";
          // No confirm dialog: Undo adds it back with the same name and coordinates.
          window.toast?.("Removed waypoint " + wp.name, { action: { label: "Undo", run: () => restoreWaypoint(target, wp) } });
          refreshActiveMaps();
        } catch (err) {
          window.toast?.(err.message, { error: true });
        }
      });

      actions.append(selBtn, renBtn, delBtn);
      li.append(info, actions);
      wpListEl.append(li);
    }
    if (focusKey) wpListEl.querySelector(`[data-focus-key="${CSS.escape(focusKey)}"]`)?.focus();
  }

  function closeAdd(surface, restoreFocus = false) {
    if (!surface?.popover || surface.popover.hidden) return;
    surface.popover.hidden = true;
    surface.pendingAddCoords = null;
    if (restoreFocus) surface.canvas.focus();
  }

  function openAddAtWorld(surface, wx, wz, height, name = "") {
    if (!surface?.popover || !lastMeta?.target_id) {
      window.toast?.("Wait for the map to load before adding a waypoint.", { error: true });
      return;
    }
    const p = lastMeta.player;
    const dim = p?.dimension ?? 0;
    const y = height ?? (p?.has_position ? Math.floor(p.y) : 64);
    surface.pendingAddCoords = { target_id: lastMeta.target_id, x: Math.floor(wx), y, z: Math.floor(wz), dimension: dim };
    if (surface.addCoordsEl) {
      surface.addCoordsEl.textContent = formatDisplay(surface.pendingAddCoords.x, y, surface.pendingAddCoords.z, dim);
    }
    if (surface.addNameInput) surface.addNameInput.value = name;
    if (surface === fullSurface) syncCornerTarget();
    surface.popover.hidden = false;
    surface.addNameInput?.focus();
  }

  // The full map's popover also walks there or fills a job corner / AutoBuild anchor.
  const goHereBtn = document.getElementById("wp-go-here");
  const cornerSel = document.getElementById("wp-corner-target");
  const useCornerBtn = document.getElementById("wp-use-corner");
  if (cornerSel && typeof CORNER_TARGETS !== "undefined") {
    cornerSel.replaceChildren(...CORNER_TARGETS.map((c) => { const o = document.createElement("option"); o.value = c.id; o.textContent = c.label; return o; }));
  }
  function syncCornerTarget() {
    const t = store.get("ui.cornerTarget");
    if (cornerSel && t && t !== "go" && [...cornerSel.options].some((o) => o.value === t)) cornerSel.value = t;
  }
  window.addEventListener("launcher:pick", syncCornerTarget);
  goHereBtn?.addEventListener("click", () => {
    const c = fullSurface?.pendingAddCoords;
    if (!c) return;
    closeAdd(fullSurface, true);
    window.goTo?.(c.x, c.y, c.z);
  });
  useCornerBtn?.addEventListener("click", () => {
    const c = fullSurface?.pendingAddCoords;
    if (!c || !cornerSel) return;
    const target = cornerSel.value;
    store.set("ui.cornerTarget", target);
    closeAdd(fullSurface, true);
    if (target === "build") { window.setBuildAnchor?.(c.x, c.y, c.z); return; }
    const line = cornerCommand(target, c.x, c.y, c.z);
    if (line) window.runCommand?.(line);
    const job = CORNER_TARGETS.find((x) => x.id === target)?.job;
    if (job) window.toast?.("Set. Open Jobs → " + jobById(job).label + " to start.", { action: { label: "Open", run: () => window.showJob?.(job) } });
  });

  function openAdd(surface, px, py) {
    const { wx, wz } = toWorld(surface, px, py);
    openAddAtWorld(surface, wx, wz);
  }

  function updateReadouts(meta) {
    const p = meta?.player || {};
    if (chunkbaseOpenBtn) chunkbaseOpenBtn.disabled = !meta?.target_id || !p.has_position;
    if (chunkbaseSettingsBtn) chunkbaseSettingsBtn.disabled = !meta?.target_id;
    if (coordinateBtn) coordinateBtn.disabled = !meta?.target_id;
    const coordsText = p.has_position ? formatDisplay(p.x, p.y, p.z, p.dimension) : "No active player";
    if (fullSurface?.coordsEl) fullSurface.coordsEl.textContent = coordsText;
    if (miniSurface?.coordsEl) miniSurface.coordsEl.textContent = coordsText;
    if (miniDimEl) {
      const badge = typeof dimensionBadge === "function" ? dimensionBadge(p.dimension ?? 0) : { id: "overworld", label: "Overworld" };
      miniDimEl.textContent = badge.label;
      miniDimEl.dataset.dim = badge.id;
    }
  }

  function isMapViewActive() {
    return typeof window.isViewVisible === "function" && window.isViewVisible("map");
  }

  function isMiniDockActive() {
    // Minimap lives on Home; poll only while it is actually on screen.
    const shown = typeof window.isViewVisible === "function" ? window.isViewVisible("home") : false;
    return shown && Boolean(miniSurface) && miniCanvas.offsetParent !== null;
  }

  function activeSurfaces() {
    const out = [];
    if (isMapViewActive() && fullSurface) out.push(fullSurface);
    if (isMiniDockActive() && miniSurface) out.push(miniSurface);
    return out;
  }

  function shouldPoll() {
    return document.visibilityState === "visible" && activeSurfaces().length > 0;
  }

  async function refreshActiveMaps() {
    const active = activeSurfaces();
    if (!active.length || document.visibilityState !== "visible") return;
    const version = ++pollVersion;
    try {
      const meta = await request("/api/map/meta");
      if (version !== pollVersion) return;

      if (lastMeta?.target_id !== meta.target_id) {
        closeChunkbaseForm();
        closeCoordinateForm();
        editingWaypoint = false;
        selectedWaypoint = "";
        for (const s of surfaces) {
          s.followPlayer = true;
          s.center = { x: 0, z: 0 };
          closeAdd(s);
        }
      }
      lastMeta = meta;
      const p = meta.player || {};
      trail = sampleBreadcrumbs(trail, meta);
      for (const s of surfaces) {
        if (p.has_position && s.followPlayer) {
          s.center = { x: p.x, z: p.z };
        }
      }
      if (addCenterBtn) addCenterBtn.disabled = !meta.target_id;
      if (miniWpHereBtn) miniWpHereBtn.disabled = !meta.target_id;
      const beaconsBtn = document.getElementById("wp-beacons");
      if (beaconsBtn) {
        beaconsBtn.setAttribute("aria-pressed", String(Boolean(meta.beacons)));
        beaconsBtn.classList.toggle("primary", Boolean(meta.beacons));
      }
      updateReadouts(meta);
      if (isMapViewActive()) renderWaypointList(meta);

      for (const s of active) {
        if (s.dragState) continue;
        drawScene(s);
        fetchTile(s, meta);
      }
    } catch (error) {
      if (version !== pollVersion) return;
      for (const s of active) {
        if (s.statusEl) s.statusEl.textContent = error.message;
      }
    }
  }

  function scheduleSurfaceRefresh(surface) {
    if (!surface) return;
    surface.tileVersion++;
    drawScene(surface);
    clearTimeout(surface.zoomTimer);
    surface.zoomTimer = setTimeout(() => {
      if (lastMeta) fetchTile(surface, lastMeta);
      else refreshActiveMaps();
    }, 120);
  }

  function attachSurfaceEvents(surface) {
    const { canvas, size } = surface;
    const coordsFromEvent = (ev) => {
      const rect = canvas.getBoundingClientRect();
      return {
        px: ((ev.clientX - rect.left) / rect.width) * size,
        py: ((ev.clientY - rect.top) / rect.height) * size,
      };
    };

    canvas.addEventListener("pointerdown", (ev) => {
      if (ev.button !== 0 || surface.dragState) return;
      closeAdd(surface);
      canvas.setPointerCapture(ev.pointerId);
      const { px, py } = coordsFromEvent(ev);
      surface.dragState = {
        startX: px,
        startY: py,
        origCenterX: surface.center.x,
        origCenterZ: surface.center.z,
        followPlayer: surface.followPlayer,
        moved: false,
      };
      canvas.classList.add("is-dragging");
    });

    canvas.addEventListener("pointermove", (ev) => {
      const { px, py } = coordsFromEvent(ev);
      const dim = lastMeta?.player ? lastMeta.player.dimension : 0;
      const { wx, wz } = toWorld(surface, px, py);
      if (surface.hoverEl) {
        const disp = typeof displayCoords === "function"
          ? displayCoords(wx, wz, dim, coordFrame)
          : { x: Math.floor(wx), z: Math.floor(wz) };
        surface.hoverEl.textContent = `Hover: ${disp.x}, ${disp.z}`;
      }

      if (!surface.dragState) return;
      const dx = px - surface.dragState.startX;
      const dy = py - surface.dragState.startY;
      if (Math.hypot(dx, dy) > 4) surface.dragState.moved = true;
      if (surface.dragState.moved) {
        surface.followPlayer = false;
        surface.center = {
          x: surface.dragState.origCenterX - dx / surface.scale,
          z: surface.dragState.origCenterZ - dy / surface.scale,
        };
        drawScene(surface);
      }
    });

    canvas.addEventListener("pointerup", (ev) => {
      if (!surface.dragState) return;
      canvas.classList.remove("is-dragging");
      const wasMoved = surface.dragState.moved;
      const { px, py } = coordsFromEvent(ev);
      surface.dragState = null;

      if (wasMoved) {
        if (lastMeta) fetchTile(surface, lastMeta);
        else refreshActiveMaps();
        return;
      }

      let hit = null;
      for (let i = surface.hitTargets.length - 1; i >= 0; i--) {
        const t = surface.hitTargets[i];
        if (t.box && px >= t.box.x && px <= t.box.x + t.box.w && py >= t.box.y && py <= t.box.y + t.box.h) {
          hit = t;
          break;
        }
      }
      if (!hit && typeof hitTest === "function") hit = hitTest(surface.hitTargets, px, py, 16);
      if (hit) {
        if (hit.kind === "end-city") {
          endCities?.select(hit.city);
          return;
        }
        if (hit.kind === "player") {
          surface.followPlayer = true;
          if (lastMeta?.player?.has_position) {
            surface.center = { x: lastMeta.player.x, z: lastMeta.player.z };
          }
          drawScene(surface);
          if (lastMeta) fetchTile(surface, lastMeta);
          return;
        }
        if (hit.offscreen) {
          panSurfaceTo(surface, hit.targetX, hit.targetZ);
          return;
        }
        selectWaypoint(lastMeta?.target_id, hit.wp);
        return;
      }
      openAdd(surface, px, py);
    });

    canvas.addEventListener("pointercancel", () => {
      if (!surface.dragState) return;
      surface.center = { x: surface.dragState.origCenterX, z: surface.dragState.origCenterZ };
      surface.followPlayer = surface.dragState.followPlayer;
      surface.dragState = null;
      canvas.classList.remove("is-dragging");
      drawScene(surface);
    });

    canvas.addEventListener("pointerleave", () => {
      if (surface.hoverEl) surface.hoverEl.textContent = "Hover: —";
    });

    canvas.addEventListener("keydown", (event) => {
      const direction = { ArrowUp: [0, -1], ArrowDown: [0, 1], ArrowLeft: [-1, 0], ArrowRight: [1, 0] }[event.key];
      if (direction) {
        event.preventDefault();
        surface.followPlayer = false;
        surface.center = {
          x: surface.center.x + (direction[0] * 32) / surface.scale,
          z: surface.center.z + (direction[1] * 32) / surface.scale,
        };
        scheduleSurfaceRefresh(surface);
      }
    });

    canvas.addEventListener("wheel", (ev) => {
      ev.preventDefault();
      const { px, py } = coordsFromEvent(ev);
      const before = toWorld(surface, px, py);
      const factor = ev.deltaY < 0 ? 1.5 : 1 / 1.5;
      const nextScale = Math.max(0.25, Math.min(8, Number((surface.scale * factor).toFixed(2))));
      if (nextScale === surface.scale) return;
      surface.followPlayer = false;
      surface.scale = nextScale;
      surface.center = {
        x: before.wx - (px - size / 2) / surface.scale,
        z: before.wz - (py - size / 2) / surface.scale,
      };
      scheduleSurfaceRefresh(surface);
    }, { passive: false });

    if (surface.addForm) {
      surface.addForm.addEventListener("submit", async (ev) => {
        ev.preventDefault();
        if (!surface.pendingAddCoords || !surface.addNameInput) return;
        const name = surface.addNameInput.value.trim();
        if (!name) return;
        try {
          await mutateWaypoint({ action: "add", name, ...surface.pendingAddCoords });
          closeAdd(surface, true);
          window.toast?.("Added waypoint " + name);
          refreshActiveMaps();
        } catch (err) {
          window.toast?.(err.message, { error: true });
        }
      });
    }
    if (surface.addCancelBtn && surface.popover) {
      surface.addCancelBtn.addEventListener("click", () => closeAdd(surface, true));
      surface.popover.addEventListener("keydown", (event) => {
        if (event.key === "Escape") { event.stopPropagation(); closeAdd(surface, true); }
      });
    }
  }

  for (const s of surfaces) attachSurfaceEvents(s);

  function setCoordFrame(nextFrame) {
    coordFrame = nextFrame || "native";
    if (frameSelect && frameSelect.value !== coordFrame) frameSelect.value = coordFrame;
    if (miniFrameSelect && miniFrameSelect.value !== coordFrame) miniFrameSelect.value = coordFrame;
    if (fullSurface?.hoverEl) fullSurface.hoverEl.textContent = "Hover: —";
    if (lastMeta) {
      updateReadouts(lastMeta);
      renderWaypointList(lastMeta);
    }
  }

  frameSelect?.addEventListener("change", () => setCoordFrame(frameSelect.value));
  miniFrameSelect?.addEventListener("change", () => setCoordFrame(miniFrameSelect.value));

  addCenterBtn?.addEventListener("click", () => fullSurface && openAdd(fullSurface, fullSurface.size / 2, fullSurface.size / 2));

  function closeChunkbaseForm(restoreFocus = false) {
    if (!chunkbaseForm) return;
    if (restoreFocus) chunkbaseSetup?.trigger.focus();
    chunkbaseForm.hidden = true;
    chunkbaseSetup = null;
  }

  function launchChunkbase(settings) {
    const url = chunkbaseURL(settings, lastMeta?.player);
    if (!url) throw new Error("Join the world to open Chunkbase at your position.");
    window.open(url, "_blank", "noopener,noreferrer");
  }

  function openChunkbase(trigger) {
    const meta = lastMeta;
    if (!meta?.target_id || !chunkbaseForm) return;
    const key = "chunkbase-link:" + meta.target_id;
    try {
      const saved = localStorage.getItem(key) || "";
      const settings = parseChunkbaseLink(saved);
      if (trigger === chunkbaseOpenBtn && settings) {
        closeChunkbaseForm();
        launchChunkbase(settings);
        return;
      }
      chunkbaseSetup = { key, target: meta.target_id, trigger };
      chunkbaseInput.value = saved;
      chunkbaseError.textContent = "";
      chunkbaseForm.hidden = false;
      chunkbaseInput.focus();
    } catch (error) {
      window.toast?.(error.message, { error: true });
    }
  }

  chunkbaseOpenBtn?.addEventListener("click", () => openChunkbase(chunkbaseOpenBtn));
  chunkbaseSettingsBtn?.addEventListener("click", () => openChunkbase(chunkbaseSettingsBtn));
  document.getElementById("chunkbase-cancel")?.addEventListener("click", () => closeChunkbaseForm(true));
  chunkbaseForm?.addEventListener("keydown", (event) => {
    if (event.key === "Escape") closeChunkbaseForm(true);
  });
  chunkbaseForm?.addEventListener("submit", (event) => {
    event.preventDefault();
    const setup = chunkbaseSetup;
    if (!setup || setup.target !== lastMeta?.target_id) return;
    const input = chunkbaseInput.value.trim();
    const settings = parseChunkbaseLink(input);
    if (!settings) {
      chunkbaseError.textContent = "Enter a Chunkbase Seed Map link with a Bedrock version and a seed.";
      return;
    }
    try {
      localStorage.setItem(setup.key, input);
    } catch (error) {
      chunkbaseError.textContent = error.message;
      return;
    }
    closeChunkbaseForm(true);
    if (fullSurface) endCities?.update(lastMeta, fullSurface.center);
    window.toast?.("Chunkbase link saved for this world.");
    if (setup.trigger === chunkbaseOpenBtn && lastMeta.player?.has_position) {
      try {
        launchChunkbase(settings);
      } catch (error) {
        window.toast?.(error.message, { error: true });
      }
    }
  });
  function closeCoordinateForm(restoreFocus = false) {
    if (!coordinateForm) return;
    coordinateForm.hidden = true;
    coordinateSetup = null;
    if (restoreFocus) coordinateBtn?.focus();
  }

  coordinateBtn?.addEventListener("click", () => {
    if (!lastMeta?.target_id || !coordinateForm) return;
    if (coordinateSetup) {
      coordinateValues.focus();
      return;
    }
    coordinateSetup = { target: lastMeta.target_id };
    coordinateValues.value = "";
    coordinateName.value = "";
    coordinateDimension.value = String(lastMeta.player?.dimension ?? 0);
    coordinateError.textContent = "";
    coordinateForm.hidden = false;
    coordinateValues.focus();
  });
  document.getElementById("wp-coord-cancel")?.addEventListener("click", () => closeCoordinateForm(true));
  coordinateForm?.addEventListener("keydown", (event) => {
    if (event.key === "Escape") closeCoordinateForm(true);
  });
  coordinateForm?.addEventListener("submit", async (event) => {
    event.preventDefault();
    const setup = coordinateSetup;
    if (!setup || setup.target !== lastMeta?.target_id) return;
    const coords = parseWaypointCoords(coordinateValues.value);
    const name = coordinateName.value.trim();
    const dimension = Number(coordinateDimension.value);
    if (!coords || !["0", "1", "2"].includes(coordinateDimension.value)) {
      coordinateError.textContent = "Enter X, Z or X, Y, Z as whole block coordinates and choose a dimension.";
      return;
    }
    if (!name) {
      coordinateError.textContent = "Enter a waypoint name.";
      return;
    }
    const player = lastMeta.player;
    const y = coords.y ?? (player?.has_position && player.dimension === dimension ? Math.floor(player.y) : 64);
    coordinateError.textContent = "";
    try {
      await mutateWaypoint({ action: "add", target_id: setup.target, name, x: coords.x, y, z: coords.z, dimension });
      if (coordinateSetup === setup) closeCoordinateForm(true);
      window.toast?.("Added waypoint " + name);
      refreshActiveMaps();
    } catch (error) {
      if (coordinateSetup === setup) coordinateError.textContent = error.message;
    }
  });

  document.getElementById("zoom-in")?.addEventListener("click", () => {
    if (!fullSurface) return;
    fullSurface.scale = Math.min(8, fullSurface.scale * 2);
    scheduleSurfaceRefresh(fullSurface);
  });
  document.getElementById("zoom-out")?.addEventListener("click", () => {
    if (!fullSurface) return;
    fullSurface.scale = Math.max(0.25, fullSurface.scale / 2);
    scheduleSurfaceRefresh(fullSurface);
  });
  document.getElementById("recenter")?.addEventListener("click", () => {
    if (!fullSurface) return;
    fullSurface.followPlayer = true;
    refreshActiveMaps();
  });

  document.getElementById("mini-zoom-in")?.addEventListener("click", () => {
    if (!miniSurface) return;
    miniSurface.scale = Math.min(8, miniSurface.scale * 2);
    scheduleSurfaceRefresh(miniSurface);
  });
  document.getElementById("mini-zoom-out")?.addEventListener("click", () => {
    if (!miniSurface) return;
    miniSurface.scale = Math.max(0.25, miniSurface.scale / 2);
    scheduleSurfaceRefresh(miniSurface);
  });
  document.getElementById("mini-recenter")?.addEventListener("click", () => {
    if (!miniSurface) return;
    miniSurface.followPlayer = true;
    refreshActiveMaps();
  });
  miniWpHereBtn?.addEventListener("click", () => {
    if (!miniSurface) return;
    const p = lastMeta?.player;
    if (p?.has_position) openAddAtWorld(miniSurface, p.x, p.z);
    else openAdd(miniSurface, miniSurface.size / 2, miniSurface.size / 2);
  });
  miniFullBtn?.addEventListener("click", () => window.showView?.("map"));

  // ---- Waypoint Beacons & Import ----
  const wpBeaconsBtn = document.getElementById("wp-beacons");
  wpBeaconsBtn?.addEventListener("click", () => {
    const next = wpBeaconsBtn.getAttribute("aria-pressed") !== "true";
    window.runCommand?.(".wp beacons " + (next ? "on" : "off"));
    setTimeout(refreshActiveMaps, 300);
  });
  const wpImportBtn = document.getElementById("wp-import-btn");
  const wpImportForm = document.getElementById("wp-import-form");
  const wpImportFile = document.getElementById("wp-import-file");
  wpImportBtn?.addEventListener("click", () => {
    if (!wpImportForm) return;
    wpImportForm.hidden = !wpImportForm.hidden;
    if (!wpImportForm.hidden) wpImportFile?.focus();
  });
  document.getElementById("wp-import-cancel")?.addEventListener("click", () => { if (wpImportForm) wpImportForm.hidden = true; });
  wpImportForm?.addEventListener("submit", (e) => {
    e.preventDefault();
    const f = wpImportFile?.value.trim();
    if (!f) return;
    window.runCommand?.(".wp import " + f);
    wpImportForm.hidden = true;
    setTimeout(refreshActiveMaps, 400);
  });

  // ---- Chest Search (/api/chests) ----
  const chestForm = document.getElementById("chest-search-form");
  const chestInput = document.getElementById("chest-search-input");
  const chestStatus = document.getElementById("chest-search-status");
  const chestList = document.getElementById("chest-search-list");
  chestForm?.addEventListener("submit", async (e) => {
    e.preventDefault();
    const q = chestInput?.value.trim() || "";
    if (!q) {
      if (chestStatus) chestStatus.textContent = "Enter an item name to search.";
      chestList?.replaceChildren();
      return;
    }
    if (chestStatus) chestStatus.textContent = "Searching chests…";
    try {
      const data = await request("/api/chests?q=" + encodeURIComponent(q));
      const rows = data.containers || [];
      if (chestStatus) {
        chestStatus.textContent = rows.length
          ? `${data.total_count} match${data.total_count === 1 ? "" : "es"} in ${rows.length} container${rows.length === 1 ? "" : "s"}.`
          : `No indexed chests contain “${q}”.`;
      }
      chestList?.replaceChildren(...rows.slice(0, 30).map((c) => {
        const li = el("li");
        const coords = `${c.x}, ${c.y}, ${c.z}`;
        const itemsText = (c.items || []).map((it) => `${itemLabel(it.name)} ×${it.count}`).join(", ");
        li.append(
          el("span", "name mono", `${coords} (${dimName(c.dimension)})`),
          el("span", "muted small", itemsText || `×${c.count}`),
        );
        const end = el("span", "end");
        if (fullSurface) {
          const show = el("button", "btn sm", "Show");
          show.type = "button";
          show.addEventListener("click", () => panSurfaceTo(fullSurface, c.x, c.z));
          end.append(show);
          const go = el("button", "btn sm", "Go");
          go.type = "button";
          go.title = "Walk to this container";
          go.addEventListener("click", () => window.goTo?.(c.x, c.y, c.z));
          end.append(go);
          const wp = el("button", "btn sm", "+ WP");
          wp.type = "button";
          wp.addEventListener("click", () => openAddAtWorld(fullSurface, c.x, c.z, c.y, `Chest: ${q}`));
          end.append(wp);
        }
        li.append(end);
        return li;
      }));
    } catch (err) {
      if (chestStatus) chestStatus.textContent = err.message;
      chestList?.replaceChildren();
    }
  });

  function syncPolling() {
    if (shouldPoll()) {
      refreshActiveMaps();
      if (!pollTimer) pollTimer = setInterval(refreshActiveMaps, 3000);
    } else {
      clearInterval(pollTimer);
      pollTimer = null;
      pollVersion++;
      for (const s of surfaces) clearTimeout(s.zoomTimer);
    }
  }

  window.addEventListener("launcher:view", syncPolling);
  window.addEventListener("launcher:map-dock", syncPolling);
  document.addEventListener("visibilitychange", syncPolling);
  syncPolling();
})();
