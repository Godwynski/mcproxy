import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import zlib from "node:zlib";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(__dirname, "..");
const distDir = path.join(rootDir, "dist");
const packDir = path.join(distDir, "pack");
const scriptsOutDir = path.join(packDir, "scripts");
const mcpackOutPath = path.join(distDir, "example-survival.mcpack");

// Standard IEEE 802.3 CRC-32 table
const CRC_TABLE = new Uint32Array(256);
for (let i = 0; i < 256; i++) {
  let c = i;
  for (let k = 0; k < 8; k++) {
    c = (c & 1) !== 0 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
  }
  CRC_TABLE[i] = c >>> 0;
}

function crc32(buf) {
  let crc = 0xffffffff;
  for (let i = 0; i < buf.length; i++) {
    crc = CRC_TABLE[(crc ^ buf[i]) & 0xff] ^ (crc >>> 8);
  }
  return (crc ^ 0xffffffff) >>> 0;
}

function pngChunk(type, data) {
  const typeBuf = Buffer.from(type, "ascii");
  const lenBuf = Buffer.alloc(4);
  lenBuf.writeUInt32BE(data.length, 0);
  const crcBuf = Buffer.alloc(4);
  crcBuf.writeUInt32BE(crc32(Buffer.concat([typeBuf, data])), 0);
  return Buffer.concat([lenBuf, typeBuf, data, crcBuf]);
}

/**
 * Generates a crisp deterministic 64x64 RGBA PNG pack icon (emerald/gold shield badge).
 */
function generatePackIconPng(size = 64) {
  const stride = size * 4 + 1;
  const raw = Buffer.alloc(stride * size);

  for (let y = 0; y < size; y++) {
    const rowStart = y * stride;
    raw[rowStart] = 0; // filter type: None
    for (let x = 0; x < size; x++) {
      const px = rowStart + 1 + x * 4;
      const border = x < 4 || x >= size - 4 || y < 4 || y >= size - 4;
      const inner = x >= 10 && x < size - 10 && y >= 10 && y < size - 10;
      const cx = x - size / 2 + 0.5;
      const cy = y - size / 2 + 0.5;
      const diamond = Math.abs(cx) + Math.abs(cy) <= 16;

      let r = 24;
      let g = 40;
      let b = 34;
      if (border) {
        r = 212;
        g = 175;
        b = 55;
      } else if (diamond) {
        r = 46;
        g = 204;
        b = 113;
      } else if (inner) {
        r = 32;
        g = 58;
        b = 48;
      }

      raw[px] = r;
      raw[px + 1] = g;
      raw[px + 2] = b;
      raw[px + 3] = 255;
    }
  }

  const signature = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]);
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(size, 0);
  ihdr.writeUInt32BE(size, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 6; // color type: RGBA
  ihdr[10] = 0;
  ihdr[11] = 0;
  ihdr[12] = 0;

  const idat = zlib.deflateSync(raw, { level: 9 });
  return Buffer.concat([
    signature,
    pngChunk("IHDR", ihdr),
    pngChunk("IDAT", idat),
    pngChunk("IEND", Buffer.alloc(0)),
  ]);
}

function collectFiles(dir, baseDir = dir) {
  const results = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const fullPath = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      results.push(...collectFiles(fullPath, baseDir));
    } else if (entry.isFile()) {
      const relPosix = path.relative(baseDir, fullPath).split(path.sep).join("/");
      results.push({ relPosix, fullPath });
    }
  }
  results.sort((a, b) => a.relPosix.localeCompare(b.relPosix));
  return results;
}

/**
 * Reproducible ZIP builder (DEFLATE, POSIX paths, fixed DOS timestamp) for Bedrock .mcpack files.
 */
function buildZipBuffer(files) {
  const localParts = [];
  const centralParts = [];
  let offset = 0;

  // Fixed DOS timestamp: 2026-01-01 00:00:00 -> date=(46<<9)|(1<<5)|1 = 0x5c21, time=0x0000
  const dosTime = 0x0000;
  const dosDate = 0x5c21;

  for (const file of files) {
    const nameBuf = Buffer.from(file.relPosix, "utf8");
    const uncompressed = fs.readFileSync(file.fullPath);
    const compressed = zlib.deflateRawSync(uncompressed, { level: 9 });
    const fileCrc = crc32(uncompressed);

    const localHeader = Buffer.alloc(30);
    localHeader.writeUInt32LE(0x04034b50, 0); // signature
    localHeader.writeUInt16LE(20, 4); // version needed
    localHeader.writeUInt16LE(0x0800, 6); // UTF-8 filename flag
    localHeader.writeUInt16LE(8, 8); // compression method: DEFLATE
    localHeader.writeUInt16LE(dosTime, 10);
    localHeader.writeUInt16LE(dosDate, 12);
    localHeader.writeUInt32LE(fileCrc, 14);
    localHeader.writeUInt32LE(compressed.length, 18);
    localHeader.writeUInt32LE(uncompressed.length, 22);
    localHeader.writeUInt16LE(nameBuf.length, 26);
    localHeader.writeUInt16LE(0, 28); // extra len

    localParts.push(localHeader, nameBuf, compressed);

    const centralHeader = Buffer.alloc(46);
    centralHeader.writeUInt32LE(0x02014b50, 0); // signature
    centralHeader.writeUInt16LE(20, 4); // version made by
    centralHeader.writeUInt16LE(20, 6); // version needed
    centralHeader.writeUInt16LE(0x0800, 8); // UTF-8 filename flag
    centralHeader.writeUInt16LE(8, 10); // compression method: DEFLATE
    centralHeader.writeUInt16LE(dosTime, 12);
    centralHeader.writeUInt16LE(dosDate, 14);
    centralHeader.writeUInt32LE(fileCrc, 16);
    centralHeader.writeUInt32LE(compressed.length, 20);
    centralHeader.writeUInt32LE(uncompressed.length, 24);
    centralHeader.writeUInt16LE(nameBuf.length, 28);
    centralHeader.writeUInt16LE(0, 30); // extra len
    centralHeader.writeUInt16LE(0, 32); // comment len
    centralHeader.writeUInt16LE(0, 34); // disk start
    centralHeader.writeUInt16LE(0, 36); // internal attrs
    centralHeader.writeUInt32LE(0, 38); // external attrs
    centralHeader.writeUInt32LE(offset, 42); // local header offset

    centralParts.push(centralHeader, nameBuf);
    offset += localHeader.length + nameBuf.length + compressed.length;
  }

  const centralDirBuf = Buffer.concat(centralParts);
  const eocd = Buffer.alloc(22);
  eocd.writeUInt32LE(0x06054b50, 0);
  eocd.writeUInt16LE(0, 4);
  eocd.writeUInt16LE(0, 6);
  eocd.writeUInt16LE(files.length, 8);
  eocd.writeUInt16LE(files.length, 10);
  eocd.writeUInt32LE(centralDirBuf.length, 12);
  eocd.writeUInt32LE(offset, 16);
  eocd.writeUInt16LE(0, 20);

  return Buffer.concat([...localParts, centralDirBuf, eocd]);
}

function main() {
  fs.rmSync(packDir, { recursive: true, force: true });
  fs.mkdirSync(scriptsOutDir, { recursive: true });

  const tscCli = path.join(rootDir, "node_modules", "typescript", "bin", "tsc");
  execFileSync(process.execPath, [tscCli, "-p", "tsconfig.build.json"], {
    cwd: rootDir,
    stdio: "inherit",
  });

  const manifestSrc = path.join(rootDir, "manifest.json");
  const manifestRaw = fs.readFileSync(manifestSrc, "utf8");
  JSON.parse(manifestRaw); // validate JSON
  fs.writeFileSync(path.join(packDir, "manifest.json"), manifestRaw, "utf8");
  fs.writeFileSync(path.join(packDir, "pack_icon.png"), generatePackIconPng(64));

  const files = collectFiles(packDir);
  const zipBuf = buildZipBuffer(files);
  fs.writeFileSync(mcpackOutPath, zipBuf);

  console.log(
    `Built ${path.relative(rootDir, mcpackOutPath)} (${zipBuf.length} bytes, ${files.length} files)`,
  );
}

main();
