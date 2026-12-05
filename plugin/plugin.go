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
//   - Tool tuya_sensors for her tasks: the readings now.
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
	devices          []tuya.Device // the account's, as last listed (nil: not yet)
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
	if err != nil || n == 0 {
		return err
	}
	b := cfgBuf[:n]
	if p.account = tuya.TokenAt(p.H, b, "account"); p.account != nil {
		p.cli = p.client(*p.account)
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
}

// refresh reads every sensor, tells her world each one's line and her screens the state.
func (p *Plugin) refresh() {
	if p.cli != nil {
		got, errs := map[string]tuya.Reading{}, map[string]string{}
		for _, s := range p.sensors {
			r, err := p.cli.Read(s.ID)
			if err != nil {
				errs[s.ID] = err.Error()
				p.H.Log(s.Name + " (" + s.ID + "): " + err.Error())
				continue
			}
			got[s.ID] = r
			p.observe("tuya_"+s.ID, "sensor "+tuya.Line(s.Name, r, p.H.Now()))
		}
		p.readings, p.errs = got, errs
	}
	p.event()
}

// listDevices: the account's devices, for her card to pick sensors from.
func (p *Plugin) listDevices() error {
	if p.cli == nil {
		return errors.New("not signed in to Smart Life yet")
	}
	ds, err := p.cli.Devices()
	if err != nil {
		return err
	}
	slices.SortStableFunc(ds, func(a, b tuya.Device) int { return strings.Compare(a.Name, b.Name) })
	p.devices = ds
	p.event()
	return nil
}

// Tool is one of its tools for her tasks: tuya_sensors.
func (p *Plugin) Tool(name string, args []byte) (string, error) {
	if name != "tuya_sensors" {
		return "", errors.New("no tool " + name)
	}
	p.refresh()
	if p.cli == nil {
		return "", errors.New("not signed in to Smart Life in her settings yet")
	}
	if len(p.sensors) == 0 {
		return "no Tuya sensor added in her settings yet", nil
	}
	var lines []string
	for _, s := range p.sensors {
		if r, ok := p.readings[s.ID]; ok {
			lines = append(lines, tuya.Line(s.Name, r, p.H.Now()))
		} else {
			lines = append(lines, s.Name+": not read ("+p.errs[s.ID]+")")
		}
	}
	return strings.Join(lines, "\n"), nil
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
	case "/ui/sensors/remove":
		id := arg("id")
		p.sensors = slices.DeleteFunc(p.sensors, func(x Sensor) bool { return x.ID == id })
		if err := p.save(); err != nil {
			return fail(500, err.Error())
		}
		delete(p.readings, id)
		p.observe("tuya_"+id, "")
		p.event()
	default:
		return 404, []byte("no " + path)
	}
	return 200, ok
}
