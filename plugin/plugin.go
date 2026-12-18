// Package plugin is the tuya plugin: the person's Tuya sensors (a temperature and humidity sensor like the TH01Y),
// read from Tuya's cloud through the person's Smart Life account (a user code and a QR code scanned in the app; no
// developer project): battery sensors sleep and talk only to it (pero, 2026-12-03).
//
// On Nina's plugin contract (nina-live wasmplug/ABI.md), driven by her calls and no goroutines of its own:
//
//   - her settings' Tuya card (web/tuya-card.js) calls UI (/ui/state, /ui/login, /ui/logout, /ui/devices,
//     /ui/sensors/add, /ui/sensors/remove, /ui/refresh); its answer is its "tuya_state" event on her screens' stream:
//     the account (never its tokens), the QR code while signing in, the account's devices, the sensors and their
//     readings, the last error;
//   - Tick, every second: a sign-in in progress asked about every two seconds (three minutes at most), and every five
//     minutes each sensor's reading into her world ("sensor office: 21.4 °C, 48 % humidity, battery high (12 min ago)")
//     and to her screens;
//   - Tools for her tasks: tuya_devices (every device of the account now, in words), tuya_control (a light or switch
//     on, off, or its brightness).
//   - its own self-check (health.go): its link to Tuya's cloud told to her when it changes (plugin_health: well,
//     unset, unsigned, unreachable), so her world, her rules and the person know why its devices are away.
//
// Every device of the account is discovered by Home Assistant's Tuya tables (tuya/things.go): its lights, switches,
// sensors and binary sensors, each read and said in her world ("light bedroom (LED_Geiling lights): on, 40 %").
//
// Its settings are Nina's to keep (config_get, config_set: mode 600): the account's sign-in (tokens, renewed here) and
// the sensors by device ID (as Smart Life shows it: the device's Virtual ID) with the person's name for each.
package plugin

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nina-ai-dev/nina-tuya-plugin/tuya"
)

// Sensor is one of the person's sensors.
type Sensor struct{ ID, Name string }

// Plugin is its state.
type Plugin struct {
	H        tuya.Host
	LoginURL string        // Tuya's sign-in (tests: a fake)
	Every    time.Duration // how often each sensor is read (5 min)
	Poll     time.Duration // how often a sign-in in progress is asked about (2 s)

	account          *tuya.Token
	sensors          []Sensor
	cli              *tuya.Client
	readings         map[string]tuya.Reading
	errs             map[string]string // sensor → its last error
	err              string            // the account's last error
	qr               string            // a sign-in in progress: its QR code (a PNG data URL)
	qrcode, userCode string
	login            string // waiting | done | expired
	until, nextPoll  time.Time
	nextRead         time.Time
	devices          []tuya.Device   // the account's, as last listed (nil: not yet)
	listed           time.Time       // when
	things           []tuya.Thing    // every device of the account now: its entities and state (tuya/things.go)
	took             []string        // control's command as the cloud took it (its data points and values): the state kept
	sent             map[string]sent // her world: each entity's state as last given (home.go)
	link, toldLink   health          // its link to Tuya's cloud as its calls say, and as Nina was last told (health.go)
	misses           int             // calls in a row that Tuya's cloud did not answer
	tellAfter        time.Time       // her refusal of plugin_health: asked again from then
	unsetRefused     bool            // she refused the link value unset (an older Nina): not told again (health.go)
}

var cfgBuf [64 << 10]byte

// Start reads its settings; the first readings five seconds on (her panel first).
func (p *Plugin) Start() error {
	if p.LoginURL == "" {
		p.LoginURL = tuya.LoginURL
	}
	if p.Every == 0 {
		p.Every = 5 * time.Minute
	}
	if p.Poll == 0 {
		p.Poll = 2 * time.Second
	}
	p.nextRead = p.H.Now().Add(5 * time.Second)
	n, err := p.H.ConfigGet(cfgBuf[:])
	if err != nil {
		return err
	}
	b := cfgBuf[:n]
	if p.account = tuya.TokenAt(p.H, b, "account"); p.account != nil {
		p.cli = p.client(*p.account)
	} else {
		p.signedOut("not signed in to Smart Life yet")
	}
	p.sensors = nil
	for i, c := 0, tuya.Count(p.H, b, "sensors"); i < c; i++ {
		at := "sensors." + strconv.Itoa(i) + "."
		p.sensors = append(p.sensors, Sensor{tuya.Str(p.H, b, at+"id"), tuya.Str(p.H, b, at+"name")})
	}
	return nil
}

func (p *Plugin) client(t tuya.Token) *tuya.Client {
	c := tuya.New(p.H, t)
	c.Saved = func(nt tuya.Token) { // a renewed token: kept
		p.account = &nt
		if err := p.save(); err != nil {
			p.H.Log("its renewed sign-in not kept: " + err.Error())
		}
	}
	c.Sent = func(id string, cv []string) { p.took = append(p.took, cv...) } // what the cloud took: control keeps it
	return c
}

func (p *Plugin) save() error {
	b := []byte(`{"sensors":[`)
	for i, s := range p.sensors {
		if i > 0 {
			b = append(b, ',')
		}
		b = tuya.Quote(append(b, `{"id":`...), s.ID)
		b = append(tuya.Quote(append(b, `,"name":`...), s.Name), '}')
	}
	b = append(b, ']')
	if p.account != nil {
		b = p.account.AppendJSON(append(b, `,"account":`...))
	}
	return p.H.ConfigSet(append(b, '}'))
}

// State is what her card shows (never the tokens), as JSON.
func (p *Plugin) State() []byte {
	now := p.H.Now()
	b := strconv.AppendBool(append(make([]byte, 0, 4096), `{"signed_in":`...), p.cli != nil)
	b = append(b, `,"sensors":[`...)
	for i, s := range p.sensors {
		if i > 0 {
			b = append(b, ',')
		}
		b = tuya.Quote(append(b, `{"id":`...), s.ID)
		b = tuya.Quote(append(b, `,"name":`...), s.Name)
		if r, ok := p.readings[s.ID]; ok {
			b = r.AppendJSON(append(b, `,"reading":`...))
			b = tuya.Quote(append(b, `,"line":`...), tuya.Line(s.Name, r, now))
		}
		if e := p.errs[s.ID]; e != "" {
			b = tuya.Quote(append(b, `,"error":`...), e)
		}
		b = append(b, '}')
	}
	b = tuya.Quote(append(b, `],"error":`...), p.err)
	b = tuya.Quote(append(b, `,"login":`...), p.login)
	if p.link.link != "" && p.link.link != "well" { // not set up, its sign-in refused, Tuya's cloud out of reach: said on its card
		b = tuya.Quote(append(b, `,"link":`...), p.link.link)
		b = tuya.Quote(append(b, `,"link_why":`...), p.link.why)
		b = tuya.Quote(append(b, `,"link_fix":`...), p.link.fix)
	}
	if p.account != nil {
		who := p.account.Username
		if who == "" {
			who = p.account.UID
		}
		b = tuya.Quote(append(b, `,"account":`...), who)
	}
	if p.login == "waiting" && p.qr != "" {
		b = tuya.Quote(append(b, `,"qr":`...), p.qr)
	}
	b = append(b, `,"things":[`...)
	for i, t := range p.things {
		if i > 0 {
			b = append(b, ',')
		}
		b = tuya.Quote(append(b, `{"id":`...), t.ID)
		b = tuya.Quote(append(b, `,"name":`...), p.label(t))
		b = tuya.Quote(append(b, `,"category":`...), t.Category)
		b = tuya.Quote(append(b, `,"kinds":`...), t.Kinds())
		b = tuya.Quote(append(b, `,"state":`...), t.State())
		b = tuya.Quote(append(b, `,"room":`...), p.room(t.ID))
		brief, alarm := t.Brief()
		b = tuya.Quote(append(b, `,"brief":`...), brief)
		b = strconv.AppendBool(append(b, `,"alarm":`...), alarm)
		b = strconv.AppendBool(append(b, `,"online":`...), t.Online)
		if e := actuator(t); e != nil {
			b = strconv.AppendBool(append(b, `,"on":`...), t.IsOn(*e))
			_, dim := t.Brightness(*e)
			b = strconv.AppendBool(append(b, `,"dims":`...), dim)
		}
		b = append(b, '}')
	}
	b = append(append(b, `],"rooms":`...), p.homeRooms()...)
	if p.devices != nil {
		b = append(b, `,"devices":[`...)
		for i, d := range p.devices {
			if i > 0 {
				b = append(b, ',')
			}
			b = tuya.Quote(append(b, `{"id":`...), d.ID)
			b = tuya.Quote(append(b, `,"name":`...), d.Name)
			b = tuya.Quote(append(b, `,"category":`...), d.Category)
			b = append(strconv.AppendBool(append(b, `,"online":`...), d.Online), '}')
		}
		b = append(b, ']')
	}
	return append(b, '}')
}

// event: its state on her screens (its card's).
func (p *Plugin) event() {
	b := append([]byte(`{"kind":"tuya_state","data":`), p.State()...)
	if err := p.H.Tell("plugin_event", append(b, '}')); err != nil {
		p.H.Log("her screens: " + err.Error())
	}
}

// observe: a line into her world ("" takes it away).
func (p *Plugin) observe(key, line string) {
	b := tuya.Quote([]byte(`{"key":`), key)
	b = tuya.Quote(append(b, `,"line":`...), line)
	if err := p.H.Tell("observe", append(b, '}')); err != nil {
		p.H.Log("her world: " + err.Error())
	}
}

// Tick: a sign-in in progress asked about; the readings when due.
func (p *Plugin) Tick(now time.Time) {
	if p.login == "waiting" {
		switch {
		case !now.Before(p.until):
			p.qr, p.login, p.err = "", "expired", "the QR code was not scanned in three minutes: sign in again"
			p.event()
		case !now.Before(p.nextPoll):
			p.nextPoll = now.Add(p.Poll)
			tok, err := tuya.Login(p.H, p.LoginURL, p.qrcode, p.userCode)
			if err != nil {
				p.H.Log("its sign-in: " + err.Error())
			} else if tok != nil {
				p.account, p.cli, p.qr, p.login = tok, p.client(*tok), "", "done"
				if err := p.save(); err != nil {
					p.H.Log("its sign-in not kept: " + err.Error())
				}
				p.H.Log("signed in to Smart Life")
				p.listDevices()
				p.refresh()
			}
		}
	}
	if !p.nextRead.IsZero() && !now.Before(p.nextRead) {
		p.nextRead = now.Add(max(p.Every, time.Minute))
		p.refresh()
	}
	p.tellHealth() // what she did not take yet (she was starting)
}

// refresh reads every device of the account (listed again every half hour), tells her world each one's line and her
// screens the state; the person's named devices (their sensors) keep their readings for her card.
func (p *Plugin) refresh() {
	if p.cli != nil {
		now := p.H.Now()
		asked, failed := false, error(nil) // whether Tuya's cloud was asked in this round, and what it last failed with
		if p.devices == nil || now.Sub(p.listed) > 30*time.Minute {
			asked = true
			if err := p.list(); err != nil {
				p.H.Log("its devices: " + err.Error())
				failed = err
			}
		}
		var ids []string
		for _, d := range p.devices {
			ids = append(ids, d.ID)
		}
		for _, s := range p.sensors {
			if !slices.Contains(ids, s.ID) {
				ids = append(ids, s.ID)
			}
		}
		things, err := p.cli.Things(ids)
		if err != nil {
			p.H.Log("reading its devices: " + err.Error())
			failed = err
		} else {
			p.things = things
			p.reachable()
		}
		if asked || len(ids) > 0 {
			p.outcome(failed) // its link, as this round says (health.go)
		}
		got, errs := map[string]tuya.Reading{}, map[string]string{}
		for _, s := range p.sensors {
			if t, ok := p.thing(s.ID); ok {
				got[s.ID] = t.Reading()
			} else if err != nil {
				errs[s.ID] = err.Error()
			} else {
				errs[s.ID] = "not in this Smart Life account"
			}
		}
		p.readings, p.errs = got, errs
		for _, t := range p.things {
			p.observe("tuya_"+t.ID, p.line(t))
		}
		p.toHome()
	}
	p.event()
}

// reachable: a device is online only when both of Tuya's lists say so. Its device list says whether the cloud reaches
// it; its details keep the last state it reported, online included (Pascal, 2026-12-12: a light switched off at the
// wall was listed offline while its details still said online and on 90 %, and its commands were refused with 2001).
// While the two disagree, the list is read again next round, so a device back on is seen online within one more.
func (p *Plugin) reachable() {
	for i := range p.things {
		for _, d := range p.devices {
			if d.ID == p.things[i].ID && !d.Online && p.things[i].Online {
				p.things[i].Online = false
				p.listed = time.Time{}
			}
		}
	}
}

// unreached: Tuya's cloud answered a command to the device with 2001, the device offline (its power or its Wi-Fi):
// taken as offline in both lists now, so her world is told it unavailable (it stops believing it on or off) and
// her card shows it, until Tuya lists it online again.
func (p *Plugin) unreached(id string) {
	for i := range p.devices {
		if p.devices[i].ID == id {
			p.devices[i].Online = false
		}
	}
	for i := range p.things {
		if p.things[i].ID == id {
			p.things[i].Online = false
			p.observe("tuya_"+id, p.line(p.things[i]))
		}
	}
	p.listed = time.Time{}
	p.toHome()
	p.event()
}

func (p *Plugin) thing(id string) (tuya.Thing, bool) {
	for _, t := range p.things {
		if t.ID == id {
			return t, true
		}
	}
	return tuya.Thing{}, false
}

// label is a device's name: the person's for it ("bedroom") with Tuya's ("LED_Geiling lights"), or Tuya's alone.
func (p *Plugin) label(t tuya.Thing) string {
	for _, s := range p.sensors {
		if s.ID == t.ID && s.Name != "" && s.Name != t.Name {
			return s.Name + " (" + t.Name + ")"
		}
	}
	return t.Name
}

// line is a device for her world: "light bedroom (LED_Geiling lights): on, 40 %", "sensor kitchen (T & H Sensor 1):
// 24.6 °C, 43 % humidity, battery high".
func (p *Plugin) line(t tuya.Thing) string {
	return firstOf(t.Kinds(), "device") + " " + p.label(t) + ": " + t.State()
}

func firstOf(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// list: the account's devices (no event).
func (p *Plugin) list() error {
	ds, err := p.cli.Devices()
	if err != nil {
		return err
	}
	slices.SortStableFunc(ds, func(a, b tuya.Device) int { return strings.Compare(a.Name, b.Name) })
	p.devices, p.listed = ds, p.H.Now()
	return nil
}

// find is the device a person names: its ID, the person's name for it, or Tuya's (exact, then a part of it); among
// several, one with a light or switch when wanted.
func (p *Plugin) find(name string, control bool) (tuya.Thing, bool) {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return tuya.Thing{}, false
	}
	for _, exact := range []bool{true, false} {
		var hits []tuya.Thing
		for _, t := range p.things {
			for _, w := range []string{t.ID, t.Name, p.label(t)} {
				w = strings.ToLower(w)
				if w == n || !exact && strings.Contains(w, n) {
					hits = append(hits, t)
					break
				}
			}
		}
		for _, t := range hits {
			if !control || actuator(t) != nil {
				return t, true
			}
		}
		if len(hits) > 0 {
			return hits[0], true
		}
	}
	return tuya.Thing{}, false
}

// actuator: a device's first light or switch (nil: none).
func actuator(t tuya.Thing) *tuya.Entity {
	for i, e := range t.Entities {
		if e.Kind == "light" || e.Kind == "switch" {
			return &t.Entities[i]
		}
	}
	return nil
}

// control turns a device on or off, or sets its brightness (percent), its white (kelvin) or its colour (hue, saturation):
// its state after, in words.
func (p *Plugin) control(device, action, value string) (string, error) {
	if p.cli == nil {
		return "", errors.New("not signed in to Smart Life in her settings yet")
	}
	if p.things == nil {
		p.refresh()
	}
	t, ok := p.find(device, true)
	if !ok {
		return "", errors.New("no Tuya device called " + strconv.Quote(device))
	}
	e := actuator(t)
	if e == nil {
		return "", errors.New(p.label(t) + " is a " + firstOf(t.Kinds(), "device") + ": nothing to switch")
	}
	if !t.Online {
		return "", errors.New(p.label(t) + " is offline: Tuya's cloud does not reach it (its power or its Wi-Fi)")
	}
	var err error
	p.took = nil
	switch strings.ToLower(action) {
	case "on":
		err = p.cli.Switch(t, *e, true)
	case "off":
		err = p.cli.Switch(t, *e, false)
	case "brightness", "dim":
		pct, perr := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(value), "%"))
		if perr != nil {
			return "", errors.New("its brightness in percent (0-100)")
		}
		err = p.cli.SetBrightness(t, *e, pct)
	case "kelvin":
		k, kerr := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(value), "K"))
		if kerr != nil {
			return "", errors.New("its colour temperature in kelvin (2000-6500)")
		}
		err = p.cli.SetKelvin(t, *e, k)
	case "hs", "colour":
		h, sat, ok := strings.Cut(strings.ReplaceAll(strings.TrimSpace(value), " ", ","), ",")
		hf, herr := strconv.ParseFloat(strings.TrimSpace(h), 64)
		sf, serr := strconv.ParseFloat(strings.Trim(strings.TrimSpace(sat), "%,"), 64)
		if !ok || herr != nil || serr != nil {
			return "", errors.New("its colour: a hue in degrees and a saturation in percent (30,100)")
		}
		err = p.cli.SetColour(t, *e, hf, sf)
	default:
		return "", errors.New("on, off, brightness, kelvin or colour")
	}
	p.outcome(err)
	if te := (*tuya.Error)(nil); errors.As(err, &te) && te.Code == "2001" {
		p.unreached(t.ID)
		return "", errors.New(p.label(t) + " is offline: Tuya's cloud does not reach it (its power or its Wi-Fi)")
	}
	if err != nil {
		return "", err
	}
	// what it is now. Tuya's cloud reports a command's effect seconds later (2026-12-05: read at once, the light turned
	// off still said on): every command is taken as the cloud took it, over what it reads (2026-12-18: a white's colour
	// temperature, read at once, still said colour, and the next brightness went back to the colour), and the device
	// read again in a few seconds
	if ts, err := p.cli.Things([]string{t.ID}); err == nil && len(ts) == 1 {
		t = ts[0]
	}
	st := map[string]string{}
	for k, v := range t.Status {
		st[k] = v
	}
	t.Status = st
	t.Took(p.took)
	for i := range p.things {
		if p.things[i].ID == t.ID {
			p.things[i] = t
		}
	}
	p.observe("tuya_"+t.ID, p.line(t))
	p.toHome()
	p.event()
	if soon := p.H.Now().Add(4 * time.Second); p.nextRead.IsZero() || soon.Before(p.nextRead) {
		p.nextRead = soon
	}
	return p.label(t) + ": " + t.State(), nil
}

// listDevices: the account's devices, for her card to pick sensors from.
func (p *Plugin) listDevices() error {
	if p.cli == nil {
		return errors.New("not signed in to Smart Life yet")
	}
	err := p.list()
	p.outcome(err)
	if err != nil {
		return err
	}
	p.event()
	return nil
}

// Tool is one of its tools for her tasks: tuya_devices (and its old name tuya_sensors), tuya_control.
func (p *Plugin) Tool(name string, args []byte) (string, error) {
	arg := func(k string) string { return strings.TrimSpace(tuya.Str(p.H, args, k)) }
	switch name {
	case "tuya_devices", "tuya_sensors":
		p.refresh()
		if p.cli == nil {
			return "", errors.New("not signed in to Smart Life in her settings yet")
		}
		if len(p.things) == 0 {
			return "no Tuya device in this Smart Life account", nil
		}
		var lines []string
		for _, t := range p.things {
			lines = append(lines, p.line(t))
		}
		return strings.Join(lines, "\n"), nil
	case "tuya_control":
		return p.control(arg("device"), arg("action"), arg("value"))
	case "nina_home_discover": // hers (home.go): its devices for her home's map
		b, err := p.homeDevices()
		return string(b), err
	case "nina_home_wire": // its home's map is hers: it brings commands to its devices and their readings. No watch:
		// it sends her world no settle (nina-live app/remotehome.go: watch says a provider keeps her world's clock),
		// so as her home's first provider (the office: tuya with the host plugin) her world's clock is her own second.
		// It said watch before nina-live wired every provider's readings (2026-12-07); in the office her world then
		// never settled: no line of a room's temperature to her voice, nothing fading with time.
		return `{"device":true}`, nil
	case "nina_home_do":
		return p.homeDo(args), nil
	}
	return "", errors.New("no tool " + name)
}

func deviceID(s string) bool {
	if len(s) < 10 || len(s) > 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9') {
			return false
		}
	}
	return true
}

var ok = []byte("{}")

// UI is its card's call: its status and answer.
func (p *Plugin) UI(method, path string, body []byte) (int, []byte) {
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	fail := func(code int, why string) (int, []byte) {
		p.err = why
		p.event()
		return code, []byte(why)
	}
	arg := func(k string) string { return strings.TrimSpace(tuya.Str(p.H, body, k)) }
	if method != "POST" {
		return 405, []byte("POST")
	}
	switch path {
	case "/ui/state":
		p.event()
	case "/ui/refresh":
		p.nextRead = p.H.Now() // its next tick
	case "/ui/login":
		uc := arg("user_code")
		if uc == "" {
			return fail(400, "the Smart Life user code (the app: Me → ⚙ → Account and Security → User Code)")
		}
		qr, err := tuya.QR(p.H, p.LoginURL, uc)
		if err != nil {
			return fail(502, "no QR code: "+err.Error())
		}
		n, err := p.H.QR(tuya.QRContent(qr), cfgBuf[:])
		if err != nil {
			return fail(502, "no QR code: "+err.Error())
		}
		now := p.H.Now()
		p.qr, p.qrcode, p.userCode, p.login, p.err = string(cfgBuf[:n]), qr, uc, "waiting", ""
		p.until, p.nextPoll = now.Add(3*time.Minute), now.Add(p.Poll)
		p.event()
	case "/ui/logout":
		p.account, p.cli, p.devices, p.readings, p.login, p.qr, p.err = nil, nil, nil, nil, "", "", ""
		p.signedOut("signed out of Smart Life on her Settings")
		if err := p.save(); err != nil {
			return fail(500, err.Error())
		}
		p.event()
	case "/ui/devices":
		if err := p.listDevices(); err != nil {
			return fail(502, err.Error())
		}
	case "/ui/sensors/add":
		s := Sensor{arg("id"), arg("name")}
		if !deviceID(s.ID) {
			return fail(400, strconv.Quote(s.ID)+" is not a Tuya device ID (Smart Life: the device → ✎ → Device information → Virtual ID)")
		}
		if p.cli == nil {
			return fail(409, "first sign in to Smart Life (its user code and the QR code)")
		}
		r, err := p.cli.Read(s.ID)
		if err != nil {
			return fail(502, s.ID+": "+err.Error())
		}
		if s.Name == "" {
			s.Name = r.Name
			if s.Name == "" {
				s.Name = s.ID
			}
		}
		p.sensors = append(slices.DeleteFunc(p.sensors, func(x Sensor) bool { return x.ID == s.ID }), s)
		slices.SortStableFunc(p.sensors, func(a, b Sensor) int { return strings.Compare(a.Name, b.Name) })
		if err := p.save(); err != nil {
			return fail(500, err.Error())
		}
		p.err, p.nextRead = "", p.H.Now()
		p.roomsChanged()
	case "/ui/control":
		if _, err := p.control(arg("id"), arg("action"), arg("value")); err != nil {
			return fail(502, err.Error())
		}
		p.err = ""
	case "/ui/room": // the room the person gives a device (its name for her): her home's map follows now (roomsChanged)
		id, room := arg("id"), arg("room")
		t, found := p.thing(id)
		if !found {
			return fail(404, "no device "+strconv.Quote(id)+" in this Smart Life account")
		}
		p.sensors = slices.DeleteFunc(p.sensors, func(x Sensor) bool { return x.ID == id })
		if room != "" {
			p.sensors = append(p.sensors, Sensor{id, room})
			slices.SortStableFunc(p.sensors, func(a, b Sensor) int { return strings.Compare(a.Name, b.Name) })
		}
		if err := p.save(); err != nil {
			return fail(500, err.Error())
		}
		p.err = ""
		p.observe("tuya_"+id, p.line(t))
		p.refresh()
		p.roomsChanged()
	case "/ui/sensors/remove":
		id := arg("id")
		p.sensors = slices.DeleteFunc(p.sensors, func(x Sensor) bool { return x.ID == id })
		if err := p.save(); err != nil {
			return fail(500, err.Error())
		}
		delete(p.readings, id)
		p.observe("tuya_"+id, "")
		p.event()
		p.roomsChanged()
	default:
		return 404, []byte("no " + path)
	}
	return 200, ok
}
