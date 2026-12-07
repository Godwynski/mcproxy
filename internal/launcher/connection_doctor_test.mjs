import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { createContext, runInContext } from "node:vm";

const source = await readFile(new URL("./web/connection-doctor.js", import.meta.url), "utf8");

function launcherDoctor() {
  const node = (tag) => ({
    tag, textContent: "", dataset: {}, children: [], dateTime: "",
    append(...children) { this.children.push(...children); },
    replaceChildren(...children) { this.children = children; },
  });
  const elements = {
    "doctor-summary": node("span"),
    "doctor-checks": node("dl"),
    "doctor-checked-at": node("time"),
    "doctor-empty": node("p"),
  };
  const document = {
    getElementById: (id) => elements[id],
    createElement: node,
  };
  const context = createContext({ document });
  runInContext(source, context);
  return { render: context.renderConnectionDoctor, elements };
}

test("connection doctor renders a failed stage and its observation time", () => {
  const { render, elements } = launcherDoctor();
  render({
    checks: [
      { label: "TCP signaling", state: "ready", detail: "Expected port mapped." },
      { label: "UDP gameplay", state: "problem", detail: "Choose Recover bridge." },
      { label: "Realm connection", state: "unknown", detail: "Join in Minecraft to check." },
    ],
    bridge: { checked_at: "2026-11-23T10:00:00Z" },
  });
  assert.equal(elements["doctor-summary"].textContent, "Action needed");
  assert.equal(elements["doctor-checked-at"].dateTime, "2026-11-23T10:00:00Z");
  const rows = elements["doctor-checks"].children;
  assert.equal(rows.length, 3);
  const [label, state, detail] = [rows[1].children[0], ...rows[1].children[1].children];
  assert.equal(label.textContent, "UDP gameplay");
  assert.equal(state.textContent, "Needs attention");
  assert.equal(detail.textContent, "Choose Recover bridge.");
});

test("connection doctor clears retained observations if status becomes unavailable", () => {
  const { render, elements } = launcherDoctor();
  render({ checks: [{ id: "upstream", label: "Realm connection", state: "ready", detail: "Connected." }] });
  assert.equal(elements["doctor-summary"].textContent, "Connected");
  assert.equal(elements["doctor-checks"].children.length, 1);
  render({});
  assert.equal(elements["doctor-summary"].textContent, "Status unavailable");
  assert.equal(elements["doctor-checks"].children.length, 0);
  assert.equal(elements["doctor-checked-at"].dateTime, "");
});

test("an idle launcher does not claim it has connected to the Realm", () => {
  const { render, elements } = launcherDoctor();
  render({ checks: [
    { label: "Windows proxy", state: "ready", detail: "Listening." },
    { label: "Realm connection", state: "unknown", detail: "Join the Realm." },
  ] });
  assert.equal(elements["doctor-summary"].textContent, "Awaiting join");
  assert.equal(elements["doctor-checks"].children[1].children[1].children[0].textContent, "Unchecked");
});

test("doctor rows carry their state so healthy rows can stay hidden", () => {
  const { render, elements } = launcherDoctor();
  render({ checks: [
    { id: "adb", label: "MuMu device", state: "ready", detail: "OK." },
    { id: "udp", label: "UDP gameplay", state: "problem", detail: "Relay down." },
  ] });
  const states = elements["doctor-checks"].children.map((row) => row.dataset.state);
  assert.deepEqual(states, ["ready", "problem"]);
});
