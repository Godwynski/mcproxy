import assert from "node:assert/strict";
import { test } from "node:test";
import "./web/core.js";

// Fake DOM just deep enough for the rail; installed before strata.js, which draws on load.
class Element {
  dataset = {}; style = {}; hidden = false; textContent = ""; title = ""; className = ""; children = []; attrs = {}; classes = new Set();
  classList = { toggle: (c, on) => { if (on) this.classes.add(c); else this.classes.delete(c); } };
  setAttribute(k, v) { this.attrs[k] = String(v); }
  append(...nodes) { this.children.push(...nodes); }
  replaceChildren(...nodes) { this.children = nodes; }
}
const elements = new Map();
const get = (id) => { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); };
let painted = 0;
Object.assign(get("core-canvas"), { width: 4, height: 100, getContext: () => ({ fillRect() { painted++; } }) });
let live, health;
Object.assign(globalThis, {
  document: { getElementById: get },
  byId: get,
  el: (tag, cls, text) => { const n = new Element(); n.className = cls || ""; if (text != null) n.textContent = String(text); return n; },
  onLive: (fn) => { live = fn; },
  onHealth: (fn) => { health = fn; },
});
await import("./web/strata.js");

const { STRATA, depthFraction, heightAt, nearestMark, strataBlock } = globalThis;
const near = (a, b) => assert.ok(Math.abs(a - b) < 1e-9, `${a} != ${b}`);
const inGame = (dimension, y) => live({ in_game: true, state: { dimension, y } });
const lit = () => get("core-marks").children.filter((li) => li.classes.has("near")).map((li) => Number(li.dataset.y));

test("heights map onto the rail and back in every dimension", () => {
  for (const dim of [0, 1, 2]) {
    const { top, bottom } = STRATA[dim];
    near(depthFraction(dim, top), 0);
    near(depthFraction(dim, bottom), 1);
    let last = -1;
    for (let y = top; y >= bottom; y--) {
      const f = depthFraction(dim, y);
      assert.ok(f > last, `dim ${dim} y ${y} must sit below y ${y + 1}`);
      last = f;
      near(heightAt(dim, f), y);
    }
  }
});

test("the Overworld gives most of the rail to the ground, and out-of-range heights stop at the ends", () => {
  near(depthFraction(0, 64), 0.2);
  assert.equal(depthFraction(0, 1000), 0);
  assert.equal(depthFraction(0, -500), 1);
  assert.equal(heightAt(0, -1), 320);
  assert.equal(heightAt(0, 2), -64);
  assert.equal(depthFraction(9, 64), depthFraction(0, 64), "an unknown dimension reads as the Overworld");
});

test("nearestMark picks the closest level within reach, otherwise none", () => {
  assert.equal(nearestMark(0, -54).label, "Diamond");
  assert.equal(nearestMark(0, 11).label, "Iron");
  assert.equal(nearestMark(1, 15).label, "Debris");
  assert.equal(nearestMark(0, -40), null);
  assert.equal(nearestMark(0, -65).label, "Diamond", "six blocks away still counts");
  assert.equal(nearestMark(0, -66), null, "seven does not");
});

test("strataBlock is repeatable and always a real color", () => {
  for (const dim of [0, 1, 2]) {
    for (let row = 0; row < 170; row++) for (let col = 0; col < 8; col++) {
      const y = heightAt(dim, (row + 0.5) / 170);
      const c = strataBlock(dim, y, col, row);
      assert.match(c, /^#[0-9a-f]{6}$/);
      assert.equal(strataBlock(dim, y, col, row), c);
    }
  }
});

test("diamonds are drawn deep and never in the sky", () => {
  const diamonds = (from, to) => {
    let n = 0;
    for (let y = from; y > to; y--) for (let col = 0; col < 40; col++) if (strataBlock(0, y, col, 400 - y) === "#6fe3dc") n++;
    return n;
  };
  assert.ok(diamonds(-30, -60) > 0);
  assert.equal(diamonds(320, 0), 0);
});

test("the rail follows the player, lights the level they are at and redraws only on a new dimension", () => {
  assert.equal(get("core-marks").children.length, STRATA[0].marks.length, "levels show before joining");
  inGame(0, -58.999);
  assert.equal(get("core-you").hidden, false);
  assert.equal(get("core-y").textContent, -59);
  near(parseFloat(get("core-you").style.top), depthFraction(0, -58.999) * 100);
  assert.deepEqual(lit(), [-59]);

  const before = painted;
  inGame(0, -40);
  assert.deepEqual(lit(), [], "leaving the level turns its label off");
  assert.equal(painted, before, "moving does not repaint the rock");

  inGame(1, 15);
  assert.ok(painted > before);
  assert.deepEqual(get("core-marks").children.map((li) => Number(li.dataset.y)), STRATA[1].marks.map((m) => m.y));
  assert.deepEqual(lit(), [15]);
});

test("the pointer hides when there is no player to point at", () => {
  inGame(0, 12);
  live({ in_game: false });
  assert.equal(get("core-you").hidden, true);
  inGame(0, 12);
  health({ active_sessions: 0, upstream_state: "idle" });
  assert.equal(get("core-you").hidden, true, "leaving the game hides it without another live update");
  live(null);
  assert.equal(get("core-you").hidden, true);
});
