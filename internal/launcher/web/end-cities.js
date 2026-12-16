function createEndCityLayer({ document, storage, load, redraw, focus, waypoint, go, reportError }) {
  const get = (id) => document.getElementById(id);
  const panel = get("end-cities");
  if (!panel) return null;
  const show = get("end-cities-show");
  const hideDone = get("end-cities-hide-done");
  const status = get("end-cities-status");
  const list = get("end-cities-list");
  const details = get("end-city-selection");
  const coords = get("end-city-coords");
  const doneButton = get("end-city-done");
  const cityID = ({ x, z }) => `${x},${z}`;
  const storageKey = (city) => `end-city-done:${scope}:${cityID(city)}`;
  let scope = "";
  let requestKey = "";
  let cities = [];
  let completed = new Set();
  let selected = null;
  let meta;
  let center;
  let activeRequest = null;

  function visibleCities() {
    return hideDone.checked ? cities.filter((city) => !completed.has(cityID(city))) : cities;
  }

  function render() {
    const visible = visibleCities();
    if (selected && !visible.includes(selected)) selected = null;
    details.hidden = !selected;
    if (selected) {
      coords.textContent = `${selected.x}, ${selected.y}, ${selected.z}`;
      doneButton.textContent = completed.has(cityID(selected)) ? "Mark as open" : "Mark done";
    }

    const { x, z } = meta?.player || {};
    const distance = (city) => Math.hypot(city.x - x, city.z - z);
    const rows = [...visible].sort((a, b) => distance(a) - distance(b)).slice(0, 12);
    const hadFocus = list.contains(document.activeElement);
    const focusedID = hadFocus ? document.activeElement.dataset.city : null;
    let nextFocus;
    list.replaceChildren(...rows.map((city) => {
      const row = document.createElement("li");
      const button = document.createElement("button");
      button.className = "btn sm";
      button.type = "button";
      const id = cityID(city);
      button.dataset.city = id;
      button.setAttribute("aria-pressed", String(selected === city));
      if (id === focusedID) nextFocus = button;
      const done = completed.has(id) ? " · Done" : "";
      button.textContent = `${city.x}, ${city.z} · ${Math.round(distance(city))} blocks${done}`;
      button.addEventListener("click", () => { select(city); focus(city); });
      row.append(button);
      return row;
    }));
    nextFocus?.focus();
    redraw();
  }

  function select(city) {
    if (!visibleCities().includes(city)) return;
    selected = city;
    render();
  }

  function reset(nextScope = "") {
    scope = nextScope;
    requestKey = "";
    cities = [];
    completed = new Set();
    selected = null;
  }

  async function update(nextMeta, nextCenter) {
    const moved = meta?.player?.x !== nextMeta?.player?.x || meta?.player?.z !== nextMeta?.player?.z;
    meta = nextMeta;
    center = nextCenter;
    panel.hidden = !meta?.target_id || !meta.player?.has_position || meta.player.dimension !== 2;
    if (panel.hidden || !show.checked) {
      if (scope) {
        reset();
        render();
      }
      status.textContent = "";
      return;
    }

    let settings;
    try {
      settings = parseChunkbaseLink(storage().getItem("chunkbase-link:" + meta.target_id));
    } catch {
      reset();
      status.textContent = "Browser storage is unavailable.";
      render();
      return;
    }
    if (!settings || !settings.platform.startsWith("bedrock_26_")) {
      reset();
      status.textContent = "Set a Chunkbase link for a Bedrock 26.x world to see predictions.";
      render();
      return;
    }

    const nextScope = JSON.stringify([meta.target_id, BigInt(settings.seed).toString()]);
    if (scope !== nextScope) {
      reset(nextScope);
      render();
    }
    const regionCenter = (value) => Math.max(-30_000_000, Math.min(30_000_000, Math.floor(value / 320) * 320 + 160));
    const x = regionCenter(center.x);
    const z = regionCenter(center.z);
    const key = JSON.stringify([scope, x, z]);
    if (key === requestKey) {
      if (moved) render();
      return;
    }
    requestKey = key;
    status.textContent = "Calculating nearby End Cities…";
    // Identity distinguishes a request from an earlier visit to the same region.
    const pending = { key };
    activeRequest = pending;
    try {
      const result = await load("/api/map/end-cities?" + new URLSearchParams({ seed: settings.seed, x, z }));
      if (activeRequest !== pending || requestKey !== key) return;
      const saved = storage();
      completed = new Set(result.cities.filter((city) => saved.getItem(storageKey(city))).map(cityID));
      const selectedID = selected && cityID(selected);
      cities = result.cities;
      selected = cities.find((city) => cityID(city) === selectedID) ?? null;
      status.textContent = cities.length ? `${cities.length} predicted nearby` : "No predicted End Cities in this area.";
      render();
    } catch (error) {
      if (activeRequest !== pending || requestKey !== key) return;
      requestKey = "";
      cities = [];
      status.textContent = "End Cities unavailable. " + error.message;
      render();
    }
  }

  show.addEventListener("change", () => update(meta, center));
  hideDone.addEventListener("change", render);
  get("end-city-waypoint").addEventListener("click", () => {
    if (selected) waypoint(selected);
  });
  get("end-city-go")?.addEventListener("click", () => {
    if (selected) go?.(selected);
  });
  doneButton.addEventListener("click", () => {
    if (!selected) return;
    const id = cityID(selected);
    try {
      const saved = storage();
      const key = storageKey(selected);
      if (completed.has(id)) {
        saved.removeItem(key);
        completed.delete(id);
      } else {
        saved.setItem(key, "1");
        completed.add(id);
      }
      render();
      if (!selected) hideDone.focus();
    } catch {
      reportError("Could not save End City status.");
    }
  });

  function draw(surface, toScreen) {
    const { ctx, size, hitTargets } = surface;
    for (const city of visibleCities()) {
      const { px, py } = toScreen(surface, city.x, city.z);
      if (px < 0 || px > size || py < 0 || py > size) continue;
      ctx.save();
      ctx.translate(px, py);
      ctx.rotate(Math.PI / 4);
      ctx.fillStyle = completed.has(cityID(city)) ? "#8892a2" : "#c89bff";
      ctx.strokeStyle = selected === city ? "#fff" : "#1b1127";
      ctx.lineWidth = selected === city ? 3 : 2;
      ctx.fillRect(-6, -6, 12, 12);
      ctx.strokeRect(-6, -6, 12, 12);
      ctx.restore();
      hitTargets.push({ kind: "end-city", city, px, py });
    }
  }

  return { update, draw, select };
}

globalThis.createEndCityLayer = createEndCityLayer;
