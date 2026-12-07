const connectionCheckStates = {
  ready: ["Ready", "ok"],
  problem: ["Needs attention", "err"],
  checking: ["Checking", "warn"],
  unknown: ["Unchecked", "unknown"],
  disabled: ["Disabled", "unknown"],
};

function renderConnectionDoctor(data = {}) {
  const summary = document.getElementById("doctor-summary");
  const list = document.getElementById("doctor-checks");
  const checkedAt = document.getElementById("doctor-checked-at");
  const empty = document.getElementById("doctor-empty");
  const checks = Array.isArray(data.checks) ? data.checks : [];
  const timestamp = data.bridge?.checked_at || "";
  const date = new Date(timestamp);
  const hasTime = !Number.isNaN(date.getTime());
  checkedAt.hidden = !hasTime;
  checkedAt.dateTime = hasTime ? timestamp : "";
  checkedAt.textContent = hasTime ? "Bridge checked at " + date.toLocaleTimeString() : "";

  if (!checks.length) {
    summary.textContent = "Status unavailable";
    summary.dataset.state = "unknown";
    empty.textContent = "Use Refresh in Realms & worlds to try again.";
    empty.hidden = false;
    list.replaceChildren();
    return;
  }

  const upstream = checks.find((check) => check.id === "upstream")?.state;
  if (checks.some((check) => check.state === "problem")) {
    summary.textContent = "Action needed";
    summary.dataset.state = "err";
  } else if (upstream === "ready") {
    summary.textContent = "Connected";
    summary.dataset.state = "ok";
  } else if (upstream === "checking") {
    summary.textContent = "Connecting";
    summary.dataset.state = "warn";
  } else {
    summary.textContent = "Awaiting join";
    summary.dataset.state = "unknown";
  }
  empty.hidden = true;
  list.replaceChildren(...checks.map((check) => {
    const row = document.createElement("div");
    const label = document.createElement("dt");
    const value = document.createElement("dd");
    const state = document.createElement("span");
    const detail = document.createElement("p");
    const [stateText, stateColor] = connectionCheckStates[check.state] || connectionCheckStates.unknown;
    label.textContent = check.label;
    state.textContent = stateText;
    state.dataset.state = stateColor;
    detail.textContent = check.detail;
    value.append(state, detail);
    row.dataset.state = check.state || "unknown";
    row.append(label, value);
    return row;
  }));
}
