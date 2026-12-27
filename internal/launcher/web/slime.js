// Slime chunks: in Bedrock they are the same in every world, because the seed plays no part. A chunk is one when
// the first number of an MT19937 generator seeded with its coordinates divides by 10.
// Algorithm found by protolambda and jocopa3: https://gist.github.com/protolambda/00b85bf34a75fd8176342b1ad28bfccc
function firstRandom(seed) {
  // The first output needs only three words of the generator's state: 0, 1 and 397.
  let word = seed >>> 0, first = word, second = 0;
  for (let i = 1; i <= 397; i++) {
    word = (Math.imul(word ^ (word >>> 30), 0x6c078965) + i) >>> 0;
    if (i === 1) second = word;
  }
  const mix = (first & 0x80000000) | (second & 0x7fffffff);
  let v = word ^ (mix >>> 1) ^ (mix & 1 ? 0x9908b0df : 0);
  v ^= v >>> 11;
  v ^= (v << 7) & 0x9d2c5680;
  v ^= (v << 15) & 0xefc60000;
  return (v ^ (v >>> 18)) >>> 0;
}

const slimeKnown = new Map(); // chunk -> answer: panning asks for the same thousands again and again
function isSlimeChunk(cx, cz) {
  const key = cx * 0x1000000 + cz;
  let is = slimeKnown.get(key);
  if (is === undefined) {
    if (slimeKnown.size > 200000) slimeKnown.clear();
    is = firstRandom(Math.imul(cx, 0x1f1f1f1f) ^ cz) % 10 === 0;
    slimeKnown.set(key, is);
  }
  return is;
}
const inSlimeChunk = (x, z) => isSlimeChunk(Math.floor(x / 16), Math.floor(z / 16));

// Tints the slime chunks on a map surface: light over dark ground, with a dark edge for snow and sand.
function drawSlimeChunks({ ctx, size, scale, center }) {
  const half = size / 2 / scale, side = 16 * scale;
  const first = (c) => Math.floor((c - half) / 16), last = (c) => Math.floor((c + half) / 16);
  ctx.fillStyle = "rgba(255, 255, 255, 0.35)";
  ctx.strokeStyle = "rgba(43, 45, 52, 0.7)";
  ctx.lineWidth = 1;
  for (let cx = first(center.x); cx <= last(center.x); cx++) {
    for (let cz = first(center.z); cz <= last(center.z); cz++) {
      if (!isSlimeChunk(cx, cz)) continue;
      const px = (cx * 16 - center.x) * scale + size / 2, py = (cz * 16 - center.z) * scale + size / 2;
      ctx.fillRect(px, py, side, side);
      if (side >= 12) ctx.strokeRect(px + 0.5, py + 0.5, side - 1, side - 1);
    }
  }
}

Object.assign(globalThis, { isSlimeChunk, inSlimeChunk, drawSlimeChunks });
