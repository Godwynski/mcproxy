// The explored map: one canvas renderer, tile fetcher and poller behind the Map view (#map-canvas) and the
// Home minimap (#mini-map-canvas). The Map view shows one dimension: yours, until you pick another tab.
// places.js draws the list and the trays; end-cities.js the predicted End Cities; slime.js the slime chunks.
(() => {
  const GLOW = "#ffc83d", INK = "#2b2d34", YOU = "#4fd8e8", DEATH = "#ff5a52";
  const font = (s) => `600 ${s.compact ? 11 : 12}px Rubik, sans-serif`;

  let lastMeta = null;
  let peekDim = null;        // the dimension picked in the tabs, or null to follow the player
  let trail = null;
  let pollTimer = null;
  let pollVersion = 0;
  let slimeShown = store.get("map.slime", false) === true;
  let homeAfter = false;     // opening something moved the map off you: closing it goes back

  const playerDim = () => lastMeta?.player?.dimension ?? 0;
  const viewDim = () => peekDim ?? playerDim();

  function createMapSurface(canvas, opts) {
    return {
      canvas, ctx: canvas.getContext("2d"), size: canvas.width, scale: 2, center: { x: 0, z: 0 }, followPlayer: true,
      tile: null, dragState: null, hitTargets: [], zoomTimer: null, tileVersion: 0, compact: false, ...opts,
    };
  }
  const fullSurface = createMapSurface(byId("map-canvas"), { statusEl: byId("map-status"), dim: viewDim });
  const miniSurface = createMapSurface(byId("mini-map-canvas"), { statusEl: byId("mini-map-status"), dim: playerDim, compact: true });
  const surfaces = [fullSurface, miniSurface];

  // ---------- the minimap's own little form ----------
  const miniPop = byId("mini-wp-popover"), miniName = byId("mini-wp-name");
  let miniSpot = null;
  function openMini(x, z) {
    if (!lastMeta?.target_id) { toast("Wait for the map to load before adding a waypoint.", { error: true }); return; }
    const p = lastMeta.player;
    miniSpot = { target_id: lastMeta.target_id, x: Math.floor(x), y: p?.has_position ? standY(p.y) : 64, z: Math.floor(z), dimension: playerDim() };
    byId("mini-wp-coords").textContent = `${miniSpot.x}, ${miniSpot.y}, ${miniSpot.z}`;
    miniName.value = "";
    miniPop.hidden = false;
    miniName.focus();
    drawScene(miniSurface);
  }
  function closeMini(refocus = false) {
    if (!miniSpot) return;
    miniSpot = null;
    miniPop.hidden = true;
    drawScene(miniSurface);
    if (refocus) miniSurface.canvas.focus();
  }
  byId("mini-wp-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const name = miniName.value.trim();
    if (!miniSpot || !name) return;
    try {
      await request("/api/waypoints", { action: "add", name, ...miniSpot });
      closeMini(true);
      toast("Saved waypoint " + name);
      refresh();
    } catch (err) {
      toast(err.message, { error: true });
    }
  });
  byId("mini-wp-cancel").addEventListener("click", () => closeMini(true));
  miniPop.addEventListener("keydown", (e) => { if (e.key === "Escape") { e.preventDefault(); closeMini(true); } });

  // ---------- what the list and the trays need from the map ----------
  const map = {
    meta: () => lastMeta,
    dim: viewDim,
    center: () => fullSurface.center,
    refresh: () => refresh(),
    redraw: () => activeSurfaces().forEach(drawScene),
    focus: () => fullSurface.canvas.focus({ preventScroll: true }),
    closeCity: (opts) => endCities.close(opts),
    cityOpen: () => endCities.isOpen(),
    show(x, z, dim) {
      const following = fullSurface.followPlayer && peekDim === null;
      if (dim !== viewDim()) pickDim(dim);
      homeAfter ||= following;
      panSurfaceTo(fullSurface, x, z);
    },
    back() { if (homeAfter) follow(); },
  };
  const endCities = createEndCityLayer({
    document,
    storage: () => localStorage,
    load: (url) => request(url),
    redraw: () => drawScene(fullSurface),
    focus: (city) => map.show(city.x, city.z, 2),
    opened: () => places.closeAll(),
    closed: () => map.back(),
    waypoint: (city) => places.openSpot({ ...city, dimension: 2 }, `End City ${city.x}, ${city.z}`),
    go: (city) => goTo(city.x, city.y, city.z),
    fly: (city) => flyTo(city.x, city.z),
    reportError: (message) => toast(message, { error: true }),
  });
  const places = createPlaces({ map, request });

  // ---------- dimension ----------
  const dimTabs = [0, 1, 2].map((dim) => {
    const b = el("button", "tab"), n = el("span", "n"), you = el("span", "you", "You");
    b.type = "button";
    b.dataset.dim = String(dim);
    b.append(el("i", "block"), el("span", "", dimensionBadge(dim).label), n, you);
    b.addEventListener("click", () => { if (dim === playerDim()) follow(); else if (dim !== viewDim()) pickDim(dim); });
    byId("map-dims").append(b);
    return { b, n, you };
  });
  function renderDims() {
    const counts = waypointCounts(lastMeta);
    dimTabs.forEach(({ b, n, you }, dim) => {
      b.setAttribute("aria-pressed", String(dim === viewDim()));
      b.title = counts[dim] === 1 ? "1 waypoint" : counts[dim] + " waypoints";
      n.textContent = counts[dim] || "";
      you.hidden = !lastMeta?.player?.has_position || dim !== playerDim();
    });
    byId("map-slime").hidden = viewDim() !== 0; // slime chunks are an Overworld thing
    byId("map-slime").setAttribute("aria-pressed", String(slimeShown));
  }
  function dimShown() {
    places.dimChanged(viewDim());
    renderDims();
    places.render();
    drawScene(fullSurface);
  }
  // Where you last were in this world, so the map does not open on an unexplored corner between games.
  const spotKey = (meta) => "map.last." + (meta?.target_id || "");
  const lastSpot = (meta) => store.get(spotKey(meta), null);
  function pickDim(dim) {
    peekDim = dim === playerDim() ? null : dim;
    homeAfter = false;
    fullSurface.followPlayer = false;
    fullSurface.center = peekCenter(lastMeta, dim, lastSpot(lastMeta));
    dimShown();
    fetchTile(fullSurface);
  }
  function follow() {
    const away = peekDim !== null;
    peekDim = null;
    homeAfter = false;
    fullSurface.followPlayer = true;
    const p = lastMeta?.player;
    fullSurface.center = p?.has_position ? { x: p.x, z: p.z } : peekCenter(lastMeta, playerDim(), lastSpot(lastMeta));
    if (away) dimShown(); else drawScene(fullSurface);
    fetchTile(fullSurface);
  }

  byId("map-slime").addEventListener("click", () => {
    slimeShown = !slimeShown;
    store.set("map.slime", slimeShown);
    renderDims();
    drawScene(fullSurface);
  });

  // ---------- drawing ----------
  const toScreen = (s, wx, wz) => worldToScreen(wx, wz, s.center, s.scale, s.size);
  const toWorld = (s, px, py) => screenToWorld(px, py, s.center, s.scale, s.size);

  const TOOLS = matchMedia("(pointer: coarse)").matches ? { w: 60, h: 150 } : { w: 46, h: 112 }; // the zoom buttons, in the top right corner
  function spreadAlongEdge(size, list, rawCoord, min = 22, step = 24) {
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

  // An arrow at the edge with a name and distance, for something the map does not reach.
  function drawEdge(s, at, { label, far, color, hit }, placedByEdge, taken) {
    const { ctx, size } = s;
    let ax = at.px, ay = at.py;
    if (at.edge === "left" || at.edge === "right") ay = spreadAlongEdge(size, placedByEdge[at.edge], ay, at.edge === "right" ? TOOLS.h + 12 : 22);
    else ax = spreadAlongEdge(size, placedByEdge[at.edge], ax);

    ctx.save();
    ctx.translate(ax, ay);
    ctx.rotate(at.angle);
    ctx.fillStyle = color;
    ctx.strokeStyle = INK;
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

    ctx.font = font(s);
    const h = 19, up = at.edge === "bottom" ? -1 : 1;
    const steps = at.edge === "left" || at.edge === "right" ? [0, 1, -1, 2, -2] : [0, up, 2 * up, 3 * up];
    const y0 = at.edge === "top" ? ay + 10 : at.edge === "bottom" ? ay - h - 10 : ay - h / 2;
    let text, w, x, y;
    // Names stack to keep off you, the markers and each other. With no room left, the distance alone.
    const place = (words) => {
      text = words;
      w = Math.ceil(ctx.measureText(text).width + 10);
      x = at.edge === "right" ? ax - w - 10 : at.edge === "left" ? ax + 10 : ax - w / 2;
      x = Math.max(4, Math.min(size - w - (at.edge === "top" ? TOOLS.w : 4), x));
      return steps.some((step) => {
        y = Math.max(4, Math.min(size - h - 4, y0 + step * (h + 2)));
        return claimBox(taken, { x, y, w, h });
      });
    };
    if (!place(`${label} ${far}`)) place(far);
    ctx.fillStyle = color === GLOW ? GLOW : INK;
    ctx.fillRect(x, y, w, h);
    ctx.fillStyle = color === GLOW ? INK : "#ffffff";
    ctx.fillText(text, x + 5, y + 14);
    s.hitTargets.push({ ...hit, px: ax, py: ay, offscreen: true, box: { x, y, w, h } });
  }

  function drawMarker({ ctx }, p, px, py, big) {
    const r = big ? 7 : 5;
    if (p.kind === "death") {
      for (const [color, width] of [[INK, 7], [p.tracked ? GLOW : DEATH, 3]]) {
        ctx.strokeStyle = color;
        ctx.lineWidth = width;
        ctx.beginPath();
        ctx.moveTo(px - r, py - r);
        ctx.lineTo(px + r, py + r);
        ctx.moveTo(px + r, py - r);
        ctx.lineTo(px - r, py + r);
        ctx.stroke();
      }
      return;
    }
    ctx.fillStyle = INK;
    ctx.fillRect(px - r - 2, py - r - 2, (r + 2) * 2, (r + 2) * 2);
    ctx.fillStyle = p.tracked ? GLOW : "#ffffff";
    ctx.fillRect(px - r, py - r, r * 2, r * 2);
  }

  function drawPlaces(s, dim, placedByEdge, taken) {
    const { ctx, size } = s;
    const full = s === fullSurface;
    const all = full ? places.places() : placesIn(lastMeta, dim); // the chosen and the nearest come first
    const from = lastMeta.player?.has_position && playerDim() === dim ? lastMeta.player : s.center;
    let edges = full ? 3 : 1;
    for (const p of all) {
      const { px, py } = toScreen(s, p.x, p.z);
      taken.push({ x: px - 7, y: py - 7, w: 14, h: 14 });
    }
    for (const p of all) {
      const { px, py } = toScreen(s, p.x, p.z);
      const chosen = p.tracked || (full && p.key === places.openKey());
      const hit = { kind: "place", key: p.key, targetX: p.x, targetZ: p.z };
      const at = clampMarkerToEdge(px, py, size, s.compact ? 18 : 22);
      if (at.clamped) {
        // Only what you chose and the nearest few point in from the edge; the list has the rest.
        if (chosen || edges-- > 0) drawEdge(s, at, { label: p.name, far: formatMapDistance(p.x, p.z, from.x, from.z), color: p.tracked ? GLOW : "#ffffff", hit }, placedByEdge, taken);
        continue;
      }
      drawMarker(s, p, px, py, chosen);
      s.hitTargets.push({ ...hit, px, py });
      ctx.font = font(s);
      const w = ctx.measureText(p.name).width, gap = chosen ? 13 : 10;
      const x = px + gap + w > size - 4 ? px - gap - w : px + gap;
      if (!claimBox(taken, { x, y: py - 7, w, h: 14 }) && !chosen) continue;
      ctx.strokeStyle = INK;
      ctx.lineWidth = 3;
      ctx.strokeText(p.name, x, py + 4);
      ctx.fillStyle = "#ffffff";
      ctx.fillText(p.name, x, py + 4);
    }
  }

  function drawYou(s, p, placedByEdge, taken) {
    const { ctx, size } = s;
    const { px, py } = toScreen(s, p.x, p.z);
    const at = clampMarkerToEdge(px, py, size, s.compact ? 18 : 22);
    if (at.clamped) {
      drawEdge(s, at, { label: "You", far: formatMapDistance(p.x, p.z, s.center.x, s.center.z), color: YOU, hit: { kind: "player" } }, placedByEdge, taken);
      return;
    }
    const vec = facingVector(p.yaw);
    ctx.save();
    ctx.translate(px, py);
    ctx.rotate(Math.atan2(vec.dz, vec.dx));
    ctx.fillStyle = YOU;
    ctx.strokeStyle = INK;
    ctx.lineWidth = 2;
    ctx.beginPath();
    ctx.moveTo(11, 0);
    ctx.lineTo(-8, -7);
    ctx.lineTo(-4, 0);
    ctx.lineTo(-8, 7);
    ctx.closePath();
    ctx.fill();
    ctx.stroke();
    ctx.restore();
  }

  // The block you are naming: a lapis square with a white edge.
  function drawSpot(s, spot) {
    const { px, py } = toScreen(s, spot.x + 0.5, spot.z + 0.5);
    for (const [color, width] of [["#ffffff", 6], ["#2149a6", 3]]) {
      s.ctx.strokeStyle = color;
      s.ctx.lineWidth = width;
      s.ctx.strokeRect(px - 8, py - 8, 16, 16);
    }
  }

  function drawScene(s) {
    const { ctx, size, tile } = s;
    const dim = s.dim();
    ctx.clearRect(0, 0, size, size);
    s.hitTargets = [];
    if (!lastMeta) return;
    if (tile && tile.target === lastMeta.target_id && tile.dim === dim) {
      const { px, py } = toScreen(s, tile.x, tile.z);
      const width = tile.size * s.scale / tile.scale;
      ctx.drawImage(tile.image, px - width / 2, py - width / 2, width, width);
    }
    if (s === fullSurface && dim === 2) endCities.draw(s, toScreen);
    if (s === fullSurface && dim === 0 && slimeShown) drawSlimeChunks(s);
    if (trail?.points.length > 1 && trail.dimension === dim) {
      ctx.strokeStyle = "rgba(255, 255, 255, 0.8)";
      ctx.lineWidth = 2;
      ctx.beginPath();
      trail.points.forEach((pt, i) => {
        const { px, py } = toScreen(s, pt.x, pt.z);
        if (i === 0) ctx.moveTo(px, py); else ctx.lineTo(px, py);
      });
      ctx.stroke();
    }
    const placedByEdge = { left: [], right: [], top: [], bottom: [] };
    const here = lastMeta.player?.has_position && playerDim() === dim ? lastMeta.player : null;
    const taken = [{ x: size - TOOLS.w, y: 0, ...TOOLS }]; // what names may not print over: the buttons, you, every marker, other names
    if (here) { const { px, py } = toScreen(s, here.x, here.z); taken.push({ x: px - 10, y: py - 10, w: 20, h: 20 }); }
    drawPlaces(s, dim, placedByEdge, taken);
    const spot = s === fullSurface ? places.spot() : miniSpot;
    if (spot?.dimension === dim) drawSpot(s, spot);
    if (here) drawYou(s, here, placedByEdge, taken);
  }

  function fetchTile(s) {
    if (!lastMeta || s.dragState) return;
    if (s === fullSurface) {
      // Predicted End Cities are for exploring: they need you in the End, looking at the End.
      const player = peekDim === null ? lastMeta.player : { has_position: false, dimension: peekDim };
      endCities.update({ ...lastMeta, player }, s.center);
    }
    const version = ++s.tileVersion;
    const next = { target: lastMeta.target_id, x: Math.round(s.center.x), z: Math.round(s.center.z), dim: s.dim(), scale: s.scale, size: s.size };
    const img = new Image();
    img.onload = () => {
      if (version !== s.tileVersion || s.dragState) return;
      s.tile = { ...next, image: img };
      drawScene(s);
      s.statusEl.textContent = "";
    };
    img.onerror = () => { if (version === s.tileVersion) s.statusEl.textContent = "Map tiles are unavailable for this world."; };
    img.src = `/api/map.png?x=${next.x}&z=${next.z}&dim=${next.dim}&w=${s.size}&h=${s.size}&scale=${s.scale}&t=${Date.now()}`;
  }

  function panSurfaceTo(s, x, z) {
    s.followPlayer = false;
    s.center = { x, z };
    drawScene(s);
    fetchTile(s);
  }
  function scheduleFetch(s) {
    s.tileVersion++;
    drawScene(s);
    clearTimeout(s.zoomTimer);
    s.zoomTimer = setTimeout(() => fetchTile(s), 120);
  }

  if (typeof ResizeObserver === "function") {
    const sizes = new ResizeObserver(() => {
      for (const s of surfaces) {
        const size = canvasPixels(s.canvas.clientWidth);
        if (!size || size === s.size) continue;
        s.size = s.canvas.width = s.canvas.height = size;
        scheduleFetch(s);
      }
    });
    for (const s of surfaces) sizes.observe(s.canvas);
  }

  // ---------- pointer, wheel and keys ----------
  function attachSurfaceEvents(s, pick) {
    const { canvas } = s;
    const full = s === fullSurface;
    const at = (ev) => { // the canvas is resized to fit its pane, so read s.size each time
      const rect = canvas.getBoundingClientRect();
      return { px: ((ev.clientX - rect.left) / rect.width) * s.size, py: ((ev.clientY - rect.top) / rect.height) * s.size };
    };
    const moved = () => { s.followPlayer = false; if (full) homeAfter = false; };

    canvas.addEventListener("pointerdown", (ev) => {
      if (ev.button !== 0 || s.dragState) return;
      canvas.setPointerCapture(ev.pointerId);
      s.dragState = { ...at(ev), center: s.center, followPlayer: s.followPlayer, moved: false };
      canvas.classList.add("is-dragging");
    });
    canvas.addEventListener("pointermove", (ev) => {
      const { px, py } = at(ev);
      if (full) {
        const { wx, wz } = toWorld(s, px, py);
        byId("map-hover").textContent = `${Math.floor(wx)}, ${Math.floor(wz)}`;
      }
      const drag = s.dragState;
      if (!drag) return;
      const dx = px - drag.px, dy = py - drag.py;
      if (Math.hypot(dx, dy) > 4) drag.moved = true;
      if (!drag.moved) return;
      moved();
      s.center = { x: drag.center.x - dx / s.scale, z: drag.center.z - dy / s.scale };
      drawScene(s);
    });
    canvas.addEventListener("pointerup", (ev) => {
      if (!s.dragState) return;
      canvas.classList.remove("is-dragging");
      const wasMoved = s.dragState.moved;
      s.dragState = null;
      if (wasMoved) { fetchTile(s); return; }

      const { px, py } = at(ev);
      const inBox = (t) => t.box && px >= t.box.x && px <= t.box.x + t.box.w && py >= t.box.y && py <= t.box.y + t.box.h;
      const hit = s.hitTargets.findLast(inBox) || hitTest(s.hitTargets, px, py, 16);
      if (hit?.kind === "end-city") endCities.select(hit.city);
      else if (hit?.kind === "player") {
        if (full) follow();
        else { s.followPlayer = true; refresh(); }
      } else if (hit?.kind === "place") {
        if (full) places.openPlace(hit.key, Boolean(hit.offscreen));
        else if (hit.offscreen) panSurfaceTo(s, hit.targetX, hit.targetZ);
        else { // the minimap has no room for details: show the place in the Map view
          showView("map");
          follow();
          places.openPlace(hit.key, true);
        }
      } else {
        const { wx, wz } = toWorld(s, px, py);
        pick(wx, wz);
      }
    });
    canvas.addEventListener("pointercancel", () => {
      if (!s.dragState) return;
      s.center = s.dragState.center;
      s.followPlayer = s.dragState.followPlayer;
      s.dragState = null;
      canvas.classList.remove("is-dragging");
      drawScene(s);
    });
    canvas.addEventListener("pointerleave", () => { if (full) byId("map-hover").textContent = ""; });
    canvas.addEventListener("keydown", (ev) => {
      const step = { ArrowUp: [0, -1], ArrowDown: [0, 1], ArrowLeft: [-1, 0], ArrowRight: [1, 0] }[ev.key];
      if (step) {
        ev.preventDefault();
        moved();
        s.center = { x: s.center.x + (step[0] * 32) / s.scale, z: s.center.z + (step[1] * 32) / s.scale };
        scheduleFetch(s);
      } else if (ev.key === "Enter") {
        ev.preventDefault();
        pick(s.center.x, s.center.z);
      }
    });
    canvas.addEventListener("wheel", (ev) => {
      ev.preventDefault();
      const { px, py } = at(ev);
      const before = toWorld(s, px, py);
      const scale = Math.max(0.25, Math.min(8, Number((s.scale * (ev.deltaY < 0 ? 1.5 : 1 / 1.5)).toFixed(2))));
      if (scale === s.scale) return;
      moved();
      s.scale = scale;
      s.center = { x: before.wx - (px - s.size / 2) / scale, z: before.wz - (py - s.size / 2) / scale };
      scheduleFetch(s);
    }, { passive: false });
  }
  attachSurfaceEvents(fullSurface, (x, z) => places.openSpot({ x, z, dimension: viewDim() }));
  attachSurfaceEvents(miniSurface, openMini);

  for (const [prefix, s] of [["", fullSurface], ["mini-", miniSurface]]) {
    byId(prefix + "zoom-in").addEventListener("click", () => { s.scale = Math.min(8, s.scale * 2); scheduleFetch(s); });
    byId(prefix + "zoom-out").addEventListener("click", () => { s.scale = Math.max(0.25, s.scale / 2); scheduleFetch(s); });
  }
  byId("recenter").addEventListener("click", follow);
  byId("mini-recenter").addEventListener("click", () => { miniSurface.followPlayer = true; refresh(); });
  byId("mini-wp-here").addEventListener("click", () => {
    const p = lastMeta?.player?.has_position ? lastMeta.player : miniSurface.center;
    openMini(p.x, p.z);
  });
  byId("mini-map-full").addEventListener("click", () => showView("map"));

  // ---------- Chunkbase ----------
  const cbForm = byId("chunkbase-form"), cbInput = byId("chunkbase-link"), cbError = byId("chunkbase-error");
  const cbOpen = byId("chunkbase-open"), cbLink = byId("chunkbase-settings");
  let cbSetup = null;
  function closeChunkbase(refocus = false) {
    if (refocus) cbSetup?.trigger.focus();
    cbForm.hidden = true;
    cbSetup = null;
  }
  // Opens the seed map at the spot and dimension on show.
  function launchChunkbase(settings) {
    window.open(chunkbaseURL(settings, { has_position: true, ...fullSurface.center, dimension: viewDim() }), "_blank", "noopener,noreferrer");
  }
  function chunkbase(trigger) {
    if (!lastMeta?.target_id) return;
    const key = "chunkbase-link:" + lastMeta.target_id;
    try {
      const settings = worldSeedMap(localStorage, lastMeta);
      if (trigger === cbOpen && settings) { closeChunkbase(); launchChunkbase(settings); return; }
      cbSetup = { key, target: lastMeta.target_id, trigger };
      cbInput.value = localStorage.getItem(key) || "";
      cbError.textContent = "";
      cbForm.hidden = false;
      cbInput.focus();
    } catch (err) {
      toast(err.message, { error: true });
    }
  }
  cbOpen.addEventListener("click", () => chunkbase(cbOpen));
  cbLink.addEventListener("click", () => chunkbase(cbLink));
  byId("chunkbase-cancel").addEventListener("click", () => closeChunkbase(true));
  cbForm.addEventListener("keydown", (e) => { if (e.key === "Escape") { e.preventDefault(); closeChunkbase(true); } });
  cbForm.addEventListener("submit", (e) => {
    e.preventDefault();
    const setup = cbSetup;
    if (!setup || setup.target !== lastMeta?.target_id) return;
    const input = cbInput.value.trim();
    const settings = parseChunkbaseLink(input);
    if (!settings) { cbError.textContent = "Enter a Chunkbase Seed Map link with a Bedrock version and a seed."; return; }
    try { localStorage.setItem(setup.key, input); } catch (err) { cbError.textContent = err.message; return; }
    closeChunkbase(true);
    fetchTile(fullSurface);
    toast("Chunkbase link saved for this world.");
    if (setup.trigger === cbOpen) launchChunkbase(settings);
  });

  // ---------- polling ----------
  function activeSurfaces() {
    const mini = isViewVisible("home") && miniSurface.canvas.offsetParent !== null;
    return [isViewVisible("map") && fullSurface, mini && miniSurface].filter(Boolean);
  }
  function renderReadout() {
    const p = lastMeta.player;
    const portal = p?.has_position ? portalSide(p.x, p.z, playerDim()) : null;
    byId("map-coords").textContent = p?.has_position ? `You are at ${Math.floor(p.x)}, ${standY(p.y)}, ${Math.floor(p.z)}` : "Not in game";
    byId("map-portal").textContent = portal ? `${portal.x}, ${portal.z} in the ${dimensionBadge(portal.dimension).label}` : "";
    byId("map-slime-here").hidden = !p?.has_position || playerDim() !== 0 || !inSlimeChunk(p.x, p.z);
    cbOpen.disabled = cbLink.disabled = !lastMeta.target_id;
    byId("mini-wp-here").disabled = !lastMeta.target_id;
  }
  async function refresh() {
    const active = activeSurfaces();
    if (!active.length || document.visibilityState !== "visible") return;
    const version = ++pollVersion;
    try {
      const meta = await request("/api/map/meta");
      if (version !== pollVersion) return;
      const before = lastMeta, wasShown = viewDim(), wasIn = playerDim();
      lastMeta = meta;
      if (before?.target_id !== meta.target_id) { // another world: nothing of the last one applies
        peekDim = null;
        homeAfter = false;
        closeChunkbase();
        closeMini();
        places.closeAll();
        endCities.close({ quiet: true });
        for (const s of surfaces) { s.followPlayer = true; s.center = peekCenter(meta, s.dim(), lastSpot(meta)); }
      } else if (playerDim() !== wasIn) {
        // You went through a portal: the map comes along, unless you are naming a spot back there.
        closeMini();
        peekDim = places.spot() && wasShown !== playerDim() ? wasShown : null;
        if (peekDim === null) fullSurface.followPlayer = true;
      }
      if (viewDim() !== wasShown) places.dimChanged(viewDim());
      if (meta.player?.has_position) store.set(spotKey(meta), { x: meta.player.x, z: meta.player.z, dimension: meta.player.dimension ?? 0 });
      trail = sampleBreadcrumbs(trail, meta);
      for (const s of surfaces) {
        if (meta.player?.has_position && s.followPlayer && s.dim() === playerDim()) s.center = { x: meta.player.x, z: meta.player.z };
      }
      renderReadout();
      renderDims();
      places.render();
      for (const s of active) {
        if (s.dragState) continue;
        drawScene(s);
        fetchTile(s);
      }
    } catch (err) {
      if (version !== pollVersion) return;
      for (const s of active) s.statusEl.textContent = err.message;
    }
  }
  function syncPolling() {
    if (document.visibilityState === "visible" && activeSurfaces().length) {
      refresh();
      pollTimer ??= setInterval(refresh, 3000);
    } else {
      clearInterval(pollTimer);
      pollTimer = null;
      pollVersion++;
      for (const s of surfaces) clearTimeout(s.zoomTimer);
    }
  }
  renderDims();
  window.addEventListener("launcher:view", syncPolling);
  window.addEventListener("launcher:map-dock", syncPolling);
  document.addEventListener("visibilitychange", syncPolling);
  syncPolling();
})();
