// What this page remembers about itself: text size, scenery, sounds and desktop notifications. Also the
// backup of everything you set up. Exposes: announce(text, level).
(() => {
  const KEY = "launcher.prefs";
  const controls = { size: byId("pref-size"), notify: byId("pref-notify"), sound: byId("pref-sound"), scenery: byId("pref-scenery") };
  let prefs = normalizePrefs(store.get(KEY));

  function show() {
    document.documentElement.dataset.size = prefs.size;
    controls.size.value = prefs.size;
    for (const k of ["notify", "sound", "scenery"]) controls[k].checked = prefs[k];
  }
  function save(change) {
    prefs = normalizePrefs({ ...prefs, ...change });
    store.set(KEY, prefs);
    show();
    window.dispatchEvent(new CustomEvent("launcher:prefs"));
  }
  controls.size.addEventListener("change", (e) => save({ size: e.target.value }));
  controls.scenery.addEventListener("change", (e) => save({ scenery: e.target.checked }));
  controls.sound.addEventListener("change", (e) => { save({ sound: e.target.checked }); if (prefs.sound) beep("done"); }); // so you know what to listen for
  controls.notify.addEventListener("change", async (e) => {
    if (!e.target.checked) { save({ notify: false }); return; }
    const answer = typeof Notification === "undefined" ? "denied" : await Notification.requestPermission();
    save({ notify: answer === "granted" });
    if (answer !== "granted") toast("The browser blocks notifications for this page. Allow them next to its address, then try again.", { error: true });
  });

  let audio = null;
  function beep(level) {
    try {
      audio ||= new AudioContext();
      const notes = level === "done" ? [523, 784] : [440, 330]; // up for good news, down for a warning
      notes.forEach((freq, i) => {
        const osc = audio.createOscillator(), gain = audio.createGain(), at = audio.currentTime + i * 0.13;
        osc.type = "square";
        osc.frequency.value = freq;
        gain.gain.setValueAtTime(0.05, at);
        gain.gain.exponentialRampToValueAtTime(0.0001, at + 0.12);
        osc.connect(gain).connect(audio.destination);
        osc.start(at);
        osc.stop(at + 0.13);
      });
    } catch { /* no sound on this machine */ }
  }

  // Tells you when you are not looking at the page. While you are, the HUD already shows it.
  let lastAt = 0;
  window.announcing = () => prefs.sound || prefs.notify;
  window.announce = (text, level) => {
    if (document.hasFocus() || Date.now() - lastAt < 4000) return false; // one at a time in a bad fight
    lastAt = Date.now();
    if (prefs.sound) beep(level);
    if (prefs.notify && typeof Notification !== "undefined" && Notification.permission === "granted") new Notification("mcproxy", { body: text, icon: "/img/logo.svg", tag: "mcproxy" });
    return prefs.sound || prefs.notify;
  };

  // ---------- backup ----------
  const msg = byId("backup-msg");
  byId("backup-save").addEventListener("click", async () => {
    try {
      const data = await request("/api/backup");
      const a = el("a");
      a.href = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], { type: "application/json" }));
      a.download = `mcproxy-backup-${new Date().toISOString().slice(0, 10)}.json`;
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 10000);
      msg.textContent = "";
    } catch (e) { msg.textContent = e.message; }
  });
  byId("backup-file").addEventListener("change", async (e) => {
    const picked = e.target.files?.[0];
    e.target.value = ""; // picking the same file again must still count
    if (!picked) return;
    let backup;
    try { backup = JSON.parse(await picked.text()); } catch { msg.textContent = "That file is not a backup from this page."; return; }
    msg.textContent = "Restoring…";
    try {
      const r = await request("/api/backup", { backup });
      msg.textContent = (r.warnings || []).join(" ");
      toast("Restored " + picked.name, { timeout: 15000, action: { label: "Undo", run: undo } });
      refresh();
    } catch (err) { msg.textContent = err.message; }
  });
  async function undo() {
    try { await request("/api/backup", { action: "undo" }); toast("Your settings are back as they were."); refresh(); }
    catch (e) { toast(e.message, { error: true }); }
  }
  function refresh() {
    window.refreshModules?.();
    for (const name of ["launcher:macros", "launcher:restored"]) window.dispatchEvent(new CustomEvent(name));
  }

  show();
})();
