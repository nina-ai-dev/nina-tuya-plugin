package plugin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nina-ai-dev/nina-tuya-plugin/internal/native"
	"github.com/nina-ai-dev/nina-tuya-plugin/tuya"
)

var nh = &native.Host{} // the fake Tuya's own crypto

func ordered(h map[string]string) []string {
	var o []string
	for _, k := range []string{"X-appKey", "X-requestId", "X-sid", "X-time", "X-token"} {
		o = append(o, k, h[k])
	}
	return o
}

// smartLife is Tuya's sharing API with one account (user code UC1) and one TH sensor; the sign-in is confirmed once
// scanned is true. Its requests are opened and checked with the tuya package's own crypto (tested against Tuya's SDK).
// Unplugged (if given): the light switched off at the wall, as Tuya's cloud tells it: listed offline, its details
// still its last state, online included, and its commands refused with 2001.
// cloudLags: the cloud takes a command and reports its effect later (a read at once still gives the state before it)
var cloudLags atomic.Bool

func smartLife(scanned *atomic.Bool, unplugged ...*atomic.Bool) *httptest.Server {
	off := func() bool { return len(unplugged) > 0 && unplugged[0].Load() }
	var mu sync.Mutex
	light := map[string]string{"switch_led": "false", "bright_value_v2": "10"} // the light's data points (its commands set them)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1.0/m/life/home-assistant/qrcode/tokens") {
			switch {
			case r.Method == "POST" && r.URL.Query().Get("usercode") == "UC1":
				fmt.Fprint(w, `{"success":true,"result":{"qrcode":"qr123"}}`)
			case r.Method == "POST":
				fmt.Fprint(w, `{"success":false,"code":1004,"msg":"user code invalid"}`)
			case !scanned.Load():
				fmt.Fprint(w, `{"success":false,"code":1,"msg":"not scanned"}`)
			default:
				fmt.Fprintf(w, `{"success":true,"t":%d,"result":{"access_token":"a1","refresh_token":"r1","expire_time":7200,
				  "uid":"u1","endpoint":%q,"terminal_id":"t1","username":"ana@example.com"}}`, time.Now().UnixMilli(), "http://"+r.Host)
			}
			return
		}
		secret, hk := tuya.RequestSecret(nh, r.Header.Get("X-requestId"), "r1")
		h := map[string]string{}
		for _, k := range []string{"X-appKey", "X-requestId", "X-sid", "X-time", "X-token"} {
			h[k] = r.Header.Get(k)
		}
		body := ""
		if r.Method == "POST" {
			var b struct{ Encdata string }
			json.NewDecoder(r.Body).Decode(&b)
			body = b.Encdata
		}
		if r.Header.Get("X-sign") != tuya.SignRequest(nh, hk, ordered(h), r.URL.Query().Get("encdata"), body) || h["X-token"] != "a1" {
			fmt.Fprint(w, `{"success":false,"code":1004,"msg":"sign invalid"}`)
			return
		}
		var params map[string]any
		if e := r.URL.Query().Get("encdata"); e != "" {
			p, _ := tuya.Decrypt(nh, e, secret)
			json.Unmarshal(p, &params)
		}
		answer := func(v string) {
			enc, _ := tuya.Encrypt(nh, []byte(v), secret)
			fmt.Fprintf(w, `{"success":true,"t":%d,"result":%q}`, time.Now().UnixMilli(), enc)
		}
		switch {
		case r.URL.Path == "/v1.0/m/life/users/homes":
			answer(`[{"ownerId":"h1","name":"Home"}]`)
		case r.URL.Path == "/v1.0/m/life/ha/home/devices" && params["homeId"] == "h1":
			answer(`[{"id":"bfa75f76ed436d0166bjen","name":"TH sensor","category":"wsdcg","online":true},{"id":"bfae7cdac7f189f072g2jp","name":"Light","category":"dj","online":` + fmt.Sprint(!off()) + `}]`)
		case r.URL.Path == "/v1.0/m/life/ha/devices/detail":
			var ds []string
			mu.Lock()
			for _, id := range strings.Split(fmt.Sprint(params["devIds"]), ",") {
				switch id {
				case "bfa75f76ed436d0166bjen":
					ds = append(ds, `{"id":"bfa75f76ed436d0166bjen","name":"TH sensor","category":"wsdcg","online":true,
					  "status":[{"code":"va_temperature","value":214},{"code":"va_humidity","value":48},{"code":"battery_state","value":"high"}]}`)
				case "bfae7cdac7f189f072g2jp":
					ds = append(ds, `{"id":"bfae7cdac7f189f072g2jp","name":"Light","category":"dj","online":true,
					  "status":[{"code":"switch_led","value":`+light["switch_led"]+`},{"code":"bright_value_v2","value":`+light["bright_value_v2"]+`}]}`)
				}
			}
			mu.Unlock()
			answer("[" + strings.Join(ds, ",") + "]")
		case r.URL.Path == "/v1.1/m/thing/bfae7cdac7f189f072g2jp/commands" && r.Method == "POST" && off():
			fmt.Fprint(w, `{"success":false,"code":2001,"msg":"2001"}`)
		case r.URL.Path == "/v1.1/m/thing/bfae7cdac7f189f072g2jp/commands" && r.Method == "POST":
			p, err := tuya.Decrypt(nh, body, secret)
			var c struct {
				Commands []struct {
					Code  string
					Value any
				}
			}
			if err != nil || json.Unmarshal(p, &c) != nil || len(c.Commands) == 0 {
				fmt.Fprint(w, `{"success":false,"code":1109,"msg":"param illegal"}`)
				return
			}
			mu.Lock()
			for _, x := range c.Commands {
				if !cloudLags.Load() { // lagging: the command taken, its effect not reported yet (as Tuya's cloud, seconds later)
					light[x.Code] = fmt.Sprint(x.Value)
				}
			}
			mu.Unlock()
			answer(`true`)
		case r.URL.Path == "/v1.1/m/life/bfae7cdac7f189f072g2jp/specifications":
			answer(`{"functions":[{"code":"switch_led","type":"Boolean","values":"{}"},{"code":"bright_value_v2","type":"Integer","values":"{\"min\":10,\"max\":1000,\"scale\":0,\"step\":1}"}],"status":[]}`)
		case strings.HasSuffix(r.URL.Path, "/specifications"):
			answer(`{"functions":[],"status":[{"code":"va_temperature","values":"{\"scale\":1}"}]}`)
		default:
			fmt.Fprint(w, `{"success":false,"code":1106,"msg":"permission deny"}`)
		}
	}))
}

// told: what it told her, by action, the last of each kind (observe by key; plugin_event its state).
func told(h *native.Host) (lines map[string]string, state map[string]any, raw string) {
	lines = map[string]string{}
	for _, t := range h.TakeTold() {
		raw += t + "\n"
		action, arg, _ := strings.Cut(t, " ")
		var a struct {
			Key, Line string
			Data      map[string]any
		}
		json.Unmarshal([]byte(arg), &a)
		switch action {
		case "observe":
			lines[a.Key] = a.Line
		case "plugin_event":
			state = a.Data
		}
	}
	return
}

func call(p *Plugin, path string, body any) (int, string) {
	b, _ := json.Marshal(body)
	code, a := p.UI("POST", path, b)
	return code, string(a)
}

// Her card signs in with the Smart Life user code: a QR code on it, and once scanned in the app (asked about in her
// ticks) she is signed in, the account's devices offered; a sensor added by its ID gives her world its line at the
// next tick. Her screens never get the tokens; its settings (Nina's to keep) do. CONTROLS: a wrong user code gives no
// QR code; before the scan she is not signed in; a malformed ID and one not in the account are not added; the QR
// code expires after three minutes of ticks.
func TestHerCardSignsInAndAddsASensor(t *testing.T) {
	var scanned atomic.Bool
	srv := smartLife(&scanned)
	defer srv.Close()
	h := &native.Host{}
	p := &Plugin{H: h, LoginURL: srv.URL, Poll: 2 * time.Second}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if c, _ := call(p, "/ui/login", map[string]string{"user_code": "nope"}); c == 200 {
		t.Error("CONTROL: a wrong user code gave a QR code")
	}
	if c, a := call(p, "/ui/login", map[string]string{"user_code": "UC1"}); c != 200 {
		t.Fatalf("login: %d %s", c, a)
	}
	_, st, _ := told(h)
	if qr, _ := st["qr"].(string); qr != "data:image/png;base64,QR(tuyaSmart--qrLogin?token=qr123)" || st["signed_in"] != false {
		t.Fatalf("CONTROL: before the scan: %v", st)
	}
	p.Tick(now.Add(3 * time.Second))
	if p.cli != nil {
		t.Fatal("CONTROL: signed in before the scan")
	}
	scanned.Store(true)
	p.Tick(now.Add(6 * time.Second))
	_, st, raw := told(h)
	if st["signed_in"] != true || st["account"] != "ana@example.com" || st["qr"] != nil || len(st["devices"].([]any)) != 2 {
		t.Fatalf("signed in: %v", st)
	}
	if strings.Contains(raw, `"a1"`) || strings.Contains(raw, `"r1"`) || strings.Contains(raw, "access_token") {
		t.Errorf("a token went to her screens: %s", raw)
	}
	if c, _ := call(p, "/ui/sensors/add", map[string]string{"id": "not an id!"}); c == 200 {
		t.Error("CONTROL: a malformed ID was added")
	}
	if c, _ := call(p, "/ui/sensors/add", map[string]string{"id": "notinthisaccount0000"}); c == 200 {
		t.Error("CONTROL: a device not in the account was added")
	}
	if c, a := call(p, "/ui/sensors/add", map[string]string{"id": "bfa75f76ed436d0166bjen", "name": "office"}); c != 200 {
		t.Fatalf("add: %d %s", c, a)
	}
	p.Tick(time.Now())
	lines, st, _ := told(h)
	if l := lines["tuya_bfa75f76ed436d0166bjen"]; l != "sensor office (TH sensor): 21.4 °C, 48 % humidity, battery high" {
		t.Errorf("her world: %q", l)
	}
	if ss, _ := st["sensors"].([]any); len(ss) != 1 || ss[0].(map[string]any)["line"] == nil {
		t.Errorf("her card's sensors: %v", st["sensors"])
	}
	cfg := string(h.Config)
	if !strings.Contains(cfg, `"refresh_token":"r1"`) || !strings.Contains(cfg, `"id":"bfa75f76ed436d0166bjen","name":"office"`) {
		t.Errorf("its settings: %s", cfg)
	}
	if got, err := p.Tool("tuya_sensors", []byte("{}")); err != nil || !strings.Contains(got, "sensor office (TH sensor): 21.4 °C") {
		t.Errorf("her task's tool: %q %v", got, err)
	}
	// every device of the account, in her world; the light switched on and dimmed by her task's tool
	if got, _ := p.Tool("tuya_devices", nil); !strings.Contains(got, "light Light: off") || !strings.Contains(got, "sensor office (TH sensor): 21.4 °C") {
		t.Errorf("her task's devices: %q", got)
	}
	if got, err := p.Tool("tuya_control", []byte(`{"device":"light","action":"on"}`)); err != nil || got != "Light: on, 0 %" {
		t.Errorf("on: %q %v", got, err)
	}
	if got, err := p.Tool("tuya_control", []byte(`{"device":"Light","action":"brightness","value":40}`)); err != nil || got != "Light: on, 40 %" {
		t.Errorf("40 %%: %q %v", got, err)
	}
	if lines, _, _ := told(h); lines["tuya_bfae7cdac7f189f072g2jp"] != "light Light: on, 40 %" {
		t.Errorf("her world after: %q", lines["tuya_bfae7cdac7f189f072g2jp"])
	}
	if _, err := p.Tool("tuya_control", []byte(`{"device":"office","action":"on"}`)); err == nil || !strings.Contains(err.Error(), "nothing to switch") {
		t.Errorf("CONTROL: a sensor switched: %v", err)
	}
	if _, err := p.Tool("tuya_control", []byte(`{"device":"the moon","action":"on"}`)); err == nil {
		t.Error("CONTROL: a device not in the account switched")
	}
	// her home (home.go): the light given a room on its card joins her map with the sensor (its room "office"); her
	// rules' command reaches it by its entity; its states go to her world. Her rooms on its card, as she says them.
	h.Rooms = `[{"slot":"r1","name":"bedroom","words":["bedroom"]}]`
	p.sent = nil // every state given anew, as at its start
	if code, _ := call(p, "/ui/room", map[string]string{"id": "bfae7cdac7f189f072g2jp", "room": "bedroom"}); code != 200 {
		t.Fatalf("a room: %d", code)
	}
	d, err := p.Tool("nina_home_discover", []byte(`{"prev":"","overrides":""}`))
	if err != nil || !strings.Contains(d, `{"kind":"light","name":"Light","room":"bedroom","entity":"light.tuya_bfae7cdac7f189f072g2jp"}`) ||
		!strings.Contains(d, `{"kind":"thermometer","name":"TH sensor","room":"office","temperature":"sensor.tuya_bfa75f76ed436d0166bjen_temperature","humidity":"sensor.tuya_bfa75f76ed436d0166bjen_humidity"}`) {
		t.Errorf("its devices for her home: %s %v", d, err)
	}
	// each device by its own label, its category, under every name tuya_control takes it by (its port's known_as
	// names the kind: nina-live declares each name); the sensor too, whose category its port names no kind of
	if !strings.Contains(d, `{"label":"dj","names":["bfae7cdac7f189f072g2jp","Light","bedroom","bedroom (Light)"]}`) ||
		!strings.Contains(d, `{"label":"wsdcg","names":["bfa75f76ed436d0166bjen","TH sensor","office","office (TH sensor)"]}`) {
		t.Errorf("its devices' kinds: %s", d)
	}
	// the same as the semantic world's discovered event takes it (HOME-MODEL.md step 6): rooms by the person's names,
	// each with its thermometer's readings; the light switched on and off, in its room
	var w struct {
		Home struct {
			Rooms   []map[string]any `json:"rooms"`
			Devices []map[string]any `json:"devices"`
		} `json:"home"`
	}
	if err := json.Unmarshal([]byte(d), &w); err != nil || len(w.Home.Rooms) != 2 || len(w.Home.Devices) != 1 ||
		w.Home.Devices[0]["room"] != "bedroom" || w.Home.Devices[0]["entity"] != "light.tuya_bfae7cdac7f189f072g2jp" ||
		!strings.Contains(d, `{"uid":"office","name":"office","temperature":"sensor.tuya_bfa75f76ed436d0166bjen_temperature","humidity":"sensor.tuya_bfa75f76ed436d0166bjen_humidity"}`) {
		t.Errorf("its home for her world: %s %v", d, err)
	}
	// it keeps no clock of her world's (no settle of its own): not watch, so Nina keeps it when it is her home's first
	if got, _ := p.Tool("nina_home_wire", []byte(`{"map":"{}","map_path":""}`)); got != `{"device":true}` {
		t.Errorf("what it brings her home: %s", got)
	}
	if got, _ := p.Tool("nina_home_do", []byte(`{"kind":"light","role":"l1","op":"off","entity":"light.tuya_bfae7cdac7f189f072g2jp"}`)); got != `{"ok":true}` {
		t.Errorf("her rule's off: %s", got)
	}
	if got, _ := p.Tool("nina_home_do", []byte(`{"act":"turn_on","entity":"light.tuya_bfae7cdac7f189f072g2jp"}`)); got != `{"ok":true}` {
		t.Errorf("an order of the world's: %s", got)
	}
	if got, _ := p.Tool("nina_home_do", []byte(`{"act":"turn_off","entity":"light.tuya_bfae7cdac7f189f072g2jp"}`)); got != `{"ok":true}` {
		t.Errorf("an order of the world's: %s", got)
	}
	// her device layer's light ops (her glow host's): a brightness it has; a colour it has not, not ok (the asker
	// falls back to on and brightness)
	if got, _ := p.Tool("nina_home_do", []byte(`{"kind":"light","role":"l1","op":"brightness","value":35,"entity":"light.tuya_bfae7cdac7f189f072g2jp"}`)); got != `{"ok":true}` {
		t.Errorf("her glow's brightness: %s", got)
	}
	if got, _ := p.Tool("nina_home_do", []byte(`{"kind":"light","role":"l1","op":"hs","value":[30,100],"entity":"light.tuya_bfae7cdac7f189f072g2jp"}`)); got != `{"ok":false}` {
		t.Errorf("CONTROL: a colour for a light without one: %s", got)
	}
	if got, _ := p.Tool("nina_home_do", []byte(`{"kind":"light","role":"l1","op":"on","entity":"light.tuya_nothing"}`)); got != `{"ok":false}` {
		t.Errorf("CONTROL: a light not its own: %s", got)
	}
	// its brightness is a level of hers (2026-12-18: "dim the bedroom light to 40 percent" was refused, cannot set: the
	// light was declared on and off only): declared as Home Assistant's plugin declares a light's, set by her world's
	// order (act set, what brightness), the state kept as the cloud took it (no read in between), and told to her world
	// as brightness_pct while it is on
	if home := string(p.worldHome(nil)); !strings.Contains(home, `"can":["power","level"],"levels":{"brightness":{"from":"brightness_pct","min":0,"max":100}}`) {
		t.Errorf("a light that dims, its level: %s", home)
	}
	if got, _ := p.Tool("nina_home_do", []byte(`{"act":"turn_on","entity":"light.tuya_bfae7cdac7f189f072g2jp"}`)); got != `{"ok":true}` {
		t.Errorf("on: %s", got)
	}
	cloudLags.Store(true) // read at once, the cloud still says what was before the command
	if got, _ := p.Tool("nina_home_do", []byte(`{"act":"set","what":"brightness","value":"40","entity":"light.tuya_bfae7cdac7f189f072g2jp"}`)); got != `{"ok":true}` {
		t.Errorf("her world's level set: %s", got)
	}
	cloudLags.Store(false)
	var lt tuya.Thing
	for _, x := range p.things {
		if x.ID == "bfae7cdac7f189f072g2jp" {
			lt = x
		}
	}
	if lt.Status["bright_value_v2"] != "406" || lt.Status["switch_led"] != "true" {
		t.Errorf("the state kept after its commands: %v", lt.Status)
	}
	if hs := p.homeStates(lt); len(hs) == 0 || hs[0].state != "on" || hs[0].pct != "40" {
		t.Errorf("its state for her world: %+v", hs)
	}
	if got, _ := p.Tool("nina_home_do", []byte(`{"act":"set","what":"volume","value":"40","entity":"light.tuya_bfae7cdac7f189f072g2jp"}`)); got != `{"ok":false}` {
		t.Errorf("CONTROL: a level it has not: %s", got)
	}
	p.Tool("nina_home_do", []byte(`{"act":"turn_off","entity":"light.tuya_bfae7cdac7f189f072g2jp"}`)) // off again, as the rest expects it
	_, st, raw2 := told(h)
	for _, want := range []string{`home_event {"event":{"kind":"ha_state","ha":{"entity_id":"light.tuya_bfae7cdac7f189f072g2jp","state":"off","attributes":{}}}}`,
		`"entity_id":"sensor.tuya_bfa75f76ed436d0166bjen_temperature","state":"21.4","attributes":{"unit_of_measurement":"°C","device_class":"temperature"}`,
		// a room given (or moved: the T&H sensor from the kitchen to the living room) is her map's now: her home
		// asked to discover it again, not left to her next start
		"home_rediscover {}"} {
		if !strings.Contains(raw2, want) {
			t.Errorf("her world lacks %s:\n%s", want, raw2)
		}
	}
	if rs, _ := st["rooms"].([]any); len(rs) != 1 {
		t.Errorf("her rooms on its card: %v", st["rooms"])
	}
	p.Tick(p.H.Now().Add(6 * time.Minute)) // read again, nothing changed: nothing given again
	if _, _, raw := told(h); strings.Contains(raw, "home_event") || strings.Contains(raw, "home_rediscover") {
		t.Errorf("CONTROL: an unchanged state given again, or a rediscovery asked with no room changed:\n%s", raw)
	}
	// loaded again (Nina restarted): its settings read back
	q := &Plugin{H: h, LoginURL: srv.URL}
	if err := q.Start(); err != nil || q.cli == nil || len(q.sensors) != 2 || q.room("bfa75f76ed436d0166bjen") != "office" || q.room("bfae7cdac7f189f072g2jp") != "bedroom" {
		t.Errorf("its next start: %v %+v", err, q.sensors)
	}
	// CONTROL: a QR code not scanned in three minutes of ticks expires
	r := &Plugin{H: &native.Host{}, LoginURL: srv.URL}
	r.Start()
	scanned.Store(false)
	call(r, "/ui/login", map[string]string{"user_code": "UC1"})
	r.Tick(time.Now().Add(3*time.Minute + time.Second))
	if r.login != "expired" || r.qr != "" {
		t.Errorf("CONTROL: after three minutes: %q %q", r.login, r.qr)
	}
}

var _ = fmt.Sprint
