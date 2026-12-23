// Pure, side-effect-free UI helpers shared across World Launcher views and Node tests.

const RISK = {
  experimental: new Set(["fly", "nofall", "velocity", "voidrescue"]),
  unitTested: new Set([
    "killaura", "dragonaura", "triggerbot", "fly", "nofall", "autototem", "autoeat",
    "autoweapon", "autoarmor", "autofish", "autoleave", "antiblind",
    "dangeralert", "durability", "replenish", "breadcrumbs",
    "autotool", "safewalk", "cheststealer", "chestindex", "autopotion",
    "autofarm", "veinminer", "autotorch", "autoshield", "projectileguard", "elytra",
  ]),
  rubberBand: new Set(["fly", "nofall", "velocity", "safewalk"]),
  liveVerified: new Set(["esp", "tracers", "nametags", "fullbright", "radar"]),
};

function riskBadges(hackId) {
  const id = String(hackId || "").toLowerCase();
  if (!id) return [];
  const badges = [];
  if (RISK.experimental.has(id)) {
    badges.push({ id: "experimental", label: "Experimental" });
  }
  if (RISK.unitTested.has(id) && !RISK.liveVerified.has(id)) {
    badges.push({ id: "unit-tested", label: "Unit-tested only" });
  }
  if (RISK.rubberBand.has(id)) {
    badges.push({ id: "rubber-band", label: "May rubber-band" });
  }
  return badges;
}

function categoryOf(mod) {
  return String((mod && mod.category) || "").replace(/^Hacks · /, "") || "Other";
}

// What a module tile shows at a glance: [icon in icons.css, a few words, shorter name if needed].
// The server's full description is in the tile's details.
const MODULE_LOOK = {
  xray: ["ore", "Ores through walls"],
  daylight: ["sun", "Always noon"],
  clear_weather: ["cloud", "No rain or storms"],
  coordinates: ["axes", "Position on screen"],
  hud: ["hud", "Speed and ping"],
  autopotion: ["potion", "Heals at low health"],
  autoshield: ["shield", "Blocks attacks"],
  autototem: ["totem", "Totem in off hand"],
  autoweapon: ["swords", "Picks your weapon"],
  dragonaura: ["dragon", "Hits the dragon"],
  projectileguard: ["fireball", "Swats fireballs"],
  killaura: ["sword", "Hits what is near"],
  triggerbot: ["crosshair", "Hits your target"],
  velocity: ["push", "Less push on screen"],
  autosprint: ["sprint", "Sprints for you"],
  autowalk: ["steps", "Walks hands-free"],
  fly: ["wings", "Not on Realms"],
  packetmove: ["move", "Walks to a position"],
  safewalk: ["boot", "Sneaks at edges"],
  voidrescue: ["rocket", "Escapes the void"],
  elytra: ["elytra", "Glides and lands"],
  antiblind: ["eye", "No blindness"],
  blockesp: ["cube", "Outlines blocks"],
  breadcrumbs: ["trail", "Shows your trail"],
  esp: ["creeper", "Boxes around mobs"],
  freecam: ["camera", "Camera only"],
  fullbright: ["lamp", "Light everywhere"],
  lavaguard: ["bucket", "Warns of hidden lava"],
  nametags: ["tag", "Names through walls"],
  tracers: ["tracer", "Lines to mobs"],
  antiafk: ["clock", "Avoids idle kicks"],
  autoarmor: ["armor", "Wears best armor"],
  autoeat: ["food", "Eats when hungry"],
  autofish: ["fish", "Reels in and recasts"],
  autoleave: ["door", "Leaves at low health"],
  replenish: ["stack", "Refills the hotbar"],
  autorespawn: ["bed", "Respawns right away"],
  cheststealer: ["loot", "Empties open chests"],
  durability: ["anvil", "Warns of worn gear"],
  nofall: ["feather", "Not on Realms"],
  vitalshud: ["heart", "Warns at low health"],
  airplace: ["float", "Places blocks in air"],
  autobuilder: ["house", "Builds a structure"],
  autofarm: ["wheat", "Harvests, replants"],
  autoplacer: ["wall", "Fills walls, floors"],
  autotool: ["shovel", "Best tool to dig"],
  autotorch: ["torch", "Torches as you walk"],
  autotunnel: ["tunnel", "Digs Nether tunnels"],
  diamondminer: ["gem", "Finds diamonds"],
  fastmine: ["bolt", "Breaks blocks faster"],
  surface: ["up", "Digs up to the sky"],
  treechop: ["axe", "Chops whole trees"],
  veinminer: ["pickaxe", "Mines the whole vein"],
  chatlog: ["chat", "Saves chat each day"],
  recorder: ["script", "Records your play"],
  chestindex: ["search", "Remembers chests"],
  dangeralert: ["bell", "Warns of creepers"],
  friends: ["star", "Never attacked"],
  macro: ["script", "Runs saved steps"],
  radar: ["radar", "Lists who is near"],
  social: ["people", "Joins and leaves"],
};
const CATEGORY_ICONS = { Combat: "sword", Movement: "steps", Render: "eye", Player: "heart" };
function moduleLook(mod) {
  const [icon, hint, name] = MODULE_LOOK[mod?.hack_id || mod?.id] || [];
  return { icon: icon || CATEGORY_ICONS[categoryOf(mod)] || "cube", hint: hint || mod?.description || "", name: name || mod?.name || "" };
}

function moduleMatches(mod, query) {
  const q = String(query || "").trim().toLowerCase();
  if (!q) return true;
  const parts = [
    mod.name,
    mod.hack_id,
    mod.id,
    categoryOf(mod),
    mod.description,
    moduleLook(mod).hint,
    mod.command,
  ];
  if (Array.isArray(mod.controls)) {
    for (const c of mod.controls) {
      if (c && c.id) parts.push(c.id);
      if (c && c.name) parts.push(c.name);
    }
  }
  const haystack = parts.filter(Boolean).join(" ").toLowerCase();
  return haystack.includes(q);
}

function categoryCounts(hacks) {
  const counts = {};
  for (const m of hacks || []) {
    const cat = categoryOf(m);
    if (!counts[cat]) counts[cat] = { on: 0, total: 0 };
    counts[cat].total += 1;
    if (m.state === "On") counts[cat].on += 1;
  }
  return counts;
}

function presetDiff(summary, hacks, allItems) {
  const enabledSet = new Set((summary && Array.isArray(summary.enabled) ? summary.enabled : []).map((s) => s.toLowerCase()));
  const turnOn = [];
  const turnOff = [];
  for (const m of hacks || []) {
    if (m.service) continue;
    const id = String(m.hack_id || "").toLowerCase();
    const isOn = m.state === "On";
    const wantOn = enabledSet.has(id);
    if (wantOn && !isOn) turnOn.push(m.name || m.hack_id);
    if (!wantOn && isOn) turnOff.push(m.name || m.hack_id);
  }
  const world = summary && summary.world && typeof summary.world === "object" ? summary.world : null;
  if (world && Array.isArray(allItems)) {
    for (const m of allItems) {
      if (m.hack_id || !Object.prototype.hasOwnProperty.call(world, m.id)) continue;
      const wt = worldToggle(m);
      if (!wt) continue;
      const wantOn = Boolean(world[m.id]);
      if (wantOn && !wt.on) turnOn.push(m.name || m.id);
      if (!wantOn && wt.on) turnOff.push(m.name || m.id);
    }
  }
  return { turnOn, turnOff };
}

function bindConflict(keys, combo, action) {
  const wantKey = String(combo || "").trim().toLowerCase();
  const wantAction = String(action || "").trim().toLowerCase();
  if (!wantKey) return null;
  for (const [k, boundAction] of Object.entries(keys || {})) {
    if (k.toLowerCase() === wantKey && String(boundAction).toLowerCase() !== wantAction) {
      return boundAction;
    }
  }
  return null;
}

// Plain names for the commands people bind, so a key list reads "Panic", not ".panic".
const COMMAND_NAMES = {
  ".panic": "Panic", ".xray": "X-ray", ".daylight": "Local Daylight", ".weather": "Clear Weather", ".nightvision": "Fullbright",
  ".coords": "Coordinates", ".hud": "Actionbar HUD", ".gui": "Modules menu in the game", ".mods": "Main menu in the game", ".cut now": "Cut the connection",
  ".dropcut": "Drop and cut", ".rescue": "Void rescue",
};
// What a bound action is called: a module's name, a known command's name, or the command itself.
function actionLabel(action, hacks) {
  const a = String(action || "").trim();
  const id = a.toLowerCase().replace(/^\.t(oggle)?\s+/, "");
  const mod = (hacks || []).find((m) => String(m.hack_id || "").toLowerCase() === id);
  return mod ? mod.name || mod.hack_id : COMMAND_NAMES[a.toLowerCase()] || a;
}

function groupBinds(keys, hacks) {
  const modules = new Set((hacks || []).map((m) => String(m.hack_id || "").toLowerCase()).filter(Boolean));
  const byAction = new Map();
  for (const [k, action] of Object.entries(keys || {})) {
    const norm = String(action);
    if (!byAction.has(norm)) {
      byAction.set(norm, {
        action: norm,
        label: actionLabel(norm, hacks),
        isModule: modules.has(norm.toLowerCase()),
        keys: [],
      });
    }
    byAction.get(norm).keys.push(k);
  }
  const list = [...byAction.values()];
  for (const g of list) {
    g.keys.sort((a, b) => a.localeCompare(b, undefined, { numeric: true }));
  }
  list.sort((a, b) => {
    if (a.isModule !== b.isModule) return a.isModule ? -1 : 1;
    return a.label.localeCompare(b.label);
  });
  return list;
}

const COMMANDS = [
  { cmd: ".gui", args: "", hint: "Hacks menu in game (close chat first)" },
  { cmd: ".mods", args: "", hint: "World tools menu in game" },
  { cmd: ".hacks", args: "", hint: "List every module and its state in chat" },
  { cmd: ".help", args: "", hint: "List the commands in chat" },
  { cmd: ".t", args: "<module>", hint: "Switch a module on or off" },
  { cmd: ".info", args: "<module>", hint: "Show a module's settings" },
  { cmd: ".set", args: "<module> <setting> <value>", hint: "Change a module setting" },
  { cmd: ".preset", args: "<save|load|list> [name]", hint: "Save or load what is switched on" },
  { cmd: ".friend", args: "<add|del|list> [player]", hint: "Players your combat modules leave alone" },
  { cmd: ".xray", args: "[on|off|outline|storage|search|all|overworld|nether]", hint: "Frames around ores, containers or one kind of block" },
  { cmd: ".daylight", args: "[on|off]", hint: "Always noon, for you only" },
  { cmd: ".weather", args: "[on|off]", hint: "No rain or storms, for you only" },
  { cmd: ".nightvision", args: "[on|off]", hint: "Light everywhere (the Fullbright module)" },
  { cmd: ".coords", args: "[on|off|default]", hint: "Show your coordinates on screen" },
  { cmd: ".hud", args: "[on|off]", hint: "Position, speed, ping and tracked waypoint above the hotbar" },
  { cmd: ".pos", args: "", hint: "Say where you are" },
  { cmd: ".ping", args: "", hint: "Measure your ping to the server" },
  { cmd: ".death", args: "", hint: "Say where you last died" },
  { cmd: ".wp", args: "<add|list|del|select|near|beacons|export|import> [name]", hint: "Save, list and point to waypoints" },
  { cmd: ".find", args: "<item>", hint: "Which chest you opened holds an item" },
  { cmd: ".blockesp", args: "<add|remove|clear|list|lava|chests|furnaces|ores|spawners>", hint: "Outline the blocks you choose through walls" },
  { cmd: ".goto", args: "<x> <y> <z>|<waypoint>|stop", hint: "Walk to a place or a waypoint" },
  { cmd: ".nudge", args: "<forward|back|left|right|north|south|east|west> [blocks]", hint: "Step a few blocks one way" },
  { cmd: ".efly", args: "[<x> <z>|<waypoint>|land|stop]", hint: "Elytra: fly where you look, to a place or a waypoint, land, or stop" },
  { cmd: ".vein", args: "[stop]", hint: "Mine the rest of the vein you last broke" },
  { cmd: ".tunnel", args: "<1-32|stop>", hint: "Dig a short 1×2 tunnel ahead" },
  { cmd: ".chop", args: "[stop]", hint: "Show or stop TreeChop" },
  { cmd: ".build", args: "<status|start|stop|pause|resume|preview|look|help>", hint: "Control AutoBuild" },
  { cmd: ".macro", args: "<list|run|stop|reload> [name]", hint: "List, run or stop macros" },
  { cmd: ".players", args: "", hint: "Who is online" },
  { cmd: ".seen", args: "<player>", hint: "When a player was last online" },
  { cmd: ".mute", args: "<player>", hint: "Hide a player's chat, on your side only" },
  { cmd: ".unmute", args: "<player>", hint: "Show a player's chat again" },
  { cmd: ".panic", args: "", hint: "Turn everything off now" },
  { cmd: ".cut", args: "[0-5000|now|idle|off]", hint: "Drop the connection now, after your next item move, or when idle" },
  { cmd: ".dropcut", args: "", hint: "Throw out the stack you hold, then drop the connection" },
  { cmd: ".autotunnel", args: "<start|to|block|home|drop|stop|status> [regular|debris|3x3] [dir|x y z] [len]", hint: "Dig Nether tunnels or go for Ancient Debris" },
  { cmd: ".miner", args: "<start|area|stop|status|home|sethome|y|unsafe>", hint: "Mine diamonds, or a whole area" },
  { cmd: ".place", args: "<select|pos1|pos2|wall|floor|chunk|mode|block|start|stop|clear>", hint: "Fill walls, floors and boxes with blocks" },
  { cmd: ".surface", args: "[targetY|stop|status]", hint: "Dig straight up to the surface" },
  { cmd: ".rescue", args: "[stop]", hint: "Fly up out of the void with elytra and rockets" },
];

const SUBCOMMANDS = {
  ".xray": [
    { sub: "on", hint: "Enable X-ray frames" },
    { sub: "off", hint: "Disable X-ray" },
    { sub: "outline", hint: "Frames around ores and containers" },
    { sub: "storage", hint: "Containers and spawners only" },
    { sub: "search", hint: "One kind of block only (<block>)" },
    { sub: "all", hint: "Show all ores" },
    { sub: "overworld", hint: "Overworld ore set" },
    { sub: "nether", hint: "Nether ore set" },
  ],
  ".wp": [
    { sub: "add", hint: "Save a waypoint at current position" },
    { sub: "list", hint: "List waypoints in this dimension" },
    { sub: "list all", hint: "List waypoints in every dimension" },
    { sub: "del", hint: "Delete a waypoint" },
    { sub: "select", hint: "Point HUD at waypoint" },
    { sub: "near", hint: "List nearby waypoints" },
    { sub: "beacons", hint: "Toggle waypoint beacons (on|off)" },
    { sub: "export", hint: "Export waypoints JSON" },
    { sub: "import", hint: "Import waypoints JSON (<file>)" },
  ],
  ".blockesp": [
    { sub: "add", hint: "Add custom block (<block>)" },
    { sub: "remove", hint: "Remove custom block (<block>)" },
    { sub: "clear", hint: "Clear custom blocks" },
    { sub: "list", hint: "Show BlockESP status" },
    { sub: "lava", hint: "Toggle lava highlights" },
    { sub: "chests", hint: "Toggle chest highlights" },
    { sub: "furnaces", hint: "Toggle furnace highlights" },
    { sub: "ores", hint: "Toggle ore highlights" },
    { sub: "spawners", hint: "Toggle spawner highlights" },
  ],
  ".cut": [
    { sub: "now", hint: "Drop the connection right away" },
    { sub: "idle", hint: "Drop it after idle seconds (1-60)" },
    { sub: "off", hint: "Disarm packet cut" },
  ],
  ".preset": [
    { sub: "save", hint: "Save current hacks as preset" },
    { sub: "load", hint: "Load saved preset" },
    { sub: "list", hint: "List saved presets" },
    { sub: "delete", hint: "Delete saved preset" },
  ],
  ".macro": [
    { sub: "list", hint: "List macros" },
    { sub: "run", hint: "Start macro by name" },
    { sub: "stop", hint: "Stop macro" },
    { sub: "reload", hint: "Reload macros.json" },
  ],
  ".friend": [
    { sub: "add", hint: "Add player to friends" },
    { sub: "del", hint: "Remove player from friends" },
    { sub: "list", hint: "List friends" },
  ],
  ".autotunnel": [
    { sub: "start", hint: "Start tunneling ([regular|debris|3x3] [auto|manual] [walk|sprint|sprint_jump] [flat|up|down] [dir] [length])" },
    { sub: "to", hint: "Tunnel 3×3 to target coordinates (<x> [y] <z>)" },
    { sub: "block", hint: "Set 3×3 filler block (auto|held|<item>)" },
    { sub: "home", hint: "Walk back to the start of the saved tunnel (digs out only fallen blocks)" },
    { sub: "drop", hint: "Drop junk or specific items/slots (junk|<item>|<slot>)" },
    { sub: "stop", hint: "Stop auto-tunneling" },
    { sub: "status", hint: "Show tunnel status" },
  ],
  ".miner": [
    { sub: "start", hint: "Start diamond mining" },
    { sub: "area", hint: "Area mining (select|pos1|pos2|chunk|down|mode|unsafe|start|stop|clear)" },
    { sub: "stop", hint: "Stop mining" },
    { sub: "status", hint: "Show miner status" },
    { sub: "home", hint: "Return to saved home" },
    { sub: "sethome", hint: "Set home at current position" },
    { sub: "unsafe", hint: "Toggle hazard checks for diamond mining (on|off)" },
  ],
  ".efly": [
    { sub: "land", hint: "Land on dry, level ground near you" },
    { sub: "stop", hint: "Take over; you keep gliding" },
  ],
  ".place": [
    { sub: "select", hint: "Tap two opposite corner blocks" },
    { sub: "pos1", hint: "Set corner 1 ([x y z] or here)" },
    { sub: "pos2", hint: "Set corner 2 ([x y z] or here)" },
    { sub: "wall", hint: "Select a wall in front of you (<length> <height>)" },
    { sub: "floor", hint: "Select a floor under you (<width> <length>)" },
    { sub: "chunk", hint: "Select 16×16 chunk floor ([y])" },
    { sub: "mode", hint: "Set method (bottom|side|nearest|top|hollow|brush)" },
    { sub: "block", hint: "Pin block item or 'held'" },
    { sub: "start", hint: "Start placing ([mode])" },
    { sub: "stop", hint: "Stop placing (keeps selection)" },
    { sub: "clear", hint: "Clear placement area" },
  ],
};

function suggest(input, hacks) {
  const raw = String(input || "");
  const trimmedStart = raw.replace(/^\s+/, "");
  const limit = 8;

  if (!trimmedStart || !trimmedStart.includes(" ")) {
    const q = trimmedStart.toLowerCase();
    const out = [];
    for (const c of COMMANDS) {
      if (!q || c.cmd.startsWith(q)) {
        out.push({
          insert: c.args ? c.cmd + " " : c.cmd,
          label: c.args ? c.cmd + " " + c.args : c.cmd,
          hint: c.hint,
        });
      }
    }
    for (const m of hacks || []) {
      const cmd = "." + m.hack_id;
      if (q && cmd.startsWith(q)) {
        out.push({
          insert: cmd + " ",
          label: cmd,
          hint: m.name + " settings",
        });
      }
    }
    return out.slice(0, limit);
  }

  const spaceIdx = trimmedStart.indexOf(" ");
  const head = trimmedStart.slice(0, spaceIdx).toLowerCase();
  const rest = trimmedStart.slice(spaceIdx + 1).toLowerCase();

  if (head === ".set") {
    const [id, ...args] = rest.split(/\s+/);
    if (!rest.includes(" ")) {
      return suggest(".info " + id, hacks).map((item) => ({
        ...item, insert: item.insert.replace(".info", ".set") + " ", label: item.label.replace(".info", ".set"),
      }));
    }
    if (!(hacks || []).some((mod) => mod.hack_id === id)) return [];
    return suggest("." + id + " " + args.join(" "), hacks).map((item) => ({
      ...item, insert: ".set " + item.insert.slice(1),
    }));
  }

  if (head === ".t" || head === ".info") {
    return (hacks || [])
      .filter((m) => !rest || m.hack_id.toLowerCase().includes(rest) || (m.name || "").toLowerCase().includes(rest))
      .slice(0, limit)
      .map((m) => ({
        insert: head + " " + m.hack_id,
        label: head + " " + m.hack_id,
        hint: m.name + (m.state ? " (" + m.state + ")" : ""),
      }));
  }

  if (SUBCOMMANDS[head]) {
    return SUBCOMMANDS[head]
      .filter((s) => !rest || s.sub.startsWith(rest))
      .slice(0, limit)
      .map((s) => ({
        insert: head + " " + s.sub + " ",
        label: head + " " + s.sub,
        hint: s.hint,
      }));
  }

  const modId = head.startsWith(".") ? head.slice(1) : "";
  const mod = (hacks || []).find((m) => m.hack_id && m.hack_id.toLowerCase() === modId);
  if (mod && Array.isArray(mod.controls)) {
    return mod.controls
      .filter((c) => !rest || c.id.toLowerCase().includes(rest) || (c.name || "").toLowerCase().includes(rest))
      .slice(0, limit)
      .map((c) => {
        const rangeHint = typeof c.min === "number" && typeof c.max === "number" && c.max > c.min
          ? `${c.type} ${c.min}–${c.max}`
          : (Array.isArray(c.options) && c.options.length ? c.options.join("|") : c.type);
        return {
          insert: "." + mod.hack_id + " " + c.id + " ",
          label: c.id,
          hint: `${c.name} (${rangeHint}, now ${c.value})`,
        };
      });
  }

  return [];
}

function paletteMatches(query, items, limit = 24) {
  const list = Array.isArray(items) ? items : [];
  const q = String(query || "").trim().toLowerCase();
  if (!q) return list.slice(0, limit);

  const scored = [];
  for (let i = 0; i < list.length; i++) {
    const item = list[i];
    const label = String(item.label || "").toLowerCase();
    const extra = String(item.keywords || "").toLowerCase();
    let rank = 99;
    if (label.startsWith(q)) rank = 0;
    else if (label.split(/[\s._-]+/).some((w) => w.startsWith(q))) rank = 1;
    else if (label.includes(q)) rank = 2;
    else if (extra.includes(q)) rank = 3;
    if (rank < 99) scored.push({ item, rank, idx: i });
  }
  scored.sort((a, b) => a.rank - b.rank || a.idx - b.idx);
  return scored.slice(0, limit).map((s) => s.item);
}

function paletteCommand(input) {
  const line = String(input || "").trim();
  if (!/^\.[\w-]+(?:\s|$)/.test(line) || /<[^>]*>/.test(line)) return "";
  const [head, ...args] = line.split(/\s+/);
  if (!args.length && COMMANDS.some((c) => c.cmd === head.toLowerCase() && c.args.startsWith("<"))) return "";
  return line;
}

// A setting's choice as words: "sprint_jump" -> "Sprint jump". What it stands for is still sent as it was.
function optionLabel(value) {
  const s = String(value ?? "").replace(/_/g, " ");
  return s && s[0].toUpperCase() + s.slice(1);
}

// The height of the block cell you stand in. On farmland, a village path or soul sand your feet are up to
// 0.125 below a whole number.
function standY(y) {
  return Math.floor((Number(y) || 0) + 0.15);
}

function numericSetting(control, raw) {
  const value = Number(raw);
  if (!String(raw).trim() || !Number.isFinite(value)) return { error: "Enter a number." };
  if (control.type === "int" && !Number.isInteger(value)) return { error: "Enter a whole number." };
  const { min, max } = control;
  if (typeof min === "number" && max > min && (value < min || value > max)) {
    return { error: `Use ${min} to ${max}.` };
  }
  return { value: String(value) };
}

function settingWriter(initial, send) {
  let value = String(initial);
  let tail = Promise.resolve();
  return {
    value: () => value,
    save(next) {
      const result = tail.then(async () => {
        await send(next);
        value = next;
        return value;
      });
      tail = result.catch(() => {});
      return result;
    },
  };
}

const LOG_RANKS = { DEBUG: 1, INFO: 2, WARN: 3, ERROR: 4 };

function levelClass(level) {
  const lvl = String(level || "INFO").toUpperCase();
  return "log-lvl-" + (LOG_RANKS[lvl] ? lvl : "INFO");
}

// The time of day on this PC's clock, like chat shows it.
function shortTimestamp(iso) {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return String(iso);
  return [d.getHours(), d.getMinutes(), d.getSeconds()].map((n) => String(n).padStart(2, "0")).join(":");
}

// How long ago something was, in the largest unit that fits. Over a month: the date.
function agoText(iso, now = Date.now()) {
  const at = new Date(iso || NaN).getTime();
  if (Number.isNaN(at) || at <= 0) return "";
  const min = Math.floor((now - at) / 60000);
  if (min < 1) return "just now";
  if (min < 60) return min + " min ago";
  const h = Math.floor(min / 60);
  if (h < 24) return h + " h ago";
  const days = Math.floor(h / 24);
  return days > 30 ? new Date(at).toLocaleDateString() : days + (days === 1 ? " day ago" : " days ago");
}

function formatLogLine(e) {
  const ts = shortTimestamp(e && e.time);
  const lvl = String((e && e.level) || "INFO").toUpperCase();
  const msg = (e && e.message) || "";
  const attrs = e && e.attrs
    ? Object.entries(e.attrs).map(([k, v]) => `${k}=${v}`).join(" ")
    : "";
  return `${ts ? `[${ts}] ` : ""}${lvl} ${msg}${attrs ? " " + attrs : ""}`;
}

function filterLogs(entries, minLevel, text) {
  const minRank = LOG_RANKS[String(minLevel || "ALL").toUpperCase()] || 0;
  const q = String(text || "").trim().toLowerCase();
  return (entries || []).filter((e) => {
    const lvl = String((e && e.level) || "INFO").toUpperCase();
    const rank = LOG_RANKS[lvl] || 2;
    if (minRank && rank < minRank) return false;
    if (!q) return true;
    return formatLogLine(e).toLowerCase().includes(q);
  });
}

function lastLines(entries, count = 200) {
  const list = Array.isArray(entries) ? entries : [];
  const slice = count > 0 && list.length > count ? list.slice(list.length - count) : list;
  return slice.map(formatLogLine).join("\n");
}

function formatUptime(seconds) {
  const total = Math.max(0, Math.floor(Number(seconds) || 0));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const pad = (n) => (n < 10 ? "0" + n : String(n));
  if (h > 0) return `${h}:${pad(m)}:${pad(s)}`;
  return `${m}:${pad(s)}`;
}

function sessionReadout(health) {
  const count = Number(health?.active_sessions ?? health?.sessions ?? 0);
  const player = health?.player || health?.connected_player || health?.player_name;
  const live = count > 0 || Boolean(player);
  const hasMetric = (value) => typeof value === "number" && Number.isFinite(value) && value >= 0;
  return {
    player: player || (count > 0 ? count + " active" : "Offline"),
    state: health ? (live ? "ok" : "unknown") : "err",
    ping: live && hasMetric(health.ping_ms) ? health.ping_ms + " ms" : "—",
    uptime: live && hasMetric(health.session_seconds) ? formatUptime(health.session_seconds) : "—",
  };
}

function reconnectSummary(health) {
  if (!health || !health.recent_reconnects || health.recent_reconnects <= 0) return "";
  const limit = health.reconnect_limit > 0 ? health.reconnect_limit : 3;
  const mins = health.reconnect_window_seconds > 0
    ? Math.max(1, Math.round(health.reconnect_window_seconds / 60))
    : 2;
  return `Reconnect attempts ${health.recent_reconnects}/${limit} in ${mins} min`;
}

function mapCheckState(state) {
  if (state === "ready") return "ok";
  if (state === "problem") return "err";
  if (state === "disabled") return "off";
  return "warn";
}

function sampleBreadcrumbs(trail, meta, limit = 300) {
  const p = meta?.player;
  if (!p?.has_position) return null;
  if (!trail || trail.target !== meta.target_id || trail.dimension !== p.dimension) {
    trail = { target: meta.target_id, dimension: p.dimension, points: [] };
  }
  const prev = trail.points.at(-1);
  if (!prev || Math.hypot(p.x - prev.x, p.z - prev.z) >= 2) {
    trail.points.push({ x: p.x, z: p.z });
    if (trail.points.length > limit) trail.points.shift();
  }
  return trail;
}

// Connection checks as rows: all of them, or only the ones that need attention.
function checkRows(health, faultsOnly) {
  if (!health) return [];
  const checks = Array.isArray(health.checks) && health.checks.length ? health.checks : fallbackChecksFromStatus(health);
  const looks = { ready: ["ok", "check", ""], problem: ["err", "warn", "problem"], checking: ["warn", "clock", "checking"], disabled: ["off", "minus", "off"] };
  return checks.filter((c) => !faultsOnly || c.state === "problem" || c.state === "checking").map((c) => {
    const [state, icon, note] = looks[c.state] || ["off", "minus", "not checked yet"];
    return { label: c.label, detail: c.detail || "", state, icon, note };
  });
}

function worstPipelineState(states) {
  if (states.includes("err")) return "err";
  if (states.includes("warn")) return "warn";
  if (states.includes("off")) return "off";
  return "ok";
}

function fallbackChecksFromStatus(health) {
  const b = health.bridge && typeof health.bridge === "object" ? health.bridge : {};
  const status = b.status || (typeof health.bridge === "string" ? health.bridge : "unknown");
  const sessions = Number(health.active_sessions || 0);
  const upstream = health.upstream_state || (sessions > 0 ? "connected" : "idle");
  return [
    { id: "proxy", label: "Local proxy", state: upstream === "stopping" ? "problem" : "ready", detail: "Local launcher responding." },
    { id: "adb", label: "MuMu device", state: status === "disabled" ? "disabled" : status === "offline" ? "problem" : b.adb_connected || status === "healthy" ? "ready" : "unknown", detail: b.detail || "MuMu ADB check." },
    { id: "tcp", label: "TCP signaling", state: status === "disabled" ? "disabled" : b.tcp_reverse || status === "healthy" ? "ready" : status === "degraded" ? "problem" : "unknown", detail: b.detail || "Signaling port forward." },
    { id: "udp", label: "UDP gameplay", state: status === "disabled" ? "disabled" : b.udp_relay || status === "healthy" ? "ready" : status === "degraded" ? "problem" : "unknown", detail: b.detail || "MuMu UDP relay." },
    { id: "signin", label: "Microsoft sign-in", state: upstream === "connected" ? "ready" : "unknown", detail: "Verified on join." },
    { id: "upstream", label: "Realm connection", state: upstream === "connected" ? "ready" : upstream === "connecting" || upstream === "reconnecting" ? "checking" : upstream === "error" ? "problem" : "unknown", detail: b.detail || "Upstream Realm link." },
  ];
}

function pipelineSteps(health) {
  if (!health) {
    return [
      { id: "mumu", label: "MuMu", state: "err", detail: "Proxy unreachable", checks: [] },
      { id: "bridge", label: "Bridge", state: "err", detail: "Proxy unreachable", checks: [] },
      { id: "proxy", label: "Proxy", state: "err", detail: "Proxy unreachable", checks: [] },
      { id: "realm", label: "Realm", state: "err", detail: "Proxy unreachable", checks: [] },
    ];
  }
  const rawChecks = Array.isArray(health.checks) && health.checks.length
    ? health.checks
    : fallbackChecksFromStatus(health);
  const byId = new Map(rawChecks.map((c) => [c.id, c]));
  const pick = (...ids) => ids.map((id) => byId.get(id)).filter(Boolean);

  const build = (id, label, checkIds) => {
    const checks = pick(...checkIds);
    const states = checks.map((c) => mapCheckState(c.state));
    const state = states.length ? worstPipelineState(states) : "warn";
    const problem = checks.find((c) => c.state === "problem") || checks[0];
    return {
      id,
      label,
      state,
      detail: problem ? problem.detail : "",
      checks,
    };
  };

  return [
    build("mumu", "MuMu", ["adb"]),
    build("bridge", "Bridge", ["tcp", "udp"]),
    build("proxy", "Proxy", ["proxy", "signin"]),
    build("realm", "Realm", ["upstream"]),
  ];
}

function quickPlayRealm({ items = [], active_id } = {}) {
  const playable = (realm) => realm.id > 0 && !realm.expired && realm.state !== "CLOSED";
  return items.find((realm) => realm.id === active_id && playable(realm)) || items.find(playable);
}

function playButtonState({ health, realm, busy, action } = {}) {
  const checks = health && Array.isArray(health.checks) ? health.checks : [];
  const proxyCheck = checks.find((c) => c.id === "proxy");
  const upstreamCheck = checks.find((c) => c.id === "upstream");
  const bridge = (health && health.bridge && typeof health.bridge === "object") ? health.bridge : {};
  const bridgeStatus = bridge.status || (typeof (health && health.bridge) === "string" ? health.bridge : "unknown");
  const upstreamState = (health && health.upstream_state) || "";
  const sessions = Number(health?.active_sessions ?? health?.sessions ?? 0);

  if (!health || upstreamState === "stopping" || (proxyCheck && proxyCheck.state === "problem")) {
    return { label: "Proxy offline", action: "none", disabled: true, pulse: false, why: "Start proxy.exe first." };
  }
  if (busy && action === "repair") {
    return {
      label: bridgeStatus === "offline" ? "Starting MuMu…" : "Reconnecting MuMu…",
      action: "none",
      disabled: true,
      pulse: true,
    };
  }
  if (busy && action === "open") {
    return { label: "Opening Minecraft…", action: "none", disabled: true, pulse: true };
  }
  if (busy && action === "play") {
    const healthy = bridgeStatus === "healthy" || bridgeStatus === "ok";
    return {
      label: healthy ? "Joining…" : "Starting MuMu…",
      action: "none",
      disabled: true,
      pulse: true,
    };
  }
  if (sessions > 0 && (upstreamState === "connected" || (upstreamCheck && upstreamCheck.state === "ready"))) {
    return { label: "In game", action: "open-hacks", disabled: false, pulse: false };
  }
  if (upstreamState === "connecting" || upstreamState === "reconnecting") {
    return { label: "Joining…", action: "none", disabled: true, pulse: true };
  }
  if (bridgeStatus === "degraded" || bridgeStatus === "offline") {
    return { label: bridgeStatus === "offline" ? "Start MuMu" : "Reconnect MuMu", action: "repair", disabled: sessions > 0, pulse: false };
  }
  if (!realm) {
    return { label: "Choose a Realm", action: "none", disabled: true, pulse: false, why: "Pick one of your worlds below first." };
  }
  if (realm.expired || realm.state === "CLOSED") {
    return { label: "Realm closed", action: "none", disabled: true, pulse: false, why: "Only its owner can open it again." };
  }
  return { label: "Play " + realm.name, action: "play", disabled: false, pulse: false };
}

function worldToScreen(wx, wz, center, scale, size) {
  return {
    px: size / 2 + (wx - center.x) * scale,
    py: size / 2 + (wz - center.z) * scale,
  };
}

function screenToWorld(px, py, center, scale, size) {
  return {
    wx: center.x + (px - size / 2) / scale,
    wz: center.z + (py - size / 2) / scale,
  };
}

function toNether(x, z) {
  return { x: Math.floor(x / 8), z: Math.floor(z / 8) };
}

function toOverworld(x, z) {
  return { x: Math.floor(x * 8), z: Math.floor(z * 8) };
}

function facingVector(yaw) {
  const rad = (Number(yaw) || 0) * (Math.PI / 180);
  return { dx: -Math.sin(rad), dz: Math.cos(rad) };
}

function hitTest(points, px, py, r) {
  const maxD2 = r * r;
  let best = null;
  let bestD2 = maxD2;
  for (const pt of points || []) {
    const dx = pt.px - px;
    const dy = pt.py - py;
    const d2 = dx * dx + dy * dy;
    if (d2 <= bestD2) {
      bestD2 = d2;
      best = pt;
    }
  }
  return best;
}

function clampMarkerToEdge(px, py, size, margin = 22) {
  const pad = 14;
  if (px >= pad && px <= size - pad && py >= pad && py <= size - pad) {
    return { clamped: false, px, py, angle: 0, edge: null };
  }
  const half = size / 2;
  const dx = px - half;
  const dy = py - half;
  const limit = Math.max(1, half - margin);
  const tx = dx !== 0 ? limit / Math.abs(dx) : Infinity;
  const ty = dy !== 0 ? limit / Math.abs(dy) : Infinity;
  const t = Math.min(tx, ty);
  const ex = half + dx * t;
  const ey = half + dy * t;
  const edge = Math.abs(dx) >= Math.abs(dy)
    ? (dx > 0 ? "right" : "left")
    : (dy > 0 ? "bottom" : "top");
  return { clamped: true, px: ex, py: ey, angle: Math.atan2(dy, dx), edge };
}

function formatMapDistance(wx, wz, refX, refZ) {
  const d = Math.hypot((Number(wx) || 0) - (Number(refX) || 0), (Number(wz) || 0) - (Number(refZ) || 0));
  if (d >= 1000) return `${(d / 1000).toFixed(1)}km`;
  return `${Math.round(d)}m`;
}

const DEFAULT_STARTER_PINS = [
  "lavaguard",
  "autoshield",
  "projectileguard",
  "blockesp",
  "fullbright",
  "killaura",
  "autoeat",
  "autototem",
];

function pinnedModules(hacks, pinIds) {
  const list = Array.isArray(hacks) ? hacks : [];
  const byId = new Map();
  for (const m of list) {
    if (m && m.hack_id) byId.set(String(m.hack_id).toLowerCase(), m);
  }
  const seen = new Set();
  const out = [];
  for (const rawId of pinIds || []) {
    const key = String(rawId || "").trim().toLowerCase();
    if (!key || seen.has(key)) continue;
    seen.add(key);
    const mod = byId.get(key);
    if (mod) out.push(mod);
  }
  return out;
}

function activeModules(hacks) {
  return (Array.isArray(hacks) ? hacks : []).filter((m) => m && m.state === "On");
}

function dimensionBadge(dim) {
  const s = typeof dim === "string" ? dim.trim().toLowerCase() : "";
  if (dim === 1 || s === "1" || s === "nether") {
    return { id: "nether", label: "Nether", tone: "err", color: "#ff665e" };
  }
  if (dim === 2 || s === "2" || s === "end") {
    return { id: "end", label: "End", tone: "purple", color: "#be9aff" };
  }
  return { id: "overworld", label: "Overworld", tone: "ok", color: "#3ddc5c" };
}

// ---------- places on the map ----------
// The waypoints and last death of one dimension in the order to show them: what the HUD points at,
// then nearest first, or by name when you are somewhere else and nothing here has a distance.
function placesIn(meta, dim) {
  const player = meta?.player;
  const from = player?.has_position && (player.dimension ?? 0) === dim ? player : null;
  const places = (meta?.waypoints || []).filter((wp) => (wp.dimension ?? 0) === dim).map((wp) => ({ ...wp, kind: "wp", key: wp.id || wp.name }));
  const death = meta?.last_death;
  if (death && (death.dimension ?? 0) === dim) places.push({ ...death, kind: "death", key: "death", name: "Last death" });
  for (const p of places) {
    p.tracked = Boolean(meta.tracking) && meta.tracking === p.key;
    p.distance = from ? Math.hypot(p.x - from.x, p.z - from.z) : null;
  }
  return places.sort((a, b) => b.tracked - a.tracked || (from ? a.distance - b.distance : a.name.localeCompare(b.name)));
}

// How many waypoints each dimension holds: [Overworld, Nether, End].
function waypointCounts(meta) {
  return [0, 1, 2].map((dim) => (meta?.waypoints || []).filter((wp) => (wp.dimension ?? 0) === dim).length);
}

// "40m SW": how far and which way, as the map shows it (north is up).
function bearingTo(from, x, z) {
  const dx = x - from.x, dz = z - from.z;
  const far = formatMapDistance(x, z, from.x, from.z);
  return Math.hypot(dx, dz) < 1 ? far : far + " " + compass(Math.atan2(-dx, dz) * (180 / Math.PI));
}

// Where a portal at this spot comes out, or null in the End.
function portalSide(x, z, dim) {
  if (dim === 0) return { ...toNether(x, z), dimension: 1 };
  if (dim === 1) return { ...toOverworld(x, z), dimension: 0 };
  return null;
}

// Where to look first in a dimension you are not in: the other end of a portal at your feet, else where
// you last were in this world, else its first place.
function peekCenter(meta, dim, last = null) {
  const p = meta?.player;
  const portal = p?.has_position ? portalSide(p.x, p.z, p.dimension ?? 0) : null;
  if (portal?.dimension === dim) return { x: portal.x, z: portal.z };
  if (last && (last.dimension ?? 0) === dim) return { x: last.x, z: last.z };
  const first = placesIn(meta, dim)[0];
  return first ? { x: first.x, z: first.z } : { x: 0, z: 0 };
}

// Keeps a box only when it covers none of the boxes kept before it, so labels never print over each other.
function claimBox(taken, box) {
  if (taken.some((t) => box.x < t.x + t.w && t.x < box.x + box.w && box.y < t.y + t.h && t.y < box.y + box.h)) return false;
  taken.push(box);
  return true;
}

const CHUNKBASE_SEED_MAP = "https://www.chunkbase.com/apps/seed-map";

function parseChunkbaseLink(value) {
  try {
    const url = new URL(value);
    if (url.origin + url.pathname !== CHUNKBASE_SEED_MAP || url.username || url.password) return null;
    const params = new URLSearchParams(url.hash.slice(1));
    const seed = params.get("seed") || "";
    const platform = params.get("platform") || "";
    const zoom = params.get("zoom") || "";
    // Minecraft seeds are signed 64-bit integers. Keep the original string for the URL.
    if (!/^-?\d{1,19}$/.test(seed) || BigInt.asIntN(64, BigInt(seed)) !== BigInt(seed)) return null;
    if (!/^bedrock_[a-z0-9_]+$/.test(platform)) return null;
    return { seed, platform, zoom: Number.isFinite(Number(zoom)) && Number(zoom) > 0 ? zoom : "0.25" };
  } catch {
    return null;
  }
}

// The seed map of a world: the link you saved for it, else the seed its server sent when you joined.
function worldSeedMap(storage, meta) {
  const saved = parseChunkbaseLink(storage.getItem("chunkbase-link:" + meta.target_id) || "");
  const key = "world-seed:" + meta.target_id;
  if (meta.seed) storage.setItem(key, meta.seed); // so it still works between games
  return saved || parseChunkbaseLink(`${CHUNKBASE_SEED_MAP}#seed=${storage.getItem(key)}&platform=bedrock_26_0`);
}

function chunkbaseURL(settings, player) {
  const dimension = ["overworld", "nether", "end"][player?.dimension];
  if (!settings || !player?.has_position || !dimension || !Number.isInteger(player.dimension) ||
      !Number.isFinite(player.x) || !Number.isFinite(player.z)) return null;
  const { seed, platform, zoom } = settings;
  const hash = new URLSearchParams({
    seed, platform, zoom, dimension, x: Math.floor(player.x), z: Math.floor(player.z),
  });
  return CHUNKBASE_SEED_MAP + "#" + hash;
}

function parseWaypointCoords(value) {
  const parts = value?.trim().split(/\s*,\s*|\s+/);
  if (!parts || (parts.length !== 2 && parts.length !== 3) || !parts.every((part) => /^[+-]?\d+$/.test(part))) return null;
  const blocks = parts.map(Number);
  if (blocks.some((block) => Math.abs(block) > 30_000_000)) return null;
  const [x, second, third] = blocks;
  return third === undefined ? { x, z: second } : { x, y: second, z: third };
}

function starterPins(hacks, preferredIds = DEFAULT_STARTER_PINS) {
  const ids = Array.isArray(preferredIds) || (preferredIds && typeof preferredIds[Symbol.iterator] === "function")
    ? preferredIds
    : DEFAULT_STARTER_PINS;
  return pinnedModules(hacks, ids);
}

// ---- Usefulness-first UI helpers (2026-11-26 refactor) ----

// Checks that need the user's attention. Disabled checks are a choice, not a fault.
function failingChecks(health) {
  const checks = Array.isArray(health?.checks) ? health.checks : [];
  return checks.filter((c) => c && c.state !== "ready" && c.state !== "disabled");
}

function inGameFromHealth(health) {
  if (!health) return false;
  const sessions = Number(health.active_sessions ?? health.sessions ?? 0);
  return sessions > 0 && (health.upstream_state === "connected" || health.upstream_state === undefined);
}

// One line for the top bar: dark when healthy, loud when not.
function connSummary(health, opts = {}) {
  if (!health) return { state: "err", text: "Proxy offline" };
  if (opts.stale) return { state: "err", text: "No response from proxy" };
  const upstream = health.upstream_state || "";
  if (upstream === "reconnecting" || upstream === "connecting") {
    return { state: "warn", text: upstream === "connecting" ? "Joining…" : "Reconnecting…" };
  }
  const failing = failingChecks(health).filter((c) => c.id !== "signin" && c.id !== "upstream");
  if (inGameFromHealth(health)) {
    const r = sessionReadout(health);
    const parts = [r.player];
    if (health.target_name) parts.push(health.target_name);
    if (r.ping !== "—") parts.push(r.ping);
    if (r.uptime !== "—") parts.push(r.uptime);
    return { state: failing.length ? "warn" : "ok", text: parts.join(", ") };
  }
  if (failing.length) {
    const worst = failing.find((c) => c.state === "problem") || failing[0];
    return { state: worst.state === "problem" ? "err" : "warn", text: worst.label + ": " + (worst.state === "problem" ? "problem" : "checking") };
  }
  return { state: "ok", text: "Ready, not in game" };
}

const RISK_NOTES = {
  experimental: "Experimental: it may misbehave.",
  "unit-tested": "Not proven in a live game yet.",
  "rubber-band": "The server may pull you back.",
};

// One compact risk marker per module instead of a pile of badges.
function riskLevel(hackId) {
  const badges = riskBadges(hackId);
  if (!badges.length) return null;
  const ids = badges.map((b) => b.id);
  const title = badges.map((b) => RISK_NOTES[b.id]).join(" ");
  if (ids.includes("experimental") || ids.includes("rubber-band")) {
    return { level: "risk", label: ids.includes("experimental") ? "Experimental" : "Rubber-band", title };
  }
  return { level: "untested", label: "Untested live", title };
}

// What X-ray shows now: "off", "search", or its preset (all, overworld, nether, storage, custom).
function xrayMode(xray) {
  if (!worldToggle(xray)?.on) return "off";
  const value = (id) => (xray.controls || []).find((c) => c.id === id)?.value || "";
  return value("search") ? "search" : value("preset") || "all";
}

// What a command said back, for a toast: its first line, short. "" when it said nothing. A heading
// ("Miner commands, each after .miner:") says nothing alone, so it points at the full text.
function replyLine(replies) {
  const first = String((Array.isArray(replies) ? replies : []).join("\n")).split("\n").map((l) => l.replace(/^\[hacks\]\s*/, "").trim()).find(Boolean) || "";
  if (first.endsWith(":")) return first.slice(0, -1) + ". Listed under Activity on Home.";
  return first.length > 160 ? first.slice(0, 159) + "…" : first;
}

// Everything that is switched on now, so Panic and loading a preset can be undone.
function switchedOn(items) {
  return (Array.isArray(items) ? items : [])
    .filter((m) => !m.service && (m.hack_id ? m.state === "On" : worldToggle(m)?.on))
    .map((m) => ({ id: m.hack_id || m.id, name: m.name || m.hack_id || m.id, job: moduleKind(m) === "job" }));
}

// Bedrock yaw: 0 = south (+Z), 90 = west, ±180 = north, -90 = east.
function compass(yaw) {
  const y = ((Number(yaw) % 360) + 360) % 360;
  if (!Number.isFinite(y)) return "";
  const names = ["S", "SW", "W", "NW", "N", "NE", "E", "SE"];
  return names[Math.round(y / 45) % 8];
}

// Proxy feed lines are chat text; flag the ones a player must not miss.
function feedLevel(text) {
  const t = String(text || "").toLowerCase().replace(/\.[a-z]\w*|\blast death\b/g, ""); // ".death" is a command and "Last death: x, y, z" a place
  if (/\b(error|failed|failure|kicked|died|death|disconnect(ed)?|refus|cannot|can't|denied)\b/.test(t)) return "err";
  if (/\b(low|not started|warning|warn|danger|stuck|retreat|hungry|lava|threat|heal up|leaves)\b/.test(t)) return "warn";
  return "";
}

// A game chat entry as a feed line.
function chatLine(e) {
  return { who: e.sender ? e.sender + (e.friend ? " (friend)" : "") : "", text: (e.muted ? "[muted] " : "") + (e.message || ""), time: e.time };
}

// "AutoTotem: totem in off hand" -> who says it and what, so the feed can be scanned by source.
// "Area corner 1: 5 64 5" stays whole: a number names a thing, not a speaker.
function feedParts(text) {
  const m = /^([A-Z][A-Za-z/ ]{1,28}): (.+)$/s.exec(String(text || ""));
  return m ? { source: m[1], text: m[2] } : { source: "", text: String(text || "") };
}

function vitalLevel(value) {
  const v = Number(value);
  if (!Number.isFinite(v)) return "";
  if (v <= 6) return "low";
  if (v <= 12) return "mid";
  return "";
}

// Map canvases draw one canvas pixel per screen pixel, so labels keep their size in a narrow pane.
// 0 means "not laid out yet, leave it alone".
function canvasPixels(width) {
  const w = Math.round(Number(width) || 0);
  return w < 1 ? 0 : Math.max(160, Math.min(640, w));
}

// Hearts and food as the game draws them: ten pips, each worth two points.
function pips(value) {
  const v = Math.max(0, Math.min(20, Math.ceil(Number(value) || 0)));
  return Array.from({ length: 10 }, (_, i) => (v >= i * 2 + 2 ? "full" : v === i * 2 + 1 ? "half" : "empty"));
}

// Enter in the Mods search toggles the module only when exactly one toggleable module matches.
function singleMatch(mods, query) {
  if (!String(query || "").trim()) return null;
  const hits = (mods || []).filter((m) => m && m.hack_id && (m.state === "On" || m.state === "Off") && moduleMatches(m, query));
  return hits.length === 1 ? hits[0] : null;
}

// Quick switches = pinned modules in pin order, then anything else that is on. Toggling a pinned
// switch never moves it, so the next click lands where the last one did.
function quickChips(hacks, pinIds) {
  const list = Array.isArray(hacks) ? hacks : [];
  const out = pinnedModules(list, pinIds);
  const seen = new Set(out.map((m) => m.hack_id));
  for (const m of list) {
    if (m && m.hack_id && m.state === "On" && !seen.has(m.hack_id)) { seen.add(m.hack_id); out.push(m); }
  }
  return out;
}

// What a running job says it is doing right now, from /api/live; "" when it does not report.
const JOB_LIVE_FIELD = { miner: "miner", area: "area", place: "placer", tunnel: "tunnel", tunnel3x3: "tunnel3x3", move: "moving", elytra: "elytra", cut: "cut" };
function jobStatus(id, live) {
  const text = live?.[JOB_LIVE_FIELD[id]] || (id === "tunnel" && live?.tunnel3x3) || "";
  return String(text).trim();
}

function itemLabel(name) {
  return String(name || "").replace(/^minecraft:/, "").replace(/_/g, " ");
}

// What a chest search found in one container: {"minecraft:diamond": 12} is "diamond ×12", most first.
function chestItems(items) {
  return Object.entries(items || {}).sort((a, b) => b[1] - a[1]).map(([name, n]) => `${itemLabel(name)} ×${n}`).join(", ");
}

// ---------- jobs ----------
// Every long-running task. `panel` jobs own a panel in the Jobs view; the others only appear in
// Home while they run (they are plain module toggles). Ids match /api/health running_jobs.
const JOBS = [
  { id: "miner", icon: "gem", label: "Diamond Miner", stop: ".miner stop", module: "diamondminer", panel: true, group: "Mining" },
  { id: "area", icon: "area", label: "Area Mine", stop: ".miner area stop", module: "diamondminer", panel: true, group: "Mining" },
  { id: "tunnel", icon: "tunnel", label: "Tunnel", stop: ".autotunnel stop", module: "autotunnel", panel: true, group: "Mining" },
  { id: "surface", icon: "up", label: "Surface", stop: ".surface stop", module: "surface", panel: true, group: "Mining" },
  { id: "place", icon: "wall", label: "Auto Place", stop: ".place stop", module: "autoplacer", panel: true, group: "Building" },
  { id: "build", icon: "house", label: "AutoBuild", stop: ".build stop", module: "autobuilder", panel: true, group: "Building" },
  { id: "move", icon: "move", label: "Move", stop: ".goto stop", module: "packetmove", panel: true, group: "Travel & Tools" },
  { id: "elytra", icon: "elytra", label: "Elytra flight", stop: ".efly stop", panel: true, group: "Travel & Tools" },
  { id: "macros", icon: "script", label: "Macros", stop: ".macro stop", module: "macro", panel: true, group: "Travel & Tools" },
  { id: "cut", icon: "cut", label: "Packet Cut", stop: ".cut off", panel: true, group: "Travel & Tools" },
  { id: "vein", icon: "pickaxe", label: "VeinMiner", stop: ".vein stop" },
  { id: "chop", icon: "axe", label: "TreeChop", stop: ".chop stop" },
];
const JOB_PANELS = JOBS.filter((j) => j.panel).map((j) => j.id);
const DEFAULT_JOB_PINS = ["miner", "tunnel", "move"];

function jobById(id) { return JOBS.find((j) => j.id === id) || null; }

// The job whose panel holds a job-backed module's settings ("diamondminer" -> miner), else null.
function jobForModule(hackId) {
  const j = JOBS.find((x) => x.module && x.module === hackId);
  return j ? j.id : null;
}

// What is running: known jobs in JOBS order, then unknown ids so nothing running is hidden.
function runningJobs(health) {
  const ids = (Array.isArray(health?.running_jobs) ? health.running_jobs : []).map((id) => (String(id) === "tunnel3x3" ? "tunnel" : String(id)));
  const out = JOBS.filter((j) => ids.includes(j.id));
  for (const id of ids) if (!jobById(id) && !out.some((j) => j.id === id)) out.push({ id, icon: "script", label: id, stop: "" });
  return out;
}

// Why an area job cannot start yet, or "" when it can. `live` is the player state, null until known.
function areaBlocker(id, live, mode) {
  if (!live || (id === "place" && mode === "brush")) return "";
  return /^Selected /.test(jobStatus(id, live)) ? "" : "Choose an area first.";
}

// The Jobs list on Home: pinned jobs first, always in pin order, then anything else that is
// running. Starting or stopping a pinned job never moves a row.
function homeJobs(pins, health) {
  const running = runningJobs(health);
  const out = [];
  for (const raw of Array.isArray(pins) ? pins : DEFAULT_JOB_PINS) {
    const j = jobById(String(raw));
    if (j?.panel && !out.some((x) => x.id === j.id)) out.push({ ...j, running: running.some((r) => r.id === j.id) });
  }
  return [...out, ...running.filter((r) => !out.some((x) => x.id === r.id)).map((r) => ({ ...r, running: true }))];
}

// "Start with last settings" for a pinned job chip; "" when the job has no one-click start.
function jobStartCommand(id, hacks) {
  const set = (hid) => ((Array.isArray(hacks) ? hacks : []).find((m) => m && m.hack_id === hid)?.settings) || {};
  switch (id) {
    case "miner": return ".miner start";
    case "area": return ".miner area start " + (set("diamondminer").areaMode || "top");
    case "place": return ".place start " + (set("autoplacer").mode || "bottom");
    case "tunnel": {
      const t = set("autotunnel");
      const len = Math.max(0, Math.floor(Number(t.length) || 0));
      if (t.mode === "debris") return `.autotunnel start debris ${len}`;
      if (t.mode === "3x3") return `.autotunnel start 3x3 ${t.direction || "facing"} ${len}`;
      return `.autotunnel start regular ${t.direction || "facing"} ${len}`;
    }
    case "surface": return ".surface";
    case "build": return ".build start";
    default: return "";
  }
}

// Which proxy messages belong in a job panel's log.
const JOB_LOG_PATTERNS = {
  miner: /diamond miner|\bminer\b(?! area)/i,
  area: /\barea\b/i,
  place: /\bplace[rd]?\b|auto place\b/i,
  tunnel: /tunnel|3[×x]3|debris/i,
  surface: /surface|mineup/i,
  move: /\bgoto\b|\bnudge|^move:|walking/i,
  elytra: /(^|\s)Elytra:|\.efly\b/,
  macros: /macro/i,
  cut: /\bcut\b|dropcut/i,
};
function jobLogMatch(id, text) {
  const re = JOB_LOG_PATTERNS[id];
  if (/^(Commands\b|Unknown command\b)/.test(String(text || ""))) return false; // .help names every job
  return Boolean(re && re.test(String(text || "")));
}

// World tools that a switch can toggle.
const WORLD_TOGGLES = ["xray", "daylight", "clear_weather", "coordinates", "hud"];
function worldToggle(m) {
  return !m || m.hack_id || !WORLD_TOGGLES.includes(m.id) ? null : { on: /^on\b|\(on\)/i.test(String(m.state || "")) }; // Coordinates can be "World default (On)"
}

// What a world tool's state says beyond on/off, which the tile already shows: "On (Preset: Nether)"
// -> "Preset: Nether". An off or merely ready tool has nothing to add.
function worldStateNote(state) {
  return String(state || "").replace(/^(off\b.*|ready)$/i, "").replace(/^on\b\s*/i, "").replace(/^\((.*)\)$/, "$1");
}

// How a module row behaves: "job" (status + Stop + Open in Jobs), "switch", "addon" (info line),
// or "info" (no switch; e.g. waypoints).
function moduleKind(m) {
  if (!m) return "info";
  if (m.service) return "service";
  if (m.hack_id) return jobForModule(m.hack_id) ? "job" : "switch";
  if (String(m.category || "") === "Realm Add-on") return "addon";
  return worldToggle(m) ? "switch" : "info";
}

// "N on" counts hack modules and world toggles that are on; add-ons and job rows are excluded.
function onCount(items) {
  let n = 0;
  for (const m of Array.isArray(items) ? items : []) {
    if (moduleKind(m) !== "switch") continue;
    if (m.hack_id ? m.state === "On" : worldToggle(m).on) n++;
  }
  return n;
}

// Unread count since the last seen sequence number; never negative.
function unreadCount(latest, seen) {
  const a = Number(latest) || 0;
  const b = Number(seen) || 0;
  return a > b ? a - b : 0;
}

function intOr(v, fallback) {
  const n = Number(v);
  return v !== "" && v !== null && v !== undefined && Number.isFinite(n) ? Math.floor(n) : fallback;
}

// ".goto x y z" with y falling back to the player's height (or 64). Returns "" without X and Z.
function gotoCommand(x, y, z, fallbackY) {
  const gx = intOr(x, null);
  const gz = intOr(z, null);
  if (gx === null || gz === null) return "";
  return `.goto ${gx} ${intOr(y, intOr(fallbackY, 64))} ${gz}`;
}

// Fly somewhere with the elytra autopilot; "" until X and Z are whole numbers.
function eflyCommand(x, z) {
  const fx = intOr(x, null);
  const fz = intOr(z, null);
  if (fx === null || fz === null) return "";
  return `.efly ${fx} ${fz}`;
}

// Dig a 3x3 tunnel toward target coordinates (Y optional); "" until X and Z are whole numbers.
function tunnel3x3ToCommand(x, y, z) {
  const tx = intOr(x, null);
  const tz = intOr(z, null);
  if (tx === null || tz === null) return "";
  const ty = intOr(y, null);
  return ty === null ? `.autotunnel to ${tx} ${tz}` : `.autotunnel to ${tx} ${ty} ${tz}`;
}

// Module settings in their sections (Go's Base.Section), in order: [{ group, controls }]. Settings
// added before any section form a first group with an empty title.
function groupControls(controls) {
  const out = [];
  for (const c of Array.isArray(controls) ? controls : []) {
    const g = String(c?.group || "");
    if (!out.length || out[out.length - 1].group !== g) out.push({ group: g, controls: [] });
    out[out.length - 1].controls.push(c);
  }
  return out;
}

// Corner targets a map click can fill. Returns the command for a target, or "".
const CORNER_TARGETS = [
  { id: "area1", label: "Area Mine corner 1", job: "area", cmd: ".miner area pos1" },
  { id: "area2", label: "Area Mine corner 2", job: "area", cmd: ".miner area pos2" },
  { id: "place1", label: "Auto Place corner 1", job: "place", cmd: ".place pos1" },
  { id: "place2", label: "Auto Place corner 2", job: "place", cmd: ".place pos2" },
  { id: "tunnel3x3", label: "3×3 Tunnel target", job: "tunnel", cmd: "" },
  { id: "build", label: "AutoBuild anchor", job: "build", cmd: "" },
];
function cornerCommand(targetId, x, y, z) {
  const t = CORNER_TARGETS.find((c) => c.id === targetId);
  const c = [x, y, z].map((v) => intOr(v, null));
  if (!t || !t.cmd || c.includes(null)) return "";
  return `${t.cmd} ${c[0]} ${c[1]} ${c[2]}`;
}

// Adds a small working macro to macros.json text, so there is something to change. Throws when the text is not valid JSON.
function withExampleMacro(raw) {
  const file = String(raw || "").trim() ? JSON.parse(raw) : {};
  const macros = Array.isArray(file.macros) ? file.macros : [];
  let name = "example";
  for (let n = 2; macros.some((m) => m.name === name); n++) name = "example " + n;
  const steps = [{ type: "cmd", cmd: ".pos" }, { type: "wait", ms: 2000 }, { type: "enable", module: "autoeat" }];
  return JSON.stringify({ ...file, macros: [...macros, { name, trigger: { type: "manual" }, steps }] }, null, 2) + "\n";
}

// Worlds a preset can be tied to, as {id, name}: where you are now, your Realms, then the servers in config.json.
function worldChoices(targets, realms) {
  const out = [];
  const add = (id, name) => { if (id && !out.some((w) => w.id === id)) out.push({ id, name: name || id }); };
  add(targets?.current?.id, String(targets?.current?.name || "").replace(/^Realm /, ""));
  for (const r of realms?.items || []) if (r.id > 0) add("realm:" + r.id, r.name);
  for (const t of targets?.items || []) if (t.remote_addr) add("server:" + t.remote_addr.trim().toLowerCase(), t.name);
  return out;
}

// ---------- generated Help ----------
const HELP_GROUPS = [
  ["Menus", [".gui", ".mods", ".hacks", ".help"]],
  ["Modules", [".t", ".info", ".set", ".preset", ".friend"]],
  ["Render", [".xray", ".daylight", ".weather", ".nightvision", ".coords", ".hud", ".blockesp"]],
  ["Navigation", [".pos", ".ping", ".death", ".wp", ".find", ".goto", ".nudge", ".efly"]],
  ["Jobs", [".miner", ".place", ".autotunnel", ".surface", ".vein", ".tunnel", ".chop", ".build", ".macro"]],
  ["Social", [".players", ".seen", ".mute", ".unmute"]],
  ["Emergency", [".panic", ".cut", ".dropcut", ".rescue"]],
];
// Groups every COMMANDS entry exactly once; unlisted commands land in "Other".
function helpSections(commands) {
  const list = Array.isArray(commands) ? commands : [];
  const used = new Set();
  const out = [];
  for (const [title, cmds] of HELP_GROUPS) {
    const items = cmds.map((c) => list.find((x) => x.cmd === c)).filter(Boolean);
    items.forEach((x) => used.add(x.cmd));
    if (items.length) out.push({ title, items });
  }
  const rest = list.filter((x) => !used.has(x.cmd));
  if (rest.length) out.push({ title: "Other", items: rest });
  return out;
}

// ---------- System view sub-tabs ----------
// groups: one array of section ids per tab, first id names the tab. Returns the ids to show for `id`
// (the whole group that contains it), falling back to the first tab.
function moreSectionsFor(groups, id) {
  const list = Array.isArray(groups) ? groups.filter((g) => Array.isArray(g) && g.length) : [];
  return list.find((g) => g.includes(id)) || list[0] || [];
}

// ---------- workspace panes ----------
// Up to three side-by-side panes; every slot always holds a distinct view, so picking a view
// that another slot holds swaps the two instead of showing it twice.
const PANE_VIEWS = ["home", "modules", "jobs", "map", "system"];
// Saved layouts and URLs from before the overhaul use the old view names.
const VIEW_ALIASES = { play: "home", mods: "modules", autobuild: "jobs", more: "system" };
const viewName = (v) => VIEW_ALIASES[v] || v;
const PANE_MAX = 3;
const PANE_NARROW = 900; // below this width only the focused pane is shown
const DEFAULT_LAYOUT = { count: 2, views: ["home", "modules", "map"], sizes: [1, 1, 1], focus: 0 };

function normalizeLayout(saved) {
  const s = saved && typeof saved === "object" ? saved : {};
  const count = [1, 2, 3].includes(s.count) ? s.count : DEFAULT_LAYOUT.count;
  const views = [];
  for (const raw of Array.isArray(s.views) ? s.views : DEFAULT_LAYOUT.views) {
    const v = viewName(raw);
    if (PANE_VIEWS.includes(v) && !views.includes(v) && views.length < PANE_MAX) views.push(v);
  }
  for (const v of [...DEFAULT_LAYOUT.views, ...PANE_VIEWS]) {
    if (views.length >= PANE_MAX) break;
    if (!views.includes(v)) views.push(v);
  }
  const sizes = [0, 1, 2].map((i) => {
    const n = Number(Array.isArray(s.sizes) ? s.sizes[i] : NaN);
    return Number.isFinite(n) && n > 0 ? Math.min(5, Math.max(0.2, n)) : 1;
  });
  const focus = Number.isInteger(s.focus) && s.focus >= 0 && s.focus < count ? s.focus : Math.min(DEFAULT_LAYOUT.focus, count - 1);
  return { count, views, sizes, focus };
}

// Slots on screen: all `count` slots when wide, only the focused one when narrow.
function visibleSlots(layout, width) {
  if (width < PANE_NARROW) return [layout.focus];
  return Array.from({ length: layout.count }, (_, i) => i);
}

// Put `view` in `slot`; if another slot holds it, the two swap. Focus moves to `slot`.
function placeView(layout, slot, view) {
  const next = normalizeLayout(layout);
  view = viewName(view);
  if (!PANE_VIEWS.includes(view) || slot < 0 || slot >= PANE_MAX) return next;
  const from = next.views.indexOf(view);
  if (from === -1) next.views[slot] = view;
  else [next.views[from], next.views[slot]] = [next.views[slot], next.views[from]];
  next.focus = Math.min(slot, next.count - 1);
  return next;
}

// Open a view from a link, URL or shortcut: focus it if it is already on screen,
// otherwise load it into the focused pane.
function openView(layout, view, width) {
  const next = normalizeLayout(layout);
  view = viewName(view);
  if (!PANE_VIEWS.includes(view)) return next;
  const shown = visibleSlots(next, width).find((i) => next.views[i] === view);
  if (shown !== undefined) { next.focus = shown; return next; }
  return placeView(next, next.focus, view);
}

function setPaneCount(layout, count) {
  const next = normalizeLayout(layout);
  if (![1, 2, 3].includes(count)) return next;
  next.count = count;
  if (next.focus >= count) next.focus = count - 1;
  return next;
}

// Drag the divider after `slot` by `delta` (in the same units as sizes); both panes keep >= 20%
// of their combined size.
function dragSizes(sizes, slot, delta) {
  const out = sizes.slice();
  const pair = out[slot] + out[slot + 1];
  if (!Number.isFinite(pair) || !Number.isFinite(delta)) return out;
  const min = pair * 0.2;
  const left = Math.min(pair - min, Math.max(min, out[slot] + delta));
  out[slot] = left;
  out[slot + 1] = pair - left;
  return out;
}

if (typeof globalThis !== "undefined") {
  Object.assign(globalThis, {
    moreSectionsFor,
    JOBS,
    JOB_PANELS,
    DEFAULT_JOB_PINS,
    jobById,
    jobForModule,
    runningJobs,
    homeJobs,
    jobStartCommand,
    jobLogMatch,
    worldToggle,
    worldStateNote,
    moduleKind,
    onCount,
    unreadCount,
    gotoCommand,
    eflyCommand,
    tunnel3x3ToCommand,
    groupControls,
    CORNER_TARGETS,
    cornerCommand,
    withExampleMacro,
    worldChoices,
    HELP_GROUPS,
    helpSections,
    PANE_VIEWS,
    VIEW_ALIASES,
    viewName,
    PANE_NARROW,
    DEFAULT_LAYOUT,
    normalizeLayout,
    visibleSlots,
    placeView,
    openView,
    setPaneCount,
    dragSizes,
    failingChecks,
    checkRows,
    inGameFromHealth,
    connSummary,
    riskLevel,
    xrayMode,
    replyLine,
    switchedOn,
    actionLabel,
    COMMAND_NAMES,
    compass,
    feedLevel,
    feedParts,
    chatLine,
    vitalLevel,
    pips,
    canvasPixels,
    singleMatch,
    quickChips,
    jobStatus,
    areaBlocker,
    itemLabel,
    chestItems,
    RISK,
    riskBadges,
    categoryOf,
    moduleLook,
    MODULE_LOOK,
    moduleMatches,
    categoryCounts,
    presetDiff,
    bindConflict,
    groupBinds,
    COMMANDS,
    SUBCOMMANDS,
    suggest,
    paletteMatches,
    paletteCommand,
    optionLabel,
    numericSetting,
    standY,
    settingWriter,
    levelClass,
    filterLogs,
    formatLogLine,
    lastLines,
    agoText, formatUptime,
    sessionReadout,
    reconnectSummary,
    pipelineSteps,
    quickPlayRealm,
    playButtonState,
    sampleBreadcrumbs,
    worldToScreen,
    screenToWorld,
    toNether,
    toOverworld,
    placesIn,
    waypointCounts,
    bearingTo,
    portalSide,
    peekCenter,
    claimBox,
    facingVector,
    hitTest,
    clampMarkerToEdge,
    formatMapDistance,
    DEFAULT_STARTER_PINS,
    pinnedModules,
    activeModules,
    dimensionBadge,
    parseChunkbaseLink,
    worldSeedMap,
    chunkbaseURL,
    parseWaypointCoords,
    starterPins,
  });
}
