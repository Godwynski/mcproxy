// Places: the waypoint list beside the map, the trays for one place and for a new spot, and the chest search.
// map.js owns the canvas and says which dimension is on show; everything here follows that choice.
function createPlaces({ map, request }) {
  const list = byId("wp-list");
  const filter = byId("wp-filter");
  const placeSheet = byId("place-sheet");
  const spotSheet = byId("spot-sheet");
  const editForm = byId("place-edit-form");
  const FILTER_FROM = 9;     // a search box is clutter until the list outgrows one look
  const rows = new Map();    // place key -> its row
  let places = [];           // every place in the dimension on show, in order
  let openKey = "";          // the place in the tray
  let found = null;          // a place that is not in the list: a chest from the search, or an earlier death
  let spot = null;           // { target_id, x, y, z, dimension } in the new-waypoint tray
  let spotOpener = null;     // what opened that tray, to give the focus back to
  let pick = "";             // what Jobs asked to pick on the map: "go", "fly" or a corner target
  let busy = false;

  const meta = () => map.meta();
  const player = () => (meta()?.player?.has_position ? meta().player : null);
  const here = (dimension) => Boolean(player()) && (player().dimension ?? 0) === dimension; // you can walk there
  const xyz = (p) => [p.x, p.y, p.z].map(Math.floor).join(", ");
  // The least time what you dropped at a death still lies there, in seconds. Undefined when nothing does.
  function itemsLeft(p) {
    const deaths = meta()?.deaths || [];
    if (p.kind === "death-old") return deaths.find((d) => d.at === p.at)?.items_left;
    const last = p.kind === "death" ? deaths[0] : null;
    return last && last.x === p.x && last.y === p.y && last.z === p.z ? last.items_left : undefined;
  }
  const clock = (seconds) => `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
  // While the clock runs it takes the place of the coordinates, which the tray shows: the row is too narrow for both.
  const whereItems = (p, left) => (left > 0 ? `items for ${clock(left)} or more` : xyz(p));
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
    openWaiting();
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
      put(row.where, whereItems(p, itemsLeft(p)));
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
    renderDeaths();
    beacons.title = player() ? "Float the names of the waypoints in your dimension in the game" : "Join the game first.";
    renderPlace();
  }
  filter.addEventListener("input", render);

  // ---------- one place ----------
  function openPlaceData() { return found || places.find((p) => p.key === openKey); }
  function renderPlace() {
    const p = openPlaceData();
    placeSheet.hidden = !p;
    if (!p) { editForm.hidden = true; return; }
    const walk = here(p.dimension);
    const portal = portalSide(p.x, p.z, p.dimension);
    placeSheet.classList.toggle("is-on", Boolean(p.tracked));
    put(byId("place-name"), p.name);
    put(byId("place-far"), p.distance === null || p.distance === undefined ? "" : bearingTo(player(), p.x, p.z));
    put(byId("place-where"), xyz(p));
    put(byId("place-portal"), portal ? `(${portal.x}, ${portal.z} in the ${dimensionBadge(portal.dimension).label})` : "");
    const left = itemsLeft(p);
    byId("place-items").hidden = left === undefined;
    put(byId("place-items"), left > 0 ? `What you dropped lasts at least ${clock(left)} more. The clock stops while nobody is near.`
      : left === 0 ? "Dropped items last 5 minutes, not counting the time when nobody is near. These may be gone." : "");
    byId("place-go").disabled = !walk;
    byId("place-go").title = walk ? "Walk there with packet movement" : player() ? `It is in the ${dimensionBadge(p.dimension).label}.` : "Join the game first.";
    const fly = walk && p.dimension !== 1;
    byId("place-fly").disabled = !fly;
    byId("place-fly").title = fly ? "Fly there with the elytra autopilot (Jobs → Elytra flight)" : !player() ? "Join the game first." : walk ? "The autopilot does not fly in the Nether." : `It is in the ${dimensionBadge(p.dimension).label}.`;
    const loose = p === found;
    byId("place-track").hidden = loose;
    put(byId("place-track"), p.tracked ? "Untrack" : "Track");
    byId("place-track").disabled = !player();
    byId("place-save-wp").hidden = !loose;
    byId("place-forget").hidden = p.kind !== "chest";
    byId("place-edit").hidden = byId("place-delete").hidden = p.kind !== "wp";
    byId("place-copy").dataset.copy = xyz(p);
  }
  function openPlace(key, show) {
    closeSpot({ quiet: true });
    map.closeCity({ quiet: true });
    found = null;
    openKey = key;
    editForm.hidden = true;
    render();
    const p = openPlaceData();
    if (!p) return;
    byId("place-icon").replaceChildren(iconWell(p.kind === "death" ? "skull" : "flag"));
    if (show) map.show(p.x, p.z, p.dimension); else map.redraw();
    placeSheet.focus({ preventScroll: true });
    const row = rows.get(key);
    if (row) showAbove(row.li, placeSheet);
  }
  // Shows a place that is not a saved waypoint: { kind, icon, name, suggestedName, x, y, z, dimension }.
  function openFound(p) {
    closeSpot({ quiet: true });
    map.closeCity({ quiet: true });
    openKey = "";
    found = { ...p, key: p.kind, distance: here(p.dimension) ? Math.hypot(p.x - player().x, p.z - player().z) : null };
    editForm.hidden = true;
    byId("place-icon").replaceChildren(iconWell(p.icon));
    renderPlace();
    map.show(p.x, p.z, p.dimension);
    placeSheet.focus({ preventScroll: true });
  }
  const openChest = (c, query) => openFound({ kind: "chest", icon: "chest", name: chestItems(c.items) || `Chest: ${query}`, suggestedName: "Chest: " + query, x: c.x, y: c.y, z: c.z, dimension: c.dimension });
  // quiet: something else is about to open, so the map and the focus stay where they are.
  function closePlace({ quiet = false } = {}) {
    if (!openKey && !found) return;
    const row = rows.get(openKey);
    openKey = "";
    found = null;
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
  byId("place-save-wp").addEventListener("click", () => {
    const p = found;
    if (p) openSpot({ x: p.x, y: p.y, z: p.z, dimension: p.dimension }, p.suggestedName || p.name);
  });
  byId("place-delete").addEventListener("click", () => { const p = openPlaceData(); if (p) remove(p); });
  byId("place-forget").addEventListener("click", () => {
    const c = found;
    if (c) attempt(async () => {
      await request("/api/chests", { action: "forget", dimension: c.dimension, x: c.x, y: c.y, z: c.z });
      closePlace();
      toast("Forgot that chest. Opening it again puts it back.");
      loadStock();
      if (byId("chest-search-input").value.trim()) searchChests();
    });
  });

  // ---------- editing a waypoint ----------
  const editError = byId("place-edit-error");
  byId("place-edit").addEventListener("click", () => {
    const p = openPlaceData();
    editForm.hidden = false;
    editError.textContent = "";
    byId("place-edit-name").value = p.name;
    byId("place-edit-coords").value = xyz(p);
    byId("place-edit-dim").value = String(p.dimension ?? 0);
    byId("place-edit-name").focus();
  });
  const endEdit = () => { editForm.hidden = true; byId("place-edit").focus(); };
  byId("place-edit-cancel").addEventListener("click", endEdit);
  editForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    const p = openPlaceData();
    const name = byId("place-edit-name").value.trim(), c = parseWaypointCoords(byId("place-edit-coords").value);
    if (!p) return;
    if (!name) { editError.textContent = "Enter a waypoint name."; return; }
    if (!c) { editError.textContent = "Enter X, Z or X, Y, Z as whole block coordinates."; return; }
    const next = { name, x: c.x, y: c.y ?? Math.floor(p.y), z: c.z, dimension: Number(byId("place-edit-dim").value) };
    const was = { name: p.name, x: p.x, y: p.y, z: p.z, dimension: p.dimension ?? 0 };
    if (next.name === was.name && xyz(next) === xyz(was) && next.dimension === was.dimension) { endEdit(); return; }
    const target = meta().target_id;
    const put1 = async (to) => {
      await mutate({ action: "update", target_id: target, id: p.key, ...to });
      const saved = meta().waypoints.find((w) => (w.id || w.name) === p.key);
      if (saved) Object.assign(saved, to);
    };
    try { await put1(next); } catch (err) { editError.textContent = err.message; return; }
    endEdit();
    if (next.dimension !== was.dimension || xyz(next) !== xyz(was)) map.show(next.x, next.z, next.dimension); // follow it to where it went
    render();
    map.redraw();
    toast("Saved " + name, { action: { label: "Undo", run: () => attempt(async () => { await put1(was); render(); map.refresh(); }) } });
  });

  // ---------- earlier deaths: the newest one is in the list above ----------
  const deathsFold = byId("deaths-fold"), deathsList = byId("deaths-list");
  let deathRows = [];
  function renderDeaths() {
    const older = (meta()?.deaths || []).slice(1);
    deathsFold.hidden = !older.length;
    put(byId("deaths-n"), older.length ? String(older.length) : "");
    // The item clock ticks in place; only a new death or a new "ago" makes new rows.
    const sig = JSON.stringify(older.map((d) => [d.x, d.y, d.z, d.dimension, d.at, agoText(d.at)]));
    const tick = () => older.forEach((d, i) => put(deathRows[i].where, whereItems(d, d.items_left)));
    if (deathsList.dataset.sig === sig) { tick(); return; }
    if (deathsList.matches(":hover")) return;
    deathsList.dataset.sig = sig;
    deathRows = older.map((d) => {
      const when = agoText(d.at), dim = d.dimension ?? 0;
      const row = placeRow("skull", () => openFound({ kind: "death-old", icon: "skull", name: "Died " + when, suggestedName: "Death", at: d.at, x: d.x, y: d.y, z: d.z, dimension: dim }));
      row.name.textContent = "Died " + when;
      row.far.textContent = dimensionBadge(dim).label;
      return row;
    });
    deathsList.replaceChildren(...deathRows.map((row) => row.li));
    tick();
  }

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
    if (target.startsWith("org")) { window.setOrganizerCorner?.(target, s.x, s.y, s.z, s.dimension); return; }
    runCommand(cornerCommand(target, s.x, s.y, s.z));
    const job = CORNER_TARGETS.find((c) => c.id === target).job;
    toast("Set. Start it from " + jobById(job).label + " in Jobs.", { action: { label: "Open", run: () => window.showJob?.(job) } });
  });
  // From the finder: coordinates you typed or pasted become a new waypoint. The map may still be loading.
  let waiting = null;
  function openWaiting() {
    if (!waiting || !meta()?.target_id) return;
    const p = waiting;
    waiting = null;
    openSpot({ ...p, dimension: p.dimension ?? (player() ? player().dimension ?? 0 : map.dim()) });
    map.show(spot.x, spot.z, spot.dimension);
  }
  window.newWaypointAt = (p) => { waiting = p; showView("map"); openWaiting(); };
  window.addEventListener("launcher:pick", (e) => { pick = e.detail; });
  byId("wp-add").addEventListener("click", () => openSpot({ ...(here(map.dim()) ? { ...player(), y: standY(player().y) } : { ...map.center(), y: 64 }), dimension: map.dim() }));

  byId("view-map").addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || e.defaultPrevented || !(spot || openKey || found || map.cityOpen())) return;
    e.preventDefault();
    if (openKey && !editForm.hidden) endEdit();
    else if (spot) closeSpot();
    else if (openKey || found) closePlace();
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
  byId("chest-search-form").addEventListener("submit", (e) => { e.preventDefault(); searchChests(); });
  async function searchChests() {
    const q = byId("chest-search-input").value.trim();
    chestList.replaceChildren();
    if (!q) { chestStatus.textContent = "Enter an item name to search."; return; }
    chestStatus.textContent = "Searching chests…";
    try {
      const data = await request("/api/chests?q=" + encodeURIComponent(q));
      const chests = data.containers || [];
      const n = chests.length;
      chestStatus.textContent = n ? `${data.total_count} match${data.total_count === 1 ? "" : "es"} in ${n} container${n === 1 ? "" : "s"}.` : `No “${q}” in the chests you have opened.`;
      showChests(chests, q);
    } catch (err) {
      chestStatus.textContent = err.message;
    }
  }
  // Nearest first; other dimensions last.
  function showChests(chests, query) {
    const away = (c) => (here(c.dimension) ? Math.hypot(c.x - player().x, c.z - player().z) : 1e9);
    chestList.replaceChildren(...chests.slice().sort((a, b) => away(a) - away(b)).slice(0, 30).map((c) => {
      const row = placeRow("chest", () => openChest(c, query));
      row.name.textContent = chestItems(c.items) || `×${c.count}`;
      row.far.textContent = here(c.dimension) ? bearingTo(player(), c.x, c.z) : dimensionBadge(c.dimension).label;
      row.where.textContent = xyz(c);
      row.main.title = row.name.textContent;
      return row.li;
    }));
  }

  // ---------- everything you own: every remembered chest, plus what you carry ----------
  const stockFold = byId("stock-fold"), stockStatus = byId("stock-status"), stockList = byId("stock-list");
  let remembered = [];
  async function loadStock() {
    if (!stockFold.open) return;
    stockStatus.textContent = "Counting…";
    try {
      remembered = (await request("/api/chests")).containers || [];
      renderStock();
    } catch (err) {
      stockStatus.textContent = err.message;
      stockList.replaceChildren();
    }
  }
  function carried() {
    const s = window.liveState?.();
    return s ? [...(s.items || []), ...(s.armor || []), ...(s.offhand ? [s.offhand] : [])] : [];
  }
  function renderStock() {
    const all = stockTotals(remembered, carried());
    const want = byId("stock-filter").value.trim().toLowerCase();
    const found = want ? all.filter((t) => itemLabel(t.name).toLowerCase().includes(want)) : all;
    stockStatus.textContent = !all.length ? "Nothing yet. Open a chest in the game and it is remembered here."
      : !found.length ? `Nothing called “${want}”.`
        : found.length > 100 ? `The 100 most of ${found.length} kinds. Filter to find the rest.` : `${found.length} kind${found.length === 1 ? "" : "s"} of item.`;
    stockList.replaceChildren(...found.slice(0, 100).map((t) => {
      const row = placeRow(t.chests.length ? "chest" : "sack", () => openStock(t));
      row.name.textContent = `${itemLabel(t.name)} ×${t.total}`;
      row.far.textContent = t.chests.length ? `${t.chests.length} container${t.chests.length === 1 ? "" : "s"}` : "";
      row.where.textContent = t.carried ? `${t.carried} on you` : "";
      row.main.title = row.name.textContent;
      return row.li;
    }));
  }
  // Where one item is: its containers go in the list above, and the only one opens straight away.
  function openStock(t) {
    const label = itemLabel(t.name);
    const only = t.chests.map((c) => ({ ...c, items: { [t.name]: c.items[t.name] } }));
    showChests(only, label);
    chestStatus.textContent = [t.carried ? `${t.carried} ${label} on you.` : "", only.length ? `In ${only.length} container${only.length === 1 ? "" : "s"}.` : "In no remembered chest."].filter(Boolean).join(" ");
    chestStatus.scrollIntoView({ block: "nearest" });
    if (only.length === 1) openChest(only[0], label);
  }
  stockFold.addEventListener("toggle", loadStock);
  byId("stock-filter").addEventListener("input", renderStock);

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

// Totals per item over the remembered containers and the slots you carry, most first.
function stockTotals(containers, slots) {
  const totals = new Map();
  const of = (name) => totals.get(name) || totals.set(name, { name, total: 0, carried: 0, chests: [] }).get(name);
  for (const c of containers || []) for (const [name, n] of Object.entries(c.items || {})) {
    if (!(n > 0)) continue;
    const t = of(name);
    t.total += n;
    t.chests.push(c);
  }
  for (const s of slots || []) {
    if (!s?.name || !(s.count > 0)) continue;
    const t = of(s.name);
    t.total += s.count;
    t.carried += s.count;
  }
  return [...totals.values()].sort((a, b) => b.total - a.total || a.name.localeCompare(b.name));
}
