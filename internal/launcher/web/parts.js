// Small DOM pieces every view shares: el, iconWell, placeRow, fillActions, showAbove and addLine.
function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined && text !== null) node.textContent = text;
  return node;
}

// The square at the left of a tile or row: its icon, lit while the thing is on.
function iconWell(icon) {
  const well = el("span", "well");
  well.append(el("i", "ic ic-" + icon));
  return well;
}

// Hearts or food as the game draws them, with the number for a glance.
function pipRow(kind, label, value) {
  const row = el("span", "pips pips-" + kind);
  row.setAttribute("role", "img");
  row.setAttribute("aria-label", `${label} ${value} of 20`);
  row.dataset.level = vitalLevel(value);
  row.append(...pips(value).map((p) => el("i", p)), el("b", "", value));
  return row;
}

// A place as a tile: icon, name, then how far away it is and where. Clicking it calls open.
function placeRow(icon, open) {
  const li = el("li", "mod"), row = el("div", "mod-row"), main = el("button", "mod-main");
  const name = el("span", "mod-name"), desc = el("span", "mod-desc"), far = el("b", "far"), where = el("span", "");
  main.type = "button";
  main.addEventListener("click", open);
  desc.append(far, where);
  main.append(iconWell(icon), name, desc);
  row.append(main);
  li.append(row);
  return { li, row, main, name, far, where };
}

// Fills a select with actions in groups (see actionGroups). A saved action that is not among them stays
// selectable, so opening the list never changes it.
function fillActions(select, groups, value, first) {
  const option = (line, label) => { const o = el("option", "", label); o.value = line; o.selected = line === value; return o; };
  const known = !value || groups.some((g) => g.actions.some((a) => a.line === value));
  select.replaceChildren(
    ...(first === undefined ? [] : [option("", first)]),
    ...(known ? [] : [option(value, actionLabel(value))]),
    ...groups.map((g) => {
      const og = el("optgroup");
      og.label = g.group;
      og.append(...g.actions.map((a) => option(a.line, a.label)));
      return og;
    }),
  );
  select.value = value || "";
}

// Scrolls a tile just far enough to stay in sight above the tray docked under it.
function showAbove(tile, sheet) {
  tile.style.scrollMarginBottom = sheet.offsetHeight + 8 + "px";
  tile.scrollIntoView({ block: "nearest", behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" });
}

// Adds one line to a feed, chat or job log and keeps the newest in view. The time shows once per
// minute: on every line it only hides what the lines say.
function addLine(list, { text, who, time, cls = "", max = 200 }) {
  const when = time ? new Date(time) : new Date();
  const at = Number.isNaN(when.getTime()) ? "" : when.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
  const parts = who ? { source: who, text } : feedParts(text);
  const line = el("span", "");
  if (who) line.append(el("i", "ic sm ic-chat"));
  if (parts.source) line.append(el("b", "", parts.source + ":"), document.createTextNode(" "));
  line.append(document.createTextNode(parts.text));
  const li = el("li", cls);
  li.title = at;
  li.append(el("time", "t", at === list.dataset.at && list.children.length ? "" : at), line);
  list.dataset.at = at;
  const atBottom = list.scrollHeight - list.scrollTop - list.clientHeight < 30;
  list.append(li);
  while (list.children.length > max) list.firstElementChild.remove();
  if (atBottom) list.scrollTop = list.scrollHeight;
}
