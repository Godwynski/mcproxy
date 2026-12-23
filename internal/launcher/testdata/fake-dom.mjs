// A fake DOM just deep enough for the launcher scripts: a real tree with classes, attributes, focus and a
// canvas that records the text drawn on it. get(id) makes the element the first time it is asked for.
export function makeDom() {
  const byId = new Map();
  const document = new EventTarget();
  class Element extends EventTarget {
    constructor(tag = "div") { super(); this.tag = tag; }
    dataset = {}; style = {}; attrs = {}; children = []; parent = null; hidden = false; disabled = false; title = ""; value = ""; own = ""; scrolls = []; drawn = [];
    offsetHeight = 300; scrollTop = 0; className = ""; hovered = false; width = 640; height = 640;
    classList = {
      contains: (c) => this.className.split(" ").includes(c),
      add: (c) => { if (!this.classList.contains(c)) this.className = (this.className + " " + c).trim(); },
      remove: (c) => this.classList.toggle(c, false),
      toggle: (c, on) => { this.className = this.className.split(" ").filter((x) => x && x !== c).concat(on ? c : []).join(" "); },
    };
    get textContent() { return this.own + this.children.map((c) => c.textContent).join(""); }
    set textContent(v) { this.own = String(v); this.children = []; }
    get isConnected() { return document.body.contains(this); }
    setAttribute(k, v) { this.attrs[k] = String(v); }
    getAttribute(k) { return this.attrs[k] ?? null; }
    removeAttribute(k) { delete this.attrs[k]; }
    append(...nodes) { for (const n of nodes) { n.parent = this; this.children.push(n); } }
    replaceChildren(...nodes) { for (const c of this.children) if (!nodes.includes(c)) c.parent = null; this.children = []; this.append(...nodes); }
    replaceWith(n) { const at = this.parent.children.indexOf(this); n.parent = this.parent; this.parent.children[at] = n; this.parent = null; }
    remove() { if (this.parent) this.parent.children = this.parent.children.filter((c) => c !== this); this.parent = null; }
    contains(n) { for (let x = n; x; x = x.parent) if (x === this) return true; return false; }
    matches(sel) { return sel === ":hover" && this.hovered; }
    all() { return this.children.flatMap((c) => (c.all ? [c, ...c.all()] : [])); }
    // ".class", ".class[data-id="x"]", or "[data-attr="val"]", anywhere below.
    querySelector(sel) {
      const attrMatch = /^\[data-([\w-]+)="(.*)"\]$/.exec(sel);
      if (attrMatch) {
        const key = attrMatch[1].replace(/-([a-z])/g, (_, c) => c.toUpperCase());
        return this.all().find((n) => n.dataset[key] === attrMatch[2]) || null;
      }
      const [, cls, id] = /^\.([\w-]+)(?:\[data-id="(.*)"\])?$/.exec(sel) || [];
      return this.all().find((n) => n.classList.contains(cls) && (id === undefined || n.dataset.id === id)) || null;
    }
    focus() { document.activeElement = this; }
    click() { if (!this.disabled) this.dispatchEvent(new Event("click")); }
    scrollIntoView(opts) { this.scrolls.push(opts); }
    // A key on a focused element reaches the elements around it, like the real thing.
    press(key) { const e = Object.assign(new Event("keydown", { cancelable: true }), { key }); for (let n = this; n; n = n.parent) n.dispatchEvent(e); return e; }
    setPointerCapture() {}
    getBoundingClientRect() { return { left: 0, top: 0, width: this.width, height: this.height }; }
    getContext() {
      return new Proxy({}, {
        get: (_, name) => (name === "measureText" ? (text) => ({ width: text.length * 7 })
          : name === "fillText" ? (text, x, y) => { this.drawn.push({ text, x, y }); }
          : name === "clearRect" ? () => { this.drawn = []; } : () => {}),
        set: () => true,
      });
    }
  }
  const get = (id) => { if (!byId.has(id)) byId.set(id, new Element()); return byId.get(id); };
  const body = new Element();
  Object.assign(document, { body, activeElement: body, getElementById: get, createElement: (tag) => new Element(tag), createTextNode: (s) => ({ textContent: s }) });
  return { document, get, Element };
}
