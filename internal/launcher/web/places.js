// Places: the waypoint list beside the map, the trays for one place and for a new spot, and the chest search.
// map.js owns the canvas and says which dimension is on show; everything here follows that choice.
function createPlaces({ map, request }) {
  const list = byId("wp-list");
  const filter = byId("wp-filter");
  const placeSheet = byId("place-sheet");
  const spotSheet = byId("spot-sheet");
  const rename = byId("place-rename-form");
  const FILTER_FROM = 9;     // a search box is clutter until the list outgrows one look
  const rows = new Map();    // place key -> its row
  let places = [];           // every place in the dimension on show, in order
  let openKey = "";          // the place in the tray
  let openChest = null;      // temporary chest search result shown in place-sheet
  let spot = null;           // { target_id, x, y, z, dimension } in the new-waypoint tray
  let spotOpener = null;     // what opened that tray, to give the focus back to
  let pick = "";             // what Jobs asked to pick on the map: "go", "fly" or a corner target
  let busy = false;

  const meta = () => map.meta();
  const player = () => (meta()?.player?.has_position ? meta().player : null);
  const here = (dimension) => Boolean(player()) && (player().dimension ?? 0) === dimension; // you can walk there
  const xyz = (p) => [p.x, p.y, p.z].map(Math.floor).join(", ");
  const put = (node, text) => { if (node.textContent !== text) node.textContent = text; };

  async function mutate(payload) {
    if (busy) throw new Error("A waypoint update is already in progress.");
    busy = true;
    try { return await request("/api/waypoints", payload); } finally { busy = false; }
  }
  async function attempt(work) {
    try { await work(); } catch (err) { toast(err.message, { error: true }); }
  }

  // ---------- the list ----------
  function makeRow(key, kind) {
    const row = placeRow(kind === "death" ? "skull" : "flag", () => (openKey === key ? closePlace() : openPlace(key, true)));
    row.li.dataset.key = key;
    row.main.setAttribute("aria-controls", "place-sheet");
    row.track = el("button", "btn sm");
    row.track.type = "button";
    row.track.addEventListener("click", () => track(key));
    row.row.append(row.track);
    return row;
  }
  function render() {
    const dim = map.dim();
    places = placesIn(meta(), dim);
    if (openKey && !openPlaceData()) openKey = ""; // deleted, or in another dimension
    const query = filter.value.trim().toLowerCase();
    filter.hidden = places.length < FILTER_FROM && !query;
    const shown = query ? places.filter((p) => p.name.toLowerCase().includes(query)) : places;
    for (const p of shown) {
      const row = rows.get(p.key) || makeRow(p.key, p.kind);
      rows.set(p.key, row);
      put(row.name, p.name);
      put(row.far, p.distance === null ? "" : bearingTo(player(), p.x, p.z));
      put(row.where, xyz(p));
      put(row.track, p.tracked ? "Untrack" : "Track");
      row.main.title = p.name;
      row.main.setAttribute("aria-expanded", String(p.key === openKey));
      row.track.setAttribute("aria-label", (p.tracked ? "Untrack " : "Track ") + p.name);
      row.track.disabled = !player();
      row.track.title = player() ? "Point the in-game HUD at it" : "Join the game first.";
      row.li.classList.toggle("is-on", p.tracked);
      row.li.classList.toggle("open", p.key === openKey);
    }
    // You keep walking while you read, so the order changes only while the list is not in use.
    const sorted = shown.map((p) => rows.get(p.key).li);
    const kept = [...list.children].filter((li) => sorted.includes(li));
    const inUse = list.matches(":hover") || list.contains(document.activeElement);
    const next = inUse ? [...kept, ...sorted.filter((li) => !kept.includes(li))] : sorted;
    if (next.length !== list.children.length || next.some((li, i) => list.children[i] !== li)) list.replaceChildren(...next);
    for (const key of rows.keys()) if (!places.some((p) => p.key === key)) rows.delete(key);

    const empty = byId("wp-empty");
    empty.hidden = shown.length > 0;
    put(empty, query ? `No waypoint here matches “${filter.value.trim()}”.` : `No waypoints in the ${dimensionBadge(dim).label} yet. Click the map to add one.`);
    byId("wp-add").disabled = !meta()?.target_id;
    const beacons = byId("wp-beacons");
    beacons.setAttribute("aria-pressed", String(Boolean(meta()?.beacons)));
    beacons.disabled = !player();
    beacons.title = player() ? "Float the names of the waypoints in your dimension in the game" : "Join the game first.";
    renderPlace();
  }
  filter.addEventListener("input", render);

  // ---------- one place ----------
  function openPlaceData() { return openChest || places.find((p) => p.key === openKey); }
  function renderPlace() {
    const p = openPlaceData();
    placeSheet.hidden = !p;
    if (!p) { rename.hidden = true; return; }
    const walk = here(p.dimension);
    const portal = portalSide(p.x, p.z, p.dimension);
    placeSheet.classList.toggle("is-on", Boolean(p.tracked));
    put(byId("place-name"), p.name);
    put(byId("place-far"), p.distance === null || p.distance === undefined ? "" : bearingTo(player(), p.x, p.z));
    put(byId("place-where"), xyz(p));
    put(byId("place-portal"), portal ? `(${portal.x}, ${portal.z} in the ${dimensionBadge(portal.dimension).label})` : "");
    byId("place-go").disabled = !walk;
    byId("place-go").title = walk ? "Walk there with packet movement" : player() ? `It is in the ${dimensionBadge(p.dimension).label}.` : "Join the game first.";
    const fly = walk && p.dimension !== 1;
    byId("place-fly").disabled = !fly;
    byId("place-fly").title = fly ? "Fly there with the elytra autopilot (Jobs → Elytra flight)" : !player() ? "Join the game first." : walk ? "The autopilot does not fly in the Nether." : `It is in the ${dimensionBadge(p.dimension).label}.`;
    const isChest = p.kind === "chest";
    byId("place-track").hidden = isChest;
    put(byId("place-track"), p.tracked ? "Untrack" : "Track");
    byId("place-track").disabled = !player();
    const saveWp = byId("place-save-wp");
    if (saveWp) saveWp.hidden = !isChest;
    byId("place-rename").hidden = byId("place-delete").hidden = p.kind !== "wp";
    byId("place-copy").dataset.copy = xyz(p);
  }
  function openPlace(key, show) {
    closeSpot({ quiet: true });
    map.closeCity({ quiet: true });
    openChest = null;
    openKey = key;
    rename.hidden = true;
    render();
    const p = openPlaceData();
    if (!p) return;
    byId("place-icon").replaceChildren(iconWell(p.kind === "death" ? "skull" : "flag"));
    if (show) map.show(p.x, p.z, p.dimension); else map.redraw();
    placeSheet.focus({ preventScroll: true });
    const row = rows.get(key);
    if (row) showAbove(row.li, placeSheet);
  }
  function openChestPlace(c, query) {
    closeSpot({ quiet: true });
    map.closeCity({ quiet: true });
    openKey = "";
    const summary = chestItems(c.items) || `Chest: ${query}`;
    openChest = {
      kind: "chest",
      key: "chest",
      name: summary,
      suggestedName: "Chest: " + query,
      x: c.x, y: c.y, z: c.z,
      dimension: c.dimension,
      distance: here(c.dimension) ? Math.hypot(c.x - player().x, c.z - player().z) : null,
    };
    rename.hidden = true;
    byId("place-icon").replaceChildren(iconWell("chest"));
    renderPlace();
    map.show(c.x, c.z, c.dimension);
    placeSheet.focus({ preventScroll: true });
  }
  // quiet: something else is about to open, so the map and the focus stay where they are.
  function closePlace({ quiet = false } = {}) {
    if (!openKey && !openChest) return;
    const row = rows.get(openKey);
    openKey = "";
    openChest = null;
    render();
    map.redraw();
    if (quiet) return;
    map.back();
    if (row?.li.isConnected) row.main.focus({ preventScroll: true }); else map.focus();
  }
  async function track(key) {
    const p = places.find((x) => x.key === key);
    if (!p) return;
    const target = meta().target_id;
    await attempt(async () => {
      if (p.tracked) {
        if (await runCommand(".wp select off", { history: false, toast: "Stopped tracking " + p.name }) === false) return;
      } else {
        await mutate(p.kind === "death" ? { action: "select-death", target_id: target } : { action: "select", target_id: target, id: key });
        const hud = (modulesCache?.items || []).find((m) => m.id === "hud");
        if (hud && !worldToggle(hud).on) toast(`Tracking ${p.name}, but the HUD that points there is off.`, { action: { label: "Turn on HUD", run: () => runCommand(".hud") } });
        else toast(`Tracking ${p.name} on the HUD`);
      }
      if (meta()?.target_id === target) meta().tracking = p.tracked ? "" : key;
      render();
      map.redraw();
    });
  }
  function remove(p) {
    const target = meta().target_id;
    return attempt(async () => {
      await mutate({ action: "remove", id: p.key, target_id: target });
      closePlace();
      // No confirm dialog: Undo adds it back with the same name and coordinates.
      toast("Deleted " + p.name, { action: { label: "Undo", run: () => attempt(async () => {
        await mutate({ action: "add", target_id: target, name: p.name, x: p.x, y: p.y, z: p.z, dimension: p.dimension });
        toast("Restored " + p.name);
        map.refresh();
      }) } });
      map.refresh();
    });
  }
  byId("place-close").addEventListener("click", () => closePlace());
  byId("place-go").addEventListener("click", () => { const p = openPlaceData(); if (p) goTo(p.x, p.y, p.z); });
  byId("place-fly").addEventListener("click", () => { const p = openPlaceData(); if (p) flyTo(p.x, p.z); });
  byId("place-track").addEventListener("click", () => track(openKey));
  byId("place-save-wp")?.addEventListener("click", () => {
    const p = openChest;
    if (p) openSpot({ x: p.x, y: p.y, z: p.z, dimension: p.dimension }, p.suggestedName || p.name);
  });
  byId("place-delete").addEventListener("click", () => { const p = openPlaceData(); if (p) remove(p); });
  byId("place-rename").addEventListener("click", () => {
    rename.hidden = false;
    byId("place-rename-name").value = openPlaceData().name;
    byId("place-rename-name").focus();
  });
  const endRename = () => { rename.hidden = true; byId("place-rename").focus(); };
  byId("place-rename-cancel").addEventListener("click", endRename);
  rename.addEventListener("submit", (e) => {
    e.preventDefault();
    const p = openPlaceData();
    const name = byId("place-rename-name").value.trim();
    if (!p || !name) return;
    if (name === p.name) { endRename(); return; }
    attempt(async () => {
      await mutate({ action: "rename", id: p.key, name, target_id: meta().target_id });
      const saved = meta().waypoints.find((w) => (w.id || w.name) === p.key);
      if (saved) saved.name = name;
      endRename();
      render();
      map.redraw();
      toast(`Renamed ${p.name} to ${name}`);
    });
  });

  // ---------- a new spot ----------
  const spotName = byId("spot-name"), spotCoords = byId("spot-coords"), spotDim = byId("spot-dim"), spotError = byId("spot-error");
  const corner = byId("wp-corner-target");
  byId("spot-icon").append(iconWell("plus"));
  corner.replaceChildren(...CORNER_TARGETS.map((c) => { const o = el("option", "", c.label); o.value = c.id; return o; }));

  function renderSpot() {
    spotSheet.hidden = !spot;
    if (!spot) return;
    const walk = here(spot.dimension);
    byId("spot-go").hidden = !walk;
    byId("spot-fly").hidden = !walk || spot.dimension === 1; // the autopilot does not fly in the Nether
    byId("spot-corner").hidden = !walk;
    byId("spot-h").textContent = pick ? "This spot" : "New waypoint";
    byId("wp-use-corner").classList.toggle("primary", Boolean(pick) && pick !== "go" && pick !== "fly");
  }
  const groundAt = (dimension) => (here(dimension) ? standY(player().y) : 64); // the height you stand at, or sea level
  function openSpot({ x, y, z, dimension }, name = "") {
    if (!meta()?.target_id) { toast("Wait for the map to load before adding a waypoint.", { error: true }); return; }
    closePlace({ quiet: true });
    map.closeCity({ quiet: true });
    if (!spot) spotOpener = document.activeElement;
    const typed = spot && !name ? spotName.value : name; // moving the spot keeps the name you typed
    spot = { target_id: meta().target_id, x: Math.floor(x), y: Math.floor(y ?? groundAt(dimension)), z: Math.floor(z), dimension };
    spotCoords.value = xyz(spot);
    spotDim.value = String(dimension);
    spotName.value = typed;
    spotError.textContent = "";
    const saved = store.get("ui.cornerTarget", "");
    if (CORNER_TARGETS.some((c) => c.id === saved)) corner.value = saved;
    renderSpot();
    map.redraw();
    (pick === "go" ? byId("spot-go") : pick === "fly" ? byId("spot-fly") : pick ? byId("wp-use-corner") : spotName).focus({ preventScroll: true });
  }
  function closeSpot({ quiet = false } = {}) {
    if (!spot) return;
    spot = null;
    pick = "";
    renderSpot();
    map.redraw();
    if (quiet) return;
    map.back();
    if (byId("view-map").contains(spotOpener)) spotOpener.focus({ preventScroll: true }); else map.focus();
  }
  // What is typed moves the mark on the map; text that is not a position yet leaves it alone.
  function readSpot() {
    const c = parseWaypointCoords(spotCoords.value);
    if (!c) return false;
    Object.assign(spot, { x: c.x, y: c.y ?? groundAt(spot.dimension), z: c.z });
    return true;
  }
  spotCoords.addEventListener("input", () => { if (spot && readSpot()) map.redraw(); });
  spotDim.addEventListener("change", () => {
    if (!spot) return;
    spot.dimension = Number(spotDim.value);
    map.show(spot.x, spot.z, spot.dimension);
    renderSpot();
  });
  byId("spot-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const s = spot;
    if (!s || s.target_id !== meta()?.target_id) return;
    const name = spotName.value.trim();
    if (!readSpot()) { spotError.textContent = "Enter X, Z or X, Y, Z as whole block coordinates."; return; }
    if (!name) { spotError.textContent = "Enter a waypoint name."; return; }
    spotError.textContent = "";
    try {
      await mutate({ action: "add", name, ...s });
      if (spot === s) closeSpot();
      toast("Saved waypoint " + name);
      map.refresh();
    } catch (err) {
      if (spot === s) spotError.textContent = err.message;
    }
  });
  byId("spot-close").addEventListener("click", () => closeSpot());
  byId("spot-go").addEventListener("click", () => {
    const s = spot;
    if (!s || !readSpot()) return;
    closeSpot();
    goTo(s.x, s.y, s.z);
  });
  byId("spot-fly").addEventListener("click", () => {
    const s = spot;
    if (!s || !readSpot()) return;
    closeSpot();
    flyTo(s.x, s.z);
  });
  byId("wp-use-corner").addEventListener("click", () => {
    const s = spot, target = corner.value;
    if (!s || !readSpot()) return;
    store.set("ui.cornerTarget", target);
    closeSpot();
    if (target === "build") { window.setBuildAnchor?.(s.x, s.y, s.z); return; }
    if (target === "tunnel3x3") { window.setTunnel3x3Target?.(s.x, s.y, s.z); return; }
    runCommand(cornerCommand(target, s.x, s.y, s.z));
    const job = CORNER_TARGETS.find((c) => c.id === target).job;
    toast("Set. Start it from " + jobById(job).label + " in Jobs.", { action: { label: "Open", run: () => window.showJob?.(job) } });
  });
  window.addEventListener("launcher:pick", (e) => { pick = e.detail; });
  byId("wp-add").addEventListener("click", () => openSpot({ ...(here(map.dim()) ? { ...player(), y: standY(player().y) } : { ...map.center(), y: 64 }), dimension: map.dim() }));

  byId("view-map").addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || e.defaultPrevented || !(spot || openKey || map.cityOpen())) return;
    e.preventDefault();
    if (openKey && !rename.hidden) endRename();
    else if (spot) closeSpot();
    else if (openKey) closePlace();
    else map.closeCity();
  });

  // ---------- in-game labels and backups ----------
  byId("wp-beacons").addEventListener("click", async () => {
    const on = !meta()?.beacons;
    if (await runCommand(".wp beacons " + (on ? "on" : "off")) !== false && meta()) { meta().beacons = on; render(); }
  });
  const importForm = byId("wp-import-form"), importFile = byId("wp-import-file");
  byId("wp-import-btn").addEventListener("click", () => {
    importForm.hidden = !importForm.hidden;
    if (!importForm.hidden) importFile.focus();
  });
  byId("wp-import-cancel").addEventListener("click", () => { importForm.hidden = true; });
  importForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    const file = importFile.value.trim();
    if (!file) return;
    importForm.hidden = true;
    await runCommand(".wp import " + file);
    map.refresh();
  });

  // ---------- chest search (/api/chests) ----------
  byId("chest-forget").addEventListener("click", () => runCommand(".find clear"));
  const chestStatus = byId("chest-search-status"), chestList = byId("chest-search-list");
  byId("chest-search-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    const q = byId("chest-search-input").value.trim();
    chestList.replaceChildren();
    if (!q) { chestStatus.textContent = "Enter an item name to search."; return; }
    chestStatus.textContent = "Searching chests…";
    try {
      const data = await request("/api/chests?q=" + encodeURIComponent(q));
      const found = data.containers || [];
      const n = found.length;
      chestStatus.textContent = n ? `${data.total_count} match${data.total_count === 1 ? "" : "es"} in ${n} container${n === 1 ? "" : "s"}.` : `No “${q}” in the chests you have opened.`;
      const away = (c) => (here(c.dimension) ? Math.hypot(c.x - player().x, c.z - player().z) : 1e9);
      chestList.replaceChildren(...found.slice().sort((a, b) => away(a) - away(b)).slice(0, 30).map((c) => {
        const row = placeRow("chest", () => openChestPlace(c, q));
        row.name.textContent = chestItems(c.items) || `×${c.count}`;
        row.far.textContent = here(c.dimension) ? bearingTo(player(), c.x, c.z) : dimensionBadge(c.dimension).label;
        row.where.textContent = xyz(c);
        row.main.title = row.name.textContent;
        return row.li;
      }));
    } catch (err) {
      chestStatus.textContent = err.message;
    }
  });

  return {
    render,
    openSpot,
    openPlace,
    places: () => places,
    openKey: () => openKey,
    spot: () => spot,
    closeAll() { closeSpot({ quiet: true }); closePlace({ quiet: true }); },
    // Another dimension is on show: a spot in the old one is no longer on the map.
    dimChanged(dim) {
      if (spot && spot.dimension !== dim) closeSpot({ quiet: true });
      filter.value = "";
    },
  };
}

globalThis.createPlaces = createPlaces;
