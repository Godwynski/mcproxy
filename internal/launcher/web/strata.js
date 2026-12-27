// Depth: a cross-section of the dimension you are in, with the levels that matter marked and a pointer
// at your height, plus the ground the HUD stands on. Pure geometry first (tested in strata_ui_test.mjs),
// then the gauge on Home.
const STRATA = {
  // `fold`: everything above y 64 is sky, so it gets only the top fifth of the rail.
  0: {
    name: "Overworld", top: 320, bottom: -64, fold: { y: 64, at: 0.2 },
    marks: [
      { y: 320, label: "Build limit" },
      { y: 63, label: "Sea level" },
      { y: 48, label: "Copper", color: "#d1764f" },
      { y: 16, label: "Iron", color: "#d9b197" },
      { y: 0, label: "Lapis", color: "#2f5fc4" },
      { y: -16, label: "Gold", color: "#f5cf4a" },
      { y: -59, label: "Diamond", color: "#6fe3dc" },
    ],
  },
  1: {
    name: "Nether", top: 128, bottom: 0,
    marks: [
      { y: 127, label: "Roof" },
      { y: 31, label: "Lava sea", color: "#f2711c" },
      { y: 15, label: "Debris", color: "#b98a72" },
    ],
  },
  2: {
    name: "End", top: 128, bottom: 0,
    marks: [
      { y: 62, label: "End stone", color: "#dde0a5" },
      { y: 0, label: "Void" },
    ],
  },
};

const strataOf = (dim) => STRATA[dim] || STRATA[0];

// Height -> 0 (top of the rail) .. 1 (bottom); out-of-range heights stop at the ends.
function depthFraction(dim, y) {
  const s = strataOf(dim);
  const v = Math.max(s.bottom, Math.min(s.top, Number(y) || 0));
  if (!s.fold) return (s.top - v) / (s.top - s.bottom);
  const { y: foldY, at } = s.fold;
  return v >= foldY ? ((s.top - v) / (s.top - foldY)) * at : at + ((foldY - v) / (foldY - s.bottom)) * (1 - at);
}

// The inverse: which height a point on the rail shows.
function heightAt(dim, fraction) {
  const s = strataOf(dim);
  const f = Math.max(0, Math.min(1, fraction));
  if (!s.fold) return s.top - f * (s.top - s.bottom);
  const { y: foldY, at } = s.fold;
  return f <= at ? s.top - (f / at) * (s.top - foldY) : foldY - ((f - at) / (1 - at)) * (foldY - s.bottom);
}

// The marked level you are close enough to be mining at, or null.
function nearestMark(dim, y, within = 6) {
  let best = null;
  for (const m of strataOf(dim).marks) {
    const d = Math.abs(m.y - y);
    if (d <= within && (!best || d < Math.abs(best.y - y))) best = m;
  }
  return best;
}

// Repeatable noise in 0..1, so the same spot always shows the same block.
function strataNoise(a, b, seed) {
  let h = Math.imul(a + 17, 374761393) ^ Math.imul(b + 31, 668265263) ^ Math.imul(seed + 7, 2246822519);
  h = Math.imul(h ^ (h >>> 13), 1274126177);
  return ((h ^ (h >>> 16)) >>> 0) / 4294967296;
}
const pick = (n, colors) => colors[Math.min(colors.length - 1, Math.floor(n * colors.length))];
// Ore chance falls off in a straight line either side of its best level.
const oreAt = (y, best, spread, peak) => Math.max(0, 1 - Math.abs(y - best) / spread) * peak;

function strataBlock(dim, y, col, row) {
  const shade = strataNoise(col >> 1, row >> 1, 1);
  const ore = strataNoise(col, row, 2);
  const firstHit = (ores) => {
    let sum = 0;
    for (const [color, chance] of ores) { sum += chance; if (ore < sum) return color; }
    return "";
  };
  if (dim === 1) {
    if (y > 123 || y < 4) return pick(shade, ["#2b2d34", "#4a4c54"]);
    if (y <= 31 && strataNoise(col >> 2, row >> 2, 3) < 0.45) return pick(shade, ["#f2711c", "#e25e12"]);
    return firstHit([["#b98a72", oreAt(y, 15, 9, 0.16)], ["#ffc83d", oreAt(y, 118, 20, 0.12)], ["#ece3da", 0.05]]) || pick(shade, ["#7a3331", "#6e2b2b", "#833b37"]);
  }
  if (dim === 2) {
    const edge = strataNoise(col >> 1, 0, 4) * 14;
    return y < 64 && y > 18 + edge ? pick(shade, ["#dde0a5", "#d3d698"]) : pick(shade, ["#2a2438", "#241f31"]);
  }
  if (y > 66) return y > 180 && y < 215 && strataNoise(col >> 1, row >> 1, 5) < 0.6 ? "#ffffff" : "#c4dcee";
  if (y > 63) return pick(shade, ["#6fa044", "#7bae4c"]);
  if (y > 58) return pick(shade, ["#8a6242", "#7d5739"]);
  if (y < -60) return pick(shade, ["#2b2d34", "#44464e"]);
  const found = firstHit([
    ["#6fe3dc", oreAt(y, -59, 48, 0.1)], ["#d2301f", oreAt(y, -59, 40, 0.07)], ["#f5cf4a", oreAt(y, -16, 36, 0.05)],
    ["#2f5fc4", oreAt(y, 0, 34, 0.05)], ["#d9b197", oreAt(y, 16, 40, 0.07)], ["#d1764f", oreAt(y, 48, 40, 0.06)],
  ]);
  if (found) return found;
  return y < 8 * strataNoise(col, row >> 1, 6) ? pick(shade, ["#55575f", "#4c4e56", "#5c5e67"]) : pick(shade, ["#8d9096", "#85888e", "#969aa0"]);
}

// The strip of blocks under the HUD, as seen from the side with your feet at its top edge. "" is open air.
function groundBlock(dim, y, col, row) {
  const hill = Math.floor(strataNoise(col >> 3, 0, 8) * 3) + (strataNoise(col >> 1, 0, 9) < 0.3 ? 1 : 0);
  if (dim === 0 && y > 110) return strataNoise(col >> 3, row >> 1, 5) < 0.35 ? "#ffffff" : ""; // up among the clouds
  const surface = dim === 0 ? 58 : dim === 2 ? 50 : Infinity;
  if (y < surface) return strataBlock(dim, y - row, col, row);
  if (row < hill) return "";
  return strataBlock(dim, (dim === 0 ? 66 : 63) - (row - hill), col, row);
}

(() => {
  const canvas = typeof document === "undefined" ? null : document.getElementById("core-canvas");
  if (!canvas) return;
  const marks = byId("core-marks");
  const you = byId("core-you");
  let drawn = null;
  let marked = null;

  function draw(dim) {
    if (dim === drawn) return;
    drawn = dim;
    const ctx = canvas.getContext("2d");
    for (let row = 0; row < canvas.height; row++) {
      const y = heightAt(dim, (row + 0.5) / canvas.height);
      for (let col = 0; col < canvas.width; col++) {
        ctx.fillStyle = strataBlock(dim, y, col, row);
        ctx.fillRect(col, row, 1, 1);
      }
    }
    marks.replaceChildren(...strataOf(dim).marks.map((m) => {
      const li = el("li");
      li.style.top = depthFraction(dim, m.y) * 100 + "%";
      li.dataset.y = m.y;
      if (m.color) { const s = el("span", "swatch"); s.style.background = m.color; li.append(s); }
      li.append(el("span", "m-name", m.label), el("span", "m-y", m.y));
      return li;
    }));
    byId("core").title = strataOf(dim).name + " levels. Ores are marked at the height where they are most common.";
  }

  function place(state) {
    you.hidden = !state;
    const near = state ? nearestMark(state.dimension, state.y) : null;
    if (near !== marked) {
      marked = near;
      for (const li of marks.children) li.classList.toggle("near", Boolean(near) && Number(li.dataset.y) === near.y);
    }
    if (!state) return;
    const y = standY(state.y);
    you.style.top = depthFraction(state.dimension, state.y) * 100 + "%";
    byId("core-y").textContent = y;
    you.setAttribute("aria-label", "You are at height " + y);
  }

  draw(0);
  onLive((d) => {
    if (!d?.in_game || !d.state) { place(null); return; }
    draw(STRATA[d.state.dimension] ? d.state.dimension : 0);
    place(d.state);
  });
  onHealth((h) => { if (!inGameFromHealth(h)) place(null); });
})();

Object.assign(globalThis, { STRATA, depthFraction, heightAt, nearestMark, strataBlock, groundBlock });
