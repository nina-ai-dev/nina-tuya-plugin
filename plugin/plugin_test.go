package plugin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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
func smartLife(scanned *atomic.Bool) *httptest.Server {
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
		if r.Header.Get("X-sign") != tuya.SignRequest(nh, hk, ordered(h), r.URL.Query().Get("encdata"), "") || h["X-token"] != "a1" {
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
			answer(`[{"id":"bfa75f76ed436d0166bjen","name":"TH sensor","category":"wsdcg","online":true},{"id":"bfae7cdac7f189f072g2jp","name":"Light","category":"dj","online":true}]`)
		case r.URL.Path == "/v1.0/m/life/ha/devices/detail" && params["devIds"] == "bfa75f76ed436d0166bjen":
			answer(`[{"id":"bfa75f76ed436d0166bjen","name":"TH sensor","online":true,"update_time":` + fmt.Sprint(time.Now().Unix()) + `,
			  "status":[{"code":"va_temperature","value":214},{"code":"va_humidity","value":48},{"code":"battery_state","value":"high"}]}]`)
		case r.URL.Path == "/v1.0/m/life/ha/devices/detail":
			answer(`[]`)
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
	if l := lines["tuya_bfa75f76ed436d0166bjen"]; l != "sensor office: 21.4 °C, 48 % humidity, battery high (just now)" {
		t.Errorf("her world: %q", l)
	}
	if ss, _ := st["sensors"].([]any); len(ss) != 1 || ss[0].(map[string]any)["line"] == nil {
		t.Errorf("her card's sensors: %v", st["sensors"])
	}
	cfg := string(h.Config)
	if !strings.Contains(cfg, `"refresh_token":"r1"`) || !strings.Contains(cfg, `"id":"bfa75f76ed436d0166bjen","name":"office"`) {
		t.Errorf("its settings: %s", cfg)
	}
	if got, err := p.Tool("tuya_sensors", []byte("{}")); err != nil || !strings.HasPrefix(got, "office: 21.4 °C") {
		t.Errorf("her task's tool: %q %v", got, err)
	}
	// loaded again (Nina restarted): its settings read back
	q := &Plugin{H: h, LoginURL: srv.URL}
	if err := q.Start(); err != nil || q.cli == nil || len(q.sensors) != 1 || q.sensors[0].Name != "office" {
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
