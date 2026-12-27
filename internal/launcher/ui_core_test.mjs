import assert from "node:assert/strict";
import { readdir } from "node:fs/promises";
import { test } from "node:test";
import "./web/core.js";

const core = globalThis;
const norm = (v) => JSON.parse(JSON.stringify(v));

test("Quick Play uses the selected open Realm or the first available Realm", () => {
  const closed = { id: 1, name: "Closed Realm", state: "CLOSED" };
  const first = { id: 2, name: "First Realm", state: "OPEN" };
  const second = { id: 3, name: "Second Realm", state: "OPEN" };
  const expired = { id: 4, name: "Expired Realm", expired: true };
  const items = [closed, first, second, expired];
  assert.equal(core.quickPlayRealm({ items, active_id: 3 }), second);
  assert.equal(core.quickPlayRealm({ items, active_id: 1 }), first);
  assert.equal(core.quickPlayRealm({ items, active_id: 4 }), first);
  assert.equal(core.quickPlayRealm({ items: [second], active_id: 0 }), second);
  assert.equal(core.quickPlayRealm({ items: [closed, expired], active_id: 1 }), undefined);
  assert.equal(core.quickPlayRealm({ items: [] }), undefined);
});

test("riskBadges assigns experimental, unit-tested, and rubber-band badges accurately", () => {
  const flyBadges = core.riskBadges("fly").map((b) => b.id);
  assert.deepEqual(norm(flyBadges.sort()), ["experimental", "rubber-band", "unit-tested"]);

  const kaBadges = core.riskBadges("killaura").map((b) => b.id);
  assert.deepEqual(norm(kaBadges), ["unit-tested"]);

  const safeWalkBadges = core.riskBadges("safewalk").map((b) => b.id);
  assert.deepEqual(norm(safeWalkBadges.sort()), ["rubber-band", "unit-tested"]);

  for (const verified of ["esp", "tracers", "nametags", "fullbright", "radar"]) {
    assert.deepEqual(norm(core.riskBadges(verified)), [], `${verified} should have no risk badges`);
  }
});

test("category helpers, search matching, and category counts", () => {
  const hacks = [
    {
      hack_id: "killaura",
      name: "KillAura",
      category: "Hacks · Combat",
      description: "Attacks nearby mobs.",
      command: ".t killaura",
      state: "On",
      controls: [{ id: "range", name: "Range", type: "float", value: "3.6", min: 1, max: 6 }],
    },
    {
      hack_id: "esp",
      name: "ESP",
      category: "Hacks · Render",
      description: "Boxes around entities.",
      command: ".t esp",
      state: "Off",
      controls: [{ id: "walls", name: "Through walls", type: "bool", value: "true" }],
    },
    {
      hack_id: "fullbright",
      name: "Fullbright",
      category: "Hacks · Render",
      description: "Night vision.",
      command: ".t fullbright",
      state: "On",
      controls: [],
    },
  ];

  assert.equal(core.categoryOf(hacks[0]), "Combat");

  assert.equal(core.moduleMatches(hacks[0], "range"), true);
  assert.equal(core.moduleMatches(hacks[1], "range"), false);
  assert.equal(core.moduleMatches(hacks[1], "walls"), true);
  assert.equal(core.moduleMatches(hacks[0], ".t killaura"), false, "nobody types these");

  const counts = core.categoryCounts(hacks);
  assert.deepEqual(norm(counts.Combat), { on: 1, total: 1 });
  assert.deepEqual(norm(counts.Render), { on: 1, total: 2 });
});

test("presetDiff computes turnOn and turnOff using LoadPreset semantics", () => {
  const hacks = [
    { hack_id: "killaura", name: "KillAura", state: "On" },
    { hack_id: "esp", name: "ESP", state: "Off" },
    { hack_id: "fly", name: "Fly", state: "Off" },
  ];
  const diff = core.presetDiff({ name: "mining", enabled: ["esp", "fly"] }, hacks);
  assert.deepEqual([...diff.turnOn], ["ESP", "Fly"]);
  assert.deepEqual([...diff.turnOff], ["KillAura"]);
});

test("bindConflict and groupBinds", () => {
  const keys = { F: "fly", R: "killaura", G: ".xray outline", X: "fly" };
  assert.equal(core.bindConflict(keys, "f", "esp"), "fly");
  assert.equal(core.bindConflict(keys, "F", "fly"), null);
  assert.equal(core.bindConflict(keys, "Z", "esp"), null);

  const hacks = [
    { hack_id: "fly", name: "Fly" },
    { hack_id: "killaura", name: "KillAura" },
  ];
  const grouped = core.groupBinds(keys, hacks);
  assert.equal(grouped[0].action, "fly");
  assert.deepEqual([...grouped[0].keys], ["F", "X"]);
  assert.equal(grouped[1].action, "killaura");
  assert.equal(grouped[2].action, ".xray outline");
  assert.equal(grouped[2].isModule, false);
});

test("paletteMatches ranks names before keywords", () => {
  const items = [
    { label: "Toggle Xray", keywords: "xray" },
    { label: "Fly", keywords: "fly" },
    { label: "FastMine", keywords: "fastmine" },
    { label: "Go to Macros", keywords: "macros" },
  ];
  const ranked = core.paletteMatches("f", items);
  assert.equal(ranked[0].label, "Fly");
  assert.equal(core.paletteMatches("", items).length, 4);
});

test("log filtering, formatting, uptime, and reconnectSummary", () => {
  const entries = [
    { time: "2026-11-24T10:00:01Z", level: "DEBUG", message: "tick" },
    { time: "2026-11-24T10:00:02Z", level: "INFO", message: "player joined", attrs: { player: "Steve" } },
    { time: "2026-11-24T10:00:03Z", level: "ERROR", message: "dial timeout" },
  ];
  assert.equal(core.levelClass("warn"), "log-lvl-WARN");
  const filtered = core.filterLogs(entries, "INFO", "steve");
  assert.equal(filtered.length, 1);
  assert.equal(filtered[0].message, "player joined");
  const local = new Date(entries[1].time).toTimeString().slice(0, 8); // this PC's clock, like chat
  assert.ok(core.formatLogLine(entries[1]).includes(`[${local}] INFO player joined player=Steve`));
  assert.equal(core.formatLogLine({ level: "INFO", message: "no time" }), "INFO no time");
  assert.equal(core.lastLines(entries, 2).split("\n").length, 2);

  assert.equal(core.formatUptime(65), "1:05");
  assert.equal(core.formatUptime(3665), "1:01:05");
  assert.equal(core.reconnectSummary({ recent_reconnects: 0 }), "");
  assert.equal(
    core.reconnectSummary({ recent_reconnects: 1, reconnect_limit: 3, reconnect_window_seconds: 120 }),
    "Reconnect attempts 1/3 in 2 min"
  );
});

test("pipelineSteps and playButtonState transitions", () => {
  const offlineSteps = core.pipelineSteps(null);
  assert.equal(offlineSteps.length, 4);
  assert.ok(offlineSteps.every((s) => s.state === "err"));

  const degradedHealth = {
    active_sessions: 0,
    upstream_state: "idle",
    bridge: { status: "degraded", detail: "UDP relay missing" },
    checks: [
      { id: "proxy", label: "Local proxy", state: "ready", detail: "Listening." },
      { id: "adb", label: "MuMu device", state: "ready", detail: "Connected." },
      { id: "tcp", label: "TCP signaling", state: "ready", detail: "Mapped." },
      { id: "udp", label: "UDP gameplay", state: "problem", detail: "Relay missing." },
      { id: "signin", label: "Microsoft sign-in", state: "unknown", detail: "Pending." },
      { id: "upstream", label: "Realm connection", state: "unknown", detail: "Awaiting join." },
    ],
  };
  const steps = core.pipelineSteps(degradedHealth);
  assert.deepEqual(
    norm(steps.map((s) => [s.id, s.state])),
    [["mumu", "ok"], ["bridge", "err"], ["proxy", "warn"], ["realm", "warn"]]
  );

  const realm = { id: 1, name: "Example", state: "OPEN", expired: false };
  assert.equal(core.playButtonState({ health: null, realm }).label, "Proxy offline");
  assert.equal(core.playButtonState({ health: degradedHealth, realm }).label, "Reconnect MuMu");
  assert.equal(core.playButtonState({ health: degradedHealth, realm, busy: true, action: "repair" }).label, "Reconnecting MuMu…");

  const healthyIdle = {
    active_sessions: 0,
    upstream_state: "idle",
    bridge: { status: "healthy" },
    checks: [{ id: "proxy", state: "ready" }, { id: "adb", state: "ready" }, { id: "tcp", state: "ready" }, { id: "udp", state: "ready" }, { id: "upstream", state: "unknown" }],
  };
  assert.equal(core.playButtonState({ health: healthyIdle, realm }).label, "Play Example");
  assert.equal(core.playButtonState({ health: healthyIdle, realm, busy: true, action: "play" }).label, "Joining…");
  assert.equal(core.playButtonState({ health: healthyIdle, realm, busy: true, action: "open" }).label, "Opening Minecraft…");
  assert.equal(core.playButtonState({ health: { ...degradedHealth, active_sessions: 1 }, realm }).disabled, true);
  assert.equal(core.playButtonState({ health: { ...healthyIdle, upstream_state: "connecting" }, realm }).label, "Joining…");
  assert.equal(core.playButtonState({ health: { ...healthyIdle, active_sessions: 1, upstream_state: "connected" }, realm }).label, "In game");
  assert.equal(core.playButtonState({ health: healthyIdle, realm: { ...realm, state: "CLOSED" } }).label, "Realm closed");
});

test("map math: screen/world conversions, nether/overworld, facingVector, and hitTest", () => {
  const center = { x: 100, z: -50 };
  const s = core.worldToScreen(110, -40, center, 2, 512);
  assert.deepEqual(norm(s), { px: 276, py: 276 });
  const w = core.screenToWorld(s.px, s.py, center, 2, 512);
  assert.deepEqual(norm(w), { wx: 110, wz: -40 });

  assert.deepEqual(norm(core.toNether(80, -16)), { x: 10, z: -2 });
  assert.deepEqual(norm(core.toOverworld(10, -2)), { x: 80, z: -16 });

  const south = core.facingVector(0);
  assert.ok(Math.abs(south.dx) < 1e-6 && Math.abs(south.dz - 1) < 1e-6);
  const west = core.facingVector(90);
  assert.ok(Math.abs(west.dx + 1) < 1e-6 && Math.abs(west.dz) < 1e-6);

  const hit = core.hitTest([{ id: "a", px: 100, py: 100 }, { id: "b", px: 104, py: 100 }], 103, 100, 8);
  assert.equal(hit.id, "b");
  assert.equal(core.hitTest([{ id: "a", px: 100, py: 100 }], 120, 120, 8), null);
});

test("session readout distinguishes the first second, idle proxy, and unavailable metrics", () => {
  assert.deepEqual(core.sessionReadout({ active_sessions: 1, player: "José", ping_ms: 0, session_seconds: 0 }),
    { player: "José", state: "ok", ping: "0 ms", uptime: "0:00" });
  assert.deepEqual(core.sessionReadout({ active_sessions: 0, uptime_seconds: 345 }),
    { player: "Offline", state: "unknown", ping: "—", uptime: "—" });
  assert.equal(core.sessionReadout({ active_sessions: 1, uptime_seconds: 345 }).uptime, "—");
  assert.equal(core.sessionReadout(null).state, "err");
});

test("numeric settings reject blank, fractional integers, and out-of-range input", () => {
  const bounds = { type: "int", min: 1, max: 6 };
  assert.deepEqual(core.numericSetting(bounds, "6"), { value: "6" });
  assert.deepEqual(core.numericSetting(bounds, ""), { error: "Enter a number." });
  assert.deepEqual(core.numericSetting(bounds, "1.5"), { error: "Enter a whole number." });
  assert.deepEqual(core.numericSetting(bounds, "7"), { error: "Use 1 to 6." });
});

test("setting writes are serialized and failed saves leave the last accepted value", async () => {
  const sent = [];
  let settle;
  const writer = core.settingWriter("2", (value) => {
    sent.push(value);
    return new Promise((resolve, reject) => { settle = value === "1" ? reject : resolve; });
  });
  const first = writer.save("3");
  await Promise.resolve();
  const queued = writer.save("1");
  assert.deepEqual(sent, ["3"]);
  settle();
  assert.equal(await first, "3");
  await Promise.resolve();
  assert.deepEqual(sent, ["3", "1"]);
  settle(new Error("invalid setting"));
  await assert.rejects(queued, /invalid setting/);
  assert.equal(writer.value(), "3");
});

test("map breadcrumbs reset on target, dimension, or session change and stay bounded", () => {
  const sample = (target_id, x, dimension = 0, has_position = true) => ({ target_id, player: { x, z: 0, dimension, has_position } });
  let trail = core.sampleBreadcrumbs(null, sample("a", 0), 2);
  trail = core.sampleBreadcrumbs(trail, sample("a", 1), 2);
  assert.equal(trail.points.length, 1);
  for (const x of [2, 4]) trail = core.sampleBreadcrumbs(trail, sample("a", x), 2);
  assert.deepEqual(trail.points.map((point) => point.x), [2, 4]);
  assert.equal(core.sampleBreadcrumbs(trail, sample("a", 9, 1), 2).points.length, 1);
  assert.equal(core.sampleBreadcrumbs(trail, sample("b", 9), 2).points.length, 1);
  assert.equal(core.sampleBreadcrumbs(trail, sample("a", 4, 0, false), 2), null);
});

test("clampMarkerToEdge and formatMapDistance clamp off-screen markers accurately", () => {
  const inside = core.clampMarkerToEdge(120, 300, 512, 22);
  assert.deepEqual(norm(inside), { clamped: false, px: 120, py: 300, angle: 0, edge: null });

  const right = core.clampMarkerToEdge(900, 256, 512, 22);
  assert.equal(right.clamped, true);
  assert.equal(right.edge, "right");
  assert.equal(right.px, 490);
  assert.equal(right.py, 256);
  assert.ok(Math.abs(right.angle) < 1e-6);

  const topLeft = core.clampMarkerToEdge(-744, -244, 512, 22);
  assert.equal(topLeft.clamped, true);
  assert.equal(topLeft.edge, "left");
  assert.equal(topLeft.px, 22);
  assert.ok(topLeft.py > 22 && topLeft.py < 256);

  const bottom = core.clampMarkerToEdge(256, 1256, 512, 22);
  assert.equal(bottom.clamped, true);
  assert.equal(bottom.edge, "bottom");
  assert.equal(bottom.px, 256);
  assert.equal(bottom.py, 490);
  assert.ok(Math.abs(bottom.angle - Math.PI / 2) < 1e-6);

  assert.equal(core.formatMapDistance(100, 0, 100, 420), "420m");
  assert.equal(core.formatMapDistance(1800, 0, 0, 0), "1.8km");
});

test("pinnedModules, activeModules, dimensionBadge, and starterPins helpers", () => {
  const hacks = [
    { hack_id: "killaura", name: "KillAura", state: "Off" },
    { hack_id: "fullbright", name: "Fullbright", state: "On" },
    { hack_id: "autotunnel", name: "Tunnel", state: "On" },
    { hack_id: "lavaguard", name: "LavaGuard", state: "Off" },
    { hack_id: "fly", name: "Fly", state: "Off" },
  ];

  // pinnedModules: preserves pin order, case-insensitive, deduplicates, ignores unknown
  const pinned = core.pinnedModules(hacks, new Set(["AutoTunnel", "killaura", "KILLAURA", "missing"]));
  assert.deepEqual(pinned.map((m) => m.hack_id), ["autotunnel", "killaura"]);
  assert.deepEqual(core.pinnedModules(null, ["killaura"]), []);
  assert.deepEqual(core.pinnedModules(hacks, null), []);

  // activeModules: returns only On modules
  assert.deepEqual(core.activeModules(hacks).map((m) => m.hack_id), ["fullbright", "autotunnel"]);
  assert.deepEqual(core.activeModules(undefined), []);

  // dimensionBadge: Overworld / Nether / End
  assert.equal(core.dimensionBadge(0).id, "overworld");
  assert.equal(core.dimensionBadge(0).label, "Overworld");
  assert.equal(core.dimensionBadge(1).id, "nether");
  assert.equal(core.dimensionBadge(1).label, "Nether");
  assert.equal(core.dimensionBadge(2).id, "end");
  assert.equal(core.dimensionBadge(2).label, "End");
  assert.equal(core.dimensionBadge("nether").id, "nether");

  // starterPins: default priority order filtered to available hacks
  assert.deepEqual(
    core.starterPins(hacks).map((m) => m.hack_id),
    ["lavaguard", "fullbright", "killaura"]
  );
  assert.deepEqual(
    core.starterPins(hacks, ["fly", "fullbright", "nope"]).map((m) => m.hack_id),
    ["fly", "fullbright"]
  );
  assert.deepEqual(core.starterPins([], undefined), []);
});

test("connSummary stays quiet when healthy and names the failing step otherwise", () => {
  const healthy = {
    active_sessions: 1, upstream_state: "connected", player: "Steve", ping_ms: 12, session_seconds: 75,
    checks: [{ id: "adb", label: "MuMu device", state: "ready" }, { id: "udp", label: "UDP gameplay", state: "ready" }],
  };
  assert.deepEqual(norm(core.connSummary(healthy)), { state: "ok", text: "Steve, 12 ms, 1:15" });
  assert.deepEqual(norm(core.connSummary(null)), { state: "err", text: "Proxy offline" });
  assert.equal(core.connSummary(healthy, { stale: true }).state, "err");
  const broken = { active_sessions: 0, upstream_state: "idle", checks: [
    { id: "udp", label: "UDP gameplay", state: "problem" },
    { id: "upstream", label: "Realm connection", state: "unknown" },
  ] };
  assert.deepEqual(norm(core.connSummary(broken)), { state: "err", text: "UDP gameplay: problem" });
  const idle = { active_sessions: 0, upstream_state: "idle", checks: [
    { id: "adb", label: "MuMu device", state: "ready" },
    { id: "signin", label: "Microsoft sign-in", state: "unknown" },
  ] };
  assert.deepEqual(norm(core.connSummary(idle)), { state: "ok", text: "Ready, not in game" });
  assert.equal(core.connSummary({ upstream_state: "reconnecting", checks: [] }).text, "Reconnecting…");
});

test("failingChecks ignores ready and disabled checks", () => {
  const checks = [
    { id: "a", state: "ready" }, { id: "b", state: "disabled" }, { id: "c", state: "problem" }, { id: "d", state: "unknown" },
  ];
  assert.deepEqual(core.failingChecks({ checks }).map((c) => c.id), ["c", "d"]);
  assert.deepEqual(core.failingChecks(undefined), []);
});

test("riskLevel collapses badges into one marker", () => {
  assert.equal(core.riskLevel("fly").level, "risk");
  assert.equal(core.riskLevel("fly").label, "Experimental");
  assert.equal(core.riskLevel("fly").title, "Experimental: it may misbehave. Not proven in a live game yet. The server may pull you back.");
  assert.equal(core.riskLevel("safewalk").label, "Rubber-band");
  assert.equal(core.riskLevel("killaura").level, "untested");
  assert.equal(core.riskLevel("esp"), null);
  assert.equal(core.riskLevel(""), null);
});

test("compass, vitalLevel and itemLabel", () => {
  assert.equal(core.compass(0), "S");
  assert.equal(core.compass(90), "W");
  assert.equal(core.compass(180), "N");
  assert.equal(core.compass(-180), "N");
  assert.equal(core.compass(-90), "E");
  assert.equal(core.compass(-45), "SE");
  assert.equal(core.compass(Number.NaN), "");
  assert.equal(core.vitalLevel(4), "low");
  assert.equal(core.vitalLevel(10), "mid");
  assert.equal(core.vitalLevel(20), "");
  assert.equal(core.vitalLevel("x"), "");
  assert.equal(core.itemLabel("minecraft:diamond_pickaxe"), "diamond pickaxe");
});

test("feedParts takes a speaker, not a numbered thing", () => {
  assert.deepEqual(core.feedParts("AutoTotem: totem in off hand"), { source: "AutoTotem", text: "totem in off hand" });
  assert.deepEqual(core.feedParts("Area corner 1: 5 64 5"), { source: "", text: "Area corner 1: 5 64 5" });
  assert.deepEqual(core.feedParts(""), { source: "", text: "" });
});

test("feedLevel flags messages a player must not miss", () => {
  assert.equal(core.feedLevel("AutoLeave: health is low (3.6). Heal up; it leaves if health drops further."), "warn");
  assert.equal(core.feedLevel("KillAura error: write packet: use of closed network connection"), "err");
  assert.equal(core.feedLevel("Miner: stuck, retreating"), "warn");
  assert.equal(core.feedLevel("Freecam ON"), "");
  assert.equal(core.feedLevel("Surface: not started, need a usable pickaxe on the hotbar"), "warn", "a start that did not happen");
  assert.equal(core.feedLevel("Pos: 200, 69, 200 (OW · E) · Last death: 0, -59, 0 (OW)"), "", "where you last died is a place, not news");
  assert.equal(core.feedLevel("Death at 1 2 3"), "err");
  assert.equal(core.feedLevel(""), "");
});

test("singleMatch only returns a module when exactly one toggleable module matches", () => {
  const mods = [
    { hack_id: "killaura", name: "KillAura", state: "On", controls: [{ id: "range", name: "Range" }] },
    { hack_id: "triggerbot", name: "TriggerBot", state: "Off", controls: [{ id: "range", name: "Range" }] },
    { hack_id: "treechop", name: "TreeChop", state: "Off" },
    { hack_id: "broken", name: "Broken", state: "Unavailable" },
  ];
  assert.equal(core.singleMatch(mods, "treechop").hack_id, "treechop");
  assert.equal(core.singleMatch(mods, "range"), null);
  assert.equal(core.singleMatch(mods, "broken"), null);
  assert.equal(core.singleMatch(mods, ""), null);
});

test("quickChips keeps pinned switches in place, then lists anything else that is on", () => {
  const hacks = [
    { hack_id: "esp", state: "On" }, { hack_id: "fly", state: "Off" }, { hack_id: "killaura", state: "On" }, { hack_id: "tracers", state: "Off" },
  ];
  assert.deepEqual(core.quickChips(hacks, ["tracers", "killaura", "nope"]).map((m) => m.hack_id), ["tracers", "killaura", "esp"]);
  const flipped = hacks.map((m) => ({ ...m, state: m.state === "On" ? "Off" : "On" }));
  assert.deepEqual(core.quickChips(flipped, ["tracers", "killaura"]).slice(0, 2).map((m) => m.hack_id), ["tracers", "killaura"], "toggling must not move a pinned switch");
  assert.deepEqual(core.quickChips([], ["x"]), []);
  assert.deepEqual(core.quickChips(hacks, null).map((m) => m.hack_id), ["esp", "killaura"]);
});

test("jobStatus reads each job's live line and stays empty when there is none", () => {
  const live = { miner: "Mining 3 of 14 ", placer: "Row 2", moving: "to 10 64 5", jobs: ["miner"] };
  assert.equal(core.jobStatus("miner", live), "Mining 3 of 14");
  assert.equal(core.jobStatus("place", live), "Row 2");
  assert.equal(core.jobStatus("move", live), "to 10 64 5");
  assert.equal(core.jobStatus("tunnel", live), "");
  assert.equal(core.jobStatus("vein", live), "");
  assert.equal(core.jobStatus("miner", null), "");
  assert.equal(core.jobStatus("tunnel", { tunnel3x3: "Row 4 of 20" }), "Row 4 of 20", "the 3×3 tunnel reports in its own field");
});

test("normalizeLayout repairs saved layouts and keeps three distinct views", () => {
  assert.deepEqual(norm(core.normalizeLayout(null)), { count: 2, views: ["home", "modules", "map"], sizes: [1, 1, 1], focus: 0 });
  const fixed = core.normalizeLayout({ count: 9, views: ["modules", "modules", "bogus", "jobs"], sizes: [0, -1, 99], focus: 7 });
  assert.equal(fixed.count, 2);
  assert.deepEqual(norm(fixed.views), ["modules", "jobs", "home"]);
  assert.deepEqual(norm(fixed.sizes), [1, 1, 5]);
  assert.equal(fixed.focus, 0);
  assert.equal(core.normalizeLayout({ count: 1 }).focus, 0);
  assert.equal(core.normalizeLayout({ count: 3, focus: 2 }).focus, 2);
});

test("saved layouts from before the overhaul migrate to the new view names", () => {
  const old = core.normalizeLayout({ count: 3, views: ["play", "autobuild", "more"], focus: 1 });
  assert.deepEqual(norm(old.views), ["home", "jobs", "system"]);
  assert.equal(old.focus, 1);
  assert.deepEqual(norm(core.normalizeLayout({ views: ["mods", "modules", "map"] }).views), ["modules", "map", "home"], "an old and new name for one view collapse to one");
  assert.equal(core.viewName("mods"), "modules");
  assert.equal(core.viewName("map"), "map");
  assert.equal(core.openView(core.normalizeLayout(null), "more", 1400).views[0], "system");
});

test("placeView swaps instead of showing a view twice", () => {
  const base = core.normalizeLayout({ count: 2, views: ["map", "modules", "home"], focus: 0 });
  const swapped = core.placeView(base, 0, "modules");
  assert.deepEqual(norm(swapped.views), ["modules", "map", "home"]);
  assert.equal(swapped.focus, 0);
  const fresh = core.placeView(base, 1, "jobs");
  assert.deepEqual(norm(fresh.views), ["map", "jobs", "home"]);
  assert.deepEqual(norm(core.placeView(base, 0, "nope").views), ["map", "modules", "home"]);
  assert.deepEqual(norm(base.views), ["map", "modules", "home"], "input is not mutated");
});

test("openView focuses a visible view, else loads it into the focused pane", () => {
  const base = core.normalizeLayout({ count: 2, views: ["map", "modules", "home"], focus: 1 });
  const focusMap = core.openView(base, "map", 1400);
  assert.deepEqual(norm(focusMap.views), ["map", "modules", "home"]);
  assert.equal(focusMap.focus, 0);
  const load = core.openView(base, "jobs", 1400);
  assert.deepEqual(norm(load.views), ["map", "jobs", "home"]);
  assert.equal(load.focus, 1);
  // "home" sits in hidden slot 2: it swaps into the focused pane.
  assert.deepEqual(norm(core.openView(base, "home", 1400).views), ["map", "home", "modules"]);
  // Narrow: only the focused pane is visible, so "map" is loaded there.
  const narrow = core.openView(base, "map", 600);
  assert.equal(narrow.views[narrow.focus], "map");
  assert.deepEqual(norm(core.visibleSlots(base, 600)), [1]);
  assert.deepEqual(norm(core.visibleSlots(core.setPaneCount(base, 3), 1400)), [0, 1, 2]);
});

test("runningJobs keeps JOBS order and never hides an unknown running id", () => {
  assert.deepEqual(core.runningJobs({ running_jobs: ["cut", "miner", "vein"] }).map((j) => j.id), ["miner", "cut", "vein"]);
  const unknown = core.runningJobs({ running_jobs: ["miner", "laser"] });
  assert.deepEqual(unknown.map((j) => j.id), ["miner", "laser"]);
  assert.equal(unknown[1].stop, "", "unknown jobs have no Stop command");
  assert.deepEqual(core.runningJobs(null), []);
  assert.deepEqual(core.runningJobs({ running_jobs: "miner" }), []);
  for (const j of core.JOBS) assert.match(j.stop, /^\.[a-z]+ /, j.id + " has a stop command");
});

test("homeJobs lists pins in a fixed order, then whatever else is running, each job once", () => {
  const list = (pins, ids) => norm(core.homeJobs(pins, { running_jobs: ids }).map((j) => [j.id, j.running]));
  assert.deepEqual(list(["tunnel", "vein", "nope", "tunnel", "cut"], ["cut"]), [["tunnel", false], ["cut", true]]);
  assert.deepEqual(list(["tunnel", "miner"], ["vein", "miner"]), [["tunnel", false], ["miner", true], ["vein", true]], "starting a pinned job does not move it");
  assert.deepEqual(list([], ["miner"]), [["miner", true]], "a running job shows even when nothing is pinned");
  assert.deepEqual(list([], ["newjob"]), [["newjob", true]], "a job this page does not know is not hidden");
  assert.deepEqual(list([], []), []);
  assert.deepEqual(norm(core.homeJobs(null, null).map((j) => j.id)), norm(core.DEFAULT_JOB_PINS));
  assert.ok(!core.DEFAULT_JOB_PINS.includes("cut"), "Packet Cut is unpinned by default");
  assert.ok(core.homeJobs(["miner"], { running_jobs: ["newjob"] }).every((j) => j.icon && j.label));
});

test("checkRows shows every check, or only the ones that need attention", () => {
  const health = { checks: [
    { label: "Local proxy", state: "ready", detail: "Listening." },
    { label: "MuMu device", state: "problem", detail: "MuMu is closed." },
    { label: "TCP signaling", state: "checking" },
    { label: "Realm connection", state: "unknown", detail: "Join the Realm." },
    { label: "UDP gameplay", state: "disabled", detail: "No device." },
  ] };
  assert.deepEqual(norm(core.checkRows(health).map((c) => [c.state, c.note])),
    [["ok", ""], ["err", "problem"], ["warn", "checking"], ["off", "not checked yet"], ["off", "off"]]);
  const faults = core.checkRows(health, true);
  assert.deepEqual(norm(faults.map((c) => c.label)), ["MuMu device", "TCP signaling"], "a check nobody could run yet is not a fault");
  assert.equal(faults[0].detail, "MuMu is closed.");
  assert.equal(faults[1].detail, "");
  assert.deepEqual(norm(core.checkRows(null, true)), []);
  assert.deepEqual(norm(core.checkRows({ bridge: { status: "offline" } }, true).map((c) => c.label)), ["MuMu device"], "older proxies without checks still name the fault");
});

test("every module tile has an icon and something short to say", () => {
  const { icon, hint, name } = core.moduleLook({ hack_id: "killaura", name: "KillAura", description: "Automatically attacks nearby living entities." });
  assert.deepEqual([icon, hint, name], ["sword", "Hits what is near", "KillAura"]);
  assert.equal(core.moduleLook({ id: "xray", name: "X-ray" }).name, "X-ray");
  const fresh = core.moduleLook({ hack_id: "brandnew", name: "BrandNew", category: "Hacks · Combat", description: "Does a thing." });
  assert.deepEqual(norm(fresh), { icon: "sword", hint: "Does a thing.", name: "BrandNew" }, "a module added later falls back to its category and description");
  assert.deepEqual(norm(core.moduleLook(undefined)), { icon: "cube", hint: "", name: "" });
  for (const [id, [, words]] of Object.entries(core.MODULE_LOOK)) assert.ok(words.length <= 20, `${id}: "${words}" does not fit a narrow tile`);
  assert.ok(core.moduleMatches({ hack_id: "killaura", name: "KillAura", category: "Hacks · Combat" }, "what is near"), "search finds the words shown on the tile");
});

test("every icon the UI names exists as a file", async () => {
  const files = new Set((await readdir(new URL("./web/img/", import.meta.url))).filter((f) => f.startsWith("ic-")).map((f) => f.slice(3, -4)));
  const used = [...Object.values(core.MODULE_LOOK).map((l) => l[0]), ...core.JOBS.map((j) => j.icon), core.moduleLook({ category: "Render" }).icon, core.moduleLook({ category: "Player" }).icon, core.moduleLook({ category: "Movement" }).icon,
    ...core.checkRows({ checks: ["ready", "problem", "checking", "disabled", "unknown"].map((state) => ({ state })) }).map((c) => c.icon)];
  assert.deepEqual(used.filter((i) => !files.has(i)), []);
});

test("feedParts splits off who is speaking, and leaves other lines whole", () => {
  assert.deepEqual(norm(core.feedParts("Diamond Miner: plugged lava at 1 2 3")), { source: "Diamond Miner", text: "plugged lava at 1 2 3" });
  assert.deepEqual(norm(core.feedParts("Packet cut armed")), { source: "", text: "Packet cut armed" });
  assert.deepEqual(norm(core.feedParts("> .wp add home: base")), { source: "", text: "> .wp add home: base" });
  assert.deepEqual(norm(core.feedParts("saved to file: x")), { source: "", text: "saved to file: x" }, "only a name at the start counts");
  assert.deepEqual(norm(core.feedParts(undefined)), { source: "", text: "" });
});

test("chatLine names friends and marks muted players", () => {
  assert.deepEqual(norm(core.chatLine({ sender: "Ann", friend: true, message: "hi", time: "t" })), { who: "Ann (friend)", text: "hi", time: "t" });
  assert.deepEqual(norm(core.chatLine({ sender: "Bob", muted: true, message: "x" })), { who: "Bob", text: "[muted] x" });
  assert.deepEqual(norm(core.chatLine({ message: "Ann joined" })), { who: "", text: "Ann joined" });
});

test("moduleKind separates job rows, switches, add-ons and info rows", () => {
  assert.equal(core.moduleKind({ hack_id: "diamondminer" }), "job");
  assert.equal(core.moduleKind({ hack_id: "surface" }), "job");
  assert.equal(core.moduleKind({ hack_id: "veinminer" }), "switch", "VeinMiner stays a toggle");
  assert.equal(core.moduleKind({ hack_id: "treechop" }), "switch");
  assert.equal(core.moduleKind({ id: "xray", state: "Off (All ores, Outline)" }), "switch");
  assert.equal(core.moduleKind({ id: "waypoints", state: "Ready" }), "info");
  assert.equal(core.moduleKind({ id: "addon_glide", category: "Realm Add-on" }), "addon");
  assert.equal(core.jobForModule("autobuilder"), "build");
  assert.equal(core.jobForModule("killaura"), null);
});

test("onCount counts hack modules and world toggles that are on, nothing else", () => {
  const items = [
    { hack_id: "killaura", state: "On" },
    { hack_id: "fly", state: "Off" },
    { hack_id: "diamondminer", state: "On" },
    { id: "xray", state: "On (All ores, Outline)" },
    { id: "coordinates", state: "World default (On)" },
    { id: "daylight", state: "Off" },
    { id: "waypoints", state: "Active: home" },
    { id: "addon_nofall", category: "Realm Add-on", state: "Pack controlled" },
  ];
  assert.equal(core.onCount(items), 3);
  assert.equal(core.onCount(null), 0);
});

test("unreadCount, gotoCommand and cornerCommand", () => {
  assert.equal(core.unreadCount(10, 7), 3);
  assert.equal(core.unreadCount(5, 9), 0, "a restarted proxy resets counters: never negative");
  assert.equal(core.unreadCount(undefined, 2), 0);
  assert.equal(core.gotoCommand("10", "", "-5", 70.6), ".goto 10 70 -5");
  assert.equal(core.gotoCommand(1.9, 64, 2.2), ".goto 1 64 2");
  assert.equal(core.gotoCommand(1, 2, 3), ".goto 1 2 3");
  assert.equal(core.gotoCommand("", 64, 3), "", "X is required");
  assert.equal(core.gotoCommand(1, null, 3), ".goto 1 64 3");
  assert.equal(core.cornerCommand("area1", 1, 2, 3), ".miner area pos1 1 2 3");
  assert.equal(core.cornerCommand("place2", -4.5, 70, 9), ".place pos2 -5 70 9");
  assert.equal(core.cornerCommand("build", 1, 2, 3), "", "AutoBuild anchors are set through the form");
  assert.equal(core.cornerCommand("tunnel3x3", 1, 2, 3), "", "3x3 target coords are filled into the form");
  assert.equal(core.tunnel3x3ToCommand(10, "", -20), ".autotunnel to 10 -20");
  assert.equal(core.tunnel3x3ToCommand(10.7, 65.2, -20.1), ".autotunnel to 10 65 -21");
  assert.equal(core.tunnel3x3ToCommand("", 65, -20), "");
  assert.equal(core.cornerCommand("area1", 1, "", 3), "");
  assert.equal(core.cornerCommand("nope", 1, 2, 3), "");
});

test("setPaneCount and dragSizes stay in bounds", () => {
  const three = core.normalizeLayout({ count: 3, focus: 2 });
  const one = core.setPaneCount(three, 1);
  assert.equal(one.count, 1);
  assert.equal(one.focus, 0);
  assert.equal(core.setPaneCount(three, 4).count, 3);
  assert.deepEqual(norm(core.dragSizes([1, 1, 1], 0, 0.5)), [1.5, 0.5, 1]);
  const r2 = (a) => a.map((n) => Math.round(n * 100) / 100);
  assert.deepEqual(r2(core.dragSizes([1, 1, 1], 0, 5)), [1.6, 0.4, 1]);
  assert.deepEqual(r2(core.dragSizes([1, 1, 1], 1, -5)), [1, 0.4, 1.6]);
  assert.deepEqual(norm(core.dragSizes([1, 1, 1], 0, NaN)), [1, 1, 1]);
});

test("moreSectionsFor shows the whole tab group and falls back to the first tab", () => {
  const groups = [["sec-chat"], ["sec-logs"], ["sec-help", "sec-settings"]];
  assert.deepEqual(norm(core.moreSectionsFor(groups, "sec-logs")), ["sec-logs"]);
  assert.deepEqual(norm(core.moreSectionsFor(groups, "sec-settings")), ["sec-help", "sec-settings"], "/settings opens Help");
  assert.deepEqual(norm(core.moreSectionsFor(groups, "sec-help")), ["sec-help", "sec-settings"]);
  assert.deepEqual(norm(core.moreSectionsFor(groups, "gone")), ["sec-chat"]);
  assert.deepEqual(norm(core.moreSectionsFor([], "sec-chat")), []);
  assert.deepEqual(norm(core.moreSectionsFor(null, "x")), []);
});


test("xrayMode reads what X-ray shows from its settings, and off when it is off", () => {
  const xray = (state, preset, search = "") => ({ id: "xray", state, controls: [{ id: "preset", value: preset }, { id: "search", value: search }] });
  assert.equal(core.xrayMode(xray("Off (Nether)", "nether")), "off");
  for (const p of ["all", "overworld", "nether", "storage", "custom"]) assert.equal(core.xrayMode(xray("On (x)", p)), p);
  assert.equal(core.xrayMode(xray("On (Search: ancient_debris)", "custom", "ancient_debris")), "search");
  assert.equal(core.xrayMode({ id: "xray", state: "On" }), "all", "no settings yet");
  assert.equal(core.xrayMode(undefined), "off");
});

test("optionLabel turns a setting's choices into words", () => {
  assert.deepEqual(["storage", "sprint_jump", "3x3", ""].map(core.optionLabel), ["Storage", "Sprint jump", "3x3", ""]);
  assert.equal(core.optionLabel(undefined), "");
});

test("replyLine is the first thing a command said, short enough for a toast", () => {
  assert.equal(core.replyLine(["[hacks] Fly on"]), "Fly on");
  assert.equal(core.replyLine(["", "Position: 1 2 3\nFacing north", "more"]), "Position: 1 2 3");
  assert.equal(core.replyLine([]), "");
  assert.equal(core.replyLine(undefined), "");
  const long = core.replyLine(["x".repeat(500)]);
  assert.equal(long.length, 160);
  assert.ok(long.endsWith("…"));
});

test("switchedOn lists modules and world tools that are on, marks jobs, and leaves services out", () => {
  const on = core.switchedOn([
    { id: "hack_fly", hack_id: "fly", name: "Fly", state: "On" },
    { id: "hack_esp", hack_id: "esp", name: "ESP", state: "Off" },
    { id: "hack_diamondminer", hack_id: "diamondminer", name: "Diamond Miner", state: "On" },
    { id: "hack_chatlog", hack_id: "chatlog", name: "ChatLog", state: "On", service: true },
    { id: "xray", name: "X-ray", state: "On (Nether)" },
    { id: "hud", name: "HUD", state: "Off" },
    { id: "coordinates", name: "Coordinates", state: "World default" },
    { id: "waypoints", name: "Waypoints", state: "On" },
  ]);
  assert.deepEqual(norm(on), [
    { id: "fly", name: "Fly", job: false }, { id: "diamondminer", name: "Diamond Miner", job: true }, { id: "xray", name: "X-ray", job: false },
  ]);
  assert.deepEqual(norm(core.switchedOn(null)), []);
});

test("worldChoices offers where you are, your Realms and your servers once each", () => {
  const targets = { current: { id: "realm:7", name: "Realm Home" }, items: [{ name: "main", remote_addr: " Play.Example.net:19132 " }, { name: "friends", realm: "Friends" }] };
  assert.deepEqual(norm(core.worldChoices(targets, { items: [{ id: 7, name: "Home" }, { id: 9, name: "Friends" }] })), [
    { id: "realm:7", name: "Home" }, { id: "realm:9", name: "Friends" }, { id: "server:play.example.net:19132", name: "main" },
  ]);
  assert.deepEqual(norm(core.worldChoices({ current: { id: "server:127.0.0.1:19132", name: "" } }, null)), [{ id: "server:127.0.0.1:19132", name: "server:127.0.0.1:19132" }]);
  assert.deepEqual(norm(core.worldChoices(null, null)), []);
});

test("jobStartCommand repeats each job's last settings", () => {
  const hacks = [
    { hack_id: "diamondminer", settings: { areaMode: "side" } },
    { hack_id: "autoplacer", settings: { mode: "hollow" } },
    { hack_id: "autotunnel", settings: { mode: "debris", direction: "north", length: "40" } },
  ];
  assert.equal(core.jobStartCommand("area", hacks), ".miner area start side");
  assert.equal(core.jobStartCommand("place", hacks), ".place start hollow");
  assert.equal(core.jobStartCommand("tunnel", hacks), ".autotunnel start debris 40", "debris mode has no direction");
  assert.equal(
    core.jobStartCommand("tunnel", [{ hack_id: "autotunnel", settings: { mode: "3x3", direction: "ne", length: "120" } }]),
    ".autotunnel start 3x3 ne 120"
  );
  assert.equal(core.jobStartCommand("tunnel", []), ".autotunnel start regular facing 0", "defaults without settings");
  assert.equal(core.jobStartCommand("miner", null), ".miner start");
  assert.equal(core.jobStartCommand("move", hacks), "", "Move has no one-click start");
  assert.equal(core.jobStartCommand("cut", hacks), "");
});

test("jobLogMatch routes proxy messages to the right job log", () => {
  assert.ok(core.jobLogMatch("miner", "[hacks] Diamond Miner on"));
  assert.ok(core.jobLogMatch("area", "Area corner 1: 1 2 3. Set pos2 or tap the opposite corner."));
  assert.ok(!core.jobLogMatch("miner", "Area corner 1: 1 2 3"));
  assert.ok(core.jobLogMatch("place", "Place corner 1: 0 64 0"));
  assert.ok(core.jobLogMatch("tunnel", "Tunnel: stopped (pickaxe worn)"));
  assert.ok(core.jobLogMatch("tunnel", "Tunnel: reached target (10, 20) (5 blocks)"));
  assert.ok(core.jobLogMatch("cut", "Packet cut armed"));
  assert.ok(!core.jobLogMatch("cut", "TreeChop: cutting oak"), "word boundary: 'cutting' is not packet cut");
  assert.ok(!core.jobLogMatch("build", "anything"), "AutoBuild keeps its own activity list");
  assert.ok(!core.jobLogMatch("nope", "x"));
  assert.ok(core.jobLogMatch("automine", "Auto Mine: marked stone at 1 2 3 (4 marks)."));
  assert.ok(!core.jobLogMatch("miner", "Auto Mine: marked stone at 1 2 3 (4 marks)."));
});

test("pips draws health the way the game does: ten pips, halves rounded up, clamped", () => {
  const count = (v) => { const p = core.pips(v); return [p.length, p.filter((x) => x === "full").length, p.filter((x) => x === "half").length]; };
  assert.deepEqual(norm(count(20)), [10, 10, 0]);
  assert.deepEqual(norm(count(17)), [10, 8, 1]);
  assert.deepEqual(norm(count(0.4)), [10, 0, 1], "barely alive still shows half a heart");
  assert.deepEqual(norm(count(0)), [10, 0, 0]);
  for (const [bad, full] of [[40, 10], [-5, 0], [undefined, 0], ["x", 0]]) assert.equal(count(bad)[1], full, String(bad));
});

test("worldSeedMap takes your link first, then the seed the server sent, also between games", () => {
  const saved = new Map();
  const storage = { getItem: (k) => saved.get(k) ?? null, setItem: (k, v) => saved.set(k, v) };
  const at = (id, seed) => core.worldSeedMap(storage, { target_id: id, seed });
  assert.equal(at("realm:7"), null);
  assert.deepEqual(at("realm:7", "-1234567890123456789"), { seed: "-1234567890123456789", platform: "bedrock_26_0", zoom: "0.25" });
  assert.equal(at("realm:7").seed, "-1234567890123456789", "remembered after you leave");
  assert.equal(at("realm:8"), null, "and only for that world");
  assert.equal(at("realm:7", "42").seed, "42", "a new world behind the same name");
  saved.set("chunkbase-link:realm:7", "https://www.chunkbase.com/apps/seed-map#seed=9&platform=bedrock_26_1");
  assert.equal(at("realm:7", "42").seed, "9");
});

test("chestItems lists what a search found, most first", () => {
  assert.equal(core.chestItems({ "minecraft:diamond_sword": 1, "minecraft:diamond": 12 }), "diamond ×12, diamond sword ×1");
  assert.equal(core.chestItems({}), "");
  assert.equal(core.chestItems(null), "");
});

test("a join button that is off says what to do", () => {
  const off = (over) => core.playButtonState({ health: { upstream_state: "waiting", checks: [] }, ...over });
  assert.match(core.playButtonState({ health: null }).why, /proxy\.exe/);
  assert.match(off({ realm: null }).why, /below/);
  assert.match(off({ realm: { name: "Home", expired: true } }).why, /owner/);
});

test("worldStateNote keeps only what the tile does not already say", () => {
  assert.equal(core.worldStateNote("On"), "");
  assert.equal(core.worldStateNote("On (Preset: Nether)"), "Preset: Nether");
  assert.equal(core.worldStateNote("Off (Preset: All ores)"), "", "a preset says nothing while the tool is off");
  assert.equal(core.worldStateNote("Ready"), "");
  assert.equal(core.worldStateNote("World default"), "World default");
  assert.equal(core.worldStateNote("Only ores"), "Only ores", "a word starting with On is not a state");
  assert.equal(core.worldStateNote(undefined), "");
});

test("canvasPixels follows the pane, within limits, and ignores a hidden canvas", () => {
  assert.equal(core.canvasPixels(331.6), 332);
  assert.equal(core.canvasPixels(40), 160);
  assert.equal(core.canvasPixels(5000), 640);
  assert.equal(core.canvasPixels(0), 0);
  assert.equal(core.canvasPixels(undefined), 0);
});

test("eflyCommand needs whole X and Z", () => {
  assert.equal(core.eflyCommand("1200", "-340"), ".efly 1200 -340");
  assert.equal(core.eflyCommand(10.7, -5.2), ".efly 10 -6");
  assert.equal(core.eflyCommand("", 3), "", "X is required");
  assert.equal(core.eflyCommand(3, "abc"), "", "Z must be a number");
});

test("groupControls keeps the order and starts a group at each new section", () => {
  const c = (id, group) => ({ id, group });
  assert.deepEqual(norm(core.groupControls([c("a"), c("b", "Rockets"), c("c", "Rockets"), c("d", "Safety")]).map((g) => [g.group, g.controls.map((x) => x.id)])),
    [["", ["a"]], ["Rockets", ["b", "c"]], ["Safety", ["d"]]]);
  assert.deepEqual(norm(core.groupControls([c("x"), c("y")])).map((g) => g.group), [""], "a module without sections is one plain list");
  assert.deepEqual(norm(core.groupControls(undefined)), []);
});

test("Elytra is a switch in Modules, and its flights are a job with their own panel and log", () => {
  assert.equal(core.moduleKind({ hack_id: "elytra" }), "switch", "its settings stay in Modules");
  const job = core.jobById("elytra");
  assert.ok(job?.panel && job.stop === ".efly stop" && job.icon === "elytra");
  assert.equal(core.jobStatus("elytra", { elytra: "Flying to 600 0, 420 blocks left" }), "Flying to 600 0, 420 blocks left");
  assert.equal(core.jobStartCommand("elytra", []), "", "a flight needs a target first");
  assert.ok(core.jobLogMatch("elytra", "Elytra: landed at 598 0 (1 rocket used)."));
  assert.ok(!core.jobLogMatch("elytra", "VoidRescue: falling into the void at Y=-50, opening elytra and boosting up."), "VoidRescue keeps out of the flight log");
  assert.ok(core.ACTIONS.some((a) => a.line === ".efly" && a.group === "Travel"), "a key or a macro can start it");
});

test("background services are hidden from switches, tunnel3x3 normalizes to tunnel, and target_name appears in connSummary", () => {
  assert.equal(core.moduleKind({ id: "hack_friends", hack_id: "friends", service: true, state: "On" }), "service");
  assert.equal(core.onCount([{ id: "hack_friends", hack_id: "friends", service: true, state: "On" }, { id: "hack_esp", hack_id: "esp", state: "On" }]), 1);
  assert.deepEqual(core.runningJobs({ running_jobs: ["tunnel3x3"] }).map((j) => j.id), ["tunnel"]);
  assert.equal(core.connSummary({ active_sessions: 1, upstream_state: "connected", player: "Steve", target_name: "MyRealm", ping_ms: 42 }).text, "Steve, MyRealm, 42 ms");
  const diff = core.presetDiff(
    { name: "mine", enabled: ["fullbright"], world: { daylight: true, hud: false } },
    [{ hack_id: "fullbright", name: "Fullbright", state: "Off" }],
    [{ id: "daylight", name: "Local Daylight", state: "Off" }, { id: "hud", name: "Actionbar HUD", state: "On" }]
  );
  assert.deepEqual(norm(diff), { turnOn: ["Fullbright", "Local Daylight"], turnOff: ["Actionbar HUD"] });
});

test("standY gives the cell you stand in on every kind of ground", () => {
  for (const [y, want] of [[64, 64], [64.00001, 64], [63.99999, 64], [63.9375, 64], [63.875, 64], [64.5, 64], [-59.0625, -59], [undefined, 0]]) {
    assert.equal(core.standY(y), want, String(y));
  }
});

test("agoText names the largest unit that fits, and a date after a month", () => {
  const now = Date.parse("2026-12-23T12:00:00Z");
  const ago = (iso) => core.agoText(iso, now);
  assert.deepEqual(["2026-12-23T11:59:30Z", "2026-12-23T11:59:00Z", "2026-12-23T11:01:00Z", "2026-12-23T11:00:00Z", "2026-12-22T12:00:01Z", "2026-12-22T12:00:00Z", "2026-12-19T03:36:05Z"].map(ago),
    ["just now", "1 min ago", "59 min ago", "1 h ago", "23 h ago", "1 day ago", "4 days ago"]);
  assert.equal(ago("2026-12-23T12:00:20Z"), "just now", "a clock that runs ahead is not the future");
  assert.equal(ago("2026-06-01T12:00:00Z"), new Date("2026-06-01T12:00:00Z").toLocaleDateString());
  assert.deepEqual([ago(""), ago(undefined), ago("soon"), ago("0001-01-01T00:00:00Z")], ["", "", "", ""]);
});

test("every action has a plain label, one group and appears once", () => {
  const { ACTIONS } = core;
  assert.equal(new Set(ACTIONS.map((a) => a.line)).size, ACTIONS.length);
  assert.equal(new Set(ACTIONS.map((a) => a.label)).size, ACTIONS.length);
  for (const a of ACTIONS) assert.ok(a.group && a.label && !/(^|\s)\.[a-z]/.test(a.label), a.label);
  for (const j of core.JOBS) assert.ok(ACTIONS.some((a) => a.line === j.stop), j.id + " can be stopped with a key");
});

test("actionLabel never shows the line behind an action", () => {
  const hacks = [{ hack_id: "fly", name: "Fly" }];
  const cases = {
    "fly": "Fly", ".t fly": "Fly", ".panic": "Panic", ".CUT  now": "Cut the connection", ".macro run Night Shift": "Run macro Night Shift",
    ".preset load pvp": "Load preset pvp", ".goto 1 64 -3": "Walk to a place: 1 64 -3", ".wp add Base": "Wp add Base", "": "",
  };
  for (const [line, label] of Object.entries(cases)) assert.equal(core.actionLabel(line, hacks), label, line);
  assert.equal(core.actionLabel(undefined, null), "");
  assert.equal(core.groupBinds({ F12: ".panic" }, hacks)[0].label, "Panic");
});

test("actionGroups adds your switches, macros and presets, and leaves jobs and services out", () => {
  const hacks = [{ hack_id: "fly", name: "Fly" }, { hack_id: "diamondminer", name: "Diamond Miner" }, { hack_id: "friends", name: "Friends", service: true }];
  const groups = core.actionGroups({ hacks, macros: ["dig"], presets: ["pvp"] });
  const of = (name) => norm(groups.find((g) => g.group === name)?.actions);
  assert.deepEqual(of("Modules, on or off"), [{ line: "fly", label: "Fly" }]);
  assert.deepEqual(of("Macros"), [{ line: ".macro run dig", label: "Run macro dig" }]);
  assert.deepEqual(of("Presets"), [{ line: ".preset load pvp", label: "Load preset pvp" }]);
  assert.equal(core.actionGroups().flatMap((g) => g.actions).length, core.ACTIONS.length);
});

test("actionForm reads the numbers of an action and picks the longest match", () => {
  assert.deepEqual(norm(core.actionForm(".cut idle 12")).values, ["12"]);
  assert.equal(core.actionForm(".cut idle 12").form.prefix, ".cut idle");
  assert.equal(core.actionForm(".cut 500").form.prefix, ".cut");
  assert.equal(core.actionForm(".goto 1 2"), null, "a number is missing");
  assert.equal(core.actionForm(".goto home"), null);
  assert.equal(core.actionForm(undefined), null);
});

test("new macro steps are complete and read back as the kind they were made as", () => {
  for (const [kind] of core.STEP_KINDS) assert.equal(core.stepKind(core.newStep(kind, "fly")), kind);
  assert.equal(core.newMacro(["My macro", "my MACRO 2"]).name, "My macro 3");
});

test("a layer cell click marks blocks, unmarks marks and does nothing on air or outside", () => {
  const layer = { x: 0, y: 5, z: 0, size: 2, names: ["minecraft:stone", "minecraft:air"], cells: [0, 1, -1, 0] };
  const view = { layer, marks: [{ x: 1, y: 5, z: 1 }] };
  assert.equal(core.autoMineToggle(view, 0, 0), ".mark at 0 5 0");
  assert.equal(core.autoMineToggle(view, 1, 1), ".mark remove 1 5 1");
  for (const [c, r] of [[1, 0], [0, 1], [2, 0], [-1, 0], [0, NaN]]) assert.equal(core.autoMineToggle(view, c, r), "");
  assert.equal(core.autoMineToggle(null, 0, 0), "");
});

test("jobProgress reads how far a job is from its status line", () => {
  assert.deepEqual(core.jobProgress("Mining: 30 of 120 blocks"), { done: 30, total: 120, percent: 25 });
  assert.deepEqual(core.jobProgress("1,234 of 2,000 placed"), { done: 1234, total: 2000, percent: 61 }, "thousands separators");
  assert.deepEqual(core.jobProgress("1 of 1 block"), { done: 1, total: 1, percent: 100 });
  assert.deepEqual(core.jobProgress("5 left (15 mined)"), { done: 15, total: 20, percent: 75 });
  assert.equal(core.jobProgress("130 of 120 blocks").percent, 100, "never past the end");
  for (const nothing of ["", null, undefined, 42, "Digging up", "0 of 0 blocks", "0 left (0 mined)", "3 of 4 chests"]) {
    assert.equal(core.jobProgress(nothing), null, String(nothing));
  }
});

test("spanText says seconds, minutes and hours", () => {
  const cases = [[0, "0 s"], [20000, "20 s"], [59000, "59 s"], [60000, "1 min"], [180000, "3 min"], [3600000, "1 h"], [3840000, "1 h 4 min"], [-5000, "0 s"], [NaN, "0 s"], [undefined, "0 s"], ["soon", "0 s"]];
  for (const [ms, want] of cases) assert.equal(core.spanText(ms), want, String(ms));
});

test("trackRuns notices jobs that began and ended between two polls, keeping the last status", () => {
  const first = core.trackRuns(new Map(), { running_jobs: ["miner", "tunnel3x3"] }, { miner: "3 of 9 blocks" }, 1000);
  assert.deepEqual([...first.open.keys()].sort(), ["miner", "tunnel"]);
  assert.deepEqual([...first.ended], []);
  // No live state on the next poll: the line it last had is kept, and so is when it began.
  const second = core.trackRuns(first.open, { running_jobs: ["miner"] }, null, 5000);
  assert.deepEqual(norm(second.open.get("miner")), { at: 1000, status: "3 of 9 blocks" });
  assert.deepEqual(norm(second.ended), [{ id: "tunnel", at: 1000, ms: 4000, status: "" }]);
  const third = core.trackRuns(second.open, {}, undefined, 9000);
  assert.deepEqual(norm(third.ended), [{ id: "miner", at: 1000, ms: 8000, status: "3 of 9 blocks" }]);
  assert.equal(third.open.size, 0);
  const junk = core.trackRuns(new Map(), { running_jobs: "miner" }, null, 1);
  assert.deepEqual([junk.open.size, junk.ended.length], [0, 0]);
});

test("jobTotals sums the runs in the history", () => {
  const run = (ms, id = "miner") => ({ id, ms });
  assert.equal(core.jobTotals([]), "");
  assert.equal(core.jobTotals([run(60000)]), "", "one run adds up to nothing");
  assert.equal(core.jobTotals("broken"), "");
  assert.equal(core.jobTotals([run(3600000), run(600000), run(undefined)]), "3 runs, 1 h 10 min in all");
});

test("skyTone follows the dimension, then the height", () => {
  assert.equal(core.skyTone(1, 200), "nether");
  assert.equal(core.skyTone(2, -40), "end");
  assert.deepEqual([58, 57, 0, -1].map((y) => core.skyTone(0, y)), ["sky", "stone", "stone", "deep"]);
  assert.equal(core.skyTone(0, undefined), "sky");
  assert.equal(core.skyTone(7, "high"), "sky");
});

test("hotbarPins takes the first four pinned switches that exist", () => {
  const hack = (hack_id) => ({ id: "hack_" + hack_id, hack_id, state: "Off" });
  const coords = { id: "coordinates", state: "Off" };
  const items = [hack("a"), hack("b"), hack("c"), hack("d"), hack("e"), hack("diamondminer"), coords, { id: "waypoints" }, { ...hack("svc"), service: true }];
  const ids = (list) => [...list].map((m) => m.hack_id || m.id);
  assert.deepEqual(ids(core.hotbarPins(items, ["gone", "diamondminer", "svc", "w:waypoints", "b", "b", "w:coordinates", "a", "c", "d"])), ["b", "coordinates", "a", "c"]);
  assert.deepEqual(ids(core.hotbarPins(items, ["coordinates"])), [], "a world tool is pinned as w:id");
  assert.deepEqual(ids(core.hotbarPins(items, ["a", "b", "c"], 2)), ["a", "b"]);
  assert.deepEqual(ids(core.hotbarPins([hack("killaura"), hack("x")], null)), ["killaura"], "starter pins until you choose");
  assert.deepEqual(ids(core.hotbarPins(items, [])), [], "unpinning everything is a choice");
  assert.deepEqual(ids(core.hotbarPins(undefined, ["a"])), []);
  assert.deepEqual(ids(core.hotbarPins(items, [null, 5, {}])), []);
});

test("routeSteps marks the first step that is not ready and leaves the later ones waiting", () => {
  const check = (id, state, detail = id + " detail") => ({ id, state, detail });
  const states = (health) => core.routeSteps(health).map((s) => s.state);
  const good = [check("proxy", "ready"), check("adb", "ready"), check("tcp", "ready"), check("udp", "disabled"), check("upstream", "ready")];
  assert.deepEqual(norm(core.routeSteps({ checks: good }).map((s) => [s.label, s.state, s.icon, s.word])),
    ["Proxy", "MuMu", "Game link", "World"].map((l) => [l, "ok", "check", ", ready"]));

  const broken = core.routeSteps({ checks: good.map((c) => (c.id === "adb" ? check("adb", "problem", "MuMu is closed.") : c)) });
  assert.deepEqual(norm(broken.map((s) => s.state)), ["ok", "err", "off", "off"]);
  assert.deepEqual([broken[1].detail, broken[1].icon, broken[1].word, broken[2].word], ["MuMu is closed.", "warn", ", problem", ", waiting"]);

  const half = core.routeSteps({ checks: [check("proxy", "ready"), check("adb", "ready"), check("tcp", "ready"), check("udp", "unknown", "Not mapped yet.")] });
  assert.deepEqual(norm(half.map((s) => s.state)), ["ok", "ok", "off", "off"]);
  assert.equal(half[2].detail, "Not mapped yet.");
  assert.equal(half[3].detail, "");
  for (const nothing of [null, undefined, {}, { checks: "no" }]) assert.deepEqual(norm(states(nothing)), ["off", "off", "off", "off"]);
});

test("wearLeft and wornItems describe what wears out and what you have on", () => {
  assert.equal(core.wearLeft({ durability: 50, max_durability: 200 }), 25);
  assert.equal(core.wearLeft({ durability: 300, max_durability: 200 }), 100);
  assert.equal(core.wearLeft({ durability: -1, max_durability: 200 }), 0);
  assert.equal(core.wearLeft({ max_durability: 10 }), 0);
  for (const it of [null, undefined, {}, { durability: 5 }, { max_durability: "x" }]) assert.equal(core.wearLeft(it), null);

  const state = { armor: [{ slot: 3, name: "boots" }, { name: "plate" }, null, { slot: 9, name: "odd" }, { slot: 0, name: "" }], offhand: { name: "totem" } };
  assert.deepEqual(norm(core.wornItems(state).map(([where, it]) => [where, it.name])), [["Feet", "boots"], ["Chest", "plate"], ["Worn", "odd"], ["Off hand", "totem"]]);
  for (const none of [null, undefined, {}, { armor: "iron" }, { offhand: {} }]) assert.deepEqual(norm(core.wornItems(none)), []);
});

test("coordsIn takes coordinates however they were copied, and nothing with other words", () => {
  const at = (t) => norm(core.coordsIn(t));
  assert.deepEqual(at("120 64 -300"), { x: 120, y: 64, z: -300 });
  assert.deepEqual(at("X: 120, Z: -300"), { x: 120, y: null, z: -300 });
  assert.deepEqual(at("  (120, 64, -300) "), { x: 120, y: 64, z: -300 });
  assert.deepEqual(at("x=1.9 y=70.2 z=-0.5"), { x: 1, y: 70, z: -1 }, "the block you stand in");
  assert.deepEqual(at("[10; -20]"), { x: 10, y: null, z: -20 });
  for (const bad of ["", "   ", null, undefined, "5", "1 2 3 4", "go to 1 2", "fly", "- - -", "99999999 0", "1e9 2"]) {
    assert.equal(core.coordsIn(bad), null, String(bad));
  }
});

test("normalizePrefs falls back one value at a time", () => {
  const def = { size: "normal", sound: false, notify: false, scenery: true };
  for (const bad of [null, undefined, "large", 5]) assert.deepEqual(norm(core.normalizePrefs(bad)), def);
  assert.deepEqual(norm(core.normalizePrefs({ size: "huge", sound: "yes", notify: true, scenery: false, extra: 1 })), { ...def, notify: true, scenery: false });
  assert.deepEqual(norm(core.normalizePrefs({ size: "large", sound: true })), { ...def, size: "large", sound: true });
  assert.notEqual(core.normalizePrefs(null), core.DEFAULT_PREFS, "a copy, never the defaults themselves");
});

test("macros can wait for each job by the id the proxy uses", () => {
  assert.deepEqual(norm(core.MACRO_JOBS), [
    ["", "any job"], ["miner", "Diamond Miner"], ["area", "Area Mine"], ["automine", "Auto Mine"], ["place", "Auto Place"], ["tunnel", "Tunnel"],
    ["surface", "Surface"], ["build", "AutoBuild"], ["move", "Move"], ["elytra", "Elytra flight"], ["organize", "Organizer"],
  ]);
});

test("moduleMatches wants every word, in any order, spaced or not", () => {
  const spaced = { hack_id: "autoeat", name: "Auto Eat", category: "Hacks · Player", description: "Eats when hungry." };
  const joined = { hack_id: "x1", name: "AutoEat" };
  for (const q of ["autoeat", "auto eat", "eat auto", "AUTO  EAT ", "auto-eat"]) {
    assert.equal(core.moduleMatches(spaced, q), true, "Auto Eat / " + q);
    assert.equal(core.moduleMatches(joined, q), true, "AutoEat / " + q);
  }
  assert.equal(core.moduleMatches(spaced, "hungry eats"), true, "words from the description");
  assert.equal(core.moduleMatches(spaced, "auto fly"), false, "every word has to be there");
  for (const q of ["", "   ", null, undefined]) assert.equal(core.moduleMatches(spaced, q), true, "nothing typed hides nothing");
  assert.equal(core.moduleMatches(spaced, "!!!"), false);
  assert.equal(core.moduleMatches({}, "eat"), false);
});
