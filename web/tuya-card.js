// nina-tuya-card: the tuya plugin's card on her Settings (cards.json, settings: true): the Smart Life sign-in, the
// sensors by device ID, the account's devices and each one's room. Her home's readings are on her own Sensors card
// (nina-ha-integration ha-ui/www/nina/nina-sensors-card.js: her rooms from her world, whichever plugin provides the
// devices; the maintainer, 2026-12-08: "card should be from Nina"), no longer on a card of this plugin's. It extends her
// card frame (window.Nina from nina-cards.js) and talks to the plugin's own process through her panel: plugin_call to
// its /ui/..., its state back as plugin events ({"ev": "plugin", "plugin": "tuya", "event": "tuya_state", ...}).
await customElements.whenDefined("nina-whatsapp-card"); // nina-cards.js loaded: window.Nina is there
const { Base, api, stream } = window.Nina;
const call = (path, body) => api("/api/do", { action: "plugin_call", arg: JSON.stringify({ plugin: "tuya", path, body: body || {} }) });
const esc = (s) => String(s ?? "").replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]);
const SENSORS = new Set(["wsdcg", "wsdcgq", "co2bj", "hjjcy", "mcs"]); // Tuya's categories that report temperature or humidity

class NinaTuyaCard extends Base {
  get css() {
    return `
      .sensors, .devs, .alarms { display: flex; flex-direction: column; gap: 6px; margin: 6px 0; }
      .s { display: flex; align-items: center; gap: 10px; background: rgba(0,0,0,.35); border-radius: 10px; padding: 8px 12px; }
      .s .n { flex: 1; min-width: 0; } .s .n b { font-weight: 600; } .s .n .id { opacity: .55; font-size: .8em; }
      .s .t { font-size: 1.6em; font-weight: 300; min-width: 2.6em; } .s .h { opacity: .8; } .s .e { color: #f0a08a; font-size: .85em; }
      .s button { padding: 6px 12px; background: rgba(255,255,255,.12); } .s input { flex: .6; }
      .qr { display: none; text-align: center; margin: 8px 0; } .qr img { width: 240px; height: 240px; background: #fff; padding: 10px; border-radius: 12px; }
      .s.alarm { background: rgba(180,40,30,.55); } .s .b { opacity: .85; }
      .msg { min-height: 1.2em; } .err { color: #f0a08a; } h4 { margin: 10px 0 2px; font-weight: 600; font-size: .95em; }`;
  }
  setConfig(c) {
    this.c = c || {};
    if (this.root) return;
    const el = this.frame("weather", 2, "mdi:thermometer", this.c.title || "Tuya sensors", this.c.subtitle || "your Smart Life account, and the sensors from it");
    el.innerHTML = `
      <div class="note acct">…</div>
      <div class="out">
        <div class="row"><input class="uc" placeholder="Smart Life user code (Me → ⚙ → Account and Security → User Code)" spellcheck="false" autocomplete="off">
          <button class="login">Show the QR code</button></div>
      </div>
      <div class="qr"><img alt="QR code to scan in Smart Life"><div class="note">In Smart Life: the scan button (top right of Home), scan this, and confirm.</div></div>
      <div class="row in"><button class="ghost logout">Sign out</button><button class="ghost list">Find its devices again</button></div>
      <div class="note msg pm"></div>
      <h4 class="in">Her sensors</h4><div class="sensors in"></div>
      <h4 class="in th">Devices</h4><div class="things in"></div>
      <h4 class="in dh">In your account</h4><div class="devs in"></div>
      <div class="row in"><input class="did" placeholder="or a device ID (the device → ✎ → Device information → Virtual ID)" spellcheck="false">
        <input class="dname" placeholder="its name" style="flex: .5"><button class="add">Add</button></div>
      <div class="note msg sm"></div>`;
    const q = (x) => this.root.querySelector(x);
    q(".login").addEventListener("click", () => this.act(q(".pm"), "asking Tuya for a QR code…", "/ui/login", { user_code: q(".uc").value.trim() }));
    q(".logout").addEventListener("click", () => this.act(q(".pm"), "signing out…", "/ui/logout"));
    q(".list").addEventListener("click", () => this.act(q(".pm"), "asking Tuya…", "/ui/devices"));
    q(".add").addEventListener("click", () => this.add(q(".did").value.trim(), q(".dname").value.trim(), () => { q(".did").value = q(".dname").value = ""; }));
  }
  getCardSize() { return 4; }
  add(id, name, done) { this.act(this.root.querySelector(".sm"), "asking Tuya for it…", "/ui/sensors/add", { id, name }, done); }
  async act(where, wait, path, body, done) {
    where.classList.remove("err"); where.textContent = wait;
    const r = await call(path, body).catch((e) => ({ error: String(e) }));
    if (r.error) { where.classList.add("err"); where.textContent = r.error; return; }
    where.textContent = ""; done?.();
  }
  connectedCallback() {
    if (this.listening) return;
    this.listening = true;
    stream().addEventListener("ev", (m) => { const e = JSON.parse(m.data); if (e.ev === "plugin" && e.plugin === "tuya" && e.event === "tuya_state") this.take(e); });
    call("/ui/state").then((r) => { if (r.error) this.root.querySelector(".sm").textContent = "the tuya plugin is not running: " + r.error; });
  }
  take(st) {
    const q = (x) => this.root.querySelector(x), box = q(".sensors");
    const have = new Set((st.sensors || []).map((s) => s.id));
    const inn = !!st.signed_in;
    // not set up (its link unset: no sign-in yet, or signed out here) is no fault: said where the account is, not as an error
    const unset = st.link === "unset";
    q(".acct").innerHTML = inn ? `signed in to Smart Life as <b>${esc(st.account)}</b>` : unset ? `not set up yet: ${esc(st.link_why)}. To set it up: ${esc(st.link_fix)}` : "not signed in to Smart Life";
    q(".out").style.display = inn ? "none" : "";
    this.root.querySelectorAll(".in").forEach((e) => (e.style.display = inn ? "" : "none"));
    const qr = q(".qr");
    if (st.qr) { qr.style.display = "block"; qr.querySelector("img").src = st.qr; } else qr.style.display = "none";
    if (st.login === "done" && !st.error) q(".pm").textContent = "";
    if (st.error) { q(".pm").classList.add("err"); q(".pm").textContent = st.error; }
    // its link (the plugin's own self-check): its sign-in refused or Tuya's cloud out of reach, with what fixes it
    const link = st.link && !unset ? `${st.link_why}: ${st.link_fix}` : "";
    if (link) { q(".pm").classList.add("err"); q(".pm").textContent = link; }
    else if (this.link && q(".pm").textContent === this.link) q(".pm").textContent = "";
    this.link = link;
    const devs = q(".devs"); devs.replaceChildren();
    const offer = (st.devices || []).filter((d) => !have.has(d.id)).sort((a, b) => SENSORS.has(b.category) - SENSORS.has(a.category));
    q(".dh").style.display = inn && offer.length ? "" : "none";
    for (const d of offer) {
      const row = document.createElement("div"); row.className = "s";
      row.innerHTML = `<div class="n"><b>${esc(d.name)}</b><div class="id">${esc(d.category)}${SENSORS.has(d.category) ? " · a sensor" : ""}${d.online ? "" : " · offline"}</div></div>`;
      const nm = document.createElement("input"); nm.placeholder = "its name (office)";
      const b = document.createElement("button"); b.textContent = "Add";
      b.addEventListener("click", () => this.add(d.id, nm.value.trim()));
      row.append(nm, b); devs.append(row);
    }
    this.things(st);
    box.replaceChildren();
    // her sensors: the named devices that read the air (a light or a gas sensor is in Devices below)
    const ss = (st.sensors || []).filter((s) => !s.reading || s.reading.temperature != null || s.reading.humidity != null);
    if (!ss.length) { box.innerHTML = `<div class="note">none yet: add one from your account</div>`; return; }
    for (const s of ss) {
      const r = s.reading || {}, d = document.createElement("div"); d.className = "s";
      const t = r.temperature != null ? `${r.temperature.toFixed(1)}°` : "–";
      const h = r.humidity != null ? `${Math.round(r.humidity)} %` : "";
      const when = r.updated ? new Date(r.updated * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" }) : "";
      d.innerHTML = `<div class="t">${t}</div><div class="n"><b>${esc(s.name)}</b> <span class="h">${h}${r.battery ? " · battery " + esc(r.battery) : ""}</span>
        <div class="id">${when ? "reported " + when : ""} · ${esc(s.id)}${r.online === false ? " · offline" : ""}</div>
        ${s.error ? `<div class="e">${esc(s.error)}</div>` : ""}</div>`;
      const b = document.createElement("button"); b.textContent = "Remove";
      b.addEventListener("click", () => this.act(q(".sm"), "removing…", "/ui/sensors/remove", { id: s.id }));
      d.append(b);
      box.append(d);
    }
  }
}
// things: every device of the account (Home Assistant's Tuya tables: its lights, switches and sensors), its state, a
// light's or switch's on and off, and its room in her home
NinaTuyaCard.prototype.things = function (st) {
  const q = (x) => this.root.querySelector(x), box = q(".things");
  const ts = st.things || [];
  q(".th").style.display = ts.length ? "" : "none";
  box.replaceChildren();
  for (const t of ts) {
    const d = document.createElement("div"); d.className = "s" + (t.alarm ? " alarm" : "");
    d.innerHTML = `<div class="n"><b>${esc(t.name)}</b> <span class="h">${esc(t.kinds || "device")}</span>
      <div class="id">${esc(t.state)}</div></div>`;
    box.append(d);
    if (t.on !== undefined && t.online) {
      const b = document.createElement("button"); b.textContent = t.on ? "Turn off" : "Turn on";
      b.addEventListener("click", () => this.act(q(".sm"), t.on ? "turning it off…" : "turning it on…", "/ui/control", { id: t.id, action: t.on ? "off" : "on" }));
      d.append(b);
    }
    // its room: one of her home's rooms (she says them), or a new one; it joins her home's map at her next start
    const rooms = (st.rooms || []).map((r) => r.name);
    if (t.room && !rooms.includes(t.room)) rooms.push(t.room);
    const sel = document.createElement("select");
    sel.title = "its room in her home";
    for (const [v, label] of [["", "no room"], ...rooms.map((r) => [r, r]), ["+", "another room…"]]) {
      const o = document.createElement("option"); o.value = v; o.textContent = label; o.selected = v === (t.room || ""); sel.append(o);
    }
    sel.addEventListener("change", () => {
      let room = sel.value;
      if (room === "+") { room = (prompt("Its room:") || "").trim().toLowerCase(); if (!room) { sel.value = t.room || ""; return; } }
      this.act(q(".sm"), "its room…", "/ui/room", { id: t.id, room });
    });
    d.insertBefore(sel, d.querySelector("button"));
  }
};
customElements.define("nina-tuya-card", NinaTuyaCard);
