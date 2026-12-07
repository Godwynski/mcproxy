import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const packRoot = path.resolve(__dirname, "..");
const mcpackPath = path.join(packRoot, "dist", "example-survival.mcpack");

/**
 * Minimal ZIP central directory reader using Node built-ins (no external deps).
 */
function readZipEntries(buffer) {
  // Find End of Central Directory (EOCD) signature 0x06054b50
  let eocdOffset = -1;
  for (let i = buffer.length - 22; i >= Math.max(0, buffer.length - 65557); i--) {
    if (buffer.readUInt32LE(i) === 0x06054b50) {
      eocdOffset = i;
      break;
    }
  }
  assert.notEqual(eocdOffset, -1, "Invalid ZIP archive: EOCD header not found");

  const entryCount = buffer.readUInt16LE(eocdOffset + 10);
  const centralDirOffset = buffer.readUInt32LE(eocdOffset + 16);

  const entries = new Map();
  let offset = centralDirOffset;

  for (let i = 0; i < entryCount; i++) {
    assert.equal(buffer.readUInt32LE(offset), 0x02014b50, "Invalid central directory signature");
    const method = buffer.readUInt16LE(offset + 10);
    const compressedSize = buffer.readUInt32LE(offset + 20);
    const nameLen = buffer.readUInt16LE(offset + 28);
    const extraLen = buffer.readUInt16LE(offset + 30);
    const commentLen = buffer.readUInt16LE(offset + 32);
    const localHeaderOffset = buffer.readUInt32LE(offset + 42);
    const name = buffer.subarray(offset + 46, offset + 46 + nameLen).toString("utf8");

    assert.equal(buffer.readUInt32LE(localHeaderOffset), 0x04034b50, `Invalid local header for ${name}`);
    const localNameLen = buffer.readUInt16LE(localHeaderOffset + 26);
    const localExtraLen = buffer.readUInt16LE(localHeaderOffset + 28);
    const dataStart = localHeaderOffset + 30 + localNameLen + localExtraLen;
    const raw = buffer.subarray(dataStart, dataStart + compressedSize);
    const content = method === 0 ? raw : method === 8 ? zlib.inflateRawSync(raw) : null;
    assert.notEqual(content, null, `Unsupported compression method ${method} for ${name}`);

    entries.set(name, content);
    offset += 46 + nameLen + extraLen + commentLen;
  }

  return entries;
}

test("built .mcpack archive has valid manifest.json at root, pinned stable APIs, pack_icon.png, and scripts/main.js", () => {
  assert.equal(fs.existsSync(mcpackPath), true, `Expected built .mcpack at ${mcpackPath}`);

  const entries = readZipEntries(fs.readFileSync(mcpackPath));
  const names = [...entries.keys()];

  // Ensure POSIX forward slashes only (no Windows backslashes in zip paths)
  for (const name of names) {
    assert.equal(name.includes("\\"), false, `Zip entry must use POSIX slashes: ${name}`);
  }

  assert.equal(entries.has("manifest.json"), true, "manifest.json must be at archive root");
  assert.equal(entries.has("scripts/main.js"), true, "scripts/main.js must be present");
  assert.equal(entries.has("scripts/policy.js"), true, "scripts/policy.js must be present");
  assert.equal(entries.has("scripts/nofall.js"), true, "scripts/nofall.js must be present");
  assert.equal(entries.has("scripts/killaura.js"), true, "scripts/killaura.js must be present");
  assert.equal(entries.has("scripts/glide.js"), true, "scripts/glide.js must be present");
  assert.equal(entries.has("scripts/elytra-boost.js"), true);
  assert.equal(entries.has("scripts/menu.js"), true, "scripts/menu.js must be present");
  assert.equal(entries.has("pack_icon.png"), true, "pack_icon.png must be present");

  const png = entries.get("pack_icon.png");
  assert.deepEqual([...png.subarray(0, 8)], [137, 80, 78, 71, 13, 10, 26, 10], "pack_icon.png must be valid PNG");

  const manifest = JSON.parse(entries.get("manifest.json").toString("utf8"));
  assert.equal(manifest.format_version, 2);
  assert.deepEqual(manifest.header.version, [1, 1, 0]);
  assert.deepEqual(manifest.header.min_engine_version, [1, 26, 60]);
  assert.match(manifest.header.uuid, /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/);

  const scriptMod = manifest.modules.find((m) => m.type === "script");
  assert.ok(scriptMod, "Script module must exist in manifest");
  assert.equal(scriptMod.entry, "scripts/main.js");
  assert.deepEqual(scriptMod.version, manifest.header.version);
  assert.equal(scriptMod.language, "javascript");

  const serverDep = manifest.dependencies.find((d) => d.module_name === "@minecraft/server");
  const uiDep = manifest.dependencies.find((d) => d.module_name === "@minecraft/server-ui");
  assert.equal(serverDep?.version, "2.11.0");
  assert.equal(uiDep?.version, "2.3.0");

  // Confirm zero beta dependencies
  for (const dep of manifest.dependencies) {
    assert.equal(String(dep.version).includes("beta"), false, `No beta dependencies allowed: ${dep.version}`);
  }
});

test("build-mcpack.mjs produces byte-for-byte reproducible .mcpack archives", async () => {
  const crypto = await import("node:crypto");
  const { execFileSync } = await import("node:child_process");

  const firstHash = crypto.createHash("sha256").update(fs.readFileSync(mcpackPath)).digest("hex");
  execFileSync(process.execPath, [path.join(packRoot, "scripts", "build-mcpack.mjs")], {
    cwd: packRoot,
    stdio: "pipe",
  });
  const secondHash = crypto.createHash("sha256").update(fs.readFileSync(mcpackPath)).digest("hex");
  assert.equal(secondHash, firstHash);
});
