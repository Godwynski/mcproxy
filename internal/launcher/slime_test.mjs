import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";

const ctx = createContext({});
runInContext(await readFile(new URL("./web/slime.js", import.meta.url), "utf8"), ctx);
const { isSlimeChunk, inSlimeChunk, drawSlimeChunks } = ctx;

test("slime chunks near the origin match the list measured in game", () => {
  // https://github.com/amatouhake/Lamium/issues/30: every slime chunk around 0, 0.
  const known = ["-4,-1", "-4,2", "-3,-2", "-3,-1", "-1,0", "0,-2", "0,4", "1,-2", "3,0", "3,1"];
  for (const at of known) assert.ok(isSlimeChunk(...at.split(",").map(Number)), at);
});

test("slime chunks match the chunks another finder tests with", () => {
  // https://github.com/depressed-pho/slime-finder-pe, test/chunk-test.ts, given there as block positions.
  assert.deepEqual([[-16, 0], [1744, 48], [0, 0], [1760, 48]].map(([x, z]) => inSlimeChunk(x, z)), [true, true, false, false]);
  assert.ok(inSlimeChunk(-0.5, 15.9), "the block just west of 0 is in chunk -1");
});

test("the generator is MT19937: seed 42 starts with 1608637542", () => {
  assert.equal(runInContext("firstRandom(42)", ctx), 1608637542);
  assert.equal(runInContext("firstRandom(5489)", ctx), 3499211612, "the reference implementation's default seed");
});

test("one chunk in ten is a slime chunk, also far out", () => {
  for (const from of [0, -1_875_000, 1_874_900]) {
    let n = 0;
    for (let x = 0; x < 100; x++) for (let z = 0; z < 100; z++) n += isSlimeChunk(from + x, from + z);
    assert.ok(n > 850 && n < 1150, `${n} of 10000 at ${from}`);
  }
  assert.equal(isSlimeChunk(-1, 0), true, "still right after the memory was emptied or filled");
});

test("drawing covers exactly the slime chunks in view, at their place", () => {
  const rects = [];
  const surface = { ctx: { fillRect: (...r) => rects.push(r), strokeRect() {} }, size: 640, scale: 4, center: { x: 0, z: 0 } };
  drawSlimeChunks(surface); // 160 blocks across: chunks -5 to 5
  assert.ok(rects.some((r) => r.join() === "256,320,64,64"), "chunk -1, 0 ends at the middle");
  assert.ok(!rects.some((r) => r.join() === "320,320,64,64"), "0, 0 is not one");
  const want = [];
  for (let x = -5; x <= 5; x++) for (let z = -5; z <= 5; z++) if (isSlimeChunk(x, z)) want.push([x * 64 + 320, z * 64 + 320, 64, 64]);
  assert.deepEqual(rects, want);
});
