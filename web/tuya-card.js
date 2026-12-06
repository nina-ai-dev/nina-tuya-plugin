// nina-tuya-card: the tuya plugin's card (cards.json: on her Home page its readings; on her Settings, with settings:
// true, the Smart Life sign-in and the sensors). It extends her card frame (window.Nina from nina-cards.js) and talks to
// the plugin's own process through her panel: plugin_call to its /ui/..., its state back as plugin events
// ({"ev": "plugin", "plugin": "tuya", "event": "tuya_state", ...}).
await customElements.whenDefined("nina-whatsapp-card"); // nina-cards.js loaded: window.Nina is there
const { Base, api, stream } = window.Nina;
const call = (path, body) => api("/api/do", { action: "plugin_call", arg: JSON.stringify({ plugin: "tuya", path, body: body || {} }) });
const esc = (s) => String(s ?? "").replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]);
const SENSORS = new Set(["wsdcg", "wsdcgq", "co2bj", "hjjcy", "mcs"]); // Tuya's categories that report temperature or humidity
// vent: a room's ventilation as her home says it (her rooms' answer: whichever plugin provides the unit, the user,
// 2026-12-06: "put ventilation to the sensor plugin together with 2 sensors"), in a few words; "" when it has none
export function vent(rooms, name) {
  const r = (rooms || []).find((x) => String(x.name || "").toLowerCase() === String(name || "").toLowerCase());
  const v = r?.ventilation;
  if (!v) return "";
  return v.power === "on" ? `🌀 on${v.preset && v.preset !== "normal" ? ", " + v.preset : ""}` : "🌀 off";
}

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
      .compact .s { padding: 4px 10px; } .compact .s .t { font-size: 1.35em; }
      .msg { min-height: 1.2em; } .err { color: #f0a08a; } h4 { margin: 10px 0 2px; font-weight: 600; font-size: .95em; }
      .rooms { display: flex; flex-direction: column; gap: 8px; margin: 6px 0; }
      .room { background: rgba(0,0,0,.35); border-radius: 12px; padding: 8px 12px; } .room.alarm { background: rgba(180,40,30,.55); }
      .room .hd { display: flex; align-items: baseline; gap: 10px; } .room .hd b { font-weight: 600; text-transform: capitalize; flex: 1; }
      .room .hd .t { font-size: 1.5em; font-weight: 300; } .room .hd .h { opacity: .8; }
      .room .v { opacity: .85; font-size: .9em; margin-top: 2px; }
      .room .dv { display: flex; align-items: center; gap: 10px; margin-top: 6px; } .room .dv .n { flex: 1; min-width: 0; }
      .room .dv .id { opacity: .6; font-size: .82em; } .room .dv button { padding: 5px 12px; background: rgba(255,255,255,.12); }`;
  }
  setConfig(c) {
    this.c = c || {};
    if (this.root) return;
    const set = !!this.c.settings;
    const el = this.frame("weather", 2, "mdi:thermometer", this.c.title || (set ? "Tuya sensors" : "Sensors"),
      this.c.subtitle || (set ? "your Smart Life account, and the sensors from it" : this.c?.expanded ? "your home's sensors and devices" : "temperature and humidity"));
    el.innerHTML = set ? `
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
      <div class="note msg sm"></div>` : `
      <div class="rooms"></div><div class="alarms"></div><div class="sensors"></div><h4 class="th">Devices</h4><div class="things"></div><div class="note msg sm"></div>`;
    const q = (x) => this.root.querySelector(x);
    if (set) {
      q(".login").addEventListener("click", () => this.act(q(".pm"), "asking Tuya for a QR code…", "/ui/login", { user_code: q(".uc").value.trim() }));
      q(".logout").addEventListener("click", () => this.act(q(".pm"), "signing out…", "/ui/logout"));
      q(".list").addEventListener("click", () => this.act(q(".pm"), "asking Tuya…", "/ui/devices"));
      q(".add").addEventListener("click", () => this.add(q(".did").value.trim(), q(".dname").value.trim(), () => { q(".did").value = q(".dname").value = ""; }));
    }
  }
  // folded on her Home page: one row (its head, the readings on its second line); opened large or on her Settings: more
  getCardSize() { return this.c?.settings || this.c?.expanded ? 4 : 1; }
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
    const q = (x) => this.root.querySelector(x), set = !!this.c.settings, box = q(".sensors");
    const have = new Set((st.sensors || []).map((s) => s.id));
    if (set) {
      const inn = !!st.signed_in;
      q(".acct").innerHTML = inn ? `signed in to Smart Life as <b>${esc(st.account)}</b>` : "not signed in to Smart Life";
      q(".out").style.display = inn ? "none" : "";
      this.root.querySelectorAll(".in").forEach((e) => (e.style.display = inn ? "" : "none"));
      const qr = q(".qr");
      if (st.qr) { qr.style.display = "block"; qr.querySelector("img").src = st.qr; } else qr.style.display = "none";
      if (st.login === "done" && !st.error) q(".pm").textContent = "";
      if (st.error) { q(".pm").classList.add("err"); q(".pm").textContent = st.error; }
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
    }
    this.things(st);
    box.replaceChildren();
    // on her Home page: only her home's devices (those with a room); folded, only the temperatures (and a warning
    // that something is detected), opened large, the devices too (the user, 2026-12-05)
    const big = set || !!this.c.expanded;
    box.classList.toggle("compact", !big);
    if (!big) { // folded: only the head, its line the rooms' temperatures (a warning first, when something is detected)
      q(".content").style.display = "none";
      const parts = (st.things || []).filter((t) => t.room && t.alarm).map((t) => `<b style="color:#f0a08a">${esc(t.room)}: ${esc(t.brief)}</b>`);
      for (const s of st.sensors || []) {
        const r = s.reading || {};
        if (r.temperature == null && r.humidity == null) continue;
        const t = r.temperature != null ? `<b>${r.temperature.toFixed(1)}°</b>` : "";
        const h = r.humidity != null ? ` ${Math.round(r.humidity)} %` : "";
        const v = vent(st.rooms, s.name);
        parts.push(`${esc(s.name)} ${t}${h}${r.online === false ? " (offline)" : ""}${v ? " " + esc(v) : ""}`);
      }
      const named = new Set((st.sensors || []).map((s) => String(s.name || "").toLowerCase()));
      for (const rm of st.rooms || []) // a room with a ventilation unit and no sensor: its ventilation alone
        if (rm.ventilation && !named.has(String(rm.name).toLowerCase())) parts.push(`${esc(rm.name)} ${esc(vent(st.rooms, rm.name))}`);
      q(".sub").innerHTML = parts.length ? parts.join(" · ") : "no sensor yet";
      return;
    }
    if (!set) { // her Home page opened large: by room (the user, 2026-12-06: "group by room, sensors and devices")
      this.byRoom(st);
      return;
    }
    if (!set) {
      const al = q(".alarms"); al.replaceChildren();
      for (const t of (st.things || []).filter((t) => t.room && t.alarm)) {
        const d = document.createElement("div"); d.className = "s alarm";
        d.innerHTML = `<div class="n"><b>${esc(t.room)}: ${esc(t.brief)}</b> <span class="h">${esc(t.name)}</span></div>`;
        al.append(d);
      }
    }
    // her sensors: the named devices that read the air (a light or a gas sensor with a room is in Devices below)
    const ss = (st.sensors || []).filter((s) => !s.reading || s.reading.temperature != null || s.reading.humidity != null);
    if (!ss.length) { box.innerHTML = `<div class="note">${set ? "none yet: add one from your account" : "no sensor yet (her settings: Tuya sensors)"}</div>`; return; }
    for (const s of ss) {
      const r = s.reading || {}, d = document.createElement("div"); d.className = "s";
      const t = r.temperature != null ? `${r.temperature.toFixed(1)}°` : "–";
      const h = r.humidity != null ? `${Math.round(r.humidity)} %` : "";
      const when = r.updated ? new Date(r.updated * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" }) : "";
      const v = set ? "" : vent(st.rooms, s.name);
      d.innerHTML = big ? `<div class="t">${t}</div><div class="n"><b>${esc(s.name)}</b> <span class="h">${h}${r.battery ? " · battery " + esc(r.battery) : ""}${v ? " · " + esc(v) : ""}</span>
        <div class="id">${when ? "reported " + when : ""}${set ? " · " + esc(s.id) : ""}${r.online === false ? " · offline" : ""}</div>
        ${s.error ? `<div class="e">${esc(s.error)}</div>` : ""}</div>`
        : `<div class="t">${t}</div><div class="n"><b>${esc(s.name)}</b> <span class="h">${h}${r.online === false ? " · offline" : ""}</span></div>`;
      if (set) {
        const b = document.createElement("button"); b.textContent = "Remove";
        b.addEventListener("click", () => this.act(q(".sm"), "removing…", "/ui/sensors/remove", { id: s.id }));
        d.append(b);
      }
      box.append(d);
    }
    if (!set) { // a room with a ventilation unit and no sensor: its own row
      const named = new Set(ss.map((s) => String(s.name || "").toLowerCase()));
      for (const rm of st.rooms || []) {
        if (!rm.ventilation || named.has(String(rm.name).toLowerCase())) continue;
        const d = document.createElement("div"); d.className = "s";
        d.innerHTML = `<div class="t">🌀</div><div class="n"><b>${esc(rm.name)}</b> <span class="h">${esc(vent(st.rooms, rm.name).replace("🌀 ", "ventilation "))}</span></div>`;
        box.append(d);
      }
    }
  }
}
// things: every device of the account (Home Assistant's Tuya tables: its lights, switches and sensors), its state, and
// a light's or switch's on and off
NinaTuyaCard.prototype.things = function (st) {
  const q = (x) => this.root.querySelector(x), box = q(".things"), set = !!this.c.settings;
  // her Home page: her home's devices only (a room given), and only opened large; her Settings: all of the account's
  const ts = (st.things || []).filter((t) => set || (this.c.expanded && t.room));
  q(".th").style.display = ts.length ? "" : "none";
  box.replaceChildren();
  for (const t of ts) {
    const d = document.createElement("div"); d.className = "s" + (t.alarm ? " alarm" : "");
    d.innerHTML = set ? `<div class="n"><b>${esc(t.name)}</b> <span class="h">${esc(t.kinds || "device")}</span>
      <div class="id">${esc(t.state)}</div></div>`
      : `<div class="n"><b>${esc(t.name)}</b> <div class="id b">${esc(t.brief)}</div></div>`;
    box.append(d);
    if (t.on !== undefined && t.online) {
      const b = document.createElement("button"); b.textContent = t.on ? "Turn off" : "Turn on";
      b.addEventListener("click", () => this.act(q(".sm"), t.on ? "turning it off…" : "turning it on…", "/ui/control", { id: t.id, action: t.on ? "off" : "on" }));
      d.append(b);
    }
    if (!set) continue;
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
// byRoom: her Home page's card opened large, one block a room: its temperature and humidity (its sensor), its
// ventilation (her rooms' answer), its devices (a light with its button, a gas sensor and what it says); a room where
// something is detected first, tinted. Devices with no room are not on her Home page (her Settings has them).
NinaTuyaCard.prototype.byRoom = function (st) {
  const q = (x) => this.root.querySelector(x);
  for (const x of [".alarms", ".sensors", ".things", ".th"]) q(x).style.display = "none";
  q(".things").replaceChildren();
  const key = (n) => String(n || "").trim().toLowerCase();
  const rooms = new Map(); // name → {name, sensor, things[], vent}
  const room = (n) => { const k = key(n); if (!rooms.has(k)) rooms.set(k, { name: String(n).trim(), things: [] }); return rooms.get(k); };
  for (const r of st.rooms || []) if (r.ventilation) room(r.name).vent = vent(st.rooms, r.name);
  const sensorIDs = new Set();
  for (const s of st.sensors || []) {
    const r = s.reading || {};
    if (r.temperature == null && r.humidity == null) continue;
    room(s.name).sensor = s; sensorIDs.add(s.id);
  }
  for (const t of st.things || []) if (t.room && !sensorIDs.has(t.id)) room(t.room).things.push(t);
  const list = [...rooms.values()].sort((a, b) => (b.things.some((t) => t.alarm) - a.things.some((t) => t.alarm)) || a.name.localeCompare(b.name));
  const box = q(".rooms"); box.replaceChildren();
  if (!list.length) { box.innerHTML = `<div class="note">no room yet (her settings: Tuya sensors, a room for each)</div>`; return; }
  for (const rm of list) {
    const alarm = rm.things.some((t) => t.alarm);
    const d = document.createElement("div"); d.className = "room" + (alarm ? " alarm" : "");
    const r = rm.sensor?.reading || {};
    const t = r.temperature != null ? `<span class="t">${r.temperature.toFixed(1)}°</span>` : "";
    const h = r.humidity != null ? `<span class="h">${Math.round(r.humidity)} %</span>` : "";
    const off = rm.sensor && r.online === false ? ` <span class="h">(offline)</span>` : "";
    d.innerHTML = `<div class="hd"><b>${esc(rm.name)}</b>${t}${h}${off}</div>${rm.vent ? `<div class="v">${esc(rm.vent.replace("🌀 ", "🌀 ventilation "))}</div>` : ""}`;
    for (const th of rm.things) {
      const row = document.createElement("div"); row.className = "dv";
      row.innerHTML = `<div class="n">${esc(th.name)} <div class="id">${esc(th.brief || th.state || "")}</div></div>`;
      if (th.on !== undefined && th.online) {
        const b = document.createElement("button"); b.textContent = th.on ? "Turn off" : "Turn on";
        b.addEventListener("click", () => this.act(q(".sm"), th.on ? "turning it off…" : "turning it on…", "/ui/control", { id: th.id, action: th.on ? "off" : "on" }));
        row.append(b);
      }
      d.append(row);
    }
    box.append(d);
  }
};
customElements.define("nina-tuya-card", NinaTuyaCard);
