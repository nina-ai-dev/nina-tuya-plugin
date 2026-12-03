// nina-tuya-card: the tuya plugin's card (cards.json: on her Home page its readings; on her Settings, with settings:
// true, its Tuya project and its sensors). It extends her card frame (window.Nina from nina-cards.js) and talks to the
// plugin's own process through her panel: plugin_call to its /ui/..., and its "tuya_state" events back on her stream.
await customElements.whenDefined("nina-whatsapp-card"); // nina-cards.js loaded: window.Nina is there
const { Base, api, stream } = window.Nina;
const call = (path, body) => api("/api/do", { action: "plugin_call", arg: JSON.stringify({ plugin: "tuya", path, body: body || {} }) });
const esc = (s) => String(s ?? "").replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]);

class NinaTuyaCard extends Base {
  get css() {
    return `
      .sensors { display: flex; flex-direction: column; gap: 6px; margin: 6px 0; }
      .s { display: flex; align-items: center; gap: 10px; background: rgba(0,0,0,.35); border-radius: 10px; padding: 8px 12px; }
      .s .n { flex: 1; min-width: 0; } .s .n b { font-weight: 600; } .s .n .id { opacity: .55; font-size: .8em; }
      .s .t { font-size: 1.6em; font-weight: 300; } .s .h { opacity: .8; } .s .e { color: #f0a08a; font-size: .85em; }
      .s button { padding: 6px 12px; background: rgba(255,255,255,.12); }
      .grid { display: grid; grid-template-columns: 110px 1fr; gap: 6px 10px; align-items: center; margin: 6px 0; }
      .msg { min-height: 1.2em; } .err { color: #f0a08a; }`;
  }
  setConfig(c) {
    this.c = c || {};
    if (this.root) return;
    const set = !!this.c.settings;
    const el = this.frame("weather", 2, "mdi:thermometer", this.c.title || (set ? "Tuya sensors" : "Sensors"),
      this.c.subtitle || (set ? "your Tuya cloud project, and the sensors by their device ID" : "temperature and humidity, as the sensors last reported"));
    el.innerHTML = set ? `
      <div class="note proj">…</div>
      <div class="grid">
        <label>Access ID</label><input class="aid" autocomplete="off" spellcheck="false">
        <label>Access Secret</label><input class="sec" type="password" autocomplete="new-password" placeholder="kept on this device, never shown">
        <label>Data center</label><select class="reg"><option value="eu">Central Europe</option><option value="weu">Western Europe</option>
          <option value="us">Western America</option><option value="eus">Eastern America</option><option value="cn">China</option><option value="in">India</option></select>
      </div>
      <div class="row"><button class="saveP">Save the project</button><span class="note msg pm"></span></div>
      <div class="sensors"></div>
      <div class="row"><input class="did" placeholder="device ID (Smart Life: the sensor → ✎ → Device information → Virtual ID)" spellcheck="false">
        <input class="dname" placeholder="its name (office)" style="flex: .5"></div>
      <div class="row"><button class="add">Add the sensor</button><button class="ghost refresh">Read them now</button><span class="note msg sm"></span></div>
      <div class="note">From <a href="https://iot.tuya.com" target="_blank" rel="noopener">iot.tuya.com</a>: a Cloud project (Smart Home), your
        Smart Life account linked to it (Devices → Link App Account), then its Access ID and Secret here.</div>` : `
      <div class="sensors"></div><div class="note msg sm"></div>`;
    const q = (x) => this.root.querySelector(x);
    if (set) {
      q(".saveP").addEventListener("click", () => this.act(q(".pm"), "checking with Tuya…", "/ui/credentials",
        { access_id: q(".aid").value.trim(), access_secret: q(".sec").value, region: q(".reg").value }, () => (q(".sec").value = "")));
      q(".add").addEventListener("click", () => this.act(q(".sm"), "asking Tuya for it…", "/ui/sensors/add",
        { id: q(".did").value.trim(), name: q(".dname").value.trim() }, () => { q(".did").value = q(".dname").value = ""; }));
      q(".refresh").addEventListener("click", () => this.act(q(".sm"), "reading…", "/ui/refresh"));
    }
  }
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
    if (set) {
      q(".proj").innerHTML = st.configured ? `project <b>${esc(st.access_id)}</b> · ${esc(st.region)}` : "no Tuya project yet";
      if (st.configured && !q(".aid").value && document.activeElement !== this) q(".reg").value = st.region || "eu";
      if (st.error) { q(".pm").classList.add("err"); q(".pm").textContent = st.error; }
    }
    box.replaceChildren();
    const ss = st.sensors || [];
    if (!ss.length) { box.innerHTML = `<div class="note">${set ? "no sensor yet: add one by its device ID" : "no sensor yet (her settings: Tuya sensors)"}</div>`; return; }
    for (const s of ss) {
      const r = s.reading || {}, d = document.createElement("div"); d.className = "s";
      const t = r.temperature != null ? `${r.temperature.toFixed(1)}°` : "–";
      const h = r.humidity != null ? `${Math.round(r.humidity)} %` : "";
      const when = r.updated ? new Date(r.updated * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" }) : "";
      d.innerHTML = `<div class="t">${t}</div><div class="n"><b>${esc(s.name)}</b> <span class="h">${h}${r.battery ? " · battery " + esc(r.battery) : ""}</span>
        <div class="id">${when ? "reported " + when : ""}${set ? " · " + esc(s.id) : ""}${r.online === false ? " · offline" : ""}</div>
        ${s.error ? `<div class="e">${esc(s.error)}</div>` : ""}</div>`;
      if (set) {
        const b = document.createElement("button"); b.textContent = "Remove";
        b.addEventListener("click", () => this.act(q(".sm"), "removing…", "/ui/sensors/remove", { id: s.id }));
        d.append(b);
      }
      box.append(d);
    }
  }
}
customElements.define("nina-tuya-card", NinaTuyaCard);
