package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nina-ai-dev/nina-tuya-plugin/tuya"
)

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
		secret, hk := tuya.RequestSecret(r.Header.Get("X-requestId"), "r1")
		h := map[string]string{}
		for _, k := range []string{"X-appKey", "X-requestId", "X-sid", "X-time", "X-token"} {
			h[k] = r.Header.Get(k)
		}
		if r.Header.Get("X-sign") != tuya.SignRequest(hk, h, r.URL.Query().Get("encdata"), "") || h["X-token"] != "a1" {
			fmt.Fprint(w, `{"success":false,"code":1004,"msg":"sign invalid"}`)
			return
		}
		var params map[string]any
		if e := r.URL.Query().Get("encdata"); e != "" {
			p, _ := tuya.Decrypt(e, secret)
			json.Unmarshal(p, &params)
		}
		answer := func(v string) {
			enc, _ := tuya.Encrypt([]byte(v), secret)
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

// her panel: what the plugin posts (its token checked)
type panel struct {
	mu     sync.Mutex
	lines  map[string]string
	states []map[string]any
}

func (pn *panel) server(t *testing.T) *httptest.Server {
	pn.lines = map[string]string{}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a struct{ Action, Arg string }
		json.NewDecoder(r.Body).Decode(&a)
		var arg struct {
			Token, Key, Line string
			Data             map[string]any
		}
		json.Unmarshal([]byte(a.Arg), &arg)
		if arg.Token != "tok" {
			t.Errorf("posted without its token: %s", a.Arg)
		}
		pn.mu.Lock()
		defer pn.mu.Unlock()
		switch a.Action {
		case "observe":
			pn.lines[arg.Key] = arg.Line
		case "plugin_event":
			pn.states = append(pn.states, arg.Data)
		}
	}))
}

func (pn *panel) last() map[string]any {
	pn.mu.Lock()
	defer pn.mu.Unlock()
	if len(pn.states) == 0 {
		return nil
	}
	return pn.states[len(pn.states)-1]
}

func waitFor(t *testing.T, what string, ok func() bool) {
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
}

// Her card signs in with the Smart Life user code: a QR code on it, and once scanned in the app she is signed in, the
// account's devices offered; a sensor added by its ID gives her world its line. Her card's state never carries the
// tokens; tuya.json is the process's alone. CONTROLS: a wrong user code gives no QR code; before the scan she is not
// signed in; a malformed ID and one not in the account are not added.
func TestHerCardSignsInAndAddsASensor(t *testing.T) {
	var scanned atomic.Bool
	tuyaSrv := smartLife(&scanned)
	defer tuyaSrv.Close()
	pn := &panel{}
	nina := pn.server(t)
	defer nina.Close()
	p := &Plugin{Path: filepath.Join(t.TempDir(), "tuya.json"), Nina: &Nina{URL: nina.URL, Token: "tok"}, Now: time.Now,
		LoginURL: tuyaSrv.URL, Poll: 20 * time.Millisecond}
	mux := http.NewServeMux()
	p.Routes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	call := func(path string, body any) int {
		b, _ := json.Marshal(body)
		resp, err := http.Post(srv.URL+path, "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := call("/ui/login", map[string]string{"user_code": "nope"}); c == 200 {
		t.Error("CONTROL: a wrong user code gave a QR code")
	}
	if c := call("/ui/login", map[string]string{"user_code": "UC1"}); c != 200 {
		t.Fatalf("login: %d %v", c, pn.last())
	}
	st := p.State()
	if qr, _ := st["qr"].(string); !strings.HasPrefix(qr, "data:image/png;base64,") || st["signed_in"] != false {
		t.Fatalf("CONTROL: before the scan: %v", st)
	}
	scanned.Store(true)
	waitFor(t, "signed in", func() bool { return p.State()["signed_in"] == true && p.State()["devices"] != nil })
	if st := p.State(); st["account"] != "ana@example.com" || st["qr"] != nil || len(st["devices"].([]tuya.Device)) != 2 {
		t.Errorf("signed in: %v", st)
	}
	if c := call("/ui/sensors/add", map[string]string{"id": "not an id!"}); c == 200 {
		t.Error("CONTROL: a malformed ID was added")
	}
	if c := call("/ui/sensors/add", map[string]string{"id": "notinthisaccount0000"}); c == 200 {
		t.Error("CONTROL: a device not in the account was added")
	}
	if c := call("/ui/sensors/add", map[string]string{"id": "bfa75f76ed436d0166bjen", "name": "office"}); c != 200 {
		t.Fatalf("add: %d %v", c, pn.last())
	}
	waitFor(t, "her world's line", func() bool {
		pn.mu.Lock()
		defer pn.mu.Unlock()
		return pn.lines["tuya_bfa75f76ed436d0166bjen"] != ""
	})
	pn.mu.Lock()
	line := pn.lines["tuya_bfa75f76ed436d0166bjen"]
	pn.mu.Unlock()
	if line != "sensor office: 21.4 °C, 48 % humidity, battery high (just now)" {
		t.Errorf("her world: %q", line)
	}
	b, _ := json.Marshal(pn.states)
	if strings.Contains(string(b), "a1") && strings.Contains(string(b), `"access_token"`) || strings.Contains(string(b), "r1\"") {
		t.Errorf("a token went to her screens: %s", b)
	}
	fi, err := os.Stat(p.Path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("tuya.json: %v %v", fi, err)
	}
	var saved Settings
	sb, _ := os.ReadFile(p.Path)
	json.Unmarshal(sb, &saved)
	if saved.Account == nil || saved.Account.RefreshToken != "r1" || len(saved.Sensors) != 1 {
		t.Errorf("saved %s", sb)
	}
}
